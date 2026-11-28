package state

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/nemesis398/hlidskjalf/internal/beszel"
	"github.com/nemesis398/hlidskjalf/internal/kuma"
)

var t0 = time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)

var errBoom = errors.New("boom")

// clock is a settable clock, safe for concurrent use.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

// fakeBeszel answers both SystemsSource and StatsSource.
type fakeBeszel struct {
	mu            sync.Mutex
	systems       []beszel.System
	systemsErr    error
	stats         []beszel.StatRecord
	statsErr      error
	containers    []beszel.ContainerRecord
	containersErr error
	events        []beszel.AlertEvent
	eventsErr     error
}

func (f *fakeBeszel) set(change func(f *fakeBeszel)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

func (f *fakeBeszel) Systems(context.Context) ([]beszel.System, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.systems, f.systemsErr
}

func (f *fakeBeszel) Stats(_ context.Context, typ string, _ time.Time) ([]beszel.StatRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if typ != "20m" {
		return nil, fmt.Errorf("unexpected stats type %q", typ)
	}
	return f.stats, f.statsErr
}

func (f *fakeBeszel) ContainerStats(_ context.Context, typ string, _ time.Time) ([]beszel.ContainerRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if typ != "1m" {
		return nil, fmt.Errorf("unexpected container stats type %q", typ)
	}
	return f.containers, f.containersErr
}

func (f *fakeBeszel) AlertsHistory(context.Context, time.Time) ([]beszel.AlertEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.events, f.eventsErr
}

// fakeKuma answers StatusSource.
type fakeKuma struct {
	mu         sync.Mutex
	metrics    []kuma.MonitorMetric
	metricsErr error
	pages      map[string]kuma.Page
	beats      map[string]kuma.Beats
	beatsErr   error
}

func (f *fakeKuma) set(change func(f *fakeKuma)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

func (f *fakeKuma) Metrics(context.Context) ([]kuma.MonitorMetric, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.metrics, f.metricsErr
}

func (f *fakeKuma) StatusPage(_ context.Context, slug string) (kuma.Page, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	page, ok := f.pages[slug]
	if !ok {
		return kuma.Page{}, fmt.Errorf("no status page %q", slug)
	}
	return page, nil
}

func (f *fakeKuma) Heartbeats(_ context.Context, slug string) (kuma.Beats, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.beatsErr != nil {
		return kuma.Beats{}, f.beatsErr
	}
	return f.beats[slug], nil
}

func newStore(b *fakeBeszel, k *fakeKuma, c *clock, o Options) *Store {
	o.Systems, o.Stats, o.Status, o.Now = b, b, k, c.Now
	if o.StatusPages == nil {
		o.StatusPages = []string{"home"}
	}
	return New(o)
}

// filled returns fakes with one answer for every call.
func filled() (*fakeBeszel, *fakeKuma) {
	b := &fakeBeszel{
		systems: []beszel.System{
			{ID: "s1", Name: "alpha", Status: "up"},
			{ID: "s2", Name: "beta", Status: "up"},
		},
		stats: []beszel.StatRecord{
			{SystemID: "s1", Created: t0.Add(-40 * time.Minute), S: beszel.SystemStats{CPU: 12}},
			{SystemID: "s1", Created: t0.Add(-20 * time.Minute), S: beszel.SystemStats{CPU: 15}},
		},
		containers: []beszel.ContainerRecord{
			{SystemID: "s1", Created: t0.Add(-2 * time.Minute), Containers: []beszel.Container{{Name: "old"}}},
			{SystemID: "s1", Created: t0.Add(-time.Minute), Containers: []beszel.Container{{Name: "gamma", CPU: 1.5}}},
		},
		events: []beszel.AlertEvent{
			{SystemID: "s1", Name: "Disk", Value: 91, Created: t0.Add(-90 * time.Minute)},
		},
	}
	k := &fakeKuma{
		metrics: []kuma.MonitorMetric{{ID: 1, Name: "alpha", Type: "http", Status: 1, ResponseMS: 42}},
		pages: map[string]kuma.Page{
			"home": {Groups: []kuma.Group{{Name: "Services", Monitors: []kuma.Monitor{{ID: 1, Name: "alpha"}}}}},
		},
		beats: map[string]kuma.Beats{
			"home": {
				ByMonitor: map[int][]kuma.Beat{1: {
					{Status: 0, Time: t0.Add(-2 * time.Hour)},
					{Status: 1, Time: t0.Add(-time.Hour)},
				}},
				Uptime24: map[int]float64{1: 0.99},
			},
		},
	}
	return b, k
}

func failAll(b *fakeBeszel, k *fakeKuma) {
	b.set(func(f *fakeBeszel) {
		f.systemsErr, f.statsErr, f.containersErr, f.eventsErr = errBoom, errBoom, errBoom, errBoom
	})
	k.set(func(f *fakeKuma) { f.metricsErr = errBoom })
}

var polledSources = []string{"beszel", "beszel-stats", "beszel-alerts", "kuma"}

func TestFailedPollKeepsLastValues(t *testing.T) {
	ctx := context.Background()
	c := &clock{t: t0}
	b, k := filled()
	s := newStore(b, k, c, Options{})

	s.PollOnce(ctx)
	before := s.Current()
	for key, src := range before.Sources {
		if !src.OK || src.Err != "" || !src.At.Equal(t0) {
			t.Fatalf("first poll: Sources[%q] = %+v, want OK at %v", key, src, t0)
		}
	}
	if len(before.Systems) != 2 || len(before.CPU24["s1"]) != 2 || len(before.Monitors) != 1 || len(before.Alerts) != 2 {
		t.Fatalf("first poll: snapshot not filled: %+v", before)
	}
	if got := before.Containers["s1"]; len(got) != 1 || got[0].Name != "gamma" {
		t.Fatalf("Containers[s1] = %+v, want the newest record's containers", got)
	}

	failAll(b, k)
	c.Set(t0.Add(time.Minute))
	s.PollOnce(ctx)
	after := s.Current()

	if !after.At.Equal(t0.Add(time.Minute)) {
		t.Errorf("At = %v, want %v", after.At, t0.Add(time.Minute))
	}
	for name, pair := range map[string][2]any{
		"Systems":    {before.Systems, after.Systems},
		"CPU24":      {before.CPU24, after.CPU24},
		"Containers": {before.Containers, after.Containers},
		"Monitors":   {before.Monitors, after.Monitors},
		"Alerts":     {before.Alerts, after.Alerts},
	} {
		if !reflect.DeepEqual(pair[0], pair[1]) {
			t.Errorf("%s changed on a failed poll:\nbefore %+v\nafter  %+v", name, pair[0], pair[1])
		}
	}
	for _, key := range polledSources {
		src := after.Sources[key]
		if src.OK || src.Err == "" || !src.At.Equal(t0) {
			t.Errorf("Sources[%q] = %+v, want not OK, an error, At %v", key, src, t0)
		}
		if !before.Sources[key].OK {
			t.Errorf("the published snapshot was mutated: before.Sources[%q] = %+v", key, before.Sources[key])
		}
	}

	// A heartbeat failure alone fails the whole kuma poll.
	k.set(func(f *fakeKuma) { f.metricsErr, f.beatsErr = nil, errBoom })
	s.PollOnce(ctx)
	if got := s.Current(); got.Sources["kuma"].OK || !reflect.DeepEqual(got.Monitors, before.Monitors) {
		t.Errorf("heartbeat failure: kuma = %+v, Monitors = %+v", got.Sources["kuma"], got.Monitors)
	}
}

func TestErrNoSystemsMarksBeszelStale(t *testing.T) {
	ctx := context.Background()
	c := &clock{t: t0}
	b, k := filled()
	var systems []beszel.System
	for i := range 24 {
		systems = append(systems, beszel.System{ID: fmt.Sprintf("s%d", i), Name: fmt.Sprintf("alpha-%d", i)})
	}
	b.set(func(f *fakeBeszel) { f.systems = systems })
	s := newStore(b, k, c, Options{})

	s.PollOnce(ctx)
	if got := len(s.Current().Systems); got != 24 {
		t.Fatalf("first poll: %d systems, want 24", got)
	}

	b.set(func(f *fakeBeszel) { f.systems, f.systemsErr = nil, beszel.ErrNoSystems })
	c.Set(t0.Add(30 * time.Second))
	s.PollOnce(ctx)
	snap := s.Current()
	if got := len(snap.Systems); got != 24 {
		t.Errorf("after ErrNoSystems: %d systems, want 24", got)
	}
	if src := snap.Sources["beszel"]; src.OK || src.Err == "" || !src.At.Equal(t0) {
		t.Errorf(`Sources["beszel"] = %+v, want not OK with an error, At %v`, src, t0)
	}

	// An empty answer without an error is the same failure.
	b.set(func(f *fakeBeszel) { f.systems, f.systemsErr = []beszel.System{}, nil })
	s.PollOnce(ctx)
	if snap := s.Current(); len(snap.Systems) != 24 || snap.Sources["beszel"].OK {
		t.Errorf("empty answer: %d systems, beszel = %+v", len(snap.Systems), snap.Sources["beszel"])
	}
}

func TestTokenNearExpiryIsNotOK(t *testing.T) {
	for _, tc := range []struct {
		name    string
		expiry  time.Time
		wantOK  bool
		wantErr string
	}{
		{"29 days", t0.Add(29 * 24 * time.Hour), false, "expires 2026-12-26"},
		{"31 days", t0.Add(31 * 24 * time.Hour), true, ""},
		{"unknown", time.Time{}, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, k := filled()
			s := newStore(b, k, &clock{t: t0}, Options{TokenExpiry: tc.expiry})
			s.pollSystems(context.Background())
			src := s.Current().Sources["beszel-token"]
			if src.OK != tc.wantOK || src.Err != tc.wantErr {
				t.Errorf(`Sources["beszel-token"] = %+v, want OK %v, Err %q`, src, tc.wantOK, tc.wantErr)
			}
		})
	}
}

func readAll(snap *Snapshot) int {
	n := len(snap.At.String())
	for _, sys := range snap.Systems {
		n += len(sys.ID) + len(sys.Name) + int(sys.Info.CPU)
	}
	for id, points := range snap.CPU24 {
		n += len(id)
		for _, p := range points {
			n += int(p.V) + p.T.Second()
		}
	}
	for id, containers := range snap.Containers {
		n += len(id)
		for _, c := range containers {
			n += len(c.Name) + int(c.CPU)
		}
	}
	for _, m := range snap.Monitors {
		n += m.ID + len(m.Name) + len(m.Group) + len(m.Type) + m.Status + m.Last.Second() + int(m.Uptime24+m.ResponseMS)
		for _, beat := range m.Recent {
			n += beat.Status + len(beat.Msg)
		}
	}
	for _, a := range snap.Alerts {
		n += a.At.Second() + len(a.Source) + len(a.Subject) + len(a.Text)
		if a.Resolved {
			n++
		}
	}
	for key, src := range snap.Sources {
		n += len(key) + len(src.Err) + src.At.Second()
		if src.OK {
			n++
		}
	}
	return n
}

func TestCurrentDuringRunIsRaceFree(t *testing.T) {
	b, k := filled()
	s := newStore(b, k, &clock{t: t0}, Options{
		SystemsEvery: time.Millisecond,
		KumaEvery:    time.Millisecond,
		StatsEvery:   time.Millisecond,
		AlertsEvery:  time.Millisecond,
	})
	s.PollOnce(context.Background()) // the readers start on a full snapshot
	first := s.Current()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	stop := make(chan struct{})
	var readers sync.WaitGroup
	for range 1000 {
		readers.Go(func() {
			sink := 0
			for {
				select {
				case <-stop:
					_ = sink
					return
				default:
				}
				sink += readAll(s.Current())
				runtime.Gosched() // let the pollers run between reads
			}
		})
	}
	s.Run(ctx)
	close(stop)
	readers.Wait()

	if s.Current() == first {
		t.Error("Run published no snapshot in 200 ms")
	}
}

func TestNoUpdateIsLost(t *testing.T) {
	ctx := context.Background()
	b, k := filled()
	s := newStore(b, k, &clock{t: t0}, Options{})
	const n = 300

	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range n {
			want := fmt.Sprintf("alpha-%d", i)
			b.set(func(f *fakeBeszel) { f.systems = []beszel.System{{ID: "s1", Name: want}} })
			s.pollSystems(ctx)
			if got := s.Current().Systems[0].Name; got != want {
				t.Errorf("after systems poll %d: Systems[0].Name = %q, want %q", i, got, want)
				return
			}
		}
	})
	wg.Go(func() {
		for i := range n {
			want := fmt.Sprintf("beta-%d", i)
			k.set(func(f *fakeKuma) { f.metrics = []kuma.MonitorMetric{{ID: 1, Name: want, Type: "http", Status: 1}} })
			s.pollKuma(ctx)
			if got := s.Current().Monitors[0].Name; got != want {
				t.Errorf("after kuma poll %d: Monitors[0].Name = %q, want %q", i, got, want)
				return
			}
		}
	})
	wg.Wait()

	snap := s.Current()
	if got, want := snap.Systems[0].Name, fmt.Sprintf("alpha-%d", n-1); got != want {
		t.Errorf("Systems[0].Name = %q, want %q", got, want)
	}
	if got, want := snap.Monitors[0].Name, fmt.Sprintf("beta-%d", n-1); got != want {
		t.Errorf("Monitors[0].Name = %q, want %q", got, want)
	}
}

