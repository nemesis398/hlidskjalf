// Command hlidskjalf is the homelab hub: one binary, several modes.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/nemesis398/hlidskjalf/internal/version"
)

var (
	stdout io.Writer = os.Stdout
	stderr io.Writer = os.Stderr
)

var commands = []struct {
	name string
	run  func(args []string) int
}{
	{"serve", runServe},
	{"helper", runHelper},
	{"wake", runWake},
	{"archive", runArchive},
	{"inventory", runInventory},
	{"token", runToken},
	{"bench", runBench},
	{"version", runVersion},
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) > 0 {
		for _, c := range commands {
			if c.name == args[0] {
				return c.run(args[1:])
			}
		}
	}
	fmt.Fprint(stderr, "usage: hlidskjalf <subcommand>\nsubcommands:")
	for _, c := range commands {
		fmt.Fprint(stderr, " ", c.name)
	}
	fmt.Fprintln(stderr)
	return 64
}

func runVersion(args []string) int {
	fmt.Fprintln(stdout, version.Version)
	return 0
}

func notImplemented(name string) int {
	fmt.Fprintf(stderr, "hlidskjalf %s: not implemented yet\n", name)
	return 70
}
