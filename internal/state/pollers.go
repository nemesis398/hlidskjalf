package state

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/nemesis398/hlidskjalf/internal/beszel"
	"github.com/nemesis398/hlidskjalf/internal/kuma"
)

const (
	day          = 24 * time.Hour
	maxCPUPoints = 72 // 24 h of 20m records
	maxRecent    = 30
	tokenWarn    = 30 * day
)

type poller struct {
	every time.Duration
	poll  func(context.Context)
}

func (s *Store) pollers() []poller {
	return []poller{
		{s.o.SystemsEvery, s.pollSystems},
		{s.o.StatsEvery, s.pollStats},
		{s.o.AlertsEvery, s.pollAlerts},
		{s.o.KumaEvery, s.pollKuma},
	}
}

// Run polls each source once at once, then on its interval, until ctx is
// done. It returns when every poller has stopped.
func (s *Store) Run(ctx context.Context) {
	if s.fake {
		return
	}
	var wg sync.WaitGroup
	for _, p := range s.pollers() {
		wg.Go(func() {
			ticker := time.NewTicker(p.every)
			defer ticker.Stop()
			for {
				p.poll(ctx)
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		})
	}
	wg.Wait()
}

// PollOnce runs every poller once, in order, synchronously.
func (s *Store) PollOnce(ctx context.Context) {
	if s.fake {
		return
	}
	for _, p := range s.pollers() {
		p.poll(ctx)
	}
}

func logFailure(source string, err error) {
	slog.Warn("state: poll failed", "source", source, "err", err)
}

// pollSystems reads the systems and the newest container stats, and checks
// the token.
func (s *Store) pollSystems(ctx context.Context) {
	now := s.o.Now()
	systems, sysErr := s.o.Systems.Systems(ctx)
	if sysErr == nil && len(systems) == 0 {
		sysErr = beszel.ErrNoSystems
	}
	records, contErr := s.o.Stats.ContainerStats(ctx, "1m", now.Add(-3*time.Minute))
	if ctx.Err() != nil {
		return // shutting down: the answers are not about the sources
	}

	var containers map[string][]beszel.Container
	if contErr == nil {
		containers = newestContainers(records)
	}
	s.publish(func(next *Snapshot) {
		if sysErr != nil {
			next.Sources[srcBeszel] = failed(next.Sources[srcBeszel], sysErr)
		} else {
			next.Systems = slices.Clone(systems)
			next.Sources[srcBeszel] = okAt(now)
		}
		if contErr != nil {
			next.containers = failed(next.containers, contErr)
		} else {
			next.Containers = containers
			next.containers = okAt(now)
		}
		next.Sources[srcToken] = s.tokenSource(next.Sources[srcToken], now)
	})
	if sysErr != nil {
		logFailure(srcBeszel, sysErr)
	}
	if contErr != nil {
		logFailure(srcStats, contErr)
	}
}

// tokenSource is not OK when the token expires in less than 30 days.
func (s *Store) tokenSource(prev Source, now time.Time) Source {
	expiry := s.o.TokenExpiry
	if !expiry.IsZero() && expiry.Sub(now) < tokenWarn {
		return Source{At: prev.At, Err: "expires " + expiry.UTC().Format("2006-01-02")}
	}
	return okAt(now)
}

// newestContainers keeps the containers of the newest record per system.
func newestContainers(records []beszel.ContainerRecord) map[string][]beszel.Container {
	newest := make(map[string]beszel.ContainerRecord)
	for _, r := range records {
		if cur, ok := newest[r.SystemID]; !ok || r.Created.After(cur.Created) {
			newest[r.SystemID] = r
		}
	}
	out := make(map[string][]beszel.Container, len(newest))
	for id, r := range newest {
		out[id] = r.Containers
	}
	return out
}

// pollStats reads the 20m stats of the last 24 h into CPU24.
func (s *Store) pollStats(ctx context.Context) {
	now := s.o.Now()
	since := now.Add(-day)
	records, err := s.o.Stats.Stats(ctx, "20m", since)
	if ctx.Err() != nil {
		return
	}

	var cpu map[string][]Point
	if err == nil {
		cpu = cpuSeries(records, since)
	}
	s.publish(func(next *Snapshot) {
		if err != nil {
			next.stats = failed(next.stats, err)
			return
		}
		next.CPU24 = cpu
		next.stats = okAt(now)
	})
	if err != nil {
		logFailure(srcStats, err)
	}
}

// cpuSeries groups CPU % by system, oldest first, drops records before since
// and keeps at most the newest maxCPUPoints.
func cpuSeries(records []beszel.StatRecord, since time.Time) map[string][]Point {
	out := make(map[string][]Point)
	for _, r := range records {
		if r.Created.Before(since) {
			continue
		}
		out[r.SystemID] = append(out[r.SystemID], Point{T: r.Created, V: r.S.CPU})
	}
	for id, points := range out {
		slices.SortStableFunc(points, func(a, b Point) int { return a.T.Compare(b.T) })
		if len(points) > maxCPUPoints {
			out[id] = points[len(points)-maxCPUPoints:]
		}
	}
	return out
}

// pollAlerts reads Beszel's alert history of the last 24 h.
func (s *Store) pollAlerts(ctx context.Context) {
	now := s.o.Now()
	since := now.Add(-day)
	events, err := s.o.Stats.AlertsHistory(ctx, since)
	if ctx.Err() != nil {
		return
	}

	var recent []beszel.AlertEvent
	for _, e := range events {
		if !e.Created.Before(since) {
			recent = append(recent, e)
		}
	}
	s.publish(func(next *Snapshot) {
		if err != nil {
			next.Sources[srcAlerts] = failed(next.Sources[srcAlerts], err)
			return
		}
		next.beszelEvents = recent
		next.Sources[srcAlerts] = okAt(now)
	})
	if err != nil {
		logFailure(srcAlerts, err)
	}
}

// pollKuma reads the metrics and every status page with its heartbeats. Any
// failed call fails the whole poll.
func (s *Store) pollKuma(ctx context.Context) {
	now := s.o.Now()
	metrics, pages, beats, err := s.fetchKuma(ctx)
	if ctx.Err() != nil {
		return
	}

	var monitors []MonitorState
	var alerts []AlertItem
	if err == nil {
		monitors, alerts = joinKuma(metrics, pages, beats, now.Add(-day))
	}
	s.publish(func(next *Snapshot) {
		if err != nil {
			next.Sources[srcKuma] = failed(next.Sources[srcKuma], err)
			return
		}
		next.Monitors = monitors
		next.kumaAlerts = alerts
		next.Sources[srcKuma] = okAt(now)
	})
	if err != nil {
		logFailure(srcKuma, err)
	}
}

func (s *Store) fetchKuma(ctx context.Context) ([]kuma.MonitorMetric, []kuma.Page, []kuma.Beats, error) {
	metrics, err := s.o.Status.Metrics(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	pages := make([]kuma.Page, 0, len(s.o.StatusPages))
	beats := make([]kuma.Beats, 0, len(s.o.StatusPages))
	for _, slug := range s.o.StatusPages {
		page, err := s.o.Status.StatusPage(ctx, slug)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("status page %s: %w", slug, err)
		}
		b, err := s.o.Status.Heartbeats(ctx, slug)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("heartbeats %s: %w", slug, err)
		}
		pages = append(pages, page)
		beats = append(beats, b)
	}
	return metrics, pages, beats, nil
}

