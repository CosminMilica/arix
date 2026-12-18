package plan

import (
	"slices"
	"strings"
	"testing"

	"github.com/CosminMilica/arix/internal/config"
	"github.com/CosminMilica/arix/internal/security"
)

func TestSecurityJob(t *testing.T) {
	root := repo(t, map[string]string{
		"svc/alpha/go.mod":          "module a\n\ngo 1.27\n",
		"svc/alpha/go.sum":          "",
		"compiler/pyproject.toml":   "[project]\nrequires-python = \">=3.12\"\n",
		"compiler/.python-version":  "3.12\n",
		".github/workflows/ci.yml":  "on: push\n",
		"arix.yaml":                 "version: 1\nsecurity:\n  scanners:\n    config: false\n",
		"svc/alpha/internal/x.go":   "package internal\n",
		"compiler/compiler/main.py": "",
	})
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Build(root, cfg, []string{"README.md"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(p.Jobs, func(j Job) bool { return j.ID == SecurityJob })
	if i < 0 {
		t.Fatalf("no security job when nothing a job covers changed: %v", ids(p))
	}
	j := p.Jobs[i]
	if got, want := stepNames(&j), []string{"secrets", "workflows", "go", "python", "summary"}; !slices.Equal(got, want) {
		t.Errorf("steps %v, want %v", got, want)
	}
	if j.Steps[4].Run != "arix security summary secrets workflows go python" {
		t.Errorf("summary step %q", j.Steps[4].Run)
	}
	if !slices.Equal(j.Tools, []string{"gitleaks", "zizmor", "gosec"}) || !j.History || j.Stage != "check" {
		t.Errorf("job %+v", j)
	}
	if j.Setup.Go != "svc/alpha/go.mod" || j.Setup.Python != "3.12" {
		t.Errorf("setup %+v", j.Setup)
	}
	if j.Summary != security.SummaryFile || !slices.Equal(j.Artifacts, []string{security.Dir}) {
		t.Errorf("summary %q, artifacts %v", j.Summary, j.Artifacts)
	}

	bare := repo(t, map[string]string{"arix.yaml": "version: 1\nsecurity:\n  scanners: {secrets: false}\n"})
	cfg, err = config.Load(bare)
	if err != nil {
		t.Fatal(err)
	}
	p, err = Build(bare, cfg, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Jobs) != 1 || stepNames(&p.Jobs[0])[0] != "config" || len(p.Jobs[0].Steps) != 2 || p.Jobs[0].History {
		t.Errorf("without workflows, Go or Python: %+v", p.Jobs)
	}

	off := repo(t, map[string]string{"arix.yaml": "version: 1\nsecurity: false\n"})
	cfg, err = config.Load(off)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := Build(off, cfg, nil, Options{}); err != nil || len(p.Jobs) != 0 {
		t.Errorf("security: false: %v, %v", ids(p), err)
	}

	clash := repo(t, map[string]string{"arix.yaml": "version: 1\njobs:\n  security: {stage: check, run: make sec}\n"})
	cfg, err = config.Load(clash)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Build(clash, cfg, nil, Options{}); err == nil || !strings.Contains(err.Error(), "security") {
		t.Errorf("a job of its own called security: %v", err)
	}
}

func TestSecurityScannersMatchConfig(t *testing.T) {
	if !slices.Equal(security.Names(), config.Scanners) {
		t.Errorf("scanners %v, config knows %v", security.Names(), config.Scanners)
	}
}
