// Package lang holds the default steps and toolchain setup of each language.
package lang

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	GovulncheckVersion = "v1.9.0"
	PipAuditVersion    = "2.10.1"
)

// Setup is what the CI job installs before arix runs: paths are relative to the repository root.
type Setup struct {
	Go        string `json:"go,omitempty"`
	GoSum     string `json:"go_sum,omitempty"`
	Node      string `json:"node,omitempty"`
	NodeCache string `json:"node_cache,omitempty"`
	NodeLock  string `json:"node_lock,omitempty"`
	Python    string `json:"python,omitempty"`
	// Rust is the crate or workspace directory; its rust-toolchain file, if any, picks the toolchain.
	Rust string `json:"rust,omitempty"`
}

// Merge fills the fields of s that are empty from o.
func (s *Setup) Merge(o Setup) {
	fill := func(dst *string, v string) {
		if *dst == "" {
			*dst = v
		}
	}
	fill(&s.Go, o.Go)
	fill(&s.GoSum, o.GoSum)
	fill(&s.Node, o.Node)
	fill(&s.NodeCache, o.NodeCache)
	fill(&s.NodeLock, o.NodeLock)
	fill(&s.Python, o.Python)
	fill(&s.Rust, o.Rust)
}

// Defaults are a unit's steps by kind (install, lint, build, test, audit; a missing kind has no default),
// the pinned tools they use and the toolchain setup.
type Defaults struct {
	Steps map[string]string
	Tools []string
	Setup Setup
}

// For returns the defaults of a unit of lang at dir, relative to root.
func For(root, dir, lang string) (Defaults, error) {
	switch lang {
	case "go":
		return goDefaults(root, dir), nil
	case "node":
		return nodeDefaults(root, dir)
	case "rust":
		return rustDefaults(root, dir), nil
	case "python":
		return pythonDefaults(root, dir), nil
	}
	return Defaults{}, fmt.Errorf("unknown language %q", lang)
}

// SetupFor is the toolchain setup of a job that asks for lang, looked up from dir towards root.
func SetupFor(root, dir, lang string) (Setup, error) {
	d, err := For(root, dir, lang)
	if err != nil {
		return Setup{}, err
	}
	return d.Setup, nil
}

func exists(root, rel string) bool {
	_, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil
}

// find looks for name in dir and its parents up to root and returns its path relative to root, or "".
func find(root, dir string, names ...string) string {
	for d := dir; ; d = path.Dir(d) {
		for _, n := range names {
			if p := path.Join(d, n); exists(root, p) {
				return p
			}
		}
		if d == "." || d == "/" {
			return ""
		}
	}
}

func goDefaults(root, dir string) Defaults {
	setup := Setup{Go: find(root, dir, "go.mod")}
	if sum := path.Join(path.Dir(setup.Go), "go.sum"); setup.Go != "" && exists(root, sum) {
		setup.GoSum = sum
	}
	return Defaults{
		Steps: map[string]string{
			"lint": `unformatted="$(gofmt -l .)"
if [ -n "$unformatted" ]; then echo "gofmt needed:"; echo "$unformatted"; exit 1; fi
go mod verify
go vet ./...
golangci-lint run ./...`,
			"build": "go build ./...",
			"test":  "go test -race -count=1 ./...",
			"audit": "go run golang.org/x/vuln/cmd/govulncheck@" + GovulncheckVersion + " ./...",
		},
		Tools: []string{"golangci-lint"},
		Setup: setup,
	}
}

type packageJSON struct {
	Scripts        map[string]string `json:"scripts"`
	Engines        map[string]string `json:"engines"`
	PackageManager string            `json:"packageManager"`
}