func TestCPU24HasAtMost72Points(t *testing.T) {
	b, k := filled()
	start := t0.Add(-26 * time.Hour)
	step := 26 * time.Hour / 80
	var records []beszel.StatRecord
	for i := 79; i >= 0; i-- { // newest first, to prove the sort
		records = append(records, beszel.StatRecord{
			SystemID: "s1",
			Created:  start.Add(time.Duration(i) * step),
			S:        beszel.SystemStats{CPU: float64(i)},
		})
	}
	b.set(func(f *fakeBeszel) { f.stats = records })
	s := newStore(b, k, &clock{t: t0}, Options{})

	s.pollStats(context.Background())
	points := s.Current().CPU24["s1"]
	if len(points) != 72 {
		t.Fatalf("%d points, want 72", len(points))
	}
	for i, p := range points {
		if p.T.Before(t0.Add(-24 * time.Hour)) {
			t.Errorf("point %d at %v is older than 24 h", i, p.T)
		}
		if i > 0 && !points[i-1].T.Before(p.T) {
			t.Errorf("point %d at %v is not after point %d at %v", i, p.T, i-1, points[i-1].T)
		}
	}
	if last := points[len(points)-1]; !last.T.Equal(start.Add(79*step)) || last.V != 79 {
		t.Errorf("newest point = %+v, want the newest record", last)
	}
}

