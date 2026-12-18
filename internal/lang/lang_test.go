package lang

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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

func TestNode(t *testing.T) {
	root := tree(t, map[string]string{
		"package-lock.json":      "{}",
		".nvmrc":                 "v24\n",
		"apps/web/package.json":  `{"scripts": {"typecheck": "tsc", "test": "vitest run"}, "engines": {"node": ">=26"}}`,
		"apps/yarn/package.json": `{"scripts": {}}`,
		"apps/yarn/yarn.lock":    "",
		"bare/package.json":      `{"engines": {"node": ">=26"}}`,
	})
	d, err := For(root, "apps/web", "node")
	if err != nil {
		t.Fatal(err)
	}
	if d.Steps["install"] != "npm ci" || d.Steps["lint"] != "npm run typecheck" || d.Steps["test"] != "npm run test" {
		t.Errorf("steps %v", d.Steps)
	}
	if _, ok := d.Steps["build"]; ok {
		t.Error("no build script: no build step")
	}
	if d.Setup.Node != "24" || d.Setup.NodeLock != "package-lock.json" || d.Setup.NodeCache != "npm" {
		t.Errorf("the root lockfile and .nvmrc apply to a workspace member: %+v", d.Setup)
	}

	y, _ := For(root, "apps/yarn", "node")
	if !strings.Contains(y.Steps["install"], "yarn install --immutable") || y.Setup.NodeCache != "yarn" {
		t.Errorf("yarn: %v %+v", y.Steps, y.Setup)
	}

	root2 := tree(t, map[string]string{"bare/package.json": `{"engines": {"node": ">=26"}}`})
	b, _ := For(root2, "bare", "node")
	if b.Setup.Node != ">=26" || b.Setup.NodeCache != "" || b.Steps["install"] != "npm install --no-audit --no-fund" {
		t.Errorf("no lockfile: %v %+v", b.Steps, b.Setup)
	}
	if _, ok := b.Steps["audit"]; ok {
		t.Error("no lockfile: no audit")
	}
	if _, err := For(root2, "missing", "node"); err == nil {
		t.Error("no package.json: want an error")
	}
}

func TestGoRustPython(t *testing.T) {
	root := tree(t, map[string]string{
		"go.mod":              "module x\n",
		"go.sum":              "",
		"tools/go.mod":        "module t\n",
		"bpf/Cargo.toml":      "",
		"py/pyproject.toml":   "[project]\nrequires-python = \">=3.12\"\n",
		"uvp/pyproject.toml":  "[project]\n",
		"uvp/uv.lock":         "",
		"uvp/.python-version": "3.11\n",
	})
	g, _ := For(root, "tools", "go")
	if g.Setup.Go != "tools/go.mod" || g.Setup.GoSum != "" || !strings.Contains(g.Steps["audit"], GovulncheckVersion) {
		t.Errorf("go: %+v %v", g.Setup, g.Steps)
	}
	r, _ := For(root, "bpf", "rust")
	if r.Setup.Rust != "bpf" || r.Steps["audit"] != "" {
		t.Errorf("rust without deny.toml has no audit: %+v %v", r.Setup, r.Steps)
	}
	p, _ := For(root, "py", "python")
	if p.Setup.Python != "3.12" || !strings.Contains(p.Steps["install"], "uv venv") {
		t.Errorf("python: %+v %v", p.Setup, p.Steps)
	}
	u, _ := For(root, "uvp", "python")
	if u.Setup.Python != "3.11" || u.Steps["install"] != "uv sync --frozen --all-extras" {
		t.Errorf("uv project: %+v %v", u.Setup, u.Steps)
	}
	if _, err := For(root, ".", "zig"); err == nil {
		t.Error("unknown language: want an error")
	}
}
