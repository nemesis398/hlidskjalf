package web

import (
	"cmp"
	"html/template"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nemesis398/hlidskjalf/internal/beszel"
	"github.com/nemesis398/hlidskjalf/internal/chart"
	"github.com/nemesis398/hlidskjalf/internal/coverage"
	"github.com/nemesis398/hlidskjalf/internal/state"
)

const (
	diskWarn    = 80.0      // a disk at this percentage or more needs you
	beatSlots   = 30        // beats drawn per core service, as state keeps them
	backupGroup = "Backups" // the Kuma group whose monitors are the backups
	day         = 24 * time.Hour
	sparkW      = 190
	sparkH      = 22
)

type homeView struct {
	Since     string
	Cells     []cell
	StatsAge  string // set when beszel-stats is stale
	Machines  []machine
	BeatCount int
	Services  []service
	Sources   []footSource
	Needs     []needItem // why the hub needs you, one line each; the bar counts them
}

// needItem is one reason why the hub needs you. Href is where the reason can
// be looked at; it is empty when there is no page for it.
type needItem struct {
	Text string
	Href string
}

type cell struct {
	Icon, Key, Value   string
	Detail             []detailPart
	Need, Muted, Stale bool
}

// detailPart is one piece of a cell's detail line. A stale piece wears the
// stale class on its own; a cell that is stale as a whole marks its line.
type detailPart struct {
	Text  string
	Stale bool
}

type machine struct {
	Name, Class                   string
	Spark                         template.HTML
	CPU, Mem, Disk, Seen          string
	CPUClass, MemClass, DiskClass string
	SeenClass                     string
}

type service struct {
	Name, Class, Uptime, MS, MSClass string
	Stale                            string // " stale" on every value when Kuma is stale
	Beats                            []string
}

type footSource struct {
	Name, Age string
	OK        bool
}

func (s *Server) serveHome(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	snap := s.st.Current()
	v := s.buildHome(snap, now)
	s.render(w, "home.html", page{Tab: "Home", Needs: len(v.Needs), Clock: s.clock(now), Seq: snap.Seq, Main: v})
}

// buildHome turns the snapshot into the Home screen; it reads nothing else.
func (s *Server) buildHome(snap *state.Snapshot, now time.Time) homeView {
	v := homeView{
		Since:     now.Add(-24 * time.Hour).In(s.loc).Format("15:04"),
		BeatCount: beatSlots,
	}
	beszel, stats := snap.Sources["beszel"], snap.Sources["beszel-stats"]
	if !stats.OK {
		v.StatsAge = staleText(now, stats)
	}

	for _, sys := range sortedSystems(snap) {
		m := machine{Name: sys.Name, CPU: "·", Mem: "·", Disk: "·"}
		points := snap.CPU24[sys.ID]
		word := "" // what a row without data says instead of its uptime
		switch {
		case sys.Status == "up":
			m.Spark = chart.Sparkline(points, sparkW, sparkH)
			m.CPU, m.Mem, m.Disk = pct(sys.Info.CPU), pct(sys.Info.MemPct), pct(sys.Info.DiskPct)
			m.Seen = uptime(sys.Info.Uptime)
			if sys.Info.DiskPct >= diskWarn {
				m.DiskClass = " w"
				v.Needs = append(v.Needs, needItem{Text: sys.Name + " disk " + strconv.FormatFloat(sys.Info.DiskPct, 'f', 0, 64) + " %"})
			}
		case sys.Status == "down" && s.away[sys.Name]:
			word = "away"
			m.Class, m.Spark, m.Seen = "away", chart.Sparkline(nil, sparkW, sparkH), word
			if n := len(points); n > 0 {
				m.Seen += " " + age(now, points[n-1].T)
			}
		case sys.Status == "down":
			word = "down"
			m.Class, m.Spark, m.Seen = "down", chart.Sparkline(nil, sparkW, sparkH), word
			if n := len(points); n > 0 {
				m.Seen += " " + age(now, points[n-1].T)
			}
			v.Needs = append(v.Needs, needItem{Text: sys.Name + " down " + downAge(now, points)})
		default: // paused or pending: neither data nor a failure
			word = sys.Status
			m.Class, m.Spark, m.Seen = "away", chart.Sparkline(nil, sparkW, sparkH), word
		}
		// A stale Beszel turns every value it feeds Overlay0 and puts its age
		// in the last column. A disk that needs you stays Peach, as it is
		// counted; a row without data keeps its word; a down row is not Red.
		if !beszel.OK {
			m.CPUClass, m.MemClass, m.SeenClass = " stale", " stale", " stale"
			if m.DiskClass == "" {
				m.DiskClass = " stale"
			}
			m.Seen = strings.TrimSpace(word + " " + age(now, beszel.At))
			if m.Class == "down" {
				m.Class = "down stale"
			}
		}
		v.Machines = append(v.Machines, m)
	}

	kuma := snap.Sources["kuma"]
	backups, nb := s.backupsCell(snap, now, kuma)
	alerts, na := s.alertsCell(snap, now)
	v.Needs = append(v.Needs, nb...)
	v.Needs = append(v.Needs, na...)
	v.Cells = []cell{
		backups,
		{Icon: iconUpdates, Key: "updates", Value: "·", Muted: true},
		alerts,
		{Icon: iconAgents, Key: "agents", Value: "·", Muted: true},
	}

	byName := make(map[string]*state.MonitorState, len(snap.Monitors))
	for i := range snap.Monitors {
		if _, ok := byName[snap.Monitors[i].Name]; !ok {
			byName[snap.Monitors[i].Name] = &snap.Monitors[i]
		}
	}
	for _, name := range s.cfg.CoreServices {
		v.Services = append(v.Services, serviceRow(name, byName[name], kuma, now))
	}

	for _, name := range []string{"beszel", "beszel-stats", "beszel-alerts", "kuma"} {
		src := snap.Sources[name]
		v.Sources = append(v.Sources, footSource{Name: name, Age: age(now, src.At), OK: src.OK})
	}

	// The hosts the tools do not cover need you too. Without an inventory
	// every system would be an orphan, so nothing is compared; before Beszel
	// and Kuma have answered once, every host would read missing.
	if len(s.inv.Hosts) > 0 && !snap.Sources["beszel"].At.IsZero() && !snap.Sources["kuma"].At.IsZero() {
		v.Needs = append(v.Needs, s.coverageNeeds(snap, now)...)
	}

	// A Beszel token near its expiry needs you; its error names the date, and
	// the status screen shows the rest. A token not checked yet needs nobody.
	if tok := snap.Sources["beszel-token"]; !tok.OK && tok.Err != "" && tok.Err != state.NotPolled {
		v.Needs = append(v.Needs, needItem{Text: "beszel token " + tok.Err, Href: "/status"})
	}
	return v
}

