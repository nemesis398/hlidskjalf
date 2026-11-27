// Package inventory reads the hub's Ansible-style inventory: the hosts it
// lists, the group each host sits in and the names Beszel and Uptime Kuma
// know the host by.
package inventory

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// outOfScope is the group whose hosts the hub watches, but does not report on.
const outOfScope = "out_of_scope"

// Inventory is the list of hosts an inventory file names.
type Inventory struct {
	Hosts []Host `json:"hosts"`
}

// Host is one host of the inventory.
type Host struct {
	Key        string   `json:"key"`                    // the host's name in hosts.yml, e.g. "ct301-gamma"
	Group      string   `json:"group"`                  // its group under all.children, e.g. "lxc_guests"
	VMID       int      `json:"vmid,omitempty"`         // proxmox_vmid from hosts.yml, 0 if none
	Node       string   `json:"node,omitempty"`         // proxmox_node from host_vars, "" if none
	BeszelName string   `json:"beszel_name,omitempty"`  // external_monitors.beszel_name
	KumaNames  []string `json:"kuma_names,omitempty"`   // external_monitors.kuma_names
	OutOfScope bool     `json:"out_of_scope,omitempty"` // Group == "out_of_scope"
}

// hostsFile is the file inside an inventory directory that lists the groups.
const hostsFile = "hosts.yml"

// varsDir is the directory inside an inventory directory that holds a file
// per host.
const varsDir = "host_vars"

// Load reads the inventory in dir: dir/hosts.yml and, for every host,
// dir/host_vars/<key>.yml. A host without a host_vars file is read from
// hosts.yml alone.
func Load(dir string) (Inventory, error) {
	path := filepath.Join(dir, hostsFile)
	b, err := os.ReadFile(path)
	if err != nil {
		return Inventory{}, fmt.Errorf("inventory: read %s: %w", path, err)
	}
	var doc struct {
		All struct {
			Children map[string]struct {
				Vars  map[string]any `yaml:"vars"`
				Hosts map[string]any `yaml:"hosts"`
			} `yaml:"children"`
		} `yaml:"all"`
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return Inventory{}, fmt.Errorf("inventory: parse %s: %w", path, err)
	}

	inv := Inventory{}
	groups := make(map[string]string, len(doc.All.Children)) // host key to its group
	for group, child := range doc.All.Children {
		for key, raw := range child.Hosts {
			if first, ok := groups[key]; ok {
				return Inventory{}, fmt.Errorf("inventory: %s: host %q is in the groups %q and %q", path, key, first, group)
			}
			groups[key] = group
			h := Host{Key: key, Group: group, OutOfScope: group == outOfScope}
			h.VMID = vmid(raw)
			if err := readVars(dir, key, &h); err != nil {
				return Inventory{}, err
			}
			inv.Hosts = append(inv.Hosts, h)
		}
	}
	sortHosts(inv.Hosts)
	return inv, nil
}

// readVars fills the host's node and monitor names from its host_vars file.
// A host without one keeps what hosts.yml gave it.
func readVars(dir, key string, h *Host) error {
	path := filepath.Join(dir, varsDir, key+".yml")
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("inventory: read %s: %w", path, err)
	}
	var vars map[string]any
	if err := yaml.Unmarshal(b, &vars); err != nil {
		return fmt.Errorf("inventory: parse %s: %w", path, err)
	}
	h.Node, _ = vars["proxmox_node"].(string)
	monitors, ok := vars["external_monitors"].(map[string]any)
	if !ok {
		return nil
	}
	h.BeszelName, _ = monitors["beszel_name"].(string)
	if names, ok := monitors["kuma_names"].([]any); ok {
		for _, n := range names {
			if name, ok := n.(string); ok {
				h.KumaNames = append(h.KumaNames, name)
			}
		}
	}
	return nil
}

// vmid is the host's proxmox_vmid, or 0 when it has none.
func vmid(raw any) int {
	m, ok := raw.(map[string]any)
	if !ok {
		return 0
	}
	switch v := m["proxmox_vmid"].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	}
	return 0
}

// Render writes the inventory as indented JSON, the hosts sorted by key.
func Render(inv Inventory) ([]byte, error) {
	out := Inventory{Hosts: slices.Clone(inv.Hosts)}
	sortHosts(out.Hosts)
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("inventory: render: %w", err)
	}
	return append(b, '\n'), nil
}

// ReadRendered reads what Render wrote.
func ReadRendered(path string) (Inventory, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Inventory{}, fmt.Errorf("inventory: read %s: %w", path, err)
	}
	var inv Inventory
	if err := json.Unmarshal(b, &inv); err != nil {
		return Inventory{}, fmt.Errorf("inventory: parse %s: %w", path, err)
	}
	sortHosts(inv.Hosts)
	return inv, nil
}

// sortHosts puts the hosts in the order of their keys.
func sortHosts(hosts []Host) {
	slices.SortStableFunc(hosts, func(a, b Host) int { return strings.Compare(a.Key, b.Key) })
}
