package kuma

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const testKey = "test-api-key"

// fixture returns the bytes of a fixture file in testdata/kuma.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "kuma", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

// serveStatusPage answers the status page and heartbeat endpoints with the
// given body. The requested slug is handed to got when it is not nil.
func serveStatusPage(t *testing.T, body string, got *string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	handler := func(w http.ResponseWriter, r *http.Request) {
		if got != nil {
			*got = r.PathValue("slug")
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(body)); err != nil {
			t.Errorf("write body: %v", err)
		}
	}
	mux.HandleFunc("GET /api/status-page/{slug}", handler)
	mux.HandleFunc("GET /api/status-page/heartbeat/{slug}", handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// authLog records the Basic auth credentials of the last request.
type authLog struct {
	mu   sync.Mutex
	user string
	pass string
}

func (a *authLog) record(user, pass string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.user, a.pass = user, pass
}

func (a *authLog) get() (string, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.user, a.pass
}

// serveMetrics answers /metrics with the given body. When key is not empty
// the request must carry it as the Basic auth password.
func serveMetrics(t *testing.T, body string, key string, auth *authLog) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if auth != nil {
			auth.record(user, pass)
		}
		if key != "" && (!ok || user != "" || pass != key) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		if _, err := w.Write([]byte(body)); err != nil {
			t.Errorf("write body: %v", err)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestStatusPageGroups(t *testing.T) {
	body := string(fixture(t, "status-page.json"))
	var gotSlug string
	srv := serveStatusPage(t, body, &gotSlug)

	c := New(srv.URL, srv.Client())
	page, err := c.StatusPage(context.Background(), "homelab")
	if err != nil {
		t.Fatalf("StatusPage: %v", err)
	}
	if gotSlug != "homelab" {
		t.Errorf("slug = %q, want %q", gotSlug, "homelab")
	}

	wantGroups := []string{"Hosts", "alpha guests", "External", "Backups"}
	if len(page.Groups) != len(wantGroups) {
		t.Fatalf("got %d groups, want %d", len(page.Groups), len(wantGroups))
	}
	for i, want := range wantGroups {
		if page.Groups[i].Name != want {
			t.Errorf("group %d = %q, want %q", i, page.Groups[i].Name, want)
		}
	}

	hosts := page.Groups[0]
	wantMonitors := []Monitor{
		{ID: 1, Name: "alpha", Type: "push"},
		{ID: 5, Name: "beta", Type: "push"},
	}
	if len(hosts.Monitors) != len(wantMonitors) {
		t.Fatalf("got %d monitors in %q, want %d", len(hosts.Monitors), hosts.Name, len(wantMonitors))
	}
	for i, want := range wantMonitors {
		if hosts.Monitors[i] != want {
			t.Errorf("monitor %d = %+v, want %+v", i, hosts.Monitors[i], want)
		}
	}
}

func TestHeartbeatsParseTimes(t *testing.T) {
	t.Run("parses utc time", func(t *testing.T) {
		body := `{"heartbeatList":{"7":[{"status":1,"time":"2026-11-27 11:15:30.736",` +
			`"msg":"fine","ping":null}]},"uptimeList":{"7_24":1}}`
		srv := serveStatusPage(t, body, nil)

		c := New(srv.URL, srv.Client())
		beats, err := c.Heartbeats(context.Background(), "homelab")
		if err != nil {
			t.Fatalf("Heartbeats: %v", err)
		}

		got := beats.ByMonitor[7]
		if len(got) != 1 {
			t.Fatalf("got %d beats for monitor 7, want 1", len(got))
		}
		want := time.Date(2026, time.November, 27, 11, 15, 30, 736000000, time.UTC)
		if !got[0].Time.Equal(want) {
			t.Errorf("time = %v, want %v", got[0].Time, want)
		}
		if got[0].Time.Location() != time.UTC {
			t.Errorf("location = %v, want UTC", got[0].Time.Location())
		}
		if got[0].Status != 1 {
			t.Errorf("status = %d, want 1", got[0].Status)
		}
		if got[0].Msg != "fine" {
			t.Errorf("msg = %q, want %q", got[0].Msg, "fine")
		}
		if got[0].Ping != 0 {
			t.Errorf("ping = %v, want 0", got[0].Ping)
		}
	})

	t.Run("counts down beats of the fixture", func(t *testing.T) {
		body := string(fixture(t, "heartbeat.json"))
		srv := serveStatusPage(t, body, nil)

		c := New(srv.URL, srv.Client())
		beats, err := c.Heartbeats(context.Background(), "homelab")
		if err != nil {
			t.Fatalf("Heartbeats: %v", err)
		}

		got := beats.ByMonitor[5]
		if len(got) != 5 {
			t.Fatalf("got %d beats for monitor 5, want 5", len(got))
		}
		down := 0
		for _, beat := range got {
			if beat.Status == 0 {
				down++
			}
		}
		if down != 2 {
			t.Errorf("got %d down beats for monitor 5, want 2", down)
		}
	})
}

func TestUptimeKeyIs24(t *testing.T) {
	t.Run("reads the fixture", func(t *testing.T) {
		body := string(fixture(t, "heartbeat.json"))
		srv := serveStatusPage(t, body, nil)

		c := New(srv.URL, srv.Client())
		beats, err := c.Heartbeats(context.Background(), "homelab")
		if err != nil {
			t.Fatalf("Heartbeats: %v", err)
		}

		got, ok := beats.Uptime24[5]
		if !ok {
			t.Fatalf("no uptime for monitor 5, got %v", beats.Uptime24)
		}
		if got != 0.9861 {
			t.Errorf("uptime of monitor 5 = %v, want 0.9861", got)
		}
		if len(beats.Uptime24) != 7 {
			t.Errorf("got %d uptimes, want 7", len(beats.Uptime24))
		}
	})

	t.Run("ignores other windows", func(t *testing.T) {
		body := `{"heartbeatList":{},"uptimeList":{"5_24":0.5,"5_30":0.25,"5_48":0.125,"7_24":1}}`
		srv := serveStatusPage(t, body, nil)

		c := New(srv.URL, srv.Client())
		beats, err := c.Heartbeats(context.Background(), "homelab")
		if err != nil {
			t.Fatalf("Heartbeats: %v", err)
		}

		if len(beats.Uptime24) != 2 {
			t.Fatalf("got %d uptimes, want 2: %v", len(beats.Uptime24), beats.Uptime24)
		}
		if got := beats.Uptime24[5]; got != 0.5 {
			t.Errorf("uptime of monitor 5 = %v, want 0.5", got)
		}
		if got := beats.Uptime24[7]; got != 1 {
			t.Errorf("uptime of monitor 7 = %v, want 1", got)
		}
	})
}

func TestMetricsParse(t *testing.T) {
	body := string(fixture(t, "metrics.txt"))
	srv := serveMetrics(t, body, testKey, nil)

	c := New(srv.URL, srv.Client()).WithAPIKey(testKey)
	metrics, err := c.Metrics(context.Background())
	if err != nil {
		t.Fatalf("Metrics: %v", err)
	}

	wantIDs := []int{1, 2, 5, 10, 11, 21, 28, 30, 43}
	if len(metrics) != len(wantIDs) {
		t.Fatalf("got %d monitors, want %d", len(metrics), len(wantIDs))
	}
	for i, want := range wantIDs {
		if metrics[i].ID != want {
			t.Errorf("monitor %d = %d, want %d", i, metrics[i].ID, want)
		}
	}

	byID := make(map[int]MonitorMetric, len(metrics))
	for _, m := range metrics {
		byID[m.ID] = m
	}

	if got := byID[5].Status; got != 0 {
		t.Errorf("status of monitor 5 = %d, want 0", got)
	}
	if got := byID[2].Type; got != "group" {
		t.Errorf("type of monitor 2 = %q, want %q", got, "group")
	}
	if got := byID[21].Uptime1d; got != 1 {
		t.Errorf("uptime of monitor 21 = %v, want 1", got)
	}
	if !byID[21].HasUptime {
		t.Error("monitor 21 has no uptime")
	}
	if byID[1].HasUptime {
		t.Error("monitor 1 has an uptime")
	}
	if got := byID[1].ResponseMS; got != -1 {
		t.Errorf("response time of monitor 1 = %v, want -1", got)
	}
	if got := byID[10].Name; got != "gamma (101)" {
		t.Errorf("name of monitor 10 = %q, want %q", got, "gamma (101)")
	}
}

func TestMetricsNeedsKey(t *testing.T) {
	body := string(fixture(t, "metrics.txt"))
	auth := &authLog{}
	srv := serveMetrics(t, body, testKey, auth)

	_, err := New(srv.URL, srv.Client()).Metrics(context.Background())
	if err == nil {
		t.Fatal("Metrics without a key returned no error")
	}
	if !strings.Contains(err.Error(), "kuma") || !strings.Contains(err.Error(), "401") {
		t.Errorf("error = %q, want it to name kuma and 401", err)
	}

	metrics, err := New(srv.URL, srv.Client()).WithAPIKey(testKey).Metrics(context.Background())
	if err != nil {
		t.Fatalf("Metrics with a key: %v", err)
	}
	if len(metrics) == 0 {
		t.Error("Metrics with a key returned no monitors")
	}

	user, pass := auth.get()
	if user != "" {
		t.Errorf("basic auth user = %q, want the empty string", user)
	}
	if pass != testKey {
		t.Errorf("basic auth password = %q, want %q", pass, testKey)
	}
}

func TestMetricsLabelEscapes(t *testing.T) {
	body := `# HELP monitor_status Monitor Status (1 = UP, 0= DOWN)
# TYPE monitor_status gauge
monitor_status{monitor_id="7",monitor_name="a \"quoted\", b",monitor_type="push"} 1
`
	srv := serveMetrics(t, body, testKey, nil)

	c := New(srv.URL, srv.Client()).WithAPIKey(testKey)
	metrics, err := c.Metrics(context.Background())
	if err != nil {
		t.Fatalf("Metrics: %v", err)
	}
	if len(metrics) != 1 {
		t.Fatalf("got %d monitors, want 1", len(metrics))
	}
	want := `a "quoted", b`
	if got := metrics[0].Name; got != want {
		t.Errorf("name = %q, want %q", got, want)
	}
}

func TestMetricsOddLabels(t *testing.T) {
	t.Run("tag labels may come first", func(t *testing.T) {
		body := `monitor_status{tag_a="x",monitor_id="7",monitor_name="alpha",monitor_type="push"} 1
`
		srv := serveMetrics(t, body, testKey, nil)

		c := New(srv.URL, srv.Client()).WithAPIKey(testKey)
		metrics, err := c.Metrics(context.Background())
		if err != nil {
			t.Fatalf("Metrics: %v", err)
		}
		if len(metrics) != 1 {
			t.Fatalf("got %d monitors, want 1", len(metrics))
		}
		if got := metrics[0].ID; got != 7 {
			t.Errorf("id = %d, want 7", got)
		}
		if got := metrics[0].Name; got != "alpha" {
			t.Errorf("name = %q, want %q", got, "alpha")
		}
	})

	t.Run("a brace inside a value does not end the labels", func(t *testing.T) {
		body := `monitor_status{monitor_id="7",monitor_name="a } b",monitor_type="push"} 1
`
		srv := serveMetrics(t, body, testKey, nil)

		c := New(srv.URL, srv.Client()).WithAPIKey(testKey)
		metrics, err := c.Metrics(context.Background())
		if err != nil {
			t.Fatalf("Metrics: %v", err)
		}
		if len(metrics) != 1 {
			t.Fatalf("got %d monitors, want 1", len(metrics))
		}
		if got := metrics[0].Name; got != "a } b" {
			t.Errorf("name = %q, want %q", got, "a } b")
		}
	})

	t.Run("a monitor without a status is left out", func(t *testing.T) {
		body := `monitor_response_time{monitor_id="7",monitor_name="alpha",monitor_type="push"} -1
`
		srv := serveMetrics(t, body, testKey, nil)

		c := New(srv.URL, srv.Client()).WithAPIKey(testKey)
		metrics, err := c.Metrics(context.Background())
		if err != nil {
			t.Fatalf("Metrics: %v", err)
		}
		if len(metrics) != 0 {
			t.Fatalf("got %d monitors, want 0", len(metrics))
		}
	})
}

// A missing or unparsable response line is an unknown response time, -1, not 0.
func TestMetricsUnknownResponseIsNegative(t *testing.T) {
	body := `monitor_status{monitor_id="7",monitor_name="a",monitor_type="http"} 1
monitor_status{monitor_id="8",monitor_name="b",monitor_type="http"} 1
monitor_response_time{monitor_id="8",monitor_name="b",monitor_type="http"} NaNx
monitor_status{monitor_id="9",monitor_name="c",monitor_type="http"} 1
monitor_response_time{monitor_id="9",monitor_name="c",monitor_type="http"} 0
`
	metrics, err := parseMetrics(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]float64{7: -1, 8: -1, 9: 0}
	if len(metrics) != len(want) {
		t.Fatalf("got %d monitors, want %d", len(metrics), len(want))
	}
	for _, m := range metrics {
		if m.ResponseMS != want[m.ID] {
			t.Errorf("response time of monitor %d = %v, want %v", m.ID, m.ResponseMS, want[m.ID])
		}
	}
}
