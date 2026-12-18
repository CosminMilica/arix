package plan

import (
	"slices"
	"testing"

	"github.com/CosminMilica/arix/internal/config"
)

func TestCommitsJob(t *testing.T) {
	root := repo(t, map[string]string{"arix.yaml": "version: 1\nsecurity: false\n"})
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Build(root, cfg, []string{"README.md"}, Options{Base: "b1", Head: "h1", Title: "feat: x"})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Jobs) != 1 || p.Jobs[0].ID != CommitsJob || p.Base != "b1" || p.Head != "h1" {
		t.Fatalf("plan %+v", p)
	}
	j := p.Jobs[0]
	if !slices.Equal(stepNames(&j), []string{"title", "commits"}) || !j.History || j.Stage != "check" {
		t.Errorf("job %+v", j)
	}
	if j.Env["ARIX_PR_TITLE"] != "feat: x" || j.Env["ARIX_BASE"] != "b1" || j.Env["ARIX_HEAD"] != "h1" {
		t.Errorf("env %v", j.Env)
	}
	if j.Steps[0].Run != `arix commits title "$ARIX_PR_TITLE"` || j.Steps[1].Run != `arix commits check "$ARIX_BASE..$ARIX_HEAD"` {
		t.Errorf("steps %+v", j.Steps)
	}

	p, err = Build(root, cfg, []string{}, Options{Base: "b1"})
	if err != nil || len(p.Jobs) != 1 || !slices.Equal(stepNames(&p.Jobs[0]), []string{"commits"}) || p.Jobs[0].Env["ARIX_HEAD"] != "HEAD" {
		t.Errorf("without a title: %+v, %v", p, err)
	}
	if p, err := Build(root, cfg, nil, Options{}); err != nil || len(p.Jobs) != 0 {
		t.Errorf("without a base: %v, %v", ids(p), err)
	}
	off := repo(t, map[string]string{"arix.yaml": "version: 1\nsecurity: false\ncommits:\n  check: false\n"})
	cfg, err = config.Load(off)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := Build(off, cfg, []string{}, Options{Base: "b1"}); err != nil || len(p.Jobs) != 0 {
		t.Errorf("commits.check: false: %v, %v", ids(p), err)
	}
}