func nodeDefaults(root, dir string) (Defaults, error) {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(dir), "package.json"))
	if err != nil {
		return Defaults{}, err
	}
	var pkg packageJSON
	if err := json.Unmarshal(data, &pkg); err != nil {
		return Defaults{}, fmt.Errorf("%s/package.json: %w", dir, err)
	}
	pm, lock := "npm", find(root, dir, "package-lock.json", "pnpm-lock.yaml", "yarn.lock")
	switch path.Base(lock) {
	case "pnpm-lock.yaml":
		pm = "pnpm"
	case "yarn.lock":
		pm = "yarn"
	}
	run := func(script string) string {
		if pm == "npm" {
			return "npm run " + script
		}
		return pm + " run " + script
	}
	steps := map[string]string{}
	switch pm {
	case "npm":
		steps["install"] = "npm ci"
		steps["audit"] = "npm audit --omit=dev --audit-level=high"
	case "pnpm":
		steps["install"] = "corepack enable\npnpm install --frozen-lockfile"
		steps["audit"] = "pnpm audit --prod --audit-level high"
	case "yarn":
		steps["install"] = "corepack enable\nyarn install --immutable"
		steps["audit"] = "yarn npm audit --environment production --severity high"
	}
	if lock == "" {
		steps["install"] = "npm install --no-audit --no-fund"
		delete(steps, "audit")
	}
	var lint []string
	for _, s := range []string{"lint", "typecheck", "type-check"} {
		if _, ok := pkg.Scripts[s]; ok {
			lint = append(lint, run(s))
		}
	}
	if len(lint) > 0 {
		steps["lint"] = strings.Join(lint, "\n")
	}
	if _, ok := pkg.Scripts["build"]; ok {
		steps["build"] = run("build")
	}
	if t, ok := pkg.Scripts["test"]; ok && !strings.Contains(t, "no test specified") {
		steps["test"] = run("test")
	}
	setup := Setup{Node: nodeVersion(root, dir, pkg), NodeLock: lock}
	if lock != "" {
		setup.NodeCache = pm
	}
	return Defaults{Steps: steps, Setup: setup}, nil
}

func nodeVersion(root, dir string, pkg packageJSON) string {
	if f := find(root, dir, ".nvmrc", ".node-version"); f != "" {
		if data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f))); err == nil {
			if v := strings.TrimSpace(string(data)); v != "" {
				return strings.TrimPrefix(v, "v")
			}
		}
	}
	if v := strings.TrimSpace(pkg.Engines["node"]); v != "" {
		return v
	}
	return "lts/*"
}

func rustDefaults(root, dir string) Defaults {
	d := Defaults{
		Steps: map[string]string{
			"lint":  "cargo fmt --check\ncargo clippy --all-targets -- -D warnings",
			"build": "cargo build --locked",
			"test":  "cargo test --locked",
		},
		Setup: Setup{Rust: dir},
	}
	if exists(root, path.Join(dir, "deny.toml")) {
		d.Steps["audit"] = "cargo deny check"
		d.Tools = append(d.Tools, "cargo-deny")
	}
	return d
}

var requiresPython = regexp.MustCompile(`(?m)^requires-python\s*=\s*"[^0-9]*([0-9]+\.[0-9]+)`)

func pythonDefaults(root, dir string) Defaults {
	version := ""
	if f := find(root, dir, ".python-version"); f != "" {
		if data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f))); err == nil {
			version = strings.TrimSpace(string(data))
		}
	}
	if version == "" {
		if data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(dir), "pyproject.toml")); err == nil {
			if m := requiresPython.FindSubmatch(data); m != nil {
				version = string(m[1])
			}
		}
	}
	if version == "" {
		version = "3.13"
	}
	install := "uv venv --allow-existing .venv\nuv pip install --python .venv -e '.[dev]' 2>/dev/null || uv pip install --python .venv -e .\nuv pip install --python .venv pytest"
	if exists(root, path.Join(dir, "uv.lock")) {
		install = "uv sync --frozen --all-extras"
	}
	return Defaults{
		Steps: map[string]string{
			"install": install,
			"lint":    "ruff check .\nruff format --check .",
			"test":    ".venv/bin/python -m pytest",
			"audit":   "uvx --from pip-audit==" + PipAuditVersion + " pip-audit --progress-spinner off .",
		},
		Tools: []string{"ruff"},
		Setup: Setup{Python: version},
	}
}
