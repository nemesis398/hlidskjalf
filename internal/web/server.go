// Package web serves the hub's screens: server-rendered HTML read only from
// the in-memory snapshot, so no request waits on Beszel or Kuma.
package web

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"html/template"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nemesis398/hlidskjalf/internal/beszel"
	"github.com/nemesis398/hlidskjalf/internal/config"
	"github.com/nemesis398/hlidskjalf/internal/inventory"
	"github.com/nemesis398/hlidskjalf/internal/state"
	assets "github.com/nemesis398/hlidskjalf/web"
)

// Nerd Font icons the screens use; the font subset in web/static/font holds them.
const (
	iconBrand   = "\U000F056E"
	iconNeeds   = "\U000F002A"
	iconBackups = "\U000F006F"
	iconUpdates = "\U000F06B0"
	iconAlerts  = "\U000F0026"
	iconAgents  = "\U000F06A9"
)

var icons = map[string]string{
	"brand": iconBrand, "needs": iconNeeds, "backups": iconBackups,
	"updates": iconUpdates, "alerts": iconAlerts, "agents": iconAgents,
}

// tabs are the bar's six tabs, in order.
var tabs = []struct{ Name, Href string }{
	{"Home", "/"}, {"Machines", "/coverage"}, {"Services", "/services"},
	{"Agents", "/agents"}, {"Config", "/config"}, {"Reports", "/reports"},
}

// Server serves the screens. Build it with NewServer.
type Server struct {
	cfg    config.Config
	st     store
	now    func() time.Time
	loc    *time.Location
	secret []byte // the edge secret; empty lets nobody in
	users  map[string]bool
	away   map[string]bool
	expiry time.Time // the Beszel token's expiry; zero when unknown
	inv    inventory.Inventory

	pages   map[string]*template.Template // by template file, each joined with layout.html
	static  map[string]asset
	timings *timings
	mux     *http.ServeMux

	pingEvery     time.Duration   // how often the event stream keeps itself alive
	coalesceEvery time.Duration   // how long the event stream waits before it writes
	stop          <-chan struct{} // closed when the server shuts down; nil never is
}

// store is what the server reads: the current snapshot, and the channel the
// next publish closes.
type store interface {
	Current() *state.Snapshot
	Changed() <-chan struct{}
}

type asset struct {
	body, gz []byte
	ctype    string
	hash     string
}

var bufPool = sync.Pool{New: func() any { return new(bytes.Buffer) }}

// NewServer returns the hub's HTTP handler. Templates and static files are
// read once, here, from web.FS. It reads the edge secret from the environment
// variable cfg.EdgeSecretEnv.
func NewServer(cfg config.Config, st *state.Store, opts ...Option) http.Handler {
	return newServer(cfg, st, time.Now, opts...)
}

// Option configures a Server.
type Option func(*Server)

// WithStop gives the server a channel whose close ends every open event
// stream. http.Server.Shutdown waits for running handlers and cancels none of
// their requests, so serve closes it from RegisterOnShutdown.
func WithStop(stop <-chan struct{}) Option {
	return func(s *Server) { s.stop = stop }
}

// WithInventory gives the server the inventory it compares the tools with.
// Without it the server knows no hosts.
func WithInventory(inv inventory.Inventory) Option {
	return func(s *Server) { s.inv = inv }
}

