package image

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CosminMilica/arix/internal/plan"
)

const stubs = `
docker() {
  case "$1 $2" in
    "buildx inspect") exit 1 ;;
    "buildx build")
      while [ $# -gt 0 ]; do
        case "$1" in
          --platform) arch=${2#linux/} ;;
          --metadata-file) meta=$2 ;;
        esac
        shift
      done
      printf '{"containerimage.digest": "sha256:%s"}' "$arch" > "$meta" ;;
    "buildx imagetools") [ "$3" = inspect ] && echo "sha256:index" ;;
  esac
  exit 0
}
trivy() { exit "${TRIVY_EXIT:-0}"; }
syft() {
  for a in "$@"; do case "$a" in spdx-json=*) echo '{}' > "${a#spdx-json=}" ;; esac; done
}
cosign() { :; }
`

// fakeTools puts docker, trivy, syft and cosign stubs on PATH that log each call to the returned file.
func fakeTools(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(bin, "calls.log")
	for _, name := range []string{"docker", "trivy", "syft", "cosign"} {
		script := "#!/bin/bash\n" + stubs + "\necho \"" + name + " $*\" >> " + log + "\n" + name + " \"$@\"\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GITHUB_OUTPUT", filepath.Join(bin, "output"))
	return log
}

func calls(t *testing.T, log string) []string {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func testImage() *plan.Image {
	return &plan.Image{
		Name: "shop-api", Repo: "ghcr.io/o/shop-api", Context: "svc/api", File: "svc/api/Dockerfile",
		Contexts:  map[string]string{"shared": "shared"},
		Args:      map[string]string{"SERVICE": "api"},
		Labels:    map[string]string{"org.opencontainers.image.revision": "abc"},
		Platforms: []string{"linux/amd64", "linux/arm64"},
		Tags:      []string{"sha-abc1234", "edge", "1.2.0"},
		Severity:  "high",
	}
}

func tool(t *testing.T) (*Tool, *bytes.Buffer) {
	var out bytes.Buffer
	return &Tool{Root: t.TempDir(), Stdout: &out, Stderr: &out}, &out
}

func TestBuild(t *testing.T) {
	log := fakeTools(t)
	tl, _ := tool(t)
	img := testImage()
	if err := tl.Build(context.Background(), img, "linux/arm64"); err != nil {
		t.Fatal(err)
	}
	got, err := tl.read(img.DigestFile("linux/arm64"))
	if err != nil || got != "sha256:arm64" {
		t.Fatalf("digest file: %q, %v", got, err)
	}
	c := calls(t, log)
	if len(c) != 3 || c[1] != "docker buildx create --name arix --driver docker-container" {
		t.Fatalf("calls:\n%s", strings.Join(c, "\n"))
	}
	for _, want := range []string{
		"--platform linux/arm64 --file svc/api/Dockerfile --provenance=false --sbom=false",
		"--output type=image,name=ghcr.io/o/shop-api,push-by-digest=true,name-canonical=true,push=true,oci-mediatypes=true",
		"--cache-from type=registry,ref=ghcr.io/o/shop-api:buildcache-arm64 --cache-to type=registry,ref=ghcr.io/o/shop-api:buildcache-arm64,mode=max,",
		"--build-context shared=shared --build-arg SERVICE=api --label org.opencontainers.image.revision=abc svc/api",
	} {
		if !strings.Contains(c[2], want) {
			t.Errorf("build call %q lacks %q", c[2], want)
		}
	}
	if err := tl.Build(context.Background(), img, "linux/s390x"); err == nil {
		t.Error("a platform the image is not built for")
	}
}

func TestPublishAndTag(t *testing.T) {
	log := fakeTools(t)
	tl, _ := tool(t)
	img := testImage()
	for _, pl := range img.Platforms {
		if err := tl.write(img.DigestFile(pl), "sha256:"+plan.Arch(pl)); err != nil {
			t.Fatal(err)
		}
	}
	digest, err := tl.Publish(context.Background(), img)
	if err != nil || digest != "sha256:index" {
		t.Fatalf("publish: %q, %v", digest, err)
	}
	want := []string{
		"docker buildx imagetools create --tag ghcr.io/o/shop-api:sha-abc1234 --annotation index:org.opencontainers.image.revision=abc ghcr.io/o/shop-api@sha256:amd64 ghcr.io/o/shop-api@sha256:arm64",
		"docker buildx imagetools inspect ghcr.io/o/shop-api:sha-abc1234 --format {{.Manifest.Digest}}",
		"trivy image --quiet --image-src remote --scanners vuln --severity HIGH,CRITICAL --ignore-unfixed --exit-code 3 --platform linux/amd64 ghcr.io/o/shop-api@sha256:index",
		"trivy image --quiet --image-src remote --scanners vuln --severity HIGH,CRITICAL --ignore-unfixed --exit-code 3 --platform linux/arm64 ghcr.io/o/shop-api@sha256:index",
		"syft scan --quiet --platform linux/amd64 -o spdx-json=" + tl.path(img.SBOMFile("linux/amd64")) + " registry:ghcr.io/o/shop-api@sha256:index",
		"syft scan --quiet --platform linux/arm64 -o spdx-json=" + tl.path(img.SBOMFile("linux/arm64")) + " registry:ghcr.io/o/shop-api@sha256:index",
		"cosign sign --yes --recursive ghcr.io/o/shop-api@sha256:index",
		"cosign attest --yes --type spdxjson --predicate " + tl.path(img.SBOMFile("linux/amd64")) + " ghcr.io/o/shop-api@sha256:amd64",
		"cosign attest --yes --type spdxjson --predicate " + tl.path(img.SBOMFile("linux/arm64")) + " ghcr.io/o/shop-api@sha256:arm64",
	}
	if got := calls(t, log); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	out, _ := os.ReadFile(os.Getenv("GITHUB_OUTPUT"))
	if !strings.Contains(string(out), "ghcr.io/o/shop-api") || !strings.Contains(string(out), "sha256:index") {
		t.Errorf("outputs: %s", out)
	}

	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	if err := tl.Tag(context.Background(), img); err != nil {
		t.Fatal(err)
	}
	c := calls(t, log)
	if len(c) != 4 || c[0] != "docker buildx imagetools create --tag ghcr.io/o/shop-api:edge ghcr.io/o/shop-api@sha256:index" ||
		!strings.HasPrefix(c[2], "docker buildx imagetools create --tag ghcr.io/o/shop-api:1.2.0 ") {
		t.Fatalf("tag calls:\n%s", strings.Join(c, "\n"))
	}

	if err := tl.write(img.IndexFile(), "sha256:other"); err != nil {
		t.Fatal(err)
	}
	if err := tl.Tag(context.Background(), img); err == nil || !strings.Contains(err.Error(), "want sha256:other") {
		t.Errorf("a tag on another digest: %v", err)
	}
}

func TestPublishGate(t *testing.T) {
	for _, c := range []struct {
		exit, want string
	}{
		{"3", "fixable critical vulnerability on linux/amd64, linux/arm64"},
		{"1", "trivy image"},
	} {
		log := fakeTools(t)
		t.Setenv("TRIVY_EXIT", c.exit)
		tl, _ := tool(t)
		img := testImage()
		for _, pl := range img.Platforms {
			if err := tl.write(img.DigestFile(pl), "sha256:"+plan.Arch(pl)); err != nil {
				t.Fatal(err)
			}
		}
		_, err := tl.Publish(context.Background(), img)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("trivy exit %s: %v, want %q", c.exit, err, c.want)
		}
		if got := strings.Join(calls(t, log), "\n"); strings.Contains(got, "cosign") {
			t.Errorf("trivy exit %s: signed anyway:\n%s", c.exit, got)
		}
	}
}