// sortedSystems returns the systems by name.
func sortedSystems(snap *state.Snapshot) []beszel.System {
	out := slices.Clone(snap.Systems)
	slices.SortStableFunc(out, func(a, b beszel.System) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// coverageNeeds names the hosts the tools do not cover, and the things the
// tools watch that no host names. It walks the coverage rows the way
// coverage.NeedsYou counts them, so the list and the count always agree.
func (s *Server) coverageNeeds(snap *state.Snapshot, now time.Time) []needItem {
	rows := coverage.Build(s.inv, snap.Systems, snap.Monitors, now)
	var out []needItem
	for _, r := range rows {
		if r.OutOfScope {
			continue
		}
		if !r.InInventory {
			// An orphan: a thing a tool watches that no host names.
			tool := "Kuma"
			if r.Beszel.Name != "" {
				tool = "Beszel"
			}
			out = append(out, needItem{Text: r.Key + " in " + tool + " matches no host", Href: "/coverage"})
			continue
		}
		if r.Beszel.Missing {
			out = append(out, needItem{Text: r.Key + " has no Beszel " + cmp.Or(r.Beszel.Name, "system"), Href: "/coverage"})
			continue
		}
		for _, c := range r.Kuma {
			if c.Missing {
				out = append(out, needItem{Text: r.Key + " has no Kuma " + cmp.Or(c.Name, "monitor"), Href: "/coverage"})
				break
			}
		}
	}
	return out
}

// backupsCell counts the Backups group's monitors whose last beat is up. A
// beat of more than a day reads as an age, in Overlay0: the time of day alone
// would not tell that the backup has not run for weeks.
func (s *Server) backupsCell(snap *state.Snapshot, now time.Time, kuma state.Source) (cell, []needItem) {
	c := cell{Icon: iconBackups, Key: "backups"}
	var ok, total int
	var detail []detailPart
	var needs []needItem
	for _, m := range snap.Monitors {
		if m.Group != backupGroup {
			continue
		}
		total++
		if m.Status == 1 {
			ok++
		}
		if !m.Last.IsZero() && now.Sub(m.Last) > day {
			detail = append(detail, detailPart{Text: m.Name + " " + age(now, m.Last), Stale: true})
		} else {
			detail = append(detail, detailPart{Text: m.Name + " " + clockOf(m.Last, s.loc)})
		}
		if m.Status != 1 {
			needs = append(needs, needItem{Text: m.Name + " backup " + backupStatus(now, m)})
		}
	}
	if total == 0 {
		c.Value, c.Muted = "·", true
	} else {
		c.Value = strconv.Itoa(ok) + " / " + strconv.Itoa(total) + " ok"
		c.Detail = detail
		c.Need = ok < total
	}
	if !kuma.OK {
		c.Detail = []detailPart{{Text: "kuma " + staleText(now, kuma)}}
		c.Stale = true
	}
	return c, needs
}

// backupStatus is the word of a backup monitor that is not up: its status, or
// how long ago its last beat was.
func backupStatus(now time.Time, m state.MonitorState) string {
	switch m.Status {
	case 0:
		return "down"
	case 2:
		return "pending"
	case 3:
		return "maintenance"
	}
	return age(now, m.Last)
}

// alertsCell sums up the alerts of the last 24 h, leaving out those of a
// machine that is away when down: its Beszel status rows and the Kuma beats
// of a monitor named like it.
func (s *Server) alertsCell(snap *state.Snapshot, now time.Time) (cell, []needItem) {
	c := cell{Icon: iconAlerts, Key: "alerts"}
	var shown []state.AlertItem
	var needs []needItem
	open := 0
	for _, a := range snap.Alerts {
		if a.At.Before(now.Add(-day)) || s.away[a.Subject] && (a.Source == "kuma" || strings.HasPrefix(a.Text, "Status")) {
			continue
		}
		shown = append(shown, a)
		if !a.Resolved {
			open++
			needs = append(needs, needItem{Text: a.Subject + " " + a.Text + " " + clockOf(a.At, s.loc)})
		}
	}
	switch {
	case len(shown) == 0:
		c.Value = "none"
	case open == 0:
		c.Value = strconv.Itoa(len(shown)) + ", recovered"
	default:
		c.Value = strconv.Itoa(len(shown)) + ", " + strconv.Itoa(open) + " open"
		c.Need = true
	}
	if len(shown) > 0 {
		a := shown[0] // newest first
		c.Detail = []detailPart{{Text: a.Subject + " " + a.Text + " " + clockOf(a.At, s.loc)}}
	}
	for _, name := range []string{"kuma", "beszel-alerts"} {
		if src := snap.Sources[name]; !src.OK {
			c.Detail = []detailPart{{Text: name + " " + staleText(now, src)}}
			c.Stale = true
			break
		}
	}
	return c, needs
}

// serviceRow is one core service: its last status, beats, uptime and response.
func serviceRow(name string, m *state.MonitorState, kuma state.Source, now time.Time) service {
	sv := service{Name: name, Uptime: "·", MS: "·", Beats: make([]string, beatSlots)}
	for i := range sv.Beats {
		sv.Beats[i] = "n"
	}
	if m == nil {
		sv.Class = " missing"
	} else {
		switch m.Status {
		case 0:
			sv.Class = " r"
		case 2:
			sv.Class = " w"
		case 3:
			sv.Class = " m"
		}
		recent := m.Recent[max(len(m.Recent)-beatSlots, 0):]
		pad := beatSlots - len(recent)
		for i, b := range recent {
			sv.Beats[pad+i] = beatClass(b.Status)
		}
		sv.Uptime = pct(100*m.Uptime24) + "%" // state keeps Kuma's 0..1 ratio
		switch {
		case m.Type == "push":
			sv.MS = "push"
		case m.ResponseMS < 0:
			sv.MS = "·" // unknown
		default:
			sv.MS = strconv.FormatFloat(m.ResponseMS, 'f', 0, 64) + " ms"
		}
	}
	if !kuma.OK {
		sv.MS, sv.MSClass, sv.Stale = age(now, kuma.At), " stale", " stale"
	}
	return sv
}

func beatClass(status int) string {
	switch status {
	case 1:
		return ""
	case 0:
		return "r"
	case 2:
		return "w"
	default:
		return "n"
	}
}

// pct is a percentage with one decimal; the unit sits in the column head.
func pct(v float64) string {
	return strconv.FormatFloat(v, 'f', 1, 64)
}

// uptime is a Beszel uptime in seconds, in its largest unit.
func uptime(sec int64) string {
	switch {
	case sec >= 86400:
		return strconv.FormatInt(sec/86400, 10) + " d"
	case sec >= 3600:
		return strconv.FormatInt(sec/3600, 10) + " h"
	default:
		return strconv.FormatInt(sec/60, 10) + " min"
	}
}

// age is how long ago t was, in its largest unit; a zero t is "never".
func age(now, t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := max(now.Sub(t), 0)
	switch {
	case d < time.Minute:
		return strconv.Itoa(int(d/time.Second)) + " s"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + " min"
	case d < 48*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + " h"
	default:
		return strconv.Itoa(int(d/(24*time.Hour))) + " d"
	}
}

// downAge is how long ago a down machine's last record was.
func downAge(now time.Time, points []state.Point) string {
	if len(points) == 0 {
		return "never"
	}
	return age(now, points[len(points)-1].T)
}

// staleText is a stale source's age: "12 min old", or "never".
func staleText(now time.Time, src state.Source) string {
	if src.At.IsZero() {
		return "never"
	}
	return age(now, src.At) + " old"
}

func clockOf(t time.Time, loc *time.Location) string {
	if t.IsZero() {
		return "·"
	}
	return t.In(loc).Format("15:04")
}
