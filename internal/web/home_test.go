package web

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nemesis398/hlidskjalf/internal/config"
	"github.com/nemesis398/hlidskjalf/internal/state"
	assets "github.com/nemesis398/hlidskjalf/web"
)

const (
	testSecretEnv = "HLIDSKJALF_TEST_EDGE_SECRET"
	testSecret    = "0123456789abcdef0123456789abcdef"
)

// fixture loads testdata/snapshots/<name>.json.
func fixture(t testing.TB, name string) *state.Snapshot {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "snapshots", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var snap state.Snapshot
	if err := json.Unmarshal(b, &snap); err != nil {
		t.Fatal(err)
	}
	return &snap
}

// testConfig lists the fixture's non-backup monitors as core services and
// its last system as away when down.
func testConfig(snap *state.Snapshot) config.Config {
	cfg := config.Config{
		Timezone:      "Europe/Berlin",
		AllowedUsers:  []string{"alice"},
		EdgeSecretEnv: testSecretEnv,
	}
	for _, m := range snap.Monitors {
		if m.Group != "Backups" {
			cfg.CoreServices = append(cfg.CoreServices, m.Name)
		}
	}
	if n := len(snap.Systems); n > 0 {
		cfg.AwayWhenDown = []string{snap.Systems[n-1].Name}
	}
	return cfg
}

// testServer serves snap with the clock stopped at snap.At.
func testServer(t testing.TB, cfg config.Config, snap *state.Snapshot) http.Handler {
	t.Helper()
	t.Setenv(testSecretEnv, testSecret)
	return newServer(cfg, state.Fake(snap), func() time.Time { return snap.At })
}

func get(t testing.TB, h http.Handler, path, user, secret string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if user != "" {
		req.Header.Set("Remote-User", user)
	}
	if secret != "" {
		req.Header.Set("X-Hlidskjalf-Edge", secret)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// home renders Home for snap as alice.
func home(t testing.TB, cfg config.Config, snap *state.Snapshot) string {
	t.Helper()
	rec := get(t, testServer(t, cfg, snap), "/", "alice", testSecret)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d: %s", rec.Code, rec.Body)
	}
	return rec.Body.String()
}

// row returns the <tr> of the machine row that names name.
func row(t *testing.T, html, name string) string {
	t.Helper()
	for _, tr := range regexp.MustCompile(`(?s)<tr[ >].*?</tr>`).FindAllString(html, -1) {
		if strings.Contains(tr, ">"+name+"<") {
			return tr
		}
	}
	t.Fatalf("no row for %s", name)
	return ""
}

func TestHomeShowsEverySystem(t *testing.T) {
	snap := fixture(t, "normal")
	html := home(t, testConfig(snap), snap)
	var at []int
	for _, name := range []string{"alpha", "beta", "gamma"} {
		i := strings.Index(html, `<td class="name w-name">`+name+`</td>`)
		if i < 0 {
			t.Fatalf("no row for %s", name)
		}
		at = append(at, i)
	}
	if !slices.IsSorted(at) {
		t.Errorf("rows out of order: %v", at)
	}
	if n := strings.Count(html, `<td class="name w-name">`); n != 3 {
		t.Errorf("machine rows = %d, want 3", n)
	}
	for _, svc := range testConfig(snap).CoreServices {
		if !strings.Contains(html, `>`+svc+`<`) {
			t.Errorf("core service %s missing", svc)
		}
	}
}

func TestHomeRequiresRemoteUser(t *testing.T) {
	snap := fixture(t, "normal")
	h := testServer(t, testConfig(snap), snap)
	cases := []struct {
		user, secret string
		want         int
	}{
		{"", "", http.StatusForbidden},
		{"", testSecret, http.StatusForbidden},
		{"mallory", testSecret, http.StatusForbidden},
		{"alice", "", http.StatusForbidden},
		{"alice", "wrong", http.StatusForbidden},
		{"alice", testSecret, http.StatusOK},
	}
	for _, c := range cases {
		for _, path := range []string{"/", "/status"} {
			if got := get(t, h, path, c.user, c.secret).Code; got != c.want {
				t.Errorf("%s user=%q secret=%q: %d, want %d", path, c.user, c.secret, got, c.want)
			}
		}
	}
	// A bearer token alone never passes requireUser.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer "+testSecret)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("bearer alone: %d, want 403", rec.Code)
	}
	// An empty secret in the environment lets nobody in.
	t.Setenv(testSecretEnv, "")
	h = newServer(testConfig(snap), state.Fake(snap), func() time.Time { return snap.At })
	if got := get(t, h, "/", "alice", "").Code; got != http.StatusForbidden {
		t.Errorf("empty secret: %d, want 403", got)
	}
	if got := get(t, h, "/healthz", "", "").Code; got != http.StatusOK {
		t.Errorf("/healthz: %d, want 200", got)
	}
}