func TestMonitorsJoinByID(t *testing.T) {
	b, k := filled()
	var beats []kuma.Beat
	for i := range 40 { // newest first, to prove the sort
		beats = append(beats, kuma.Beat{Status: 1, Time: t0.Add(-time.Duration(i+1) * time.Minute)})
	}
	k.set(func(f *fakeKuma) {
		f.metrics = []kuma.MonitorMetric{
			{ID: 1, Name: "alpha-metric", Type: "http", Status: 1, ResponseMS: 42, Uptime1d: 0.5, HasUptime: true},
			{ID: 2, Name: "web", Type: "group", Status: 1},
			{ID: 3, Name: "gamma", Type: "ping", Status: 0, Uptime1d: 0.97, HasUptime: true},
			{ID: 4, Name: "beta", Type: "dns", Status: 1},
		}
		f.pages = map[string]kuma.Page{
			"home":  {Groups: []kuma.Group{{Name: "Services", Monitors: []kuma.Monitor{{ID: 1, Name: "alpha"}}}}},
			"other": {Groups: []kuma.Group{{Name: "Extra", Monitors: []kuma.Monitor{{ID: 4, Name: "beta"}, {ID: 1, Name: "alpha"}}}}},
		}
		f.beats = map[string]kuma.Beats{
			"home":  {ByMonitor: map[int][]kuma.Beat{1: beats}, Uptime24: map[int]float64{1: 0.99}},
			"other": {Uptime24: map[int]float64{4: 0.8}},
		}
	})
	s := newStore(b, k, &clock{t: t0}, Options{StatusPages: []string{"home", "other"}})

	s.pollKuma(context.Background())
	monitors := s.Current().Monitors
	type row struct {
		ID       int
		Name     string
		Group    string
		Uptime24 float64
	}
	var got []row
	for _, m := range monitors {
		got = append(got, row{m.ID, m.Name, m.Group, m.Uptime24})
	}
	want := []row{
		{1, "alpha-metric", "Services", 0.99},
		{4, "beta", "Extra", 0.8},
		{3, "gamma", "", 0.97},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Monitors = %+v, want %+v", got, want)
	}

	m := monitors[0]
	if m.Type != "http" || m.Status != 1 || m.ResponseMS != 42 {
		t.Errorf("monitor 1 = %+v, want the metric's type, status and response time", m)
	}
	if len(m.Recent) != 30 {
		t.Fatalf("Recent has %d beats, want 30", len(m.Recent))
	}
	if !m.Recent[0].Time.Equal(t0.Add(-30*time.Minute)) || !m.Recent[29].Time.Equal(t0.Add(-time.Minute)) {
		t.Errorf("Recent spans %v to %v, want the newest 30 oldest first", m.Recent[0].Time, m.Recent[29].Time)
	}
	if !m.Last.Equal(t0.Add(-time.Minute)) {
		t.Errorf("Last = %v, want the newest beat", m.Last)
	}
	if monitors[2].Recent != nil || !monitors[2].Last.IsZero() {
		t.Errorf("monitor 3 without beats = %+v", monitors[2])
	}
}

