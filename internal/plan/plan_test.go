package plan

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/CosminMilica/arix/internal/config"
	"github.com/CosminMilica/arix/internal/tools"
)

func repo(t *testing.T, files map[string]string) string {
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

const arixYAML = `version: 1
security: false
units:
  svc/*:
    audit: false
    paths: [shared]
  svc/beta:
    test: go test ./unit/...
    timeout: 30
services:
  pg:
    image: postgres:17
    env: {POSTGRES_DB: "{name}"}
jobs:
  db:
    for_each: svc/*
    services: [pg]
    dir: "{path}"
    run: echo {name}
  bpf:
    stage: build
    run: make bpf
    artifacts: [bin/x.o]
    paths: [bpf]
  kernel:
    stage: verify
    needs: [bpf]
    matrix: {kernel: ["6.1", "6.6"]}
    runner: "{kernel}-runner"
    run: make kernel K={kernel}
  docs:
    stage: check
    run: make docs
`

func fixture(t *testing.T) (string, *config.Config) {
	t.Helper()
	root := repo(t, map[string]string{
		"svc/alpha/go.mod":   "module a\n\ngo 1.27\n",
		"svc/alpha/go.sum":   "",
		"svc/beta/go.mod":    "module b\n\ngo 1.27\n",
		"web/package.json":   `{"scripts": {"lint": "eslint .", "build": "vite build", "test": "echo \"Error: no test specified\""}}`,
		"web/pnpm-lock.yaml": "",
		"web/.nvmrc":         "v26.1.0\n",
		"bpf/Cargo.toml":     "[package]\n",
		"bpf/deny.toml":      "",
		"arix.yaml":          arixYAML,
	})
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	return root, cfg
}

func ids(p *Plan) []string {
	var out []string
	for _, j := range p.Jobs {
		out = append(out, j.ID)
	}
	return out
}

func TestBuildAll(t *testing.T) {
	root, cfg := fixture(t)
	p, err := Build(root, cfg, nil, Options{Publish: true})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"check-bpf", "check-svc-alpha", "check-svc-beta", "check-web", "docs",
		"bpf",
		"db-svc-alpha", "db-svc-beta", "kernel-6-1", "kernel-6-6",
	}
	if !slices.Equal(ids(p), want) {
		t.Fatalf("jobs:\n got %v\nwant %v", ids(p), want)
	}

	alpha, _ := p.Job("check-svc-alpha")
	if names := stepNames(alpha); !slices.Equal(names, []string{"lint", "build", "test"}) {
		t.Errorf("alpha steps %v: audit is off for svc/*", names)
	}
	if alpha.Setup.Go != "svc/alpha/go.mod" || alpha.Setup.GoSum != "svc/alpha/go.sum" || alpha.Dir != "svc/alpha" {
		t.Errorf("alpha setup %+v dir %s", alpha.Setup, alpha.Dir)
	}
	if !slices.Contains(alpha.Tools, "golangci-lint") {
		t.Errorf("alpha tools %v", alpha.Tools)
	}
	beta, _ := p.Job("check-svc-beta")
	if beta.Steps[2].Run != "go test ./unit/..." || beta.Timeout != 30 {
		t.Errorf("beta: the exact path overrides the glob: %+v timeout %d", beta.Steps, beta.Timeout)
	}

	web, _ := p.Job("check-web")
	if names := stepNames(web); !slices.Equal(names, []string{"install", "lint", "build", "audit"}) {
		t.Errorf("web steps %v: the npm placeholder test script is not a test", names)
	}
	if web.Steps[0].Run != "corepack enable\npnpm install --frozen-lockfile" || web.Setup.Node != "26.1.0" || web.Setup.NodeCache != "pnpm" {
		t.Errorf("web: %+v %+v", web.Steps[0], web.Setup)
	}

	rust, _ := p.Job("check-bpf")
	if rust.Setup.Rust != "bpf" || !slices.Contains(rust.Tools, "cargo-deny") {
		t.Errorf("bpf: %+v %v", rust.Setup, rust.Tools)
	}

	db, _ := p.Job("db-svc-beta")
	if db.Name != "db svc/beta" || db.Dir != "svc/beta" || db.Steps[0].Run != "echo beta" || db.Services[0].Env["POSTGRES_DB"] != "beta" {
		t.Errorf("db: %+v", db)
	}
	k, _ := p.Job("kernel-6-6")
	if k.Runner != "6.6-runner" || k.Steps[0].Run != "make kernel K=6.6" || !p.NeedsArtifacts(k) {
		t.Errorf("kernel: %+v", k)
	}
}

func stepNames(j *Job) []string {
	var out []string
	for _, s := range j.Steps {
		out = append(out, s.Name)
	}
	return out
}

