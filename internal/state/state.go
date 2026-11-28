// Package state holds the hub's in-memory view of Beszel and Uptime Kuma.
//
// Pollers call the sources in the background and publish an immutable
// *Snapshot. A page calls Current and never waits on the network.
package state

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nemesis398/hlidskjalf/internal/beszel"
	"github.com/nemesis398/hlidskjalf/internal/kuma"
)

// The keys of Snapshot.Sources.
const (
	srcBeszel = "beszel"
	srcStats  = "beszel-stats"
	srcAlerts = "beszel-alerts"
	srcKuma   = "kuma"
	srcToken  = "beszel-token"
)

// NotPolled is the error a source carries before its first poll.
const NotPolled = "not polled yet"

// SystemsSource lists the Beszel systems.
type SystemsSource interface {
	Systems(ctx context.Context) ([]beszel.System, error)
}

// StatsSource reads Beszel's stats and alert history.
type StatsSource interface {
	Stats(ctx context.Context, typ string, since time.Time) ([]beszel.StatRecord, error)
	ContainerStats(ctx context.Context, typ string, since time.Time) ([]beszel.ContainerRecord, error)
	AlertsHistory(ctx context.Context, since time.Time) ([]beszel.AlertEvent, error)
}

// StatusSource reads Uptime Kuma's metrics and status pages.
type StatusSource interface {
	Metrics(ctx context.Context) ([]kuma.MonitorMetric, error)
	StatusPage(ctx context.Context, slug string) (kuma.Page, error)
	Heartbeats(ctx context.Context, slug string) (kuma.Beats, error)
}

// Snapshot is one published view. It is never changed after publishing:
// readers may keep and range over it without locks.
type Snapshot struct {
	At         time.Time                     // when this snapshot was published
	Seq        uint64                        // one higher on every publish; the first snapshot has 0
	Systems    []beszel.System               // as Beszel returns them
	CPU24      map[string][]Point            // by system ID: CPU % of the 20m records of the last 24 h, oldest first
	Containers map[string][]beszel.Container // by system ID: the containers of the newest 1m container record
	Monitors   []MonitorState                // sorted by Group (status-page order), then Name
	Alerts     []AlertItem                   // last 24 h, newest first
	Sources    map[string]Source

	// Each poller owns its half; publish derives Alerts and
	// Sources["beszel-stats"] from them.
	kumaAlerts   []kumaAlert // every Kuma outage seen in the last 24 h
	beszelEvents []beszel.AlertEvent
	stats        Source // the 20m stats half of beszel-stats
	containers   Source // the 1m container half of beszel-stats
}

// Point is one value of a series.
type Point struct {
	T time.Time
	V float64
}

// MonitorState is one Kuma monitor, joined from /metrics and the status pages.
type MonitorState struct {
	ID                   int
	Name, Group, Type    string
	Status               int
	Last                 time.Time
	Uptime24, ResponseMS float64
	Recent               []kuma.Beat
}

// AlertItem is one alert of the last 24 h, from Kuma or Beszel.
type AlertItem struct {
	At                    time.Time
	Source, Subject, Text string
	Resolved              bool
}

// Source is the health of one poller: At is its last success, Err its last
// error, empty when OK.
type Source struct {
	OK  bool
	At  time.Time
	Err string
}

// Options configures a Store.
type Options struct {
	Systems     SystemsSource
	Stats       StatsSource
	Status      StatusSource
	StatusPages []string         // Kuma status-page slugs, in order; the first slug that lists a monitor gives its group
	TokenExpiry time.Time        // the Beszel token's expiry; zero means unknown
	Now         func() time.Time // nil means time.Now

	SystemsEvery, KumaEvery, StatsEvery, AlertsEvery time.Duration // zero means 30s, 30s, 5m, 60s
}

// Store holds the current snapshot.
type Store struct {
	o    Options
	fake bool
	mu   sync.Mutex // taken by publish and Changed; guards ch
	cur  atomic.Pointer[Snapshot]
	ch   chan struct{} // closed by the next publish; guarded by mu
}

