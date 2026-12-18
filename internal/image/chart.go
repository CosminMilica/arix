package image

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"

	"github.com/CosminMilica/arix/internal/gha"
	"github.com/CosminMilica/arix/internal/plan"
)

var pushedDigest = regexp.MustCompile(`(?m)^Digest:\s*(sha256:[0-9a-f]{64})\s*$`)

// PublishChart packages the chart at version, pushes it to its OCI repository and signs the pushed
// digest with cosign. It returns the digest.
func (t *Tool) PublishChart(ctx context.Context, c *plan.Chart, version string) (string, error) {
	file := c.File(version)
	if err := os.MkdirAll(t.path(plan.ChartDir), 0o755); err != nil {
		return "", err
	}
	if err := t.run(ctx, "helm", "package", c.Path, "--version", version, "--app-version", version, "--destination", plan.ChartDir); err != nil {
		return "", err
	}
	if _, err := os.Stat(t.path(file)); err != nil {
		return "", fmt.Errorf("helm package did not write %s: is the chart named %s?", file, c.Name)
	}
	fmt.Fprintf(t.Stdout, "+ helm push %s oci://%s\n", file, c.Repo)
	push := exec.CommandContext(ctx, "helm", "push", file, "oci://"+c.Repo)
	push.Dir = t.Root
	out, err := push.CombinedOutput()
	if _, werr := t.Stdout.Write(out); werr != nil {
		return "", werr
	}
	if err != nil {
		return "", fmt.Errorf("helm push: %w", err)
	}
	m := pushedDigest.FindSubmatch(out)
	if m == nil {
		return "", fmt.Errorf("no digest in the helm push output")
	}
	digest := string(m[1])
	subject := c.Repo + "/" + c.Name
	if err := t.run(ctx, "cosign", "sign", "--yes", subject+"@"+digest); err != nil {
		return "", err
	}
	for _, err := range []error{gha.SetOutput("subject", subject), gha.SetOutput("digest", digest)} {
		if err != nil {
			return "", err
		}
	}
	fmt.Fprintf(t.Stdout, "%s@%s\n", subject, strings.TrimSpace(digest))
	return digest, nil
}
