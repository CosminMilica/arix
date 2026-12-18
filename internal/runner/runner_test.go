package runner

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CosminMilica/arix/internal/lang"
	"github.com/CosminMilica/arix/internal/plan"
)

type fakeTools struct{ installed []string }

func (f *fakeTools) Install(name, binDir string) (string, error) {
	f.installed = append(f.installed, name)
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return "", err
	}
	p := filepath.Join(binDir, name)
	return p, os.WriteFile(p, []byte("#!/bin/sh\necho tool-"+name+"\n"), 0o755)
}

func opts(t *testing.T, root string) (Options, *bytes.Buffer) {
	t.Helper()
	t.Setenv("GITHUB_ACTIONS", "")
	t.Setenv("GITHUB_STEP_SUMMARY", "")
	t.Setenv("UV_PYTHON", "")
	var out bytes.Buffer
	return Options{Root: root, OutDir: t.TempDir(), Tools: &fakeTools{}, Stdout: &out, Stderr: &out}, &out
}

func TestRun(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "unit"), 0o755); err != nil {
		t.Fatal(err)
	}
	j := &plan.Job{
		ID: "check-unit", Name: "check unit", Stage: "check", Dir: "unit",
		Env:   map[string]string{"GREETING": "hi"},
		Setup: lang.Setup{Python: "3.13"},
		Tools: []string{"lint"},
		Steps: []plan.Step{
			{Name: "env", Run: `test "$GREETING" = hi && test "$ARIX_JOB" = check-unit && test "$UV_PYTHON" = 3.13 && test "$(basename "$PWD")" = unit && lint`},
			{Name: "fails", Run: "false"},
			{Name: "still runs", Run: "mkdir -p ../bin/sub && echo built > ../bin/sub/out.txt && echo '| a |' > ../summary.md && echo ' sha256:x' > ../digest"},
		},
		Artifacts: []string{"bin/sub"},
		Summary:   "summary.md",
		Outputs:   map[string]string{"digest": "digest", "missing": "nope"},
	}
	o, out := opts(t, root)
	res, err := Run(context.Background(), j, o)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Failure || len(res.Steps) != 3 {
		t.Fatalf("result %+v\n%s", res, out)
	}
	for i, want := range []Status{Success, Failure, Success} {
		if res.Steps[i].Status != want {
			t.Errorf("step %s: %s, want %s\n%s", res.Steps[i].Name, res.Steps[i].Status, want, out)
		}
	}
	if !strings.Contains(out.String(), "tool-lint") {
		t.Errorf("the pinned tool is not on PATH in the same step:\n%s", out)
	}
	if res.Summary != "| a |\n" {
		t.Errorf("summary %q", res.Summary)
	}
	if len(res.Outputs) != 1 || res.Outputs["digest"] != "sha256:x" {
		t.Errorf("outputs %v", res.Outputs)
	}
	saved, err := ReadResult(filepath.Join(o.OutDir, ResultFile))
	if err != nil || saved.Status != Failure {
		t.Fatalf("result file: %+v, %v", saved, err)
	}

	other := t.TempDir()
	if err := UnpackAll(o.OutDir, other); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(other, "bin", "sub", "out.txt"))
	if err != nil || string(got) != "built\n" {
		t.Fatalf("artifact round trip: %q, %v", got, err)
	}
}

func TestRunWithArtifactsIn(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "bin", "x.o"), []byte("obj"), 0o644); err != nil {
		t.Fatal(err)
	}
	in := filepath.Join(t.TempDir(), "arix-artifact-bpf")
	if err := os.MkdirAll(in, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := pack(src, []string{"bin/*.o"}, filepath.Join(in, ArtifactFile)); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	o, out := opts(t, root)
	o.ArtifactsIn = filepath.Dir(in)
	j := &plan.Job{ID: "kernel", Dir: ".", Steps: []plan.Step{{Name: "use", Run: "test $(cat bin/x.o) = obj"}}}
	res, err := Run(context.Background(), j, o)
	if err != nil || res.Status != Success {
		t.Fatalf("%+v, %v\n%s", res, err, out)
	}

	o.Root = t.TempDir()
	o.ArtifactsIn = filepath.Join(t.TempDir(), "missing")
	if res, err := Run(context.Background(), j, o); err != nil || res.Status != Failure {
		t.Fatalf("no artifacts dir is fine, the step then fails: %+v, %v", res, err)
	}
}

func TestUnpackRefusesEscapes(t *testing.T) {
	dir := t.TempDir()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "../evil", Mode: 0o644, Size: 1, Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ArtifactFile), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := UnpackAll(dir, root); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("want a refusal, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "evil")); err == nil {
		t.Fatal("a file was written outside the root")
	}
}

func TestToolFailureFailsTheJob(t *testing.T) {
	root := t.TempDir()
	o, _ := opts(t, root)
	o.Tools = nil
	res, err := Run(context.Background(), &plan.Job{ID: "x", Dir: ".", Tools: []string{"t"}, Steps: []plan.Step{{Name: "s", Run: "true"}}}, o)
	if err != nil || res.Status != Failure || !strings.Contains(res.Error, "no tool installer") || len(res.Steps) != 0 {
		t.Fatalf("%+v, %v", res, err)
	}
}
