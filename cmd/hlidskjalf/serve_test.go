package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// serveConfig writes a valid configuration whose secrets come from the
// HLIDSKJALF_TEST_* variables and returns its path.
func serveConfig(t *testing.T) string {
	t.Helper()
	const doc = `listen: 127.0.0.1:0
public_url: https://hub.example.org
allowed_users: [alice]
beszel: {url: "http://127.0.0.1:1", token_env: HLIDSKJALF_TEST_BESZEL}
kuma: {url: "http://127.0.0.1:1", api_key_env: HLIDSKJALF_TEST_KUMA}
edge_secret_env: HLIDSKJALF_TEST_EDGE
data_dir: /tmp
`
	path := filepath.Join(t.TempDir(), "hub.yaml")
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestServeRefusesMissingSecrets(t *testing.T) {
	cases := []struct{ empty, want string }{
		{"HLIDSKJALF_TEST_BESZEL", "HLIDSKJALF_TEST_BESZEL"},
		{"HLIDSKJALF_TEST_KUMA", "HLIDSKJALF_TEST_KUMA"},
		{"HLIDSKJALF_TEST_EDGE", "HLIDSKJALF_TEST_EDGE"},
	}
	for _, c := range cases {
		t.Run(c.empty, func(t *testing.T) {
			for _, env := range []string{"HLIDSKJALF_TEST_BESZEL", "HLIDSKJALF_TEST_KUMA", "HLIDSKJALF_TEST_EDGE"} {
				t.Setenv(env, "set")
			}
			t.Setenv(c.empty, "")
			_, errb := capture(t)
			if code := runServe([]string{"--config", serveConfig(t)}); code != 78 {
				t.Fatalf("exit %d, want 78; stderr %q", code, errb)
			}
			if !strings.Contains(errb.String(), c.want) {
				t.Errorf("stderr %q does not name %s", errb, c.want)
			}
		})
	}
}