// New returns a store whose snapshot has no data and every source not OK
// until the first poll.
func New(o Options) *Store {
	if o.Now == nil {
		o.Now = time.Now
	}
	o.SystemsEvery = cmp.Or(o.SystemsEvery, 30*time.Second)
	o.KumaEvery = cmp.Or(o.KumaEvery, 30*time.Second)
	o.StatsEvery = cmp.Or(o.StatsEvery, 5*time.Minute)
	o.AlertsEvery = cmp.Or(o.AlertsEvery, 60*time.Second)

	notYet := Source{Err: NotPolled}
	s := &Store{o: o, ch: make(chan struct{})}
	s.cur.Store(&Snapshot{
		At:         o.Now(),
		CPU24:      map[string][]Point{},
		Containers: map[string][]beszel.Container{},
		Sources: map[string]Source{
			srcBeszel: notYet,
			srcStats:  notYet,
			srcAlerts: notYet,
			srcKuma:   notYet,
			srcToken:  notYet,
		},
		stats:      notYet,
		containers: notYet,
	})
	return s
}

// Fake returns a store that only returns snap; Run and PollOnce return at once.
func Fake(snap *Snapshot) *Store {
	if snap == nil {
		snap = &Snapshot{}
	}
	s := &Store{fake: true, ch: make(chan struct{})}
	s.cur.Store(snap)
	return s
}

// Current returns the latest snapshot. It never blocks and is never nil.
func (s *Store) Current() *Snapshot {
	return s.cur.Load()
}

// Changed returns a channel that the next publish closes. A reader that waits
// on it learns that a newer snapshot is there; the reader never blocks the
// publisher. The channel of a fake store is never closed.
func (s *Store) Changed() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ch
}

// publish copies the current snapshot, lets change replace its fields and
// Sources entries, derives the merged fields and stores the copy. change must
// replace slices and maps, never write into the ones it finds.
func (s *Store) publish(change func(next *Snapshot)) {
	s.mu.Lock()
	defer s.mu.Unlock()

	next := *s.cur.Load()
	next.Sources = maps.Clone(next.Sources)
	change(&next)
	next.Sources[srcStats] = joinSources(next.stats, next.containers)
	next.Alerts = mergeAlerts(kumaItems(next.kumaAlerts), beszelAlerts(next.beszelEvents, next.Systems))
	next.At = s.o.Now()
	next.Seq++
	s.cur.Store(&next)

	// The readers of the old channel learn of the new snapshot; a fresh one
	// takes its place for the next publish.
	close(s.ch)
	s.ch = make(chan struct{})
}

// okAt is a successful poll at t.
func okAt(t time.Time) Source {
	return Source{OK: true, At: t}
}

// failed keeps the last success of prev and records err.
func failed(prev Source, err error) Source {
	return Source{At: prev.At, Err: err.Error()}
}

// joinSources is OK when both halves are, and At is the older of their last
// successes, zero while either half has never succeeded.
func joinSources(a, b Source) Source {
	out := Source{OK: a.OK && b.OK}
	if !a.At.IsZero() && !b.At.IsZero() {
		out.At = a.At
		if b.At.Before(out.At) {
			out.At = b.At
		}
	}
	var errs []string
	for _, e := range []string{a.Err, b.Err} {
		if e != "" && !slices.Contains(errs, e) {
			errs = append(errs, e)
		}
	}
	out.Err = strings.Join(errs, "; ")
	return out
}

// beszelAlerts turns history rows into alerts, naming systems from systems.
func beszelAlerts(events []beszel.AlertEvent, systems []beszel.System) []AlertItem {
	names := make(map[string]string, len(systems))
	for _, sys := range systems {
		names[sys.ID] = sys.Name
	}
	out := make([]AlertItem, 0, len(events))
	for _, e := range events {
		subject := names[e.SystemID]
		if subject == "" {
			subject = e.SystemID
		}
		out = append(out, AlertItem{
			At:       e.Created,
			Source:   "beszel",
			Subject:  subject,
			Text:     e.Name + " " + strconv.FormatFloat(e.Value, 'f', -1, 64),
			Resolved: e.Resolved != nil,
		})
	}
	return out
}

// kumaItems returns the alerts of kept.
func kumaItems(kept []kumaAlert) []AlertItem {
	out := make([]AlertItem, 0, len(kept))
	for _, a := range kept {
		out = append(out, a.item)
	}
	return out
}

// mergeAlerts returns a new list of both halves, newest first.
func mergeAlerts(a, b []AlertItem) []AlertItem {
	out := make([]AlertItem, 0, len(a)+len(b))
	out = append(out, a...)
	out = append(out, b...)
	slices.SortStableFunc(out, func(x, y AlertItem) int { return y.At.Compare(x.At) })
	return out
}
