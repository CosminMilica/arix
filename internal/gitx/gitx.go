// Package gitx runs git in a repository.
package gitx

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

type Repo struct {
	Dir string
}

func (r Repo) Run(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = r.Dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.String(), nil
}

// TagExists reports whether refs/tags/<tag> exists.
func (r Repo) TagExists(tag string) (bool, error) {
	cmd := exec.Command("git", "rev-parse", "-q", "--verify", "refs/tags/"+tag)
	cmd.Dir = r.Dir
	err := cmd.Run()
	if err == nil {
		return true, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return false, fmt.Errorf("git rev-parse refs/tags/%s: %w", tag, err)
}

// LastTag is the nearest tag reachable from HEAD that matches pattern, or "" when there is none.
func (r Repo) LastTag(pattern string) (string, error) {
	cmd := exec.Command("git", "describe", "--tags", "--abbrev=0", "--match", pattern)
	cmd.Dir = r.Dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := stderr.String()
		if strings.Contains(msg, "No names found") || strings.Contains(msg, "No tags can describe") ||
			strings.Contains(msg, "cannot describe") {
			return "", nil
		}
		return "", fmt.Errorf("git describe: %s", strings.TrimSpace(msg))
	}
	return strings.TrimSpace(stdout.String()), nil
}