func TestKumaDownBeatIsAlert(t *testing.T) {
	b, k := filled()
	resolved := t0.Add(-2 * time.Hour)
	b.set(func(f *fakeBeszel) {
		f.systems = []beszel.System{{ID: "s1", Name: "beta"}}
		f.events = []beszel.AlertEvent{
			{SystemID: "s1", Name: "Disk", Value: 91, Created: t0.Add(-90 * time.Minute)},
			{SystemID: "s9", Name: "CPU", Value: 80, Created: t0.Add(-3 * time.Hour), Resolved: &resolved},
			{SystemID: "s1", Name: "Memory", Value: 95, Created: t0.Add(-25 * time.Hour)},
		}
	})
	k.set(func(f *fakeKuma) {
		f.metrics = []kuma.MonitorMetric{
			{ID: 1, Name: "alpha", Type: "http", Status: 1},
			{ID: 3, Name: "gamma", Type: "ping", Status: 0},
		}
		f.pages = map[string]kuma.Page{
			"home": {Groups: []kuma.Group{{Name: "Services", Monitors: []kuma.Monitor{{ID: 1}, {ID: 3}}}}},
		}
		f.beats = map[string]kuma.Beats{"home": {ByMonitor: map[int][]kuma.Beat{
			1: {
				{Status: 1, Time: t0.Add(-time.Hour)},
				{Status: 0, Time: t0.Add(-25 * time.Hour), Msg: "too old"},
				{Status: 0, Time: t0.Add(-2 * time.Hour), Msg: "timeout"},
			},
			3: {
				{Status: 1, Time: t0.Add(-3 * time.Hour)},
				{Status: 0, Time: t0.Add(-30 * time.Minute)},
			},
		}}}
	})
	s := newStore(b, k, &clock{t: t0}, Options{})

	s.PollOnce(context.Background())
	want := []AlertItem{
		{At: t0.Add(-30 * time.Minute), Source: "kuma", Subject: "gamma", Text: "down", Resolved: false},
		{At: t0.Add(-90 * time.Minute), Source: "beszel", Subject: "beta", Text: "Disk 91", Resolved: false},
		{At: t0.Add(-2 * time.Hour), Source: "kuma", Subject: "alpha", Text: "timeout", Resolved: true},
		{At: t0.Add(-3 * time.Hour), Source: "beszel", Subject: "s9", Text: "CPU 80", Resolved: true},
	}
	if got := s.Current().Alerts; !reflect.DeepEqual(got, want) {
		t.Errorf("Alerts =\n%+v\nwant\n%+v", got, want)
	}
}

