package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/CosminMilica/arix/internal/plan"
)

var (
	goDirective = regexp.MustCompile(`(?m)^(go|toolchain)\s+(?:go)?(\S+)`)
	leadingNum  = regexp.MustCompile(`^v?(\d+)`)
)

// toolchainWarnings tells, once per difference, where this machine's Go or Node is not the version CI sets
// up for the job, so a local run that differs from CI says why.
func toolchainWarnings(dir string, j *plan.Job, seen map[string]bool, stderr io.Writer) {
	warn := func(msg string) {
		if !seen[msg] {
			seen[msg] = true
			fmt.Fprintf(stderr, "warning: %s\n", msg)
		}
	}
	if j.Setup.Go != "" {
		if want := goWant(filepath.Join(dir, filepath.FromSlash(j.Setup.Go))); want != "" {
			have, err := output(filepath.Join(dir, filepath.FromSlash(filepath.Dir(j.Setup.Go))), "go", "env", "GOVERSION")
			have = strings.TrimPrefix(have, "go")
			switch {
			case err != nil:
				warn(fmt.Sprintf("CI uses Go %s; there is no go here", want))
			case have != want && !strings.HasPrefix(have, want+"."):
				warn(fmt.Sprintf("CI uses Go %s (%s), here go is %s", want, j.Setup.Go, have))
			}
		}
	}
	if m := leadingNum.FindStringSubmatch(j.Setup.Node); m != nil {
		have, err := output(dir, "node", "--version")
		switch {
		case err != nil:
			warn(fmt.Sprintf("CI uses Node %s; there is no node here", j.Setup.Node))
		case leadingNum.FindStringSubmatch(have) == nil || leadingNum.FindStringSubmatch(have)[1] != m[1]:
			warn(fmt.Sprintf("CI uses Node %s, here node is %s", j.Setup.Node, have))
		}
	}
}

// goWant is the Go version setup-go installs for go.mod: its toolchain line, else its go line.
func goWant(goMod string) string {
	data, err := os.ReadFile(goMod)
	if err != nil {
		return ""
	}
	want := ""
	for _, m := range goDirective.FindAllStringSubmatch(string(data), -1) {
		if m[1] == "toolchain" || want == "" {
			want = m[2]
		}
	}
	return want
}

func output(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}