func TestDiskAt80IsPeach(t *testing.T) {
	snap := fixture(t, "normal")
	snap.Systems[0].Info.DiskPct = 80.0
	snap.Systems[1].Info.DiskPct = 79.9
	snap.Systems[2].Info.DiskPct = 12.0
	html := home(t, testConfig(snap), snap)
	if !strings.Contains(row(t, html, "alpha"), `<td class="num w-pct w">80.0</td>`) {
		t.Errorf("disk at 80 %% not Peach: %s", row(t, html, "alpha"))
	}
	if strings.Contains(row(t, html, "beta"), `w-pct w"`) {
		t.Errorf("disk at 79.9 %% is Peach")
	}
	if !strings.Contains(html, `<a class="stat warn" href="/status">`+iconNeeds+` 1 needs you</a>`) {
		t.Errorf("needs-you count is not 1 in Peach")
	}
}

func TestAwayIsOverlay0NotRed(t *testing.T) {
	snap := fixture(t, "normal")
	snap.Systems[2].Status = "down"
	id := snap.Systems[2].ID
	snap.CPU24[id] = snap.CPU24[id][:len(snap.CPU24[id])-2] // last record 40 min ago
	snap.Alerts = append(snap.Alerts, state.AlertItem{At: snap.At.Add(-time.Hour), Source: "beszel", Subject: "gamma", Text: "Status 0"})
	html := home(t, testConfig(snap), snap)
	tr := row(t, html, "gamma")
	if !strings.HasPrefix(tr, `<tr class="away">`) {
		t.Errorf("away row lacks class away: %s", tr)
	}
	if strings.Contains(tr, "var(--red)") || strings.Contains(tr, "down") || strings.Contains(tr, " r\"") {
		t.Errorf("away row is red: %s", tr)
	}
	if !strings.Contains(tr, "away 40 min") {
		t.Errorf("away row lacks its age: %s", tr)
	}
	if strings.Contains(html, "Status 0") || !strings.Contains(html, ">1, recovered<") {
		t.Errorf("an away system's status alert reached Home")
	}
	css := readStatic(t, "style.css")
	if !regexp.MustCompile(`tr\.away td \{[^}]*var\(--overlay0\)`).MatchString(css) {
		t.Errorf("tr.away is not Overlay0 in style.css")
	}

	// The same machine, not in away_when_down, is failed.
	cfg := testConfig(snap)
	cfg.AwayWhenDown = nil
	if tr := row(t, home(t, cfg, snap), "gamma"); !strings.HasPrefix(tr, `<tr class="down">`) {
		t.Errorf("a down machine not in away_when_down is not failed: %s", tr)
	}
}

func TestStaleSourceShowsAge(t *testing.T) {
	snap := fixture(t, "normal")
	snap.Sources["beszel"] = state.Source{At: snap.At.Add(-12 * time.Minute), Err: "beszel: no systems"}
	snap.Sources["kuma"] = state.Source{Err: "kuma: connection refused"}
	html := home(t, testConfig(snap), snap)
	tr := row(t, html, "alpha")
	if !strings.Contains(tr, `<td class="seen w-age stale">12 min</td>`) || !strings.Contains(tr, `<td class="num w-pct stale">`) {
		t.Errorf("stale beszel row lacks its age in Overlay0: %s", tr)
	}
	if !strings.Contains(html, `<span class="ms w-age stale">never</span>`) {
		t.Errorf("a never-polled kuma does not read never")
	}
	status := get(t, testServer(t, testConfig(snap), snap), "/status", "alice", testSecret).Body.String()
	for _, want := range []string{`<p class="warn">beszel: 12 min old, beszel: no systems</p>`, `<p class="warn">kuma: never, kuma: connection refused</p>`} {
		if !strings.Contains(status, want) {
			t.Errorf("/status lacks %q", want)
		}
	}
}

