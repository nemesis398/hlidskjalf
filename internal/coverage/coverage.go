// Package coverage puts the three lists the hub knows side by side: the
// hosts of the Ansible-style inventory, the systems Beszel reports and the
// monitors Uptime Kuma runs. A host that a tool does not watch is missing;
// a thing a tool watches that no host names is an orphan.
package coverage

import (
	"math"
	"slices"
	"strings"
	"time"

	"github.com/nemesis398/hlidskjalf/internal/beszel"
	"github.com/nemesis398/hlidskjalf/internal/inventory"
	"github.com/nemesis398/hlidskjalf/internal/state"
)

// Cell is one tool's view of one host.
type Cell struct {
	Name    string        // the name the tool knows the host by
	Status  string        // Beszel: the system's status; Kuma: "up", "down", "pending", "maintenance"
	Age     time.Duration // Kuma: now minus the monitor's last beat; Beszel: 0
	Missing bool          // the host names it, but the tool has no such system or monitor
}

// Row is one host of the coverage table.
type Row struct {
	Key         string
	InInventory bool
	OutOfScope  bool
	Beszel      Cell
	Kuma        []Cell // one per name in the host's kuma names; one missing cell when it has none
	Marks       []string
}

// Build joins the inventory, the Beszel systems and the Kuma monitors into
// one row per host, then one row per orphan.
func Build(inv inventory.Inventory, systems []beszel.System, monitors []state.MonitorState, now time.Time) []Row {
	beszelByName := make(map[string]beszel.System, len(systems))
	for _, sys := range systems {
		beszelByName[sys.Name] = sys
	}
	kumaByName := make(map[string]state.MonitorState, len(monitors))
	for _, m := range monitors {
		kumaByName[m.Name] = m
	}

	claimedBeszel := make(map[string]bool) // the systems a host names
	claimedKuma := make(map[string]bool)   // the monitors a host names
	rows := make([]Row, 0, len(inv.Hosts))
	for _, h := range inv.Hosts {
		row := Row{Key: h.Key, InInventory: true, OutOfScope: h.OutOfScope}
		row.Beszel = beszelCell(h.BeszelName, beszelByName)
		if h.BeszelName != "" {
			claimedBeszel[h.BeszelName] = true
		}
		if len(h.KumaNames) == 0 {
			row.Kuma = []Cell{{Missing: true}}
		} else {
			for _, name := range h.KumaNames {
				row.Kuma = append(row.Kuma, kumaCell(name, kumaByName, now))
				claimedKuma[name] = true
			}
		}
		if h.OutOfScope {
			row.Marks = append(row.Marks, "out of scope")
		}
		rows = append(rows, row)
	}
	slices.SortStableFunc(rows, func(a, b Row) int { return strings.Compare(a.Key, b.Key) })

	orphans := make([]Row, 0, len(systems)+len(monitors))
	for _, sys := range systems {
		if claimedBeszel[sys.Name] {
			continue
		}
		orphans = append(orphans, Row{
			Key:    sys.Name,
			Beszel: Cell{Name: sys.Name, Status: sys.Status},
			Marks:  []string{"orphan"},
		})
	}
	for _, m := range monitors {
		if claimedKuma[m.Name] {
			continue
		}
		orphans = append(orphans, Row{
			Key:   m.Name,
			Kuma:  []Cell{kumaCell(m.Name, kumaByName, now)},
			Marks: []string{"orphan"},
		})
	}
	slices.SortStableFunc(orphans, func(a, b Row) int { return strings.Compare(a.Key, b.Key) })
	return append(rows, orphans...)
}

// beszelCell is the cell of the Beszel system with the given name.
func beszelCell(name string, systems map[string]beszel.System) Cell {
	if name == "" {
		return Cell{Missing: true}
	}
	sys, ok := systems[name]
	if !ok {
		return Cell{Name: name, Missing: true}
	}
	return Cell{Name: sys.Name, Status: sys.Status}
}

// kumaCell is the cell of the Kuma monitor with the given name.
func kumaCell(name string, monitors map[string]state.MonitorState, now time.Time) Cell {
	m, ok := monitors[name]
	if !ok {
		return Cell{Name: name, Missing: true}
	}
	return Cell{Name: m.Name, Status: kumaStatus(m.Status), Age: beatAge(now, m.Last)}
}

// kumaStatus is the word of a monitor's status: 0 down, 1 up, 2 pending,
// 3 maintenance.
func kumaStatus(status int) string {
	switch status {
	case 0:
		return "down"
	case 1:
		return "up"
	case 2:
		return "pending"
	case 3:
		return "maintenance"
	default:
		return "unknown"
	}
}

// Never is the age of a monitor that never beat.
const Never = time.Duration(math.MaxInt64)

// beatAge is how long ago the monitor's last beat was.
func beatAge(now, last time.Time) time.Duration {
	if last.IsZero() {
		return Never
	}
	d := now.Sub(last)
	if d < 0 {
		return 0
	}
	return d
}

// NeedsYou counts the rows that need attention: a row that a tool does not
// cover, and every orphan. A host out of scope never counts.
func NeedsYou(rows []Row) int {
	n := 0
	for _, r := range rows {
		if r.OutOfScope {
			continue
		}
		if !r.InInventory {
			n++
			continue
		}
		if r.Beszel.Missing {
			n++
			continue
		}
		for _, c := range r.Kuma {
			if c.Missing {
				n++
				break
			}
		}
	}
	return n
}
