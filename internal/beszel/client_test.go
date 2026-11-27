package beszel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const testToken = "test-token"

// serveCollections routes /api/collections/{collection}/records to fn and
// checks the Authorization header on every request.
func serveCollections(t *testing.T, fn func(w http.ResponseWriter, r *http.Request, collection string)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got, want := r.Header.Get("Authorization"), "Bearer "+testToken; got != want {
			t.Errorf("Authorization header = %q, want %q", got, want)
		}
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) != 4 || parts[0] != "api" || parts[1] != "collections" || parts[3] != "records" {
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
			return
		}
		fn(w, r, parts[2])
	}))
	t.Cleanup(srv.Close)
	return srv
}

// fixture returns the bytes of a fixture file in testdata/beszel.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "beszel", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

// serveFixture answers every request with the given fixture.
func serveFixture(t *testing.T, name string) *httptest.Server {
	t.Helper()
	body := fixture(t, name)
	return serveCollections(t, func(w http.ResponseWriter, r *http.Request, collection string) {
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write(body); err != nil {
			t.Errorf("write fixture %s: %v", name, err)
		}
	})
}

func TestSystemsDecodesInfo(t *testing.T) {
	srv := serveFixture(t, "systems.json")
	c := New(srv.URL, testToken, srv.Client())

	systems, err := c.Systems(context.Background())
	if err != nil {
		t.Fatalf("Systems: %v", err)
	}

	want := []string{"alpha", "beta", "gamma"}
	if len(systems) != len(want) {
		t.Fatalf("got %d systems, want %d", len(systems), len(want))
	}
	for i, name := range want {
		if systems[i].Name != name {
			t.Errorf("system %d = %q, want %q", i, systems[i].Name, name)
		}
	}

	alpha := systems[0]
	if alpha.ID != "alpha0000000001" {
		t.Errorf("alpha ID = %q", alpha.ID)
	}
	if alpha.Status != "up" {
		t.Errorf("alpha status = %q", alpha.Status)
	}
	if alpha.Info.CPU != 13.1 {
		t.Errorf("alpha cpu = %v, want 13.1", alpha.Info.CPU)
	}
	if alpha.Info.MemPct != 30.38 {
		t.Errorf("alpha mem = %v, want 30.38", alpha.Info.MemPct)
	}
	if alpha.Info.DiskPct != 27.95 {
		t.Errorf("alpha disk = %v, want 27.95", alpha.Info.DiskPct)
	}
	if alpha.Info.Uptime != 30070 {
		t.Errorf("alpha uptime = %v, want 30070", alpha.Info.Uptime)
	}
	if alpha.Info.Version != "0.21.1" {
		t.Errorf("alpha version = %q", alpha.Info.Version)
	}
	if want := [3]float64{3.1, 2.54, 1.46}; alpha.Info.Load != want {
		t.Errorf("alpha load = %v, want %v", alpha.Info.Load, want)
	}
}

