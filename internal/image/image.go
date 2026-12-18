// Package image builds, checks, signs and tags the container images of a plan with docker buildx, trivy,
// syft and cosign.
package image

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/CosminMilica/arix/internal/config"
	"github.com/CosminMilica/arix/internal/gha"
	"github.com/CosminMilica/arix/internal/plan"
)

// vulnExit is trivy's exit code for a vulnerability, apart from its own errors (1).
const vulnExit = 3

// Builder is the buildx builder arix uses; the docker driver cannot push by digest with OCI media types.
const Builder = "arix"

type Tool struct {
	Root   string
	Stdout io.Writer
	Stderr io.Writer
}

func (t *Tool) cmd(ctx context.Context, name string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, name, args...)
	c.Dir = t.Root
	c.Stdout = t.Stdout
	c.Stderr = t.Stderr
	return c
}

func (t *Tool) run(ctx context.Context, name string, args ...string) error {
	fmt.Fprintf(t.Stdout, "+ %s %s\n", name, strings.Join(args, " "))
	if err := t.cmd(ctx, name, args...).Run(); err != nil {
		return fmt.Errorf("%s %s: %w", name, args[0], err)
	}
	return nil
}

func (t *Tool) output(ctx context.Context, name string, args ...string) (string, error) {
	c := t.cmd(ctx, name, args...)
	var out bytes.Buffer
	c.Stdout = &out
	if err := c.Run(); err != nil {
		return "", fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return strings.TrimSpace(out.String()), nil
}

func (t *Tool) path(rel string) string {
	return filepath.Join(t.Root, filepath.FromSlash(rel))
}

func (t *Tool) write(rel, content string) error {
	p := t.path(rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(content), 0o644)
}

func (t *Tool) read(rel string) (string, error) {
	data, err := os.ReadFile(t.path(rel))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

func flags(name string, m map[string]string) []string {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		out = append(out, name, k+"="+m[k])
	}
	return out
}

// Build pushes the image for one platform by digest only, and records the digest for the publish job.
// Its layers are cached in the image's repository, under a buildcache tag per architecture.
func (t *Tool) Build(ctx context.Context, img *plan.Image, platform string) error {
	if !slices.Contains(img.Platforms, platform) {
		return fmt.Errorf("image %s is not built for %s", img.Name, platform)
	}
	if _, err := t.output(ctx, "docker", "buildx", "inspect", Builder); err != nil {
		if err := t.run(ctx, "docker", "buildx", "create", "--name", Builder, "--driver", "docker-container"); err != nil {
			return err
		}
	}
	meta, err := os.CreateTemp("", "arix-build-*.json")
	if err != nil {
		return err
	}
	meta.Close()
	defer os.Remove(meta.Name())
	cache := img.Repo + ":buildcache-" + plan.Arch(platform)
	args := []string{"buildx", "build", "--builder", Builder, "--platform", platform, "--file", img.File,
		"--provenance=false", "--sbom=false", "--metadata-file", meta.Name(),
		"--output", "type=image,name=" + img.Repo + ",push-by-digest=true,name-canonical=true,push=true,oci-mediatypes=true",
		"--cache-from", "type=registry,ref=" + cache,
		"--cache-to", "type=registry,ref=" + cache + ",mode=max,image-manifest=true,oci-mediatypes=true,ignore-error=true"}
	args = append(args, flags("--build-context", img.Contexts)...)
	args = append(args, flags("--build-arg", img.Args)...)
	args = append(args, flags("--label", img.Labels)...)
	args = append(args, img.Context)
	if err := t.run(ctx, "docker", args...); err != nil {
		return err
	}
	data, err := os.ReadFile(meta.Name())
	if err != nil {
		return err
	}
	var m struct {
		Digest string `json:"containerimage.digest"`
	}
	if err := json.Unmarshal(data, &m); err != nil || !strings.HasPrefix(m.Digest, "sha256:") {
		return fmt.Errorf("no image digest in the buildx metadata: %s", data)
	}
	fmt.Fprintf(t.Stdout, "%s %s: %s@%s\n", img.Name, platform, img.Repo, m.Digest)
	return t.write(img.DigestFile(platform), m.Digest)
}

// Publish merges the platforms into one image under its first tag, then gates it on trivy, writes an
// SBOM per platform and signs it with cosign. It returns the digest of the merged image.
func (t *Tool) Publish(ctx context.Context, img *plan.Image) (string, error) {
	digests := map[string]string{}
	var refs []string
	for _, pl := range img.Platforms {
		d, err := t.read(img.DigestFile(pl))
		if err != nil {
			return "", fmt.Errorf("%s %s was not built: %w", img.Name, pl, err)
		}
		digests[pl] = d
		refs = append(refs, img.Repo+"@"+d)
	}
	first := img.Repo + ":" + img.Tags[0]
	args := []string{"buildx", "imagetools", "create", "--tag", first}
	for _, k := range slices.Sorted(maps.Keys(img.Labels)) {
		args = append(args, "--annotation", "index:"+k+"="+img.Labels[k])
	}
	if err := t.run(ctx, "docker", append(args, refs...)...); err != nil {
		return "", err
	}
	digest, err := t.output(ctx, "docker", "buildx", "imagetools", "inspect", first, "--format", "{{.Manifest.Digest}}")
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(digest, "sha256:") {
		return "", fmt.Errorf("%s: unexpected digest %q", first, digest)
	}
	ref := img.Repo + "@" + digest

	var vulnerable []string
	for _, pl := range img.Platforms {
		err := t.run(ctx, "trivy", "image", "--quiet", "--image-src", "remote", "--scanners", "vuln",
			"--severity", trivySeverities(img.Severity), "--ignore-unfixed", "--exit-code", fmt.Sprint(vulnExit), "--platform", pl, ref)
		var exit *exec.ExitError
		switch {
		case errors.As(err, &exit) && exit.ExitCode() == vulnExit:
			vulnerable = append(vulnerable, pl)
		case err != nil:
			return "", err
		}
	}
	if len(vulnerable) > 0 {
		return "", fmt.Errorf("%s has a fixable critical vulnerability on %s: not signed or tagged", ref, strings.Join(vulnerable, ", "))
	}
	for _, pl := range img.Platforms {
		sbom := t.path(img.SBOMFile(pl))
		if err := os.MkdirAll(filepath.Dir(sbom), 0o755); err != nil {
			return "", err
		}
		if err := t.run(ctx, "syft", "scan", "--quiet", "--platform", pl, "-o", "spdx-json="+sbom, "registry:"+ref); err != nil {
			return "", err
		}
	}
	if err := t.run(ctx, "cosign", "sign", "--yes", "--recursive", ref); err != nil {
		return "", err
	}
	for _, pl := range img.Platforms {
		if err := t.run(ctx, "cosign", "attest", "--yes", "--type", "spdxjson",
			"--predicate", t.path(img.SBOMFile(pl)), img.Repo+"@"+digests[pl]); err != nil {
			return "", err
		}
	}
	if err := t.write(img.IndexFile(), digest); err != nil {
		return "", err
	}
	summary := fmt.Sprintf("**%s** `%s`\n\n%s; tags %s\n", img.Name, ref, strings.Join(img.Platforms, ", "), strings.Join(img.Tags, ", "))
	if err := t.write(img.SummaryFile(), summary); err != nil {
		return "", err
	}
	for _, err := range []error{gha.SetOutput("subject", img.Repo), gha.SetOutput("digest", digest)} {
		if err != nil {
			return "", err
		}
	}
	return digest, nil
}

// Tag adds the image's other tags to the published digest, without rebuilding, and checks that each
// tag ends up on that digest.
func (t *Tool) Tag(ctx context.Context, img *plan.Image) error {
	digest, err := t.read(img.IndexFile())
	if err != nil {
		return fmt.Errorf("%s was not published: %w", img.Name, err)
	}
	for _, tag := range img.Tags[1:] {
		ref := img.Repo + ":" + tag
		if err := t.run(ctx, "docker", "buildx", "imagetools", "create", "--tag", ref, img.Repo+"@"+digest); err != nil {
			return err
		}
		got, err := t.output(ctx, "docker", "buildx", "imagetools", "inspect", ref, "--format", "{{.Manifest.Digest}}")
		if err != nil {
			return err
		}
		if got != digest {
			return fmt.Errorf("%s is %s, want %s", ref, got, digest)
		}
		fmt.Fprintf(t.Stdout, "%s -> %s\n", ref, digest)
	}
	return nil
}

// trivySeverities are min and the severities above it, as trivy's --severity takes them.
func trivySeverities(min string) string {
	if min == "" {
		min = config.DefaultSeverity
	}
	i := max(slices.Index(config.Severities, min), 0)
	return strings.ToUpper(strings.Join(config.Severities[i:], ","))
}
