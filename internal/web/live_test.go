package web

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nemesis398/hlidskjalf/internal/config"
	"github.com/nemesis398/hlidskjalf/internal/inventory"
	"github.com/nemesis398/hlidskjalf/internal/state"
)

// pubStore is a store a test can publish to.
type pubStore struct {
	mu   sync.Mutex
	snap *state.Snapshot
	ch   chan struct{}
}

func newPubStore() *pubStore {
	return &pubStore{snap: &state.Snapshot{Seq: 1}, ch: make(chan struct{})}
}

func (p *pubStore) Current() *state.Snapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.snap
}

func (p *pubStore) Changed() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ch
}

// publish stores a snapshot with the given Seq and wakes the readers.
func (p *pubStore) publish(seq uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.snap = &state.Snapshot{Seq: seq}
	close(p.ch)
	p.ch = make(chan struct{})
}

// eventsServer is a server whose store the test publishes to. Its pings
// are off, and a burst collapses within 300 ms.
func eventsServer(t *testing.T, st *pubStore) *Server {
	t.Helper()
	t.Setenv(testSecretEnv, testSecret)
	srv := newServer(config.Config{
		Timezone:      "Europe/Berlin",
		AllowedUsers:  []string{"alice"},
		EdgeSecretEnv: testSecretEnv,
	}, st, time.Now)
	srv.pingEvery = time.Hour
	srv.coalesceEvery = 300 * time.Millisecond
	return srv
}

// openEvents opens /events on ts as alice and returns the response and its
// lines, read by one goroutine until the body is closed.
func openEvents(t *testing.T, ts *httptest.Server) (*http.Response, <-chan string) {
	t.Helper()
	return openEventsAt(t, ts.Client(), ts.URL)
}

// openEventsAt is openEvents for a server at base, asked through c.
func openEventsAt(t *testing.T, c *http.Client, base string) (*http.Response, <-chan string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, base+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Remote-User", "alice")
	req.Header.Set("X-Hlidskjalf-Edge", testSecret)
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	return res, lines
}

// collect gathers the lines that arrive within wait.
func collect(lines <-chan string, wait time.Duration) []string {
	var out []string
	deadline := time.After(wait)
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				return out
			}
			out = append(out, line)
		case <-deadline:
			return out
		}
	}
}

// dataEvents are the Seq values of the events in lines.
func dataEvents(lines []string) []string {
	var out []string
	for _, l := range lines {
		if v, ok := strings.CutPrefix(l, "data: "); ok {
			out = append(out, v)
		}
	}
	return out
}

func TestEventsSendsSeqAndCoalesces(t *testing.T) {
	st := newPubStore()
	ts := httptest.NewServer(eventsServer(t, st))
	t.Cleanup(ts.Close) // after the body is closed: Close waits for the stream
	res, lines := openEvents(t, ts)

	for key, want := range map[string]string{"Content-Type": "text/event-stream", "Cache-Control": "no-store", "X-Accel-Buffering": "no"} {
		if got := res.Header.Get(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}

	// The first event carries the Seq of the snapshot the page shows.
	if got := dataEvents(collect(lines, 200*time.Millisecond)); len(got) != 1 || got[0] != "1" {
		t.Fatalf("the first events are %v, want one with the Seq 1", got)
	}

	// Ten publishes within 100 ms give at most two events, and the last one
	// carries the newest Seq.
	for i := range 10 {
		st.publish(uint64(2 + i))
		time.Sleep(5 * time.Millisecond)
	}
	got := dataEvents(collect(lines, time.Second))
	if len(got) == 0 || len(got) > 2 {
		t.Fatalf("the burst gave the events %v, want one or two", got)
	}
	if last := got[len(got)-1]; last != "11" {
		t.Errorf("the last event carries %q, want the newest Seq 11", last)
	}
}

// A quiet stream sends a comment line now and then.
func TestEventsPings(t *testing.T) {
	srv := eventsServer(t, newPubStore())
	srv.pingEvery = 20 * time.Millisecond
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	_, lines := openEvents(t, ts)
	if got := collect(lines, 300*time.Millisecond); !slices.Contains(got, ": ping") {
		t.Errorf("the stream holds no ping: %q", got)
	}
}

func TestEventsNeedsUser(t *testing.T) {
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
	}
	for _, c := range cases {
		if got := get(t, h, "/events", c.user, c.secret).Code; got != c.want {
			t.Errorf("user=%q secret=%q: %d, want %d", c.user, c.secret, got, c.want)
		}
	}
}

// The stream ends when the request ends.
func TestEventsEndsWithRequest(t *testing.T) {
	srv := eventsServer(t, newPubStore())
	returned := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv.ServeHTTP(w, r)
		if r.URL.Path == "/events" {
			close(returned)
		}
	}))
	defer ts.Close()

	conn, err := net.Dial("tcp", strings.TrimPrefix(ts.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "GET /events HTTP/1.1\r\nHost: hub\r\nRemote-User: alice\r\nX-Hlidskjalf-Edge: %s\r\n\r\n", testSecret)
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	rd := bufio.NewReader(conn)
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			t.Fatalf("the stream ended before its first event: %v", err)
		}
		if strings.HasPrefix(line, "data: ") {
			break
		}
	}

	conn.Close()
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler did not return with the request")
	}
}