func TestSelect(t *testing.T) {
	root, cfg := fixture(t)
	cases := map[string]struct {
		changed []string
		want    []string
	}{
		"nothing":                   {[]string{}, []string{"docs"}},
		"one unit":                  {[]string{"svc/alpha/main.go"}, []string{"check-svc-alpha", "docs", "db-svc-alpha"}},
		"unit paths":                {[]string{"shared/lib.go"}, []string{"check-svc-alpha", "check-svc-beta", "docs", "db-svc-alpha", "db-svc-beta"}},
		"needs pull in their jobs":  {[]string{"bpf/src/main.rs"}, []string{"check-bpf", "docs", "bpf", "kernel-6-1", "kernel-6-6"}},
		"arix.yaml runs everything": {[]string{"arix.yaml"}, nil},
		"workflows run everything":  {[]string{".github/workflows/ci.yml"}, nil},
		"outside every unit":        {[]string{"README.md"}, []string{"docs"}},
	}
	all, err := Build(root, cfg, nil, Options{Publish: true})
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range cases {
		p, err := Build(root, cfg, c.changed, Options{Publish: true})
		if err != nil {
			t.Fatal(err)
		}
		want := c.want
		if want == nil {
			want = ids(all)
		}
		if !slices.Equal(ids(p), want) {
			t.Errorf("%s:\n got %v\nwant %v", name, ids(p), want)
		}
	}
}

func TestStagesAndRoundTrip(t *testing.T) {
	root, cfg := fixture(t)
	p, err := Build(root, cfg, nil, Options{Publish: true})
	if err != nil {
		t.Fatal(err)
	}
	stages, err := p.Stages(testLock)
	if err != nil {
		t.Fatal(err)
	}
	if stages["publish"] != "[]" {
		t.Errorf("publish: %s", stages["publish"])
	}
	var verify []GitHubJob
	if err := json.Unmarshal([]byte(stages["verify"]), &verify); err != nil {
		t.Fatal(err)
	}
	if len(verify) != 4 || !verify[2].Download || verify[0].Download {
		t.Errorf("verify: %+v", verify)
	}

	file := filepath.Join(t.TempDir(), "plan.json")
	data, _ := json.Marshal(p)
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
	back, err := Read(file)
	if err != nil {
		t.Fatal(err)
	}
	k, _ := back.Job("kernel-6-1")
	if !back.NeedsArtifacts(k) {
		t.Error("needs survive the plan file")
	}
	if _, err := back.Job("nope"); err == nil {
		t.Error("unknown job: want an error")
	}
}

func TestBuildErrors(t *testing.T) {
	root := repo(t, map[string]string{"a/go.mod": "module a\n", "b/go.mod": "module b\n"})
	for doc, want := range map[string]string{
		"version: 1\njobs:\n  x:\n    for_each: zzz/*\n    run: echo\n":                                   "matches no unit",
		"version: 1\njobs:\n  check-a:\n    stage: check\n    run: echo\n":                                "two jobs have the id check-a",
		"version: 1\njobs:\n  x:\n    run: echo\n    stage: build\n    needs: [y]\n  y:\n    run: echo\n": "not before",
	} {
		cfg, err := config.Parse([]byte(doc))
		if err == nil {
			_, err = Build(root, cfg, nil, Options{Publish: true})
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", doc, err, want)
		}
	}
}

func TestMatrixListHistoryAndSetupDir(t *testing.T) {
	root := repo(t, map[string]string{
		"go.mod":                   "module r\n\ngo 1.27\n",
		"bpf/Cargo.toml":           "[package]\n",
		"compiler/pyproject.toml":  "[project]\nrequires-python = \">=3.12\"\n",
		"compiler/.python-version": "3.12\n",
		"arix.yaml": `version: 1
ignore: [".", "*"]
security: false
jobs:
  install:
    name: "install ({arch})"
    matrix:
      - {arch: amd64, runner: ubuntu-latest}
      - {arch: arm64, runner: ubuntu-24.04-arm}
    runner: "{runner}"
    setup: [go, rust:bpf, python:compiler, helm]
    history: true
    run: make install ARCH={arch}
`,
	})
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Build(root, cfg, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := ids(p), []string{"install-amd64-ubuntu-latest", "install-arm64-ubuntu-24-04-arm"}; !slices.Equal(got, want) {
		t.Fatalf("jobs %v, want %v", got, want)
	}
	j := p.Jobs[1]
	if j.Name != "install (arm64)" || j.Runner != "ubuntu-24.04-arm" || j.Steps[0].Run != "make install ARCH=arm64" || !j.History {
		t.Errorf("job: %+v", j)
	}
	if j.Setup.Go != "go.mod" || j.Setup.Rust != "bpf" || j.Setup.Python != "3.12" || !slices.Equal(j.Tools, []string{"helm"}) {
		t.Errorf("setup %+v, tools %v", j.Setup, j.Tools)
	}
	stages, err := p.Stages(testLock)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stages["verify"], `"history":true`) {
		t.Errorf("matrix: %s", stages["verify"])
	}

	key := toolsKey(testLock, []string{"helm"})
	if len(key) != 16 || !strings.Contains(stages["verify"], `"tools":"`+key+`"`) {
		t.Errorf("tools key %q, matrix: %s", key, stages["verify"])
	}
	if toolsKey(testLock, nil) != "" || toolsKey(testLock, []string{"a", "helm"}) != toolsKey(testLock, []string{"helm", "a"}) {
		t.Error("the tools key depends on the order of the tools, or is set without tools")
	}
	bumped := &tools.Lock{Tools: map[string]*tools.Tool{"helm": {Version: "9.9.9"}}}
	if toolsKey(bumped, []string{"helm"}) == key {
		t.Error("the tools key does not change with a version")
	}
}

var testLock = &tools.Lock{Tools: map[string]*tools.Tool{"helm": {Version: "3.22.1"}}}