var tagRE = regexp.MustCompile(`<(/?[a-zA-Z][a-zA-Z0-9]*)((?:[^>"]|"[^"]*")*)>`)
var classRE = regexp.MustCompile(`\bclass="([^"]*)"`)

// skeleton is the sequence of elements and their classes, without text.
func skeleton(html string) []string {
	var out []string
	for _, m := range tagRE.FindAllStringSubmatch(html, -1) {
		s := m[1]
		if c := classRE.FindStringSubmatch(m[2]); c != nil {
			s += "." + strings.ReplaceAll(c[1], " ", ".")
		}
		out = append(out, s)
	}
	return out
}

func TestWidestValuesKeepTheLayout(t *testing.T) {
	normal, widest := fixture(t, "normal"), fixture(t, "widest")
	a, b := skeleton(home(t, testConfig(normal), normal)), skeleton(home(t, testConfig(widest), widest))
	if len(a) < 100 {
		t.Fatalf("skeleton too short: %d", len(a))
	}
	if !slices.Equal(a, b) {
		for i := range min(len(a), len(b)) {
			if a[i] != b[i] {
				t.Fatalf("layouts differ at element %d: %s vs %s", i, a[i], b[i])
			}
		}
		t.Fatalf("layouts differ in length: %d vs %d", len(a), len(b))
	}
	html := home(t, testConfig(widest), widest)
	for _, want := range []string{">100.0<", ">gamma-relay-0002<", ">1000 ms<", ">9999 d<"} {
		if !strings.Contains(html, want) {
			t.Errorf("widest Home lacks %q", want)
		}
	}
}

func readStatic(t testing.TB, name string) string {
	t.Helper()
	b, err := assets.FS.ReadFile("static/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestHomeWeight(t *testing.T) {
	snap := fixture(t, "widest")
	total := len(home(t, testConfig(snap), snap)) + len(readStatic(t, "style.css")) + len(readStatic(t, "timing.js"))
	if total >= 200<<10 {
		t.Errorf("Home weighs %d bytes, budget 200 KB", total)
	}
	if n := len(readStatic(t, "timing.js")); n >= 1024 {
		t.Errorf("timing.js is %d bytes, budget 1 KB", n)
	}
}

func TestHomeBudget(t *testing.T) {
	snap := fixture(t, "normal")
	h := testServer(t, testConfig(snap), snap)
	var took []time.Duration
	for range 200 {
		start := time.Now()
		rec := get(t, h, "/", "alice", testSecret)
		took = append(took, time.Since(start))
		if rec.Code != http.StatusOK {
			t.Fatal(rec.Code)
		}
	}
	slices.Sort(took)
	if p95 := took[189]; p95 >= 50*time.Millisecond {
		t.Errorf("Home p95 = %v, budget 50 ms", p95)
	}
}

func TestTimingKeepsP95(t *testing.T) {
	snap := fixture(t, "normal")
	h := testServer(t, testConfig(snap), snap)
	for i := range 600 {
		body := `{"path":"/","responseStart":` + itoa(i) + `,"domContentLoadedEventEnd":` + itoa(2*i) + `,"loadEventEnd":` + itoa(3*i) + `}`
		req := httptest.NewRequest(http.MethodPost, "/ui/timing", strings.NewReader(body))
		req.Header.Set("Remote-User", "alice")
		req.Header.Set("X-Hlidskjalf-Edge", testSecret)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("POST /ui/timing = %d", rec.Code)
		}
	}
	// Kept: 100..599. Nearest rank: p50 is the 250th (349), p95 the 475th (574).
	status := get(t, h, "/status", "alice", testSecret).Body.String()
	want := `<tr><td class="w-name">/</td><td class="w-age">500</td><td class="w-age">349</td><td class="w-age">574</td><td class="w-age">698</td><td class="w-age">1148</td><td class="w-age">1047</td><td class="w-age">1722</td></tr>`
	if !strings.Contains(status, want) {
		t.Errorf("/status timings:\n%s\nwant row %s", status, want)
	}
	// Unknown paths and junk are not kept.
	for _, body := range []string{`{"path":"/nope","responseStart":1}`, `{"path":"/","responseStart":-1}`, `not json`} {
		req := httptest.NewRequest(http.MethodPost, "/ui/timing", strings.NewReader(body))
		req.Header.Set("Remote-User", "alice")
		req.Header.Set("X-Hlidskjalf-Edge", testSecret)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", body, rec.Code)
		}
	}
}