// Every page carries the Seq of the snapshot it was rendered from.
func TestBodyCarriesSeq(t *testing.T) {
	snap := fixture(t, "normal")
	snap.Seq = 42
	html := home(t, testConfig(snap), snap)
	if !strings.Contains(html, `<body data-seq="42">`) {
		t.Errorf("the body carries no Seq: %s", html[:200])
	}
	for _, path := range []string{"/status", "/coverage"} {
		rec := get(t, testServer(t, testConfig(snap), snap), path, "alice", testSecret)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `<body data-seq="42">`) {
			t.Errorf("the body of %s carries no Seq", path)
		}
	}
}

// The status line is the last thing in the body, and the style pins it to the
// bottom of the window.
func TestFootIsPinned(t *testing.T) {
	snap := fixture(t, "normal")
	html := home(t, testConfig(snap), snap)
	i := strings.Index(html, "<body")
	if i < 0 {
		t.Fatal("the page has no body")
	}
	body := html[i:]
	end := strings.Index(body, "</body>")
	if end < 0 {
		t.Fatal("the body is not closed")
	}
	inside := strings.TrimSpace(body[:end])
	if !strings.HasSuffix(inside, "</footer>") {
		t.Errorf("the footer is not the last element of the body: %s", inside[len(inside)-120:])
	}
	if strings.Index(inside, "<footer class=\"foot\">") < strings.Index(inside, "</main>") {
		t.Error("the footer sits inside the main")
	}

	css := readStatic(t, "style.css")
	rule := regexp.MustCompile(`\.foot \{([^}]*)\}`)
	m := rule.FindStringSubmatch(css)
	if m == nil {
		t.Fatal("style.css has no .foot rule")
	}
	if !strings.Contains(m[1], "position: sticky") {
		t.Errorf(".foot is not sticky: %s", m[1])
	}
	if !strings.Contains(m[1], "bottom: 0") {
		t.Errorf(".foot is not at the bottom: %s", m[1])
	}
	if !regexp.MustCompile(`body \{[^}]*min-height: 100dvh`).MatchString(css) {
		t.Error("the body is not as tall as the window")
	}
	if !regexp.MustCompile(`main \{[^}]*flex: 1`).MatchString(css) {
		t.Error("the main does not grow")
	}
}

// A backup beat of more than a day reads as an age, in Overlay0.
func TestOldBackupBeatShowsAge(t *testing.T) {
	snap := fixture(t, "normal")
	for i := range snap.Monitors {
		if snap.Monitors[i].Group == "Backups" {
			snap.Monitors[i].Last = snap.At.Add(-65 * 24 * time.Hour)
		}
	}
	html := home(t, testConfig(snap), snap)
	if !strings.Contains(html, `<span class="stale">alpha-restic 65 d</span>`) {
		t.Errorf("the old beat does not read as an age: %s", html)
	}
	if !strings.Contains(html, `<div class="v">2 / 2 ok</div>`) {
		t.Error("the ok count changed")
	}
}

// The list of reasons is as long as the count in the bar.
func TestNeedsListMatchesCount(t *testing.T) {
	for _, name := range []string{"normal", "widest"} {
		t.Run(name, func(t *testing.T) {
			snap := fixture(t, name)
			html := home(t, testConfig(snap), snap)
			items := strings.Count(html, `class="need-item"`)
			m := regexp.MustCompile(`(\d+) needs you</a>`).FindStringSubmatch(html)
			if m == nil {
				t.Fatalf("Home shows no needs-you count")
			}
			n, _ := strconv.Atoi(m[1])
			if n != items {
				t.Errorf("the bar counts %d, the list holds %d lines", n, items)
			}
		})
	}
}

// A host a tool does not watch is named in the list, with its monitor.
func TestNeedsNamesCoverageGap(t *testing.T) {
	snap := fixture(t, "normal")
	inv := inventory.Inventory{Hosts: []inventory.Host{
		{Key: "alpha", Group: "proxmox_hosts", BeszelName: "alpha", KumaNames: []string{"alpha-nope"}},
	}}
	h := testCoverageServer(t, testConfig(snap), snap, inv)
	rec := get(t, h, "/", "alice", testSecret)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d", rec.Code)
	}
	html := rec.Body.String()
	if !strings.Contains(html, "alpha has no Kuma alpha-nope") {
		t.Errorf("the list does not name the host and its monitor: %s", html)
	}
	if !strings.Contains(html, `href="/coverage"`) {
		t.Error("the coverage item does not link to the coverage screen")
	}
}