func newServer(cfg config.Config, st store, now func() time.Time, opts ...Option) *Server {
	loc, err := time.LoadLocation(cmp.Or(cfg.Timezone, "Europe/Berlin"))
	if err != nil {
		slog.Error("web: timezone unknown, using UTC", "timezone", cfg.Timezone, "err", err)
		loc = time.UTC
	}
	s := &Server{
		cfg:           cfg,
		st:            st,
		now:           now,
		loc:           loc,
		users:         set(cfg.AllowedUsers),
		away:          set(cfg.AwayWhenDown),
		static:        loadStatic(),
		timings:       newTimings("/", "/status"),
		pingEvery:     25 * time.Second,
		coalesceEvery: time.Second,
	}
	for _, opt := range opts {
		opt(s)
	}
	if cfg.EdgeSecretEnv != "" {
		s.secret = []byte(os.Getenv(cfg.EdgeSecretEnv))
	}
	if len(s.secret) == 0 {
		slog.Error("web: no edge secret, every page answers 403", "env", cfg.EdgeSecretEnv)
	}
	if cfg.Beszel.TokenEnv != "" {
		s.expiry, _ = beszel.TokenExpiry(os.Getenv(cfg.Beszel.TokenEnv))
	}
	s.pages = s.parsePages("home.html", "status.html", "coverage.html")

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /static/", s.serveStatic)
	mux.Handle("GET /{$}", s.requireUser(http.HandlerFunc(s.serveHome)))
	mux.Handle("GET /status", s.requireUser(http.HandlerFunc(s.serveStatus)))
	mux.Handle("GET /coverage", s.requireUser(http.HandlerFunc(s.serveCoverage)))
	mux.Handle("GET /events", s.requireUser(http.HandlerFunc(s.serveEvents)))
	mux.Handle("POST /ui/timing", s.requireUser(http.HandlerFunc(s.timings.serve)))
	s.mux = mux
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	s.mux.ServeHTTP(w, r)
}

// requireUser passes a request only when X-Hlidskjalf-Edge carries the edge
// secret and Remote-User is a non-empty, allowed user. Caddy sets both after Authelia;
// a bearer token never passes here.
func (s *Server) requireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		edge := []byte(r.Header.Get("X-Hlidskjalf-Edge"))
		user := r.Header.Get("Remote-User")
		if len(s.secret) == 0 || subtle.ConstantTimeCompare(edge, s.secret) != 1 || user == "" || !s.users[user] {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func set(list []string) map[string]bool {
	m := make(map[string]bool, len(list))
	for _, v := range list {
		m[v] = true
	}
	return m
}

// parsePages parses layout.html with each page template into its own set.
func (s *Server) parsePages(names ...string) map[string]*template.Template {
	funcs := template.FuncMap{
		"static": s.staticURL,
		"icon":   func(name string) string { return icons[name] },
	}
	base := template.Must(template.New("").Funcs(funcs).ParseFS(assets.FS, "templates/layout.html"))
	out := make(map[string]*template.Template, len(names))
	for _, n := range names {
		out[n] = template.Must(template.Must(base.Clone()).ParseFS(assets.FS, "templates/"+n))
	}
	return out
}

// page is what layout.html renders: the bar, and the page's own data in Main.
type page struct {
	Tab   string
	Needs int
	Clock string
	Seq   uint64 // the Seq of the snapshot this page was rendered from
	Main  any
}

type tab struct {
	Name, Href string
	On         bool
}

func (p page) Tabs() []tab {
	out := make([]tab, len(tabs))
	for i, t := range tabs {
		out[i] = tab{t.Name, t.Href, t.Name == p.Tab}
	}
	return out
}

// render executes a page into a pooled buffer and writes it once.
func (s *Server) render(w http.ResponseWriter, name string, p page) {
	buf := bufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer bufPool.Put(buf)
	if err := s.pages[name].ExecuteTemplate(buf, "layout", p); err != nil {
		slog.Error("web: render", "page", name, "err", err)
		http.Error(w, "render failed", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	w.Write(buf.Bytes())
}

func (s *Server) clock(now time.Time) string {
	return now.In(s.loc).Format("Mon 02 Jan 15:04")
}

// loadStatic reads web/static once, gzips what compresses and hashes every
// file for its URL.
func loadStatic() map[string]asset {
	sub, err := fs.Sub(assets.FS, "static")
	if err != nil {
		panic(err)
	}
	out := map[string]asset{}
	err = fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := fs.ReadFile(sub, p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(body)
		a := asset{body: body, hash: hex.EncodeToString(sum[:6])}
		a.ctype = cmp.Or(mime.TypeByExtension(path.Ext(p)), "application/octet-stream")
		switch path.Ext(p) {
		case ".css", ".js", ".txt":
			var gz bytes.Buffer
			zw, _ := gzip.NewWriterLevel(&gz, gzip.BestCompression)
			zw.Write(body)
			zw.Close()
			a.gz = gz.Bytes()
		}
		out[p] = a
		return nil
	})
	if err != nil {
		panic(err)
	}
	// A stylesheet names other static files (the fonts); give each its hash,
	// then hash the rewritten stylesheet, so no immutable URL goes unhashed.
	for p, a := range out {
		if path.Ext(p) != ".css" {
			continue
		}
		a.body = staticRefRE.ReplaceAllFunc(a.body, func(m []byte) []byte {
			name := string(staticRefRE.FindSubmatch(m)[1])
			ref, ok := out[name]
			if !ok {
				panic("web: " + p + " names a missing static file " + name)
			}
			return []byte(`url("/static/` + name + "?h=" + ref.hash + `")`)
		})
		sum := sha256.Sum256(a.body)
		a.hash = hex.EncodeToString(sum[:6])
		var gz bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&gz, gzip.BestCompression)
		zw.Write(a.body)
		zw.Close()
		a.gz = gz.Bytes()
		out[p] = a
	}
	return out
}

// staticRefRE matches a url("/static/...") reference without a query.
var staticRefRE = regexp.MustCompile(`url\("/static/([^"?]+)"\)`)

// staticURL is the URL of a static file, with its content hash so an
// immutable cache never keeps an old copy.
func (s *Server) staticURL(name string) string {
	return "/static/" + name + "?h=" + s.static[name].hash
}

func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request) {
	a, ok := s.static[strings.TrimPrefix(r.URL.Path, "/static/")]
	if !ok {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", a.ctype)
	h.Set("Cache-Control", "max-age=31536000, immutable")
	body := a.body
	if a.gz != nil {
		h.Set("Vary", "Accept-Encoding")
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			h.Set("Content-Encoding", "gzip")
			body = a.gz
		}
	}
	w.Write(body)
}

