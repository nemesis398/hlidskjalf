package web

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nemesis398/hlidskjalf/internal/beszel"
	"github.com/nemesis398/hlidskjalf/internal/config"
	"github.com/nemesis398/hlidskjalf/internal/coverage"
	"github.com/nemesis398/hlidskjalf/internal/inventory"
	"github.com/nemesis398/hlidskjalf/internal/state"
)

// testInventory is the invented inventory of the coverage screen: alpha is
// covered by both tools, beta names a monitor no tool runs, and gamma sits
// out of scope.
func testInventory() inventory.Inventory {
	return inventory.Inventory{Hosts: []inventory.Host{
		{Key: "alpha", Group: "proxmox_hosts", BeszelName: "alpha", KumaNames: []string{"alpha-restic"}},
		{Key: "beta", Group: "proxmox_hosts", BeszelName: "beta", KumaNames: []string{"beta-nope"}},
		{Key: "gamma", Group: "out_of_scope", OutOfScope: true},
	}}
}

// testCoverageServer serves snap with the inventory of the coverage screen.
func testCoverageServer(t testing.TB, cfg config.Config, snap *state.Snapshot, inv inventory.Inventory) http.Handler {
	t.Helper()
	t.Setenv(testSecretEnv, testSecret)
	return newServer(cfg, state.Fake(snap), func() time.Time { return snap.At }, WithInventory(inv))
}

// coveragePage returns the coverage screen for snap.
func coveragePage(t testing.TB, snap *state.Snapshot, inv inventory.Inventory) string {
	t.Helper()
	h := testCoverageServer(t, testConfig(snap), snap, inv)
	rec := get(t, h, "/coverage", "alice", testSecret)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /coverage = %d: %s", rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func TestCoveragePage(t *testing.T) {
	snap := fixture(t, "normal")
	inv := testInventory()
	html := coveragePage(t, snap, inv)

	// The screen lists every host of the inventory.
	for _, key := range []string{"alpha", "beta", "gamma"} {
		if !strings.Contains(html, ">"+key+"<") {
			t.Errorf("the coverage screen lacks the host %s", key)
		}
	}

	// A Kuma cell no monitor answers reads missing, in Peach.
	tr := row(t, html, "beta")
	if !strings.Contains(tr, `class="missing">missing<`) {
		t.Errorf("the missing kuma cell does not read missing: %s", tr)
	}
	css := readStatic(t, "style.css")
	if !regexp.MustCompile(`\.missing \{[^}]*var\(--peach\)`).MatchString(css) {
		t.Errorf("missing is not Peach in style.css")
	}

	// A system no host names is an orphan, in Peach.
	snap.Systems = append(snap.Systems, beszel.System{ID: "sys0004", Name: "omega", Status: "up"})
	html = coveragePage(t, snap, inv)
	tr = row(t, html, "omega")
	if !strings.HasPrefix(tr, `<tr class="orphan">`) {
		t.Errorf("the orphan row lacks its class: %s", tr)
	}
	if !regexp.MustCompile(`tr\.orphan td \{[^}]*var\(--peach\)`).MatchString(css) {
		t.Errorf("an orphan row is not Peach in style.css")
	}

	// The Home count grows by the rows that need you.
	rows := coverage.Build(inv, snap.Systems, snap.Monitors, snap.At)
	want := coverage.NeedsYou(rows)
	if want == 0 {
		t.Fatalf("the fixture needs nobody")
	}
	base := needsOnHome(t, snap, inventory.Inventory{})
	if got := needsOnHome(t, snap, inv); got != base+want {
		t.Errorf("the needs-you count is %d, want %d plus %d coverage rows", got, base, want)
	}
}

// needsOnHome is the "needs you" count Home shows for snap and inv.
func needsOnHome(t testing.TB, snap *state.Snapshot, inv inventory.Inventory) int {
	t.Helper()
	h := testCoverageServer(t, testConfig(snap), snap, inv)
	rec := get(t, h, "/", "alice", testSecret)
	m := regexp.MustCompile(`(\d+) needs you</a>`).FindStringSubmatch(rec.Body.String())
	if m == nil {
		t.Fatalf("Home shows no needs-you count")
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

func TestCoverageNeedsTheUser(t *testing.T) {
	snap := fixture(t, "normal")
	h := testCoverageServer(t, testConfig(snap), snap, testInventory())
	cases := []struct {
		user, secret string
		want         int
	}{
		{"", "", http.StatusForbidden},
		{"", testSecret, http.StatusForbidden},
		{"mallory", testSecret, http.StatusForbidden},
		{"alice", "", http.StatusForbidden},
		{"alice", "wrong", http.StatusForbidden},
		{"alice", testSecret, http.StatusOK},
	}
	for _, c := range cases {
		if got := get(t, h, "/coverage", c.user, c.secret).Code; got != c.want {
			t.Errorf("user=%q secret=%q: %d, want %d", c.user, c.secret, got, c.want)
		}
	}
}

func TestMachinesTabLinksToCoverage(t *testing.T) {
	snap := fixture(t, "normal")
	html := home(t, testConfig(snap), snap)
	if !strings.Contains(html, `<a class="tab" href="/coverage">Machines</a>`) {
		t.Errorf("the Machines tab does not link to /coverage")
	}
}

// With no inventory nothing is compared: the count is the one Home had
// before, and the coverage page says so.
func TestEmptyInventoryAddsNothing(t *testing.T) {
	snap := fixture(t, "normal")
	snap.Systems[0].Info.DiskPct = 85.0
	withNone := coveragePage(t, snap, inventory.Inventory{})
	if !strings.Contains(withNone, "no inventory is loaded") {
		t.Errorf("the coverage page does not say that no inventory is loaded")
	}
	if strings.Contains(withNone, `class="orphan"`) {
		t.Errorf("an empty inventory made orphans")
	}
	// The same snapshot without any inventory option is the count Home had
	// before the coverage screen existed.
	plain := regexp.MustCompile(`(\d+) needs you</a>`).FindStringSubmatch(home(t, testConfig(snap), snap))
	if plain == nil {
		t.Fatalf("Home shows no needs-you count")
	}
	for _, inv := range []inventory.Inventory{{}, {Hosts: []inventory.Host{}}} {
		if got := strconv.Itoa(needsOnHome(t, snap, inv)); got != plain[1] {
			t.Errorf("an empty inventory changed the needs-you count: %s, want %s", got, plain[1])
		}
	}
}

// Before Beszel or Kuma has answered once, their empty lists say nothing about
// coverage: no host counts as missing.
func TestNeverPolledSourceSkipsCoverage(t *testing.T) {
	for _, name := range []string{"beszel", "kuma"} {
		t.Run(name, func(t *testing.T) {
			snap := fixture(t, "normal")
			snap.Sources[name] = state.Source{Err: "not polled yet"}
			base := needsOnHome(t, snap, inventory.Inventory{})
			if got := needsOnHome(t, snap, testInventory()); got != base {
				t.Errorf("needs-you count = %d, want %d without the coverage rows", got, base)
			}
		})
	}
}
