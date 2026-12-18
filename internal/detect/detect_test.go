package detect

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/CosminMilica/arix/internal/config"
)

func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for p, content := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func cfg(t *testing.T, doc string) *config.Config {
	t.Helper()
	c, err := config.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestUnits(t *testing.T) {
	root := tree(t, map[string]string{
		"go.mod":                                       "module x",
		"bpf/Cargo.toml":                               "[workspace]\nmembers = [\"a\"]\n",
		"bpf/a/Cargo.toml":                             "[package]\n",
		"compiler/pyproject.toml":                      "[project]\n",
		"console/backend/go.mod":                       "module y",
		"console/frontend/package.json":                `{"name": "f"}`,
		"console/frontend/node_modules/z/package.json": `{}`,
		"web/package.json":                             `{"workspaces": ["apps/*"]}`,
		"web/apps/one/package.json":                    `{}`,
		"tools/package.json":                           `{}`,
		"tools/go.mod":                                 "module t",
		".github/actions/x/package.json":               `{}`,
		"testdata/fixture/go.mod":                      "module f",
		"deploy/lab/pyproject.toml":                    "[project]\n",
		"examples/go.mod":                              "module e",
	})
	got, err := Units(root, cfg(t, "version: 1\nignore: [examples, deploy/*]\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []Unit{
		{".", "go"},
		{"bpf", "rust"},
		{"compiler", "python"},
		{"console/backend", "go"},
		{"console/frontend", "node"},
		{"tools", "go"},
		{"tools", "node"},
		{"web", "node"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("units:\n got %v\nwant %v", got, want)
	}
}

func TestUnitsConfigOverride(t *testing.T) {
	root := tree(t, map[string]string{
		"tools/package.json": `{}`,
		"tools/go.mod":       "module t",
		"scripts/run.sh":     "",
	})
	got, err := Units(root, cfg(t, "version: 1\nunits:\n  tools: {lang: go}\n  scripts: {lang: python}\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []Unit{{"scripts", "python"}, {"tools", "go"}}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