func TestCurrentNeverNil(t *testing.T) {
	b, k := filled()
	failAll(b, k)
	s := newStore(b, k, &clock{t: t0}, Options{TokenExpiry: t0.Add(24 * time.Hour)})
	if s.Current() == nil {
		t.Fatal("Current() is nil after New")
	}

	s.PollOnce(context.Background())
	snap := s.Current()
	if snap == nil {
		t.Fatal("Current() is nil after PollOnce")
	}
	if len(snap.Sources) != 5 {
		t.Errorf("Sources = %+v, want 5 entries", snap.Sources)
	}
	for _, key := range append(polledSources, "beszel-token") {
		if src, ok := snap.Sources[key]; !ok || src.OK || src.Err == "" {
			t.Errorf("Sources[%q] = %+v, want not OK with an error", key, src)
		}
	}

	fixed := &Snapshot{Systems: []beszel.System{{ID: "s1", Name: "alpha"}}}
	f := Fake(fixed)
	done := make(chan struct{})
	go func() {
		f.Run(context.Background())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Fake(...).Run did not return at once")
	}
	if f.Current() != fixed {
		t.Error("Fake(...).Current() is not the given snapshot")
	}
}

func TestBeszelStatsAgeIsTheOlderHalf(t *testing.T) {
	ctx := context.Background()
	c := &clock{t: t0}
	b, k := filled()
	s := newStore(b, k, c, Options{})

	s.pollSystems(ctx) // only the container half has succeeded
	if src := s.Current().Sources["beszel-stats"]; src.OK || !src.At.IsZero() {
		t.Errorf(`one half never polled: Sources["beszel-stats"] = %+v, want not OK, At zero`, src)
	}

	s.pollStats(ctx)
	c.Set(t0.Add(3 * time.Hour))
	s.pollSystems(ctx) // containers fresh, CPU24 3 h old
	if src := s.Current().Sources["beszel-stats"]; !src.OK || !src.At.Equal(t0) {
		t.Errorf(`Sources["beszel-stats"] = %+v, want OK at the older half's %v`, src, t0)
	}
}

func TestOneBeszelCallFailingLeavesSystemsFresh(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fail   func(f *fakeBeszel)
		source string
	}{
		{"containers", func(f *fakeBeszel) { f.containersErr = errBoom }, "beszel-stats"},
		{"20m stats", func(f *fakeBeszel) { f.statsErr = errBoom }, "beszel-stats"},
		{"alerts", func(f *fakeBeszel) { f.eventsErr = errBoom }, "beszel-alerts"},
		{"empty containers", func(f *fakeBeszel) { f.containers = nil }, "beszel-stats"},
		{"empty 20m stats", func(f *fakeBeszel) { f.stats = nil }, "beszel-stats"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			c := &clock{t: t0}
			b, k := filled()
			s := newStore(b, k, c, Options{})
			s.PollOnce(ctx)

			b.set(func(f *fakeBeszel) {
				f.systems = []beszel.System{{ID: "s1", Name: "alpha-2"}}
				tc.fail(f)
			})
			later := t0.Add(time.Minute)
			c.Set(later)
			s.PollOnce(ctx)
			snap := s.Current()
			if src := snap.Sources["beszel"]; !src.OK || src.Err != "" || !src.At.Equal(later) {
				t.Errorf(`Sources["beszel"] = %+v, want OK at %v`, src, later)
			}
			if len(snap.Systems) != 1 || snap.Systems[0].Name != "alpha-2" {
				t.Errorf("Systems = %+v, want the fresh answer", snap.Systems)
			}
			if src := snap.Sources[tc.source]; src.OK || src.Err == "" || !src.At.Equal(t0) {
				t.Errorf("Sources[%q] = %+v, want not OK with an error, At %v", tc.source, src, t0)
			}
		})
	}
}

// kumaOnly returns the Kuma alerts of snap.
func kumaOnly(snap *Snapshot) []AlertItem {
	var out []AlertItem
	for _, a := range snap.Alerts {
		if a.Source == "kuma" {
			out = append(out, a)
		}
	}
	return out
}

func setBeats(k *fakeKuma, beats map[int][]kuma.Beat) {
	k.set(func(f *fakeKuma) { f.beats = map[string]kuma.Beats{"home": {ByMonitor: beats}} })
}

func TestOutageIsOneAlert(t *testing.T) {
	b, k := filled()
	var beats []kuma.Beat
	beats = append(beats, kuma.Beat{Status: 1, Time: t0.Add(-60 * time.Minute)})
	for i := range 10 {
		msg := "refused"
		if i == 0 {
			msg = "timeout"
		}
		beats = append(beats, kuma.Beat{Status: 0, Time: t0.Add(time.Duration(i-59) * time.Minute), Msg: msg})
	}
	beats = append(beats,
		kuma.Beat{Status: 1, Time: t0.Add(-49 * time.Minute)},
		kuma.Beat{Status: 0, Time: t0.Add(-10 * time.Minute)},
		kuma.Beat{Status: 0, Time: t0.Add(-9 * time.Minute)},
	)
	setBeats(k, map[int][]kuma.Beat{1: beats})
	s := newStore(b, k, &clock{t: t0}, Options{})

	s.pollKuma(context.Background())
	want := []AlertItem{
		{At: t0.Add(-10 * time.Minute), Source: "kuma", Subject: "alpha", Text: "down"},
		{At: t0.Add(-59 * time.Minute), Source: "kuma", Subject: "alpha", Text: "timeout", Resolved: true},
	}
	if got := kumaOnly(s.Current()); !reflect.DeepEqual(got, want) {
		t.Errorf("Kuma alerts =\n%+v\nwant\n%+v", got, want)
	}
}

