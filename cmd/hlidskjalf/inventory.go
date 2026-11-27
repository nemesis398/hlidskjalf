package main

import (
	"fmt"

	"github.com/nemesis398/hlidskjalf/internal/inventory"
)

// runInventory implements "inventory render DIR": it reads the inventory in
// DIR and writes it as JSON.
func runInventory(args []string) int {
	if len(args) != 2 || args[0] != "render" {
		fmt.Fprintln(stderr, "usage: hlidskjalf inventory render DIR")
		return 64
	}
	inv, err := inventory.Load(args[1])
	if err != nil {
		fmt.Fprintln(stderr, "hlidskjalf inventory:", err)
		return 1
	}
	b, err := inventory.Render(inv)
	if err != nil {
		fmt.Fprintln(stderr, "hlidskjalf inventory:", err)
		return 1
	}
	stdout.Write(b)
	return 0
}