// sourceOrder is the order sources are listed in; others follow by name.
var sourceOrder = []string{"beszel", "beszel-stats", "beszel-alerts", "beszel-token", "kuma"}

func sourceNames(m map[string]state.Source) []string {
	out := slices.Clone(sourceOrder)
	var rest []string
	for k := range m {
		if !slices.Contains(sourceOrder, k) {
			rest = append(rest, k)
		}
	}
	slices.Sort(rest)
	return append(out, rest...)
}

type statusSource struct {
	Name, Age, Err string
	OK             bool
}

type statusView struct {
	Warnings []string
	Sources  []statusSource
	Keep     int
	Timings  []timingRow
	Expiry   string // the Beszel token's expiry date; empty when unknown
}

func (s *Server) serveStatus(w http.ResponseWriter, r *http.Request) {
	snap := s.st.Current()
	now := s.now()
	v := statusView{Keep: keepTimings, Timings: s.timings.rows()}
	if !s.expiry.IsZero() {
		v.Expiry = s.expiry.UTC().Format("2006-01-02")
	}
	for _, name := range sourceNames(snap.Sources) {
		src := snap.Sources[name]
		a := age(now, src.At)
		v.Sources = append(v.Sources, statusSource{Name: name, Age: a, Err: src.Err, OK: src.OK})
		if !src.OK {
			if a != "never" {
				a += " old"
			}
			v.Warnings = append(v.Warnings, name+": "+a+", "+cmp.Or(src.Err, "no data"))
		}
	}
	s.render(w, "status.html", page{Tab: "", Needs: len(s.buildHome(snap, now).Needs), Clock: s.clock(now), Seq: snap.Seq, Main: v})
}