func TestGroupMonitorRaisesNoAlert(t *testing.T) {
	b, k := filled()
	k.set(func(f *fakeKuma) {
		f.metrics = append(f.metrics, kuma.MonitorMetric{ID: 2, Name: "web", Type: "group", Status: 0})
		f.beats["home"].ByMonitor[2] = []kuma.Beat{{Status: 0, Time: t0.Add(-5 * time.Minute)}}
	})
	s := newStore(b, k, &clock{t: t0}, Options{})

	s.pollKuma(context.Background())
	want := []AlertItem{{At: t0.Add(-2 * time.Hour), Source: "kuma", Subject: "alpha", Text: "down", Resolved: true}}
	if got := kumaOnly(s.Current()); !reflect.DeepEqual(got, want) {
		t.Errorf("Kuma alerts = %+v, want only monitor 1's %+v", got, want)
	}
}

func TestKumaAlertIsKeptFor24h(t *testing.T) {
	ctx := context.Background()
	c := &clock{t: t0}
	b, k := filled() // monitor 1: down at -2 h, up at -1 h
	s := newStore(b, k, c, Options{})
	s.pollKuma(ctx)
	want := []AlertItem{{At: t0.Add(-2 * time.Hour), Source: "kuma", Subject: "alpha", Text: "down", Resolved: true}}
	first := s.Current()

	// The heartbeat route no longer holds the outage's beats.
	c.Set(t0.Add(time.Hour))
	setBeats(k, map[int][]kuma.Beat{1: {{Status: 1, Time: t0.Add(59 * time.Minute)}}})
	s.pollKuma(ctx)
	if got := kumaOnly(s.Current()); !reflect.DeepEqual(got, want) {
		t.Errorf("after the beats are gone: Kuma alerts = %+v, want %+v", got, want)
	}
	if got := kumaOnly(first); !reflect.DeepEqual(got, want) {
		t.Errorf("the published snapshot was mutated: %+v", got)
	}

	c.Set(t0.Add(22*time.Hour - time.Minute))
	s.pollKuma(ctx)
	if got := kumaOnly(s.Current()); !reflect.DeepEqual(got, want) {
		t.Errorf("just under 24 h: Kuma alerts = %+v, want %+v", got, want)
	}

	c.Set(t0.Add(22*time.Hour + time.Minute))
	s.pollKuma(ctx)
	if got := kumaOnly(s.Current()); len(got) != 0 {
		t.Errorf("past 24 h: Kuma alerts = %+v, want none", got)
	}
}

func TestOngoingOutageStaysOneAlert(t *testing.T) {
	ctx := context.Background()
	c := &clock{t: t0}
	b, k := filled()
	down := func(d time.Duration) kuma.Beat { return kuma.Beat{Status: 0, Time: t0.Add(d)} }
	setBeats(k, map[int][]kuma.Beat{1: {down(-3 * time.Minute), down(-2 * time.Minute), down(-time.Minute)}})
	s := newStore(b, k, c, Options{})
	s.pollKuma(ctx)

	// The window slides: the outage's first beats are gone, it goes on.
	c.Set(t0.Add(2 * time.Minute))
	setBeats(k, map[int][]kuma.Beat{1: {down(-time.Minute), down(0), down(time.Minute)}})
	s.pollKuma(ctx)
	want := []AlertItem{{At: t0.Add(-3 * time.Minute), Source: "kuma", Subject: "alpha", Text: "down"}}
	if got := kumaOnly(s.Current()); !reflect.DeepEqual(got, want) {
		t.Errorf("ongoing: Kuma alerts = %+v, want %+v", got, want)
	}

	c.Set(t0.Add(3 * time.Minute))
	setBeats(k, map[int][]kuma.Beat{1: {down(time.Minute), {Status: 1, Time: t0.Add(2 * time.Minute)}}})
	s.pollKuma(ctx)
	want[0].Resolved = true
	if got := kumaOnly(s.Current()); !reflect.DeepEqual(got, want) {
		t.Errorf("resolved: Kuma alerts = %+v, want %+v", got, want)
	}
}

func TestOpenOutageAfterResolvedAlertIsNew(t *testing.T) {
	t0 := time.Date(2026, 11, 27, 8, 0, 0, 0, time.UTC)
	since := t0.Add(-time.Hour)
	kept := []kumaAlert{{monitor: 7, item: AlertItem{At: t0, Source: "kuma", Subject: "alpha", Text: "down", Resolved: true}}}
	// The up beat that ended the first outage has scrolled out of the answer.
	fresh := kumaAnswer{alerts: []kumaAlert{{monitor: 7, open: true, item: AlertItem{At: t0.Add(2 * time.Hour), Source: "kuma", Subject: "alpha", Text: "down"}}}}
	got := keepKumaAlerts(kept, fresh, since)
	if len(got) != 2 {
		t.Fatalf("got %d alerts, want 2: a new outage after a resolved one is its own alert", len(got))
	}
	if got[0].item.Resolved {
		t.Error("the new outage reads resolved")
	}
}