// The bar's count leads to the list of reasons.
func TestNeedsCountLinksToTheList(t *testing.T) {
	snap := fixture(t, "normal")
	html := home(t, testConfig(snap), snap)
	if !strings.Contains(html, `<a class="stat warn" href="/#needs">`) {
		t.Errorf("the count does not link to the list: %s", html[:200])
	}
	if !strings.Contains(html, `id="needs"`) {
		t.Error("the list has no id")
	}
}

// The context of a request that ends is done, so the handler returns.
func TestEventsReturnsWhenTheContextIsDone(t *testing.T) {
	srv := eventsServer(t, newPubStore())
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/events", nil).WithContext(ctx)
	req.Header.Set("Remote-User", "alice")
	req.Header.Set("X-Hlidskjalf-Edge", testSecret)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		srv.ServeHTTP(rec, req)
		close(done)
	}()
	time.Sleep(50 * time.Millisecond) // the handler waits on the stream
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler did not return with the request")
	}
}

// live.js stays small, holds no framework and recovers from a closed stream.
func TestLiveScriptIsSmall(t *testing.T) {
	js := readStatic(t, "live.js")
	if n := len(js); n >= 2048 {
		t.Errorf("live.js is %d bytes, budget 2 KB", n)
	}
	for _, want := range []string{`new EventSource("/events")`, "DOMParser", "location.reload()", `redirect: "manual"`, "opaqueredirect", "readyState === 2"} {
		if !strings.Contains(js, want) {
			t.Errorf("live.js lacks %q", want)
		}
	}
	snap := fixture(t, "normal")
	if !regexp.MustCompile(`<script src="/static/live\.js\?h=[0-9a-f]+" defer></script>`).MatchString(home(t, testConfig(snap), snap)) {
		t.Error("Home does not load live.js with defer")
	}
}

// The server's WriteTimeout does not cut the stream: pings still arrive long
// after it.
func TestEventsOutliveWriteTimeout(t *testing.T) {
	srv := eventsServer(t, newPubStore())
	srv.pingEvery = 50 * time.Millisecond
	ts := httptest.NewUnstartedServer(srv)
	ts.Config.WriteTimeout = 200 * time.Millisecond
	ts.Start()
	t.Cleanup(ts.Close)
	_, lines := openEvents(t, ts)
	collect(lines, time.Second)
	if got := collect(lines, 300*time.Millisecond); !slices.Contains(got, ": ping") {
		t.Errorf("after 1 s the stream holds no ping: %q", got)
	}
}

// Shutdown ends an open stream at once instead of waiting for its deadline.
func TestShutdownEndsStreams(t *testing.T) {
	stop := make(chan struct{})
	srv := eventsServer(t, newPubStore())
	WithStop(stop)(srv)
	hs := &http.Server{Handler: srv}
	hs.RegisterOnShutdown(func() { close(stop) })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- hs.Serve(ln) }()

	_, lines := openEventsAt(t, &http.Client{}, "http://"+ln.Addr().String())
	if got := dataEvents(collect(lines, 200*time.Millisecond)); len(got) != 1 {
		t.Fatalf("the stream opened with the events %v, want one", got)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	if err := hs.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("Shutdown took %v with a stream open, want under 1 s", d)
	}
	if err := <-served; err != http.ErrServerClosed {
		t.Errorf("Serve returned %v", err)
	}
}

// The status line's data part leads to the status screen.
func TestFootLinksToStatus(t *testing.T) {
	snap := fixture(t, "normal")
	html := home(t, testConfig(snap), snap)
	if !regexp.MustCompile(`<footer class="foot">.*<a href="/status">data:`).MatchString(html) {
		t.Errorf("the status line does not link to /status: %s", html[strings.LastIndex(html, "<footer"):])
	}
}

// A Beszel token near its expiry needs you: one line naming the date, linked
// to the status screen, and one more in the count.
func TestTokenExpiryNeedsYou(t *testing.T) {
	count := func(html string) (n, items int) {
		m := regexp.MustCompile(`(\d+) needs you</a>`).FindStringSubmatch(html)
		if m == nil {
			t.Fatal("Home shows no needs-you count")
		}
		n, _ = strconv.Atoi(m[1])
		return n, strings.Count(html, `class="need-item"`)
	}
	snap := fixture(t, "normal")
	before, _ := count(home(t, testConfig(snap), snap))

	snap.Sources["beszel-token"] = state.Source{Err: "expires 2026-12-26"}
	html := home(t, testConfig(snap), snap)
	if !strings.Contains(html, `<li class="need-item"><a href="/status">beszel token expires 2026-12-26</a></li>`) {
		t.Errorf("the list does not name the token's expiry: %s", html)
	}
	n, items := count(html)
	if n != before+1 || items != n {
		t.Errorf("the bar counts %d (before %d), the list holds %d lines", n, before, items)
	}

	// A token not checked yet needs nobody.
	snap.Sources["beszel-token"] = state.Source{Err: state.NotPolled}
	if n, _ := count(home(t, testConfig(snap), snap)); n != before {
		t.Errorf("an unpolled token counts %d, want %d", n, before)
	}
}
