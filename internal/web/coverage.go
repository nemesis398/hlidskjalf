package web

import (
	"net/http"
	"strconv"
	"time"

	"github.com/nemesis398/hlidskjalf/internal/coverage"
	"github.com/nemesis398/hlidskjalf/internal/inventory"
)

// staleBeat is the age at which a Kuma beat is too old to trust.
const staleBeat = 10 * time.Minute

// coverageView is what coverage.html renders.
type coverageView struct {
	NoInventory bool // no inventory is loaded, so there is nothing to compare
	Rows        []coverageRow
}

// coverageRow is one row of the coverage table.
type coverageRow struct {
	Key    string
	Group  string
	Node   string
	Beszel coverageCell
	Kuma   []coverageCell
	Marks  []string
	Orphan bool
}

// coverageCell is one tool's view of one host.
type coverageCell struct {
	Name    string
	Status  string
	Age     string
	Missing bool
	Stale   bool
}

// serveCoverage answers the coverage screen: the inventory's hosts, the
// systems Beszel reports and the monitors Kuma runs, side by side. It reads
// the snapshot and the inventory, and nothing else.
func (s *Server) serveCoverage(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	snap := s.st.Current()
	if len(s.inv.Hosts) == 0 {
		s.render(w, "coverage.html", page{Tab: "Machines", Needs: len(s.buildHome(snap, now).Needs), Clock: s.clock(now), Seq: snap.Seq, Main: coverageView{NoInventory: true}})
		return
	}
	rows := coverage.Build(s.inv, snap.Systems, snap.Monitors, now)
	kumaStale := !snap.Sources["kuma"].OK

	// The row knows only the key; the group and the node come from the
	// inventory the row came from.
	groups := make(map[string]inventory.Host, len(s.inv.Hosts))
	for _, h := range s.inv.Hosts {
		groups[h.Key] = h
	}

	v := coverageView{Rows: make([]coverageRow, 0, len(rows))}
	for _, row := range rows {
		host := groups[row.Key]
		cr := coverageRow{
			Key:    row.Key,
			Group:  host.Group,
			Node:   host.Node,
			Orphan: !row.InInventory,
			Marks:  row.Marks,
		}
		cr.Beszel = coverageCell{
			Name:    row.Beszel.Name,
			Status:  row.Beszel.Status,
			Missing: row.Beszel.Missing,
		}
		for _, c := range row.Kuma {
			cr.Kuma = append(cr.Kuma, coverageCell{
				Name:    c.Name,
				Status:  c.Status,
				Age:     durationAge(c.Age),
				Missing: c.Missing,
				Stale:   !c.Missing && (kumaStale || c.Age > staleBeat),
			})
		}
		v.Rows = append(v.Rows, cr)
	}
	s.render(w, "coverage.html", page{Tab: "Machines", Needs: len(s.buildHome(snap, now).Needs), Clock: s.clock(now), Seq: snap.Seq, Main: v})
}

// durationAge is how long ago a beat was, in its largest unit. A beat that
// never came reads "never".
func durationAge(d time.Duration) string {
	switch {
	case d >= coverage.Never:
		return "never"
	case d <= 0:
		return "0 s"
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
