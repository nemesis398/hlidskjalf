// Package config loads and validates the hub's configuration file.
package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// defaultTimezone is used when the file leaves the timezone empty.
const defaultTimezone = "Europe/Berlin"

// scopes are the permissions a token may carry, in the order the docs list
// them. Package auth checks routes against the same list.
var scopes = []string{"read", "helper", "wake", "archive", "bridge", "survey", "mc-stats"}

// Scopes returns a copy of the permissions a token may carry.
func Scopes() []string {
	return append([]string(nil), scopes...)
}

// ValidScope reports whether s is one of Scopes.
func ValidScope(s string) bool {
	for _, k := range scopes {
		if s == k {
			return true
		}
	}
	return false
}

// Config is the hub's configuration.
type Config struct {
	Listen        string       `yaml:"listen"`
	PublicURL     string       `yaml:"public_url"`
	Timezone      string       `yaml:"timezone"`
	AllowedUsers  []string     `yaml:"allowed_users"`
	Beszel        BeszelConfig `yaml:"beszel"`
	Kuma          KumaConfig   `yaml:"kuma"`
	EdgeSecretEnv string       `yaml:"edge_secret_env"`
	Inventory     string       `yaml:"inventory"`
	CoreServices  []string     `yaml:"core_services"`
	AwayWhenDown  []string     `yaml:"away_when_down"`
	DataDir       string       `yaml:"data_dir"`
	Tokens        []Token      `yaml:"tokens"`
}

// BeszelConfig points at the Beszel hub. The token itself is read from the
// environment variable named by TokenEnv.
type BeszelConfig struct {
	URL      string `yaml:"url"`
	TokenEnv string `yaml:"token_env"`
}

// KumaConfig points at the Kuma hub. The API key itself is read from the
// environment variable named by APIKeyEnv.
type KumaConfig struct {
	URL         string   `yaml:"url"`
	APIKeyEnv   string   `yaml:"api_key_env"`
	StatusPages []string `yaml:"status_pages"`
}

// Token is one client allowed to talk to the hub. SHA256 is the hash of the
// token's secret; the secret itself never lives in the file.
type Token struct {
	Client string `yaml:"client"`
	Scope  string `yaml:"scope"`
	SHA256 string `yaml:"sha256"`
}

// Load reads the configuration file at path and returns it validated. Secrets
// are named by environment variable, never stored in the file, so Load does
// not read the environment.
func Load(path string) (Config, error) {
	cfg, err := decode(path)
	if err != nil {
		return Config{}, err
	}
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// decode reads the file at path and decodes it. Unknown keys are rejected.
func decode(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, fmt.Errorf("config: read %s: %w", path, err)
	}
	defer f.Close()

	var cfg Config
	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		if errors.Is(err, io.EOF) {
			// An empty file is a configuration without any key.
			return cfg, nil
		}
		return Config{}, fmt.Errorf("config: parse %s: %w", path, err)
	}
	return cfg, nil
}

// validate checks the required keys, the timezone and every token.
func (c *Config) validate() error {
	required := []struct {
		key   string
		value string
	}{
		{"listen", c.Listen},
		{"public_url", c.PublicURL},
		{"beszel.url", c.Beszel.URL},
		{"beszel.token_env", c.Beszel.TokenEnv},
		{"kuma.url", c.Kuma.URL},
		{"kuma.api_key_env", c.Kuma.APIKeyEnv},
		{"edge_secret_env", c.EdgeSecretEnv},
		{"data_dir", c.DataDir},
	}
	for _, r := range required {
		if r.value == "" {
			return fmt.Errorf("config: %s missing", r.key)
		}
	}
	if len(c.AllowedUsers) == 0 {
		return fmt.Errorf("config: allowed_users missing")
	}
	for i, u := range c.AllowedUsers {
		if strings.TrimSpace(u) == "" {
			return fmt.Errorf("config: allowed_users[%d] is empty", i)
		}
	}
	if c.Timezone == "" {
		c.Timezone = defaultTimezone
	}
	if _, err := time.LoadLocation(c.Timezone); err != nil {
		return fmt.Errorf("config: timezone %q: %w", c.Timezone, err)
	}
	seen := map[string]int{}
	for i, tok := range c.Tokens {
		if err := tok.validate(i); err != nil {
			return err
		}
		if j, dup := seen[tok.SHA256]; dup {
			return fmt.Errorf("config: tokens[%d].sha256 repeats tokens[%d].sha256", i, j)
		}
		seen[tok.SHA256] = i
	}
	return nil
}

// validate checks one token. i is its index in the file.
func (t Token) validate(i int) error {
	if t.Client == "" {
		return fmt.Errorf("config: tokens[%d].client missing", i)
	}
	if !ValidScope(t.Scope) {
		return fmt.Errorf("config: tokens[%d].scope %q is not a known scope", i, t.Scope)
	}
	if !isSHA256(t.SHA256) {
		return fmt.Errorf("config: tokens[%d].sha256 is not 64 lowercase hex characters", i)
	}
	return nil
}

// isSHA256 reports whether s is 64 lowercase hex characters.
func isSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'f':
		default:
			return false
		}
	}
	return true
}
