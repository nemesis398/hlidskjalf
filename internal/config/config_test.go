package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// hash is a made-up hash of 64 lowercase hex characters.
const hash = "3f0c9d1e7b5a4c2d8e6f0a1b3c5d7e9f1a2b4c6d8e0f2a4b6c8d0e2f4a6b8c0d"

// validConfig returns a complete configuration document as a map, so that a
// single key can be removed for the missing-key cases.
func validConfig() map[string]any {
	return map[string]any{
		"listen":          ":8080",
		"public_url":      "https://hub.example.org",
		"timezone":        "Europe/Berlin",
		"allowed_users":   []string{"alice"},
		"beszel":          map[string]any{"url": "https://beszel.example.org", "token_env": "HUB_BESZEL_TOKEN"},
		"kuma":            map[string]any{"url": "https://kuma.example.org", "api_key_env": "HUB_KUMA_API_KEY", "status_pages": []string{"main"}},
		"edge_secret_env": "HUB_EDGE_SECRET",
		"inventory":       "inventory.json",
		"core_services":   []string{"alpha"},
		"away_when_down":  []string{"alpha"},
		"data_dir":        "/var/lib/hlidskjalf",
		"tokens": []any{
			map[string]any{"client": "claude-code", "scope": "read", "sha256": hash},
		},
	}
}

// writeConfig writes cfg into a file in a temporary directory and returns the
// path of the file.
func writeConfig(t *testing.T, cfg map[string]any) string {
	t.Helper()
	data, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestExampleLoads(t *testing.T) {
	cfg, err := Load("../../config.example.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.Listen != ":8080" {
		t.Errorf("Listen = %q, want %q", cfg.Listen, ":8080")
	}
	if cfg.PublicURL != "https://hub.example.org" {
		t.Errorf("PublicURL = %q, want %q", cfg.PublicURL, "https://hub.example.org")
	}
	if cfg.Timezone != "Europe/Berlin" {
		t.Errorf("Timezone = %q, want %q", cfg.Timezone, "Europe/Berlin")
	}
	if len(cfg.AllowedUsers) != 1 || cfg.AllowedUsers[0] != "alice" {
		t.Errorf("AllowedUsers = %v, want [alice]", cfg.AllowedUsers)
	}
	if cfg.Beszel.URL != "https://beszel.example.org" {
		t.Errorf("Beszel.URL = %q, want %q", cfg.Beszel.URL, "https://beszel.example.org")
	}
	if cfg.Beszel.TokenEnv != "HUB_BESZEL_TOKEN" {
		t.Errorf("Beszel.TokenEnv = %q, want %q", cfg.Beszel.TokenEnv, "HUB_BESZEL_TOKEN")
	}
	if cfg.Kuma.URL != "https://kuma.example.org" {
		t.Errorf("Kuma.URL = %q, want %q", cfg.Kuma.URL, "https://kuma.example.org")
	}
	if cfg.Kuma.APIKeyEnv != "HUB_KUMA_API_KEY" {
		t.Errorf("Kuma.APIKeyEnv = %q, want %q", cfg.Kuma.APIKeyEnv, "HUB_KUMA_API_KEY")
	}
	if len(cfg.Kuma.StatusPages) != 1 || cfg.Kuma.StatusPages[0] != "main" {
		t.Errorf("Kuma.StatusPages = %v, want [main]", cfg.Kuma.StatusPages)
	}
	if cfg.EdgeSecretEnv != "HUB_EDGE_SECRET" {
		t.Errorf("EdgeSecretEnv = %q, want %q", cfg.EdgeSecretEnv, "HUB_EDGE_SECRET")
	}
	if cfg.Inventory != "inventory.json" {
		t.Errorf("Inventory = %q, want %q", cfg.Inventory, "inventory.json")
	}
	if len(cfg.CoreServices) != 3 {
		t.Errorf("CoreServices = %v, want 3 entries", cfg.CoreServices)
	}
	if len(cfg.AwayWhenDown) != 1 || cfg.AwayWhenDown[0] != "alpha" {
		t.Errorf("AwayWhenDown = %v, want [alpha]", cfg.AwayWhenDown)
	}
	if cfg.DataDir != "/var/lib/hlidskjalf" {
		t.Errorf("DataDir = %q, want %q", cfg.DataDir, "/var/lib/hlidskjalf")
	}
	if len(cfg.Tokens) != 1 {
		t.Fatalf("got %d tokens, want 1", len(cfg.Tokens))
	}
	tok := cfg.Tokens[0]
	if tok.Client != "claude-code" {
		t.Errorf("Token.Client = %q, want %q", tok.Client, "claude-code")
	}
	if tok.Scope != "read" {
		t.Errorf("Token.Scope = %q, want %q", tok.Scope, "read")
	}
	if tok.SHA256 != hash {
		t.Errorf("Token.SHA256 = %q, want %q", tok.SHA256, hash)
	}
}

func TestMissingKeyIsNamed(t *testing.T) {
	cases := []struct {
		name   string
		remove func(m map[string]any)
		want   string
	}{
		{"listen", func(m map[string]any) { delete(m, "listen") }, "listen"},
		{"public_url", func(m map[string]any) { delete(m, "public_url") }, "public_url"},
		{"allowed_users", func(m map[string]any) { delete(m, "allowed_users") }, "allowed_users"},
		{"beszel.url", func(m map[string]any) { delete(m["beszel"].(map[string]any), "url") }, "beszel.url"},
		{"beszel.token_env", func(m map[string]any) { delete(m["beszel"].(map[string]any), "token_env") }, "beszel.token_env"},
		{"kuma.url", func(m map[string]any) { delete(m["kuma"].(map[string]any), "url") }, "kuma.url"},
		{"kuma.api_key_env", func(m map[string]any) { delete(m["kuma"].(map[string]any), "api_key_env") }, "kuma.api_key_env"},
		{"edge_secret_env", func(m map[string]any) { delete(m, "edge_secret_env") }, "edge_secret_env"},
		{"data_dir", func(m map[string]any) { delete(m, "data_dir") }, "data_dir"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig()
			tc.remove(cfg)
			path := writeConfig(t, cfg)

			_, err := Load(path)
			if err == nil {
				t.Fatalf("Load succeeded, want error naming %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not name %q", err, tc.want)
			}
		})
	}
}

func TestEmptyFileNamesMissingKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	_, err := Load(path)
	if err == nil {
		t.Fatal("Load succeeded, want error for the missing keys")
	}
	if !strings.Contains(err.Error(), "listen") {
		t.Errorf("error %q does not name the missing key", err)
	}
}

func TestUnknownKeyRejected(t *testing.T) {
	path := writeConfig(t, validConfig())
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open config: %v", err)
	}
	if _, err := f.WriteString("\ncolour: red\n"); err != nil {
		f.Close()
		t.Fatalf("write config: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close config: %v", err)
	}

	_, err = Load(path)
	if err == nil {
		t.Fatal("Load succeeded, want error for the unknown key")
	}
	if !strings.Contains(err.Error(), "colour") {
		t.Errorf("error %q does not name the unknown key", err)
	}
}

func TestBadScopeRejected(t *testing.T) {
	cfg := validConfig()
	cfg["tokens"].([]any)[0].(map[string]any)["scope"] = "admin"
	path := writeConfig(t, cfg)

	_, err := Load(path)
	if err == nil {
		t.Fatal("Load succeeded, want error for the bad scope")
	}
	for _, want := range []string{"tokens[0].scope", "admin"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}

func TestTimezoneDefaultsToEuropeBerlin(t *testing.T) {
	cfg := validConfig()
	delete(cfg, "timezone")
	path := writeConfig(t, cfg)

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Timezone != "Europe/Berlin" {
		t.Errorf("Timezone = %q, want %q", got.Timezone, "Europe/Berlin")
	}
}

func TestUnknownTimezoneRejected(t *testing.T) {
	cfg := validConfig()
	cfg["timezone"] = "Mars/Olympus"
	path := writeConfig(t, cfg)

	_, err := Load(path)
	if err == nil {
		t.Fatal("Load succeeded, want error for the unknown timezone")
	}
	if !strings.Contains(err.Error(), "timezone") {
		t.Errorf("error %q does not name the timezone", err)
	}
}

func TestTokenHashMustBe64Hex(t *testing.T) {
	cases := []struct {
		name string
		hash string
	}{
		{"too short", strings.Repeat("a", 63)},
		{"upper case", strings.ToUpper(strings.Repeat("ab", 32))},
		{"not hex", strings.Repeat("a", 63) + "g"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig()
			cfg["tokens"].([]any)[0].(map[string]any)["sha256"] = tc.hash
			path := writeConfig(t, cfg)

			_, err := Load(path)
			if err == nil {
				t.Fatal("Load succeeded, want error for the bad hash")
			}
			if !strings.Contains(err.Error(), "tokens[0].sha256") {
				t.Errorf("error %q does not name %q", err, "tokens[0].sha256")
			}
		})
	}
}

func TestDuplicateTokenHashRejected(t *testing.T) {
	cfg := validConfig()
	first := cfg["tokens"].([]any)[0].(map[string]any)
	cfg["tokens"] = append(cfg["tokens"].([]any), map[string]any{
		"client": "openwebui", "scope": "read", "sha256": first["sha256"],
	})
	_, err := Load(writeConfig(t, cfg))
	if err == nil {
		t.Fatal("Load succeeded, want error for a hash listed twice")
	}
	if !strings.Contains(err.Error(), "tokens[1].sha256") {
		t.Errorf("error %q does not name %q", err, "tokens[1].sha256")
	}
}

func TestScopesIsACopy(t *testing.T) {
	s := Scopes()
	s[0] = "admin"
	if ValidScope("admin") || !ValidScope("read") {
		t.Fatal("changing the slice from Scopes changed the accepted scopes")
	}
}

func TestEmptyAllowedUserRejected(t *testing.T) {
	cfg := validConfig()
	cfg["allowed_users"] = []string{"alice", ""}
	_, err := Load(writeConfig(t, cfg))
	if err == nil || !strings.Contains(err.Error(), "allowed_users[1]") {
		t.Fatalf("Load = %v, want an error naming allowed_users[1]", err)
	}
}
