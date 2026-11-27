package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/nemesis398/hlidskjalf/internal/version"
)

func capture(t *testing.T) (out, errb *bytes.Buffer) {
	t.Helper()
	out, errb = &bytes.Buffer{}, &bytes.Buffer{}
	so, se := stdout, stderr
	stdout, stderr = out, errb
	t.Cleanup(func() { stdout, stderr = so, se })
	return out, errb
}

func TestUnknownSubcommandExits64(t *testing.T) {
	_, errb := capture(t)
	if got := run([]string{"nope"}); got != 64 {
		t.Fatalf("exit = %d, want 64", got)
	}
	for _, name := range []string{"serve", "helper", "wake", "archive", "inventory", "token", "bench", "version"} {
		if !strings.Contains(errb.String(), name) {
			t.Errorf("stderr does not list %q: %q", name, errb.String())
		}
	}
}

func TestVersionPrints(t *testing.T) {
	out, _ := capture(t)
	if got := run([]string{"version"}); got != 0 {
		t.Fatalf("exit = %d, want 0", got)
	}
	if strings.TrimSpace(out.String()) != version.Version {
		t.Fatalf("printed %q, want %q", out.String(), version.Version)
	}
}

func TestStubsExit70(t *testing.T) {
	for _, name := range []string{"serve", "helper", "wake", "archive", "inventory", "token", "bench"} {
		_, errb := capture(t)
		if got := run([]string{name}); got != 70 {
			t.Errorf("%s: exit = %d, want 70", name, got)
		}
		if want := "hlidskjalf " + name + ": not implemented yet"; !strings.Contains(errb.String(), want) {
			t.Errorf("%s: stderr %q lacks %q", name, errb.String(), want)
		}
	}
}
