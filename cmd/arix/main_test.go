package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CosminMilica/arix"
	"github.com/CosminMilica/arix/internal/tools"
)

func repo(t *testing.T, messages ...string) string {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	for _, m := range messages {
		git(t, dir, "commit", "-q", "--allow-empty", "-m", m)
	}
	return dir
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func arixRun(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	t.Setenv("GITHUB_ACTIONS", "")
	t.Setenv("GITHUB_OUTPUT", "")
	t.Setenv("GITHUB_STEP_SUMMARY", "")
	var out, errOut bytes.Buffer
	err := run(args, &out, &errOut)
	return out.String(), errOut.String(), err
}

func TestCommitsCheck(t *testing.T) {
	dir := repo(t, "chore: init", "feat: ok", "bad message")
	out, errOut, err := arixRun(t, "-C", dir, "commits", "check", "HEAD~2..HEAD")
	if !errors.Is(err, errFailed) || !strings.Contains(errOut, `"bad message" is not`) || out != "" {
		t.Fatalf("bad commit: %v, %q, %q", err, out, errOut)
	}
	out, _, err = arixRun(t, "-C", dir, "commits", "check", "HEAD~2..HEAD~1")
	if err != nil || !strings.Contains(out, "follows Conventional Commits") {
		t.Fatalf("good range: %v, %q", err, out)
	}
}

func TestCommitsTitleUsesConfig(t *testing.T) {
	dir := repo(t, "chore: init")
	if _, _, err := arixRun(t, "-C", dir, "commits", "title", "fix(a,b): x"); err != nil {
		t.Fatalf("default scope: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "arix.yaml"), []byte("version: 1\ncommits:\n  scope: '[a-z]+'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, errOut, err := arixRun(t, "-C", dir, "commits", "title", "fix(a,b): x")
	if !errors.Is(err, errFailed) || !strings.Contains(errOut, "PR title") {
		t.Fatalf("configured scope: %v, %q", err, errOut)
	}
}

func TestReleaseVersion(t *testing.T) {
	dir := repo(t, "chore: init", "feat: x")
	outFile := filepath.Join(t.TempDir(), "out")
	summary := filepath.Join(t.TempDir(), "summary")
	var out, errOut bytes.Buffer
	t.Setenv("GITHUB_OUTPUT", outFile)
	t.Setenv("GITHUB_STEP_SUMMARY", summary)
	if err := run([]string{"-C", dir, "release", "version"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(outFile)
	if !strings.HasPrefix(string(got), "version=0.1.0\nsha=") {
		t.Fatalf("outputs: %q", got)
	}
	if s, _ := os.ReadFile(summary); string(s) != "Release: 0.1.0\n" {
		t.Fatalf("summary: %q", s)
	}

	if _, _, err := arixRun(t, "-C", dir, "release", "version", "--force", "v2.0.0"); err == nil || !strings.Contains(err.Error(), "not X.Y.Z") {
		t.Fatalf("bad forced version: %v", err)
	}
	cmd := exec.Command("git", "tag", "v0.1.0")
	cmd.Dir = dir
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := arixRun(t, "-C", dir, "release", "version", "--force", "0.1.0"); err == nil || !strings.Contains(err.Error(), "already released") {
		t.Fatalf("tagged version: %v", err)
	}
	out2, _, err := arixRun(t, "-C", dir, "release", "version")
	if err != nil || !strings.Contains(out2, "nothing to release") {
		t.Fatalf("nothing new: %v, %q", err, out2)
	}
}

func TestUsage(t *testing.T) {
	var ue usageError
	for _, args := range [][]string{{}, {"nope"}, {"commits"}, {"commits", "check"}, {"release", "create", "--version", "1.0.0"}, {"tools", "install"}} {
		if _, _, err := arixRun(t, args...); !errors.As(err, &ue) {
			t.Errorf("%v: %v, want a usage error", args, err)
		}
	}
}

func TestEmbeddedLock(t *testing.T) {
	lock, err := tools.ParseLock(arix.ToolsLock)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range lock.Names() {
		for _, p := range lock.Tools[name].Built() {
			if lock.Tools[name].SHA256[p] == "" {
				t.Errorf("%s has no sha256 for %s", name, p)
			}
		}
	}
}
