package repo

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The forbidden strings are assembled from pieces so that this file does not
// match itself.
func forbidden() []string {
	j := func(p ...string) string { return strings.Join(p, "") }
	return []string{
		j("mboe", "hme"),
		j("familie", "boehme"),
		j("rune", "knowledge"),
		j("host", "inger"),
		j("mun", "inn"),
		j("hug", "inn"),
		j("no", "de1"),
		j("no", "de2"),
		j("ct", "203"),
		j("10.", "69."),
		j("100.", "123."),
	}
}

var account = strings.Join([]string{"nemesis", "398"}, "")
var modulePath = "github.com/" + account + "/hlidskjalf"

// scan walks root (minus .git and the built binary) and reports every file
// that holds a private string or the account name outside the module path.
func scan(root string) ([]string, error) {
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if rel == "hlidskjalf" || rel == "hlidskjalf-linux-amd64" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := strings.ToLower(string(data))
		for _, s := range forbidden() {
			if strings.Contains(text, s) {
				found = append(found, rel+": "+s)
			}
		}
		if strings.Contains(strings.ReplaceAll(text, modulePath, ""), account) {
			found = append(found, rel+": "+account+" outside the module path")
		}
		return nil
	})
	return found, err
}

func TestNoPrivateStrings(t *testing.T) {
	found, err := scan(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		t.Errorf("private string: %s", f)
	}
}

func TestScanCatchesPlant(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ok.txt"), []byte("alpha beta gamma "+modulePath), 0o644); err != nil {
		t.Fatal(err)
	}
	if found, _ := scan(dir); len(found) != 0 {
		t.Fatalf("clean tree reported: %v", found)
	}
	for _, s := range append(forbidden(), account) {
		if err := os.WriteFile(filepath.Join(dir, "plant.txt"), []byte("x "+s+" y"), 0o644); err != nil {
			t.Fatal(err)
		}
		if found, _ := scan(dir); len(found) == 0 {
			t.Errorf("plant %q not found", s)
		}
	}
}