// joinKuma joins the metrics to the status pages by monitor ID and collects
// the down beats since since as alerts. pages and beats are in slug order.
func joinKuma(metrics []kuma.MonitorMetric, pages []kuma.Page, beats []kuma.Beats, since time.Time) ([]MonitorState, []AlertItem) {
	groupOf := make(map[int]string)  // monitor ID: its first group
	pageName := make(map[int]string) // monitor ID: its name on that page
	rank := make(map[string]int)     // group name: first position
	for _, page := range pages {
		for _, g := range page.Groups {
			if _, ok := rank[g.Name]; !ok {
				rank[g.Name] = len(rank)
			}
			for _, m := range g.Monitors {
				if _, ok := groupOf[m.ID]; !ok {
					groupOf[m.ID] = g.Name
					pageName[m.ID] = m.Name
				}
			}
		}
	}

	beatsOf := make(map[int][]kuma.Beat) // oldest first, from the first slug that has any
	uptime := make(map[int]float64)
	for _, b := range beats {
		for id, list := range b.ByMonitor {
			if _, ok := beatsOf[id]; !ok && len(list) > 0 {
				sorted := slices.Clone(list)
				slices.SortStableFunc(sorted, func(x, y kuma.Beat) int { return x.Time.Compare(y.Time) })
				beatsOf[id] = sorted
			}
		}
		for id, u := range b.Uptime24 {
			if _, ok := uptime[id]; !ok {
				uptime[id] = u
			}
		}
	}

	names := make(map[int]string, len(metrics))
	monitors := make([]MonitorState, 0, len(metrics))
	for _, m := range metrics {
		names[m.ID] = m.Name
		if m.Type == "group" {
			continue
		}
		ms := MonitorState{
			ID:         m.ID,
			Name:       m.Name,
			Group:      groupOf[m.ID],
			Type:       m.Type,
			Status:     m.Status,
			ResponseMS: m.ResponseMS,
		}
		if u, ok := uptime[m.ID]; ok {
			ms.Uptime24 = u
		} else if m.HasUptime {
			ms.Uptime24 = m.Uptime1d
		}
		if all := beatsOf[m.ID]; len(all) > 0 {
			ms.Recent = all[max(0, len(all)-maxRecent):]
			ms.Last = all[len(all)-1].Time
		}
		monitors = append(monitors, ms)
	}
	rankOf := func(id int) int {
		if g, ok := groupOf[id]; ok {
			return rank[g]
		}
		return len(rank) // monitors on no page come last
	}
	slices.SortStableFunc(monitors, func(a, b MonitorState) int {
		return cmp.Or(
			cmp.Compare(rankOf(a.ID), rankOf(b.ID)),
			cmp.Compare(a.Name, b.Name),
			cmp.Compare(a.ID, b.ID),
		)
	})

	ids := make([]int, 0, len(beatsOf))
	for id := range beatsOf {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var alerts []AlertItem
	for _, id := range ids {
		subject := cmp.Or(names[id], pageName[id], fmt.Sprintf("monitor %d", id))
		all := beatsOf[id]
		upLater := false
		for i := len(all) - 1; i >= 0; i-- {
			beat := all[i]
			if beat.Status == 1 {
				upLater = true
				continue
			}
			if beat.Status != 0 || beat.Time.Before(since) {
				continue
			}
			alerts = append(alerts, AlertItem{
				At:       beat.Time,
				Source:   "kuma",
				Subject:  subject,
				Text:     cmp.Or(beat.Msg, "down"),
				Resolved: upLater,
			})
		}
	}
	return monitors, alerts
}
