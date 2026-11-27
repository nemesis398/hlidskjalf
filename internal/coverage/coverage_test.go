package coverage

import (
	"testing"
	"time"

	"github.com/nemesis398/hlidskjalf/internal/beszel"
	"github.com/nemesis398/hlidskjalf/internal/inventory"
	"github.com/nemesis398/hlidskjalf/internal/state"
)

// testNow is the moment the tests look from.
var testNow = time.Date(2026, 11, 14, 6, 42, 0, 0, time.UTC)

// rowByKey returns the row with the given key.
func rowByKey(t *testing.T, rows []Row, key string) Row {
	t.Helper()
	for _, r := range rows {
		if r.Key == key {
			return r
		}
	}
	t.Fatalf("no row for %q in %+v", key, rows)
	return Row{}
}

func TestCoverageMarksMissingKuma(t *testing.T) {
	inv := inventory.Inventory{Hosts: []inventory.Host{
		{Key: "alpha", Group: "proxmox_hosts", BeszelName: "alpha", KumaNames: []string{"alpha-web"}},
	}}
	systems := []beszel.System{{ID: "s1", Name: "alpha", Status: "up"}}
	monitors := []state.MonitorState{{ID: 1, Name: "alpha-web", Status: 1, Last: testNow.Add(-time.Minute)}}

	rows := Build(inv, systems, monitors, testNow)
	r := rowByKey(t, rows, "alpha")
	if len(r.Kuma) != 1 {
		t.Fatalf("kuma cells = %d, want 1: %+v", len(r.Kuma), r.Kuma)
	}
	if r.Kuma[0].Missing {
		t.Errorf("the kuma cell is missing: %+v", r.Kuma[0])
	}
	if r.Kuma[0].Name != "alpha-web" || r.Kuma[0].Status != "up" {
		t.Errorf("the kuma cell is wrong: %+v", r.Kuma[0])
	}
	if r.Beszel.Missing || r.Beszel.Name != "alpha" {
		t.Errorf("the beszel cell is wrong: %+v", r.Beszel)
	}
	if n := NeedsYou(rows); n != 0 {
		t.Errorf("needs you = %d, want 0", n)
	}

	// A host that names a monitor no tool runs has a missing cell.
	inv.Hosts[0].KumaNames = []string{"alpha-web", "alpha-gone"}
	rows = Build(inv, systems, monitors, testNow)
	r = rowByKey(t, rows, "alpha")
	if len(r.Kuma) != 2 {
		t.Fatalf("kuma cells = %d, want 2: %+v", len(r.Kuma), r.Kuma)
	}
	if !r.Kuma[1].Missing {
		t.Errorf("the second kuma cell is not missing: %+v", r.Kuma[1])
	}
	if n := NeedsYou(rows); n != 1 {
		t.Errorf("needs you = %d, want 1", n)
	}
}

func TestCoverageListsOrphanMonitor(t *testing.T) {
	inv := inventory.Inventory{Hosts: []inventory.Host{
		{Key: "alpha", Group: "proxmox_hosts", BeszelName: "alpha", KumaNames: []string{"alpha-web"}},
	}}
	systems := []beszel.System{{ID: "s1", Name: "alpha", Status: "up"}}
	monitors := []state.MonitorState{
		{ID: 1, Name: "alpha-web", Status: 1, Last: testNow.Add(-time.Minute)},
		{ID: 2, Name: "stray", Status: 0, Last: testNow.Add(-2 * time.Minute)},
	}
	rows := Build(inv, systems, monitors, testNow)
	r := rowByKey(t, rows, "stray")
	if r.InInventory {
		t.Errorf("the orphan row is in the inventory: %+v", r)
	}
	if len(r.Marks) != 1 || r.Marks[0] != "orphan" {
		t.Errorf("marks = %v, want [orphan]", r.Marks)
	}
	if len(r.Kuma) != 1 || r.Kuma[0].Name != "stray" || r.Kuma[0].Status != "down" {
		t.Errorf("the orphan kuma cell is wrong: %+v", r.Kuma)
	}
	if r.Beszel.Missing {
		t.Errorf("the orphan's beszel cell is missing: %+v", r.Beszel)
	}
	if n := NeedsYou(rows); n != 1 {
		t.Errorf("needs you = %d, want 1", n)
	}
}

func TestCoverageMapsDifferentNames(t *testing.T) {
	inv := inventory.Inventory{Hosts: []inventory.Host{
		{Key: "ct301-gamma", Group: "lxc_guests", BeszelName: "gm", KumaNames: []string{"gm (301)"}},
	}}
	systems := []beszel.System{{ID: "s1", Name: "gm", Status: "up"}}
	monitors := []state.MonitorState{{ID: 1, Name: "gm (301)", Status: 1, Last: testNow.Add(-time.Minute)}}

	rows := Build(inv, systems, monitors, testNow)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1: %+v", len(rows), rows)
	}
	r := rows[0]
	if r.Key != "ct301-gamma" {
		t.Errorf("key = %q, want ct301-gamma", r.Key)
	}
	if r.Beszel.Missing || r.Beszel.Name != "gm" || r.Beszel.Status != "up" {
		t.Errorf("the beszel cell is wrong: %+v", r.Beszel)
	}
	if len(r.Kuma) != 1 || r.Kuma[0].Missing || r.Kuma[0].Name != "gm (301)" {
		t.Errorf("the kuma cell is wrong: %+v", r.Kuma)
	}
	if n := NeedsYou(rows); n != 0 {
		t.Errorf("needs you = %d, want 0", n)
	}
}

func TestOutOfScopeNeverCounts(t *testing.T) {
	inv := inventory.Inventory{Hosts: []inventory.Host{
		{Key: "alpha", Group: "proxmox_hosts", BeszelName: "alpha", KumaNames: []string{"alpha-web"}},
		{Key: "epsilon", Group: "out_of_scope", OutOfScope: true},
	}}
	systems := []beszel.System{{ID: "s1", Name: "alpha", Status: "up"}}
	monitors := []state.MonitorState{{ID: 1, Name: "alpha-web", Status: 1, Last: testNow.Add(-time.Minute)}}
	rows := Build(inv, systems, monitors, testNow)
	r := rowByKey(t, rows, "epsilon")
	if !r.OutOfScope {
		t.Errorf("the row is not out of scope: %+v", r)
	}
	if !r.Beszel.Missing {
		t.Errorf("the out-of-scope host has no missing cell: %+v", r.Beszel)
	}
	if n := NeedsYou(rows); n != 0 {
		t.Errorf("needs you = %d, want 0", n)
	}
}