func TestStatsFollowsPages(t *testing.T) {
	type row struct {
		System  string         `json:"system"`
		Created string         `json:"created"`
		Stats   map[string]any `json:"stats"`
	}
	type answer struct {
		Items      []row `json:"items"`
		Page       int   `json:"page"`
		PerPage    int   `json:"perPage"`
		TotalItems int   `json:"totalItems"`
		TotalPages int   `json:"totalPages"`
	}

	srv := serveCollections(t, func(w http.ResponseWriter, r *http.Request, collection string) {
		if collection != "system_stats" {
			t.Errorf("collection = %q, want system_stats", collection)
		}
		if got := r.URL.Query().Get("sort"); got != "created" {
			t.Errorf("sort = %q, want created", got)
		}
		if got := r.URL.Query().Get("perPage"); got != "500" {
			t.Errorf("perPage = %q, want 500", got)
		}
		page, err := strconv.Atoi(r.URL.Query().Get("page"))
		if err != nil {
			t.Errorf("page parameter: %v", err)
		}
		count := 500
		if page == 2 {
			count = 3
		}
		items := make([]row, 0, count)
		for i := 0; i < count; i++ {
			items = append(items, row{
				System:  "alpha0000000001",
				Created: "2026-11-27 16:35:51.193Z",
				Stats:   map[string]any{"cpu": 1},
			})
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(answer{
			Items:      items,
			Page:       page,
			PerPage:    500,
			TotalItems: 503,
			TotalPages: 2,
		}); err != nil {
			t.Errorf("encode answer: %v", err)
		}
	})
	c := New(srv.URL, testToken, srv.Client())

	records, err := c.Stats(context.Background(), "1m", time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if len(records) != 503 {
		t.Fatalf("got %d records, want 503", len(records))
	}
	if records[0].SystemID != "alpha0000000001" {
		t.Errorf("record system = %q", records[0].SystemID)
	}
}

func TestStatsFilterHasTypeAndSince(t *testing.T) {
	var got string
	srv := serveCollections(t, func(w http.ResponseWriter, r *http.Request, collection string) {
		got = r.URL.Query().Get("filter")
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(`{"items":[],"page":1,"perPage":500,"totalItems":0,"totalPages":1}`)); err != nil {
			t.Errorf("write answer: %v", err)
		}
	})
	c := New(srv.URL, testToken, srv.Client())

	_, err := c.Stats(context.Background(), "1m", time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	want := `(type='1m' && created>'2026-11-27 10:00:00.000Z')`
	if got != want {
		t.Errorf("filter = %q, want %q", got, want)
	}
}

func TestStatsMapsEveryKey(t *testing.T) {
	body := `{"items":[{"system":"alpha0000000001","created":"2026-11-27 16:35:51.193Z","stats":{` +
		`"cpu":14.32,"m":27.14,"mu":11.15,"mp":41.08,"mb":14.77,"mz":5.5,` +
		`"s":27.14,"su":0.94,"d":928.5,"du":256.95,"dp":27.95,` +
		`"dio":[496845,2421009],"b":[955,2711],` +
		`"t":{"acpitz":63,"k10temp_tctl":64.13},` +
		`"g":{"card1":{"n":"AMD Radeon 780M","mu":1342.55,"mt":17989.97,"u":7.35,"p":23.99}},` +
		`"la":[2.47,2.44,1.49],` +
		`"ni":{"wlp4s0":[316,1702,256668993,2356469541]},` +
		`"z":{"b:00000000-0000-0000-0000-000000000001":{"h":"ONLINE"}},` +
		`"unknown":123}}],` +
		`"page":1,"perPage":500,"totalItems":1,"totalPages":1}`

	srv := serveCollections(t, func(w http.ResponseWriter, r *http.Request, collection string) {
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(body)); err != nil {
			t.Errorf("write answer: %v", err)
		}
	})
	c := New(srv.URL, testToken, srv.Client())

	records, err := c.Stats(context.Background(), "1m", time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
	rec := records[0]
	if rec.SystemID != "alpha0000000001" {
		t.Errorf("system = %q", rec.SystemID)
	}
	if want := time.Date(2026, 11, 27, 16, 35, 51, 193000000, time.UTC); !rec.Created.Equal(want) {
		t.Errorf("created = %s, want %s", rec.Created, want)
	}

	s := rec.S
	scalars := []struct {
		name string
		got  float64
		want float64
	}{
		{"cpu", s.CPU, 14.32},
		{"mem", s.MemGB, 27.14},
		{"mem used", s.MemUsedGB, 11.15},
		{"mem pct", s.MemPct, 41.08},
		{"mem buff", s.MemBuffGB, 14.77},
		{"zfs arc", s.ZFSArcGB, 5.5},
		{"swap", s.SwapGB, 27.14},
		{"swap used", s.SwapUsedGB, 0.94},
		{"disk", s.DiskGB, 928.5},
		{"disk used", s.DiskUsedGB, 256.95},
		{"disk pct", s.DiskPct, 27.95},
	}
	for _, tc := range scalars {
		if tc.got != tc.want {
			t.Errorf("%s = %v, want %v", tc.name, tc.got, tc.want)
		}
	}
	if want := [2]float64{496845, 2421009}; s.DiskIO != want {
		t.Errorf("disk io = %v, want %v", s.DiskIO, want)
	}
	if want := [2]float64{955, 2711}; s.Net != want {
		t.Errorf("net = %v, want %v", s.Net, want)
	}
	if want := [3]float64{2.47, 2.44, 1.49}; s.Load != want {
		t.Errorf("load = %v, want %v", s.Load, want)
	}
	if want := map[string]float64{"acpitz": 63, "k10temp_tctl": 64.13}; !sameFloats(s.Temps, want) {
		t.Errorf("temps = %v, want %v", s.Temps, want)
	}
	if want := map[string][4]float64{"wlp4s0": {316, 1702, 256668993, 2356469541}}; !sameIfaces(s.Ifaces, want) {
		t.Errorf("ifaces = %v, want %v", s.Ifaces, want)
	}
	gpu, ok := s.GPU["card1"]
	if !ok {
		t.Fatalf("gpu = %v, want a card1 entry", s.GPU)
	}
	if gpu.Name != "AMD Radeon 780M" {
		t.Errorf("gpu name = %q", gpu.Name)
	}
	if gpu.MemUsed != 1342.55 || gpu.MemTotal != 17989.97 || gpu.Util != 7.35 || gpu.Power != 23.99 {
		t.Errorf("gpu = %+v", gpu)
	}
	pool, ok := s.Pools["b:00000000-0000-0000-0000-000000000001"]
	if !ok {
		t.Fatalf("pools = %v, want a tank entry", s.Pools)
	}
	if pool.Health != "ONLINE" {
		t.Errorf("pool health = %q", pool.Health)
	}
}

func TestEmptySystemsIsErrNoSystems(t *testing.T) {
	srv := serveCollections(t, func(w http.ResponseWriter, r *http.Request, collection string) {
		w.Header().Set("Content-Type", "application/json")
		body := `{"items":[],"page":1,"perPage":500,"totalItems":0,"totalPages":1}`
		if _, err := w.Write([]byte(body)); err != nil {
			t.Errorf("write answer: %v", err)
		}
	})
	c := New(srv.URL, testToken, srv.Client())

	_, err := c.Systems(context.Background())
	if !errors.Is(err, ErrNoSystems) {
		t.Fatalf("error = %v, want ErrNoSystems", err)
	}
}

func TestUnauthorizedIsError(t *testing.T) {
	srv := serveCollections(t, func(w http.ResponseWriter, r *http.Request, collection string) {
		http.Error(w, "nope", http.StatusUnauthorized)
	})
	c := New(srv.URL, testToken, srv.Client())

	_, err := c.Systems(context.Background())
	if err == nil {
		t.Fatal("want an error for a 401 answer")
	}
	msg := err.Error()
	if !strings.Contains(msg, "beszel") {
		t.Errorf("error %q does not mention beszel", msg)
	}
	if !strings.Contains(msg, "401") {
		t.Errorf("error %q does not mention 401", msg)
	}
}

func TestTokenExpiry(t *testing.T) {
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"exp":1821694304}`))
	token := "eyJhbGciOiJIUzI1NiJ9." + payload + ".signature"

	exp, err := TokenExpiry(token)
	if err != nil {
		t.Fatalf("TokenExpiry: %v", err)
	}
	want := time.Date(2027, 9, 23, 10, 11, 44, 0, time.UTC)
	if !exp.Equal(want) {
		t.Errorf("expiry = %s, want %s", exp, want)
	}
}

func TestContainerStatsDecode(t *testing.T) {
	srv := serveFixture(t, "container_stats_1m.json")
	c := New(srv.URL, testToken, srv.Client())

	records, err := c.ContainerStats(context.Background(), "1m", time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ContainerStats: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("got %d records, want 3", len(records))
	}
	if records[0].SystemID != "alpha0000000001" {
		t.Errorf("system = %q", records[0].SystemID)
	}
	if want := time.Date(2026, 11, 27, 16, 35, 51, 193000000, time.UTC); !records[0].Created.Equal(want) {
		t.Errorf("created = %s, want %s", records[0].Created, want)
	}
	if len(records[0].Containers) != 2 {
		t.Fatalf("got %d containers, want 2", len(records[0].Containers))
	}
	first := records[0].Containers[0]
	if first.Name != "app-01" || first.CPU != 0 || first.MemMB != 256.2 {
		t.Errorf("container = %+v", first)
	}
	if first.Net != [2]float64{} {
		t.Errorf("net = %v, want the zero value", first.Net)
	}
	third := records[1].Containers[0]
	if third.Name != "app-03" {
		t.Errorf("container name = %q", third.Name)
	}
	if want := [2]float64{3130, 2811}; third.Net != want {
		t.Errorf("net = %v, want %v", third.Net, want)
	}
}

func TestAlertsHistoryOpenIsNil(t *testing.T) {
	srv := serveFixture(t, "alerts_history.json")
	c := New(srv.URL, testToken, srv.Client())

	events, err := c.AlertsHistory(context.Background(), time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("AlertsHistory: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("got %d events, want 3", len(events))
	}
	if events[0].Resolved == nil {
		t.Fatal("the resolved event has no resolution time")
	}
	if want := time.Date(2026, 11, 27, 9, 49, 58, 791000000, time.UTC); !events[0].Resolved.Equal(want) {
		t.Errorf("resolved = %s, want %s", events[0].Resolved, want)
	}
	if events[1].Resolved != nil {
		t.Errorf("the open event has resolution time %s, want nil", events[1].Resolved)
	}
	if events[1].SystemID != "beta00000000002" || events[1].Name != "Disk" || events[1].Value != 91 {
		t.Errorf("event = %+v", events[1])
	}
}

func TestAlertsDecode(t *testing.T) {
	srv := serveFixture(t, "alerts.json")
	c := New(srv.URL, testToken, srv.Client())

	alerts, err := c.Alerts(context.Background())
	if err != nil {
		t.Fatalf("Alerts: %v", err)
	}
	if len(alerts) != 5 {
		t.Fatalf("got %d alerts, want 5", len(alerts))
	}
	if alerts[0].ID != "a00000000000001" || alerts[0].SystemID != "alpha0000000001" || alerts[0].Name != "Disk" {
		t.Errorf("alert = %+v", alerts[0])
	}
	if alerts[0].Min != 10 || alerts[0].Value != 85 || alerts[0].Triggered {
		t.Errorf("alert = %+v", alerts[0])
	}
	if !alerts[4].Triggered {
		t.Errorf("alert = %+v, want triggered", alerts[4])
	}
}

func sameFloats(got, want map[string]float64) bool {
	if len(got) != len(want) {
		return false
	}
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return true
}

func sameIfaces(got, want map[string][4]float64) bool {
	if len(got) != len(want) {
		return false
	}
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return true
}
