package web

import (
	"regexp"
	"strings"
	"testing"
)

func TestNoForbiddenStyle(t *testing.T) {
	normal, widest := fixture(t, "normal"), fixture(t, "widest")
	texts := map[string]string{
		"style.css":   readStatic(t, "style.css"),
		"timing.js":   readStatic(t, "timing.js"),
		"home normal": home(t, testConfig(normal), normal),
		"home widest": home(t, testConfig(widest), widest),
		"status":      get(t, testServer(t, testConfig(normal), normal), "/status", "alice", testSecret).Body.String(),
	}
	radius := regexp.MustCompile(`border-radius\s*:\s*([^;}]*)`)
	for name, text := range texts {
		low := strings.ToLower(text)
		for _, bad := range []string{"#a6e3a1", "transition", "animation", "box-shadow", "gradient", "opacity", "transparent", "rgba("} {
			if strings.Contains(low, bad) {
				t.Errorf("%s contains %q", name, bad)
			}
		}
		for _, m := range radius.FindAllStringSubmatch(low, -1) {
			if strings.TrimSpace(m[1]) != "0" {
				t.Errorf("%s has border-radius %q", name, m[1])
			}
		}
	}
}

func TestPaletteAndWidths(t *testing.T) {
	css := readStatic(t, "style.css")
	for _, want := range []string{
		"--crust: #11111b;", "--mantle: #181825;", "--base: #1e1e2e;", "--surface0: #313244;", "--surface1: #45475a;", "--surface2: #585b70;",
		"--overlay0: #6c7086;", "--overlay1: #7f849c;", "--subtext0: #a6adc8;", "--subtext1: #bac2de;", "--text: #cdd6f4;",
		"--mauve: #cba6f7;", "--peach: #fab387;", "--red: #f38ba8;", "--blue: #89b4fa;",
		".w-pct { width: 6ch;", ".w-size { width: 9ch;", ".w-name { width: 18ch;", ".w-age { width: 7ch;",
		"font-variant-numeric: tabular-nums;", ".bar {", "height: 32px;",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css lacks %q", want)
		}
	}
}