func TestOpenOutageEndingInTheAnswerJoinsItsAlert(t *testing.T) {
	t0 := time.Date(2026, 11, 27, 8, 0, 0, 0, time.UTC)
	since := t0.Add(-time.Hour)
	kept := []kumaAlert{{monitor: 7, item: AlertItem{At: t0, Source: "kuma", Subject: "alpha", Text: "down"}}}
	// The outage's first beats have scrolled out; it ends with an up beat in this answer.
	fresh := kumaAnswer{
		alerts: []kumaAlert{{monitor: 7, open: true, item: AlertItem{At: t0.Add(2 * time.Hour), Source: "kuma", Subject: "alpha", Text: "down", Resolved: true}}},
		lastUp: map[int]time.Time{7: t0.Add(3 * time.Hour)},
	}
	got := keepKumaAlerts(kept, fresh, since)
	if len(got) != 1 || !got[0].item.Resolved || !got[0].item.At.Equal(t0) {
		t.Fatalf("got %+v, want the one kept alert, resolved", got)
	}
}

func TestPageOnlyMonitorsJoin(t *testing.T) {
	b, k := filled()
	k.set(func(f *fakeKuma) {
		f.metrics = []kuma.MonitorMetric{
			{ID: 1, Name: "alpha-metric", Type: "http", Status: 1, ResponseMS: 42},
			{ID: 3, Name: "gamma", Type: "ping", Status: 0},
		}
		f.pages = map[string]kuma.Page{
			"home": {Groups: []kuma.Group{{Name: "Services", Monitors: []kuma.Monitor{
				{ID: 1, Name: "alpha", Type: "http"},
				{ID: 6, Name: "epsilon", Type: "push"},
				{ID: 7, Name: "web", Type: "group"},
			}}}},
			"other": {Groups: []kuma.Group{{Name: "Extra", Monitors: []kuma.Monitor{
				{ID: 5, Name: "delta", Type: "push"},
			}}}},
		}
		f.beats = map[string]kuma.Beats{
			"home": {ByMonitor: map[int][]kuma.Beat{
				1: {{Status: 0, Time: t0.Add(-time.Minute)}},
				7: {{Status: 0, Time: t0.Add(-time.Minute)}},
			}},
			"other": {
				ByMonitor: map[int][]kuma.Beat{5: { // newest first, to prove the sort
					{Status: 0, Time: t0.Add(-10 * time.Minute), Msg: "no push"},
					{Status: 1, Time: t0.Add(-20 * time.Minute)},
				}},
				Uptime24: map[int]float64{5: 0.75},
			},
		}
	})
	s := newStore(b, k, &clock{t: t0}, Options{StatusPages: []string{"home", "other"}})

	s.pollKuma(context.Background())
	type row struct {
		ID         int
		Name       string
		Group      string
		Type       string
		Status     int
		ResponseMS float64
		Uptime24   float64
		Last       time.Time
		Recent     int
	}
	var got []row
	for _, m := range s.Current().Monitors {
		got = append(got, row{m.ID, m.Name, m.Group, m.Type, m.Status, m.ResponseMS, m.Uptime24, m.Last, len(m.Recent)})
	}
	want := []row{
		{1, "alpha-metric", "Services", "http", 1, 42, 0, t0.Add(-time.Minute), 1},
		{6, "epsilon", "Services", "push", 2, -1, 0, time.Time{}, 0},
		{5, "delta", "Extra", "push", 0, -1, 0.75, t0.Add(-10 * time.Minute), 2},
		{3, "gamma", "", "ping", 0, 0, 0, time.Time{}, 0},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Monitors =\n%+v\nwant\n%+v", got, want)
	}

	var subjects []string
	for _, a := range kumaOnly(s.Current()) {
		subjects = append(subjects, a.Subject)
	}
	slices.Sort(subjects)
	if want := []string{"alpha-metric", "delta"}; !reflect.DeepEqual(subjects, want) {
		t.Errorf("Kuma alert subjects = %v, want %v", subjects, want)
	}
}

// An expired Beszel token answers 200 with no items on every collection: no
// half is replaced by empty, and no Beszel source reads OK.
func TestExpiredTokenKeepsEveryBeszelHalf(t *testing.T) {
	ctx := context.Background()
	c := &clock{t: t0}
	b, k := filled()
	s := newStore(b, k, c, Options{})
	s.PollOnce(ctx)
	before := s.Current()

	b.set(func(f *fakeBeszel) { f.systems, f.stats, f.containers, f.events = nil, nil, nil, nil })
	c.Set(t0.Add(time.Minute))
	s.PollOnce(ctx)
	snap := s.Current()
	if !reflect.DeepEqual(snap.Systems, before.Systems) {
		t.Errorf("Systems = %+v, want the last %+v", snap.Systems, before.Systems)
	}
	if !reflect.DeepEqual(snap.CPU24, before.CPU24) {
		t.Errorf("CPU24 = %+v, want the last %+v", snap.CPU24, before.CPU24)
	}
	if !reflect.DeepEqual(snap.Containers, before.Containers) {
		t.Errorf("Containers = %+v, want the last %+v", snap.Containers, before.Containers)
	}
	if !reflect.DeepEqual(snap.Alerts, before.Alerts) {
		t.Errorf("Alerts = %+v, want the last %+v", snap.Alerts, before.Alerts)
	}
	for _, name := range []string{"beszel", "beszel-stats", "beszel-alerts"} {
		if src := snap.Sources[name]; src.OK || src.Err == "" || !src.At.Equal(t0) {
			t.Errorf("Sources[%q] = %+v, want not OK with an error, At %v", name, src, t0)
		}
	}
}