func TestPublishNeedsEveryPlatform(t *testing.T) {
	fakeTools(t)
	tl, _ := tool(t)
	img := testImage()
	if err := tl.write(img.DigestFile("linux/amd64"), "sha256:amd64"); err != nil {
		t.Fatal(err)
	}
	if _, err := tl.Publish(context.Background(), img); err == nil || !strings.Contains(err.Error(), "linux/arm64 was not built") {
		t.Errorf("missing platform: %v", err)
	}
}

func TestPublishChart(t *testing.T) {
	log := fakeTools(t)
	bin := filepath.Dir(log)
	helm := "#!/bin/bash\necho \"helm $*\" >> " + log + `
case "$1" in
  package) mkdir -p "$8" && touch "$8/$(basename "$2")-$4.tgz" ;;
  push) echo "Pushed: x"; echo "Digest: sha256:` + strings.Repeat("ab", 32) + `" ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "helm"), []byte(helm), 0o755); err != nil {
		t.Fatal(err)
	}
	tl, _ := tool(t)
	c := &plan.Chart{Name: "shop", Path: "deploy/helm/shop", Repo: "ghcr.io/o/charts"}
	digest, err := tl.PublishChart(context.Background(), c, "1.2.0")
	if err != nil || digest != "sha256:"+strings.Repeat("ab", 32) {
		t.Fatalf("publish: %q, %v", digest, err)
	}
	want := []string{
		"helm package deploy/helm/shop --version 1.2.0 --app-version 1.2.0 --destination .arix-charts",
		"helm push .arix-charts/shop-1.2.0.tgz oci://ghcr.io/o/charts",
		"cosign sign --yes ghcr.io/o/charts/shop@" + digest,
	}
	if got := calls(t, log); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	out, _ := os.ReadFile(os.Getenv("GITHUB_OUTPUT"))
	if !strings.Contains(string(out), "ghcr.io/o/charts/shop") {
		t.Errorf("outputs: %s", out)
	}

	other := &plan.Chart{Name: "other", Path: "deploy/helm/shop", Repo: "ghcr.io/o/charts"}
	if _, err := tl.PublishChart(context.Background(), other, "1.2.0"); err == nil || !strings.Contains(err.Error(), "named other") {
		t.Errorf("chart name mismatch: %v", err)
	}
}
