// Package release picks the version to release and publishes the GitHub release.
package release

import (
	"fmt"
	"os"
	"os/exec"

	"github.com/CosminMilica/arix/internal/commits"
	"github.com/CosminMilica/arix/internal/gitx"
)

// Version is forced when given, otherwise the next version from the commits; "" means nothing to release.
// It fails when the version is not X.Y.Z or is already tagged.
func Version(repo gitx.Repo, rules *commits.Rules, forced string) (string, error) {
	v := forced
	if v == "" {
		next, err := rules.Next(repo)
		if err != nil {
			return "", err
		}
		v = next
	}
	if v == "" {
		return "", nil
	}
	if !commits.IsVersion(v) {
		return "", fmt.Errorf("%s is not X.Y.Z", v)
	}
	exists, err := repo.TagExists("v" + v)
	if err != nil {
		return "", err
	}
	if exists {
		return "", fmt.Errorf("v%s is already released", v)
	}
	return v, nil
}

// Create tags target as v<version> and publishes the release with generated notes and the given files,
// through the gh CLI (GH_TOKEN and GH_REPO come from the environment).
func Create(dir, version, target string, files []string) error {
	if !commits.IsVersion(version) {
		return fmt.Errorf("%s is not X.Y.Z", version)
	}
	if target == "" {
		return fmt.Errorf("a target commit is required")
	}
	tag := "v" + version
	args := append([]string{"release", "create", tag, "--target", target, "--title", tag, "--generate-notes", "--"}, files...)
	cmd := exec.Command("gh", args...)
	cmd.Dir = dir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("gh release create %s: %w", tag, err)
	}
	return nil
}
