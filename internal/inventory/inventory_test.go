package inventory

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// fixtureDir is the invented inventory the tests read.
const fixtureDir = "../../testdata/inventory"

// loadFixture reads the fixture inventory.
func loadFixture(t *testing.T) Inventory {
	t.Helper()
	inv, err := Load(fixtureDir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return inv
}

// hostByKey returns the host with the given key.
func hostByKey(t *testing.T, inv Inventory, key string) Host {
	t.Helper()
	for _, h := range inv.Hosts {
		if h.Key == key {
			return h
		}
	}
	t.Fatalf("no host %q in %+v", key, inv.Hosts)
	return Host{}
}

func TestLoadReadsGroupsAndVMIDs(t *testing.T) {
	inv := loadFixture(t)
	cases := []struct {
		key, group string
		vmid       int
	}{
		{"alpha", "proxmox_hosts", 110},
		{"beta", "proxmox_hosts", 120},
		{"ct301-gamma", "lxc_guests", 301},
		{"vm302-delta", "proxmox_vms", 302},
		{"epsilon", "out_of_scope", 0},
	}
	if len(inv.Hosts) != len(cases) {
		t.Fatalf("hosts = %d, want %d: %+v", len(inv.Hosts), len(cases), inv.Hosts)
	}
	for _, c := range cases {
		h := hostByKey(t, inv, c.key)
		if h.Group != c.group {
			t.Errorf("%s: group = %q, want %q", c.key, h.Group, c.group)
		}
		if h.VMID != c.vmid {
			t.Errorf("%s: vmid = %d, want %d", c.key, h.VMID, c.vmid)
		}
	}
	if !hostByKey(t, inv, "epsilon").OutOfScope {
		t.Errorf("epsilon is not out of scope")
	}
	for _, h := range inv.Hosts {
		if h.Key != "epsilon" && h.OutOfScope {
			t.Errorf("%s is out of scope", h.Key)
		}
	}
}

func TestNodeFromProxmoxNodeKey(t *testing.T) {
	inv := loadFixture(t)
	if got := hostByKey(t, inv, "ct301-gamma").Node; got != "beta" {
		t.Errorf("ct301-gamma: node = %q, want %q", got, "beta")
	}
	if got := hostByKey(t, inv, "vm302-delta").Node; got != "" {
		t.Errorf("vm302-delta: node = %q, want empty", got)
	}
}

func TestNamesFromExternalMonitors(t *testing.T) {
	inv := loadFixture(t)
	cases := []struct {
		key    string
		beszel string
		kuma   []string
	}{
		{"alpha", "alpha", []string{"alpha-restic"}},
		{"beta", "beta", []string{"beta-borg", "beta-web"}},
		{"ct301-gamma", "gm", []string{"gm (301)"}},
		{"vm302-delta", "", nil},
	}
	for _, c := range cases {
		h := hostByKey(t, inv, c.key)
		if h.BeszelName != c.beszel {
			t.Errorf("%s: beszel name = %q, want %q", c.key, h.BeszelName, c.beszel)
		}
		if !reflect.DeepEqual(h.KumaNames, c.kuma) {
			t.Errorf("%s: kuma names = %v, want %v", c.key, h.KumaNames, c.kuma)
		}
	}
}

func TestRenderIsStable(t *testing.T) {
	inv := loadFixture(t)
	a, err := Render(inv)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	b, err := Render(inv)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if string(a) != string(b) {
		t.Errorf("two renders differ:\n%s\n%s", a, b)
	}
	if len(a) == 0 || a[len(a)-1] != '\n' {
		t.Errorf("the render does not end in a newline")
	}
	if want := `"key": "alpha"`; !strings.Contains(string(a), want) {
		t.Errorf("the render lacks %q:\n%s", want, a)
	}
	path := filepath.Join(t.TempDir(), "inventory.json")
	if err := os.WriteFile(path, a, 0o600); err != nil {
		t.Fatal(err)
	}
	back, err := ReadRendered(path)
	if err != nil {
		t.Fatalf("ReadRendered: %v", err)
	}
	if !reflect.DeepEqual(back, inv) {
		t.Errorf("read back %+v, want %+v", back, inv)
	}
}

func TestHostInTwoGroupsIsError(t *testing.T) {
	dir := t.TempDir()
	doc := `all:
  children:
    one:
      hosts:
        alpha:
    two:
      hosts:
        alpha:
`
	if err := os.WriteFile(filepath.Join(dir, "hosts.yml"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(dir)
	if err == nil {
		t.Fatal("Load: no error for a host in two groups")
	}
	if !strings.Contains(err.Error(), "alpha") {
		t.Errorf("the error does not name the host: %v", err)
	}
}
