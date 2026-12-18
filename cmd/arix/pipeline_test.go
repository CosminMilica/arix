package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/CosminMilica/arix/internal/gitx"
	"github.com/CosminMilica/arix/internal/lang"
	"github.com/CosminMilica/arix/internal/plan"
)

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestLocalChanges(t *testing.T) {
	dir := repo(t)
	write(t, filepath.Join(dir, ".gitignore"), "ignored.txt\n")
	write(t, filepath.Join(dir, "base.txt"), "a\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "feat: base")
	git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	write(t, filepath.Join(dir, "committed.txt"), "c\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "feat: on the branch")
	write(t, filepath.Join(dir, "staged.txt"), "s\n")
	git(t, dir, "add", "staged.txt")
	write(t, filepath.Join(dir, "base.txt"), "b\n")
	write(t, filepath.Join(dir, "untracked.txt"), "u\n")
	write(t, filepath.Join(dir, "ignored.txt"), "i\n")
	write(t, filepath.Join(dir, ".arix-security", "go.sarif"), "{}\n")

	var stderr bytes.Buffer
	got, base, err := localChanges(gitx.Repo{Dir: dir}, "", false, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"base.txt", "committed.txt", "staged.txt", "untracked.txt"}; !slices.Equal(got, want) {
		t.Errorf("changes %v, want %v", got, want)
	}
	if len(base) != 40 || !strings.Contains(stderr.String(), "where this branch left origin/main") {
		t.Errorf("stderr %q", stderr.String())
	}

	if got, _, err := localChanges(gitx.Repo{Dir: dir}, "HEAD", false, &stderr); err != nil || !slices.Equal(got, []string{"base.txt", "staged.txt", "untracked.txt"}) {
		t.Errorf("against HEAD: %v, %v", got, err)
	}
	if got, _, err := localChanges(gitx.Repo{Dir: dir}, "", true, &stderr); err != nil || got != nil {
		t.Errorf("--all: %v, %v", got, err)
	}
	git(t, dir, "update-ref", "-d", "refs/remotes/origin/main")
	if _, _, err := localChanges(gitx.Repo{Dir: dir}, "", false, &stderr); err == nil || !strings.Contains(err.Error(), "--all") {
		t.Errorf("without origin/main: %v", err)
	}
}

func TestToolchainWarnings(t *testing.T) {
	dir := t.TempDir()
	bin := t.TempDir()
	write(t, filepath.Join(dir, "svc", "go.mod"), "module x\n\ngo 1.27\n\ntoolchain go1.27.5\n")
	write(t, filepath.Join(bin, "go"), "#!/bin/sh\necho go1.26.3\n")
	write(t, filepath.Join(bin, "node"), "#!/bin/sh\necho v24.1.0\n")
	t.Setenv("PATH", bin)

	seen := map[string]bool{}
	var stderr bytes.Buffer
	j := &plan.Job{Setup: lang.Setup{Go: "svc/go.mod", Node: "24"}}
	toolchainWarnings(dir, j, seen, &stderr)
	toolchainWarnings(dir, j, seen, &stderr)
	if got, want := stderr.String(), "warning: CI uses Go 1.27.5 (svc/go.mod), here go is 1.26.3\n"; got != want {
		t.Errorf("warnings %q, want %q", got, want)
	}

	stderr.Reset()
	write(t, filepath.Join(bin, "go"), "#!/bin/sh\necho go1.27.5\n")
	toolchainWarnings(dir, &plan.Job{Setup: lang.Setup{Go: "svc/go.mod", Node: "22"}}, map[string]bool{}, &stderr)
	if got, want := stderr.String(), "warning: CI uses Node 22, here node is v24.1.0\n"; got != want {
		t.Errorf("warnings %q, want %q", got, want)
	}

	stderr.Reset()
	t.Setenv("PATH", t.TempDir())
	toolchainWarnings(dir, j, map[string]bool{}, &stderr)
	if !strings.Contains(stderr.String(), "there is no go here") || !strings.Contains(stderr.String(), "there is no node here") {
		t.Errorf("missing toolchains: %q", stderr.String())
	}
}