func TestPageOnlyGroupMonitorRaisesNoAlert(t *testing.T) {
	b, k := filled()
	k.set(func(f *fakeKuma) {
		f.pages["home"].Groups[0].Monitors = append(f.pages["home"].Groups[0].Monitors, kuma.Monitor{ID: 2, Name: "web", Type: "group"})
		f.beats["home"].ByMonitor[2] = []kuma.Beat{{Status: 0, Time: t0.Add(-5 * time.Minute)}}
	})
	s := newStore(b, k, &clock{t: t0}, Options{})

	s.pollKuma(context.Background())
	want := []AlertItem{{At: t0.Add(-2 * time.Hour), Source: "kuma", Subject: "alpha", Text: "down", Resolved: true}}
	if got := kumaOnly(s.Current()); !reflect.DeepEqual(got, want) {
		t.Errorf("Kuma alerts = %+v, want only monitor 1's %+v", got, want)
	}
}

func TestBeszelWithoutContainersIsNoAlarm(t *testing.T) {
	ctx := context.Background()
	b, k := filled()
	b.set(func(f *fakeBeszel) { f.containers = nil })
	s := newStore(b, k, &clock{t: t0}, Options{})
	s.PollOnce(ctx)
	s.PollOnce(ctx)
	if src := s.Current().Sources["beszel-stats"]; !src.OK {
		t.Errorf("Sources[beszel-stats] = %+v: a Beszel that never had containers is not a failure", src)
	}
}

// The first alerts poll can come before the first systems poll: the pollers
// start at once. A source that has never been polled does not hold the alerts
// back.
func TestFirstAlertsPollBeforeSystemsIsNotStale(t *testing.T) {
	ctx := context.Background()
	b, k := filled()
	s := newStore(b, k, &clock{t: t0}, Options{})

	s.pollAlerts(ctx)
	if src := s.Current().Sources[srcAlerts]; !src.OK || src.Err != "" {
		t.Errorf(`Sources[%q] = %+v, want OK: the systems poll has not run yet`, srcAlerts, src)
	}
	s.pollSystems(ctx)
	if src := s.Current().Sources[srcAlerts]; !src.OK || src.Err != "" {
		t.Errorf(`after the systems poll Sources[%q] = %+v, want OK`, srcAlerts, src)
	}
}

// A systems poll that failed after it ran does hold the alerts back.
func TestFailedSystemsPollGatesAlerts(t *testing.T) {
	ctx := context.Background()
	b, k := filled()
	s := newStore(b, k, &clock{t: t0}, Options{})

	s.pollSystems(ctx)
	b.set(func(f *fakeBeszel) { f.systemsErr = errBoom })
	s.pollSystems(ctx)

	s.pollAlerts(ctx)
	src := s.Current().Sources[srcAlerts]
	if src.OK || src.Err == "" {
		t.Errorf(`Sources[%q] = %+v, want not OK with an error`, srcAlerts, src)
	}
}

// Every publish carries a Seq one higher than the one before it.
func TestSeqRisesOnPublish(t *testing.T) {
	ctx := context.Background()
	b, k := filled()
	s := newStore(b, k, &clock{t: t0}, Options{})

	if got := s.Current().Seq; got != 0 {
		t.Errorf("the first snapshot has Seq %d, want 0", got)
	}
	for i := range 3 {
		s.pollSystems(ctx)
		if got, want := s.Current().Seq, uint64(i+1); got != want {
			t.Fatalf("after publish %d: Seq = %d, want %d", i+1, got, want)
		}
	}
}

// The channel of Changed is closed by the next publish, and a fresh one takes
// its place.
func TestChangedClosesOnPublish(t *testing.T) {
	ctx := context.Background()
	b, k := filled()
	s := newStore(b, k, &clock{t: t0}, Options{})

	ch := s.Changed()
	select {
	case <-ch:
		t.Fatal("Changed is closed before any publish")
	default:
	}

	s.pollSystems(ctx)
	select {
	case <-ch:
	default:
		t.Fatal("Changed is not closed by the publish")
	}

	// The next publish closes the fresh channel, not the old one.
	next := s.Changed()
	if next == ch {
		t.Fatal("Changed returns the same channel after a publish")
	}
	s.pollSystems(ctx)
	select {
	case <-next:
	default:
		t.Fatal("the fresh channel is not closed by the publish")
	}
}

// A fake store never publishes, so its channel stays open.
func TestFakeStoreNeverClosesChanged(t *testing.T) {
	f := Fake(nil)
	select {
	case <-f.Changed():
		t.Fatal("a fake store closed its channel")
	default:
	}
}