func TestStaticIsImmutableAndGzipped(t *testing.T) {
	snap := fixture(t, "normal")
	h := testServer(t, testConfig(snap), snap)
	req := httptest.NewRequest(http.MethodGet, "/static/style.css", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "max-age=31536000, immutable" || rec.Header().Get("Content-Encoding") != "gzip" {
		t.Errorf("static: %d %v", rec.Code, rec.Header())
	}
	if !strings.Contains(home(t, testConfig(snap), snap), `href="/static/style.css?h=`) {
		t.Errorf("Home does not link the hashed stylesheet")
	}
}

func itoa(i int) string {
	b, _ := json.Marshal(i)
	return string(b)
}

func BenchmarkHome(b *testing.B) {
	snap := fixture(b, "normal")
	h := testServer(b, testConfig(snap), snap)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Remote-User", "alice")
	req.Header.Set("X-Hlidskjalf-Edge", testSecret)
	b.ReportAllocs()
	for b.Loop() {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		io.Discard.Write(rec.Body.Bytes())
	}
}

func TestEmptyRemoteUserRefused(t *testing.T) {
	snap := fixture(t, "normal")
	cfg := testConfig(snap)
	cfg.AllowedUsers = []string{"alice", ""}
	h := testServer(t, cfg, snap)
	for _, path := range []string{"/", "/status"} {
		if got := get(t, h, path, "", testSecret).Code; got != http.StatusForbidden {
			t.Errorf("%s with the edge secret and no Remote-User: %d, want 403", path, got)
		}
	}
}

func TestEveryStaticURLIsHashed(t *testing.T) {
	snap := fixture(t, "normal")
	h := testServer(t, testConfig(snap), snap)
	css := get(t, h, "/static/style.css", "", "").Body.String()
	status := get(t, h, "/status", "alice", testSecret).Body.String()
	urlRE := regexp.MustCompile(`/static/[^"')\s]+`)
	urls := urlRE.FindAllString(home(t, testConfig(snap), snap)+status+css, -1)
	if len(urls) < 4 {
		t.Fatalf("found only %d static URLs: %v", len(urls), urls)
	}
	for _, u := range urls {
		p, hash, ok := strings.Cut(u, "?h=")
		if !ok {
			t.Errorf("%s carries no ?h=", u)
			continue
		}
		rec := get(t, h, p, "", "")
		sum := sha256.Sum256(rec.Body.Bytes())
		if rec.Code != http.StatusOK || hex.EncodeToString(sum[:6]) != hash {
			t.Errorf("%s: %d, hash of the served file is %x", u, rec.Code, sum[:6])
		}
	}
}

func TestStaleBeszelKeepsMarks(t *testing.T) {
	snap := fixture(t, "normal")
	snap.Sources["beszel"] = state.Source{At: snap.At.Add(-12 * time.Minute), Err: "beszel: no systems"}
	snap.Systems[0].Info.DiskPct = 85.0
	snap.Systems[1].Info.DiskPct = 12.0
	snap.Systems[2].Status = "down"
	html := home(t, testConfig(snap), snap)
	alpha := row(t, html, "alpha")
	if !strings.Contains(alpha, `<td class="num w-pct w">85.0</td>`) || !strings.Contains(alpha, `<td class="seen w-age stale">12 min</td>`) {
		t.Errorf("stale disk at 85 %% lacks Peach or its age: %s", alpha)
	}
	if !strings.Contains(html, iconNeeds+` 1 needs you</a>`) {
		t.Errorf("needs-you count is not 1")
	}
	if g := row(t, html, "gamma"); !strings.Contains(g, `<td class="seen w-age stale">away 12 min</td>`) {
		t.Errorf("stale away row lost its word: %s", g)
	}
	cfg := testConfig(snap)
	cfg.AwayWhenDown = nil
	g := row(t, home(t, cfg, snap), "gamma")
	if !strings.HasPrefix(g, `<tr class="down stale">`) || !strings.Contains(g, `>down 12 min</td>`) {
		t.Errorf("stale down row: %s", g)
	}
	css := readStatic(t, "style.css")
	if !regexp.MustCompile(`tr\.down\.stale td\.name, tr\.down\.stale td\.seen \{[^}]*var\(--overlay0\)`).MatchString(css) {
		t.Errorf("a stale down row is not Overlay0 in style.css")
	}
}

func TestStaleKumaMarksEveryValue(t *testing.T) {
	snap := fixture(t, "normal")
	snap.Sources["kuma"] = state.Source{At: snap.At.Add(-5 * time.Minute), Err: "kuma: timeout"}
	html := home(t, testConfig(snap), snap)
	for _, want := range []string{`<span class="dot stale">`, `<span class="beats stale">`, `<span class="up w-pct stale">`, `<span class="ms w-age stale">5 min</span>`} {
		if n := strings.Count(html, want); n != len(testConfig(snap).CoreServices) {
			t.Errorf("%q on %d services, want every one", want, n)
		}
	}
	if !regexp.MustCompile(`<div class="cell[^"]* stale"><div class="k"><i>` + iconBackups).MatchString(html) {
		t.Errorf("the backups cell is not stale")
	}
	css := readStatic(t, "style.css")
	for _, sel := range []string{`.s .dot.stale`, `.beats.stale span:not(.n)`, `.up.stale`, `.cell.stale .v`} {
		if !regexp.MustCompile(regexp.QuoteMeta(sel) + `[^{]*\{[^}]*var\(--overlay0\)`).MatchString(css) {
			t.Errorf("%s is not Overlay0 in style.css", sel)
		}
	}
}

func TestStatusShowsTokenExpiry(t *testing.T) {
	snap := fixture(t, "normal")
	cfg := testConfig(snap)
	cfg.Beszel.TokenEnv = "HLIDSKJALF_TEST_BESZEL_TOKEN"
	exp := snap.At.Add(200 * 24 * time.Hour).UTC()
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"exp":` + strconv.FormatInt(exp.Unix(), 10) + `}`))
	t.Setenv(cfg.Beszel.TokenEnv, "x."+payload+".y")
	status := get(t, testServer(t, cfg, snap), "/status", "alice", testSecret).Body.String()
	if want := "beszel token expires " + exp.Format("2006-01-02"); !strings.Contains(status, want) {
		t.Errorf("/status lacks %q", want)
	}
}

// svc returns the service row of Home that names name.
func svc(t *testing.T, html, name string) string {
	t.Helper()
	for _, d := range regexp.MustCompile(`<div class="s[ "].*?</div>`).FindAllString(html, -1) {
		if strings.Contains(d, ">"+name+"</span>") {
			return d
		}
	}
	t.Fatalf("no service row for %s", name)
	return ""
}

// firstPolled returns the first core service of snap that is not a push monitor.
func firstPolled(t *testing.T, snap *state.Snapshot) *state.MonitorState {
	t.Helper()
	core := testConfig(snap).CoreServices
	for i := range snap.Monitors {
		if m := &snap.Monitors[i]; m.Type != "push" && slices.Contains(core, m.Name) {
			return m
		}
	}
	t.Fatal("the fixture has no polled core service")
	return nil
}

// Kuma's uptime is a ratio; Home shows it as a percentage.
func TestUptimeRatioIsAPercentage(t *testing.T) {
	snap := fixture(t, "normal")
	m := firstPolled(t, snap)
	m.Uptime24 = 0.9861
	if d := svc(t, home(t, testConfig(snap), snap), m.Name); !strings.Contains(d, `w-pct">98.6%</span>`) {
		t.Errorf("uptime 0.9861 does not read 98.6%%: %s", d)
	}
}

// A negative response time is unknown, not 0 ms.
func TestUnknownResponseReadsDot(t *testing.T) {
	snap := fixture(t, "normal")
	m := firstPolled(t, snap)
	m.ResponseMS = -1
	if d := svc(t, home(t, testConfig(snap), snap), m.Name); !strings.Contains(d, `<span class="ms w-age">·</span>`) {
		t.Errorf("response time -1 does not read ·: %s", d)
	}
}
