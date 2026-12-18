package plan

import (
	"slices"
	"strings"
	"testing"

	"github.com/CosminMilica/arix/internal/config"
)

const imagesYAML = `version: 1
publish:
  tags: [edge]
  release_tags: [latest]
jobs:
  agent:
    stage: build
    run: make agent
    artifacts: [bin/agent]
images:
  shop-{name}:
    for_each: svc/*
    context: "{path}"
    contexts: {shared: shared}
    args: {SERVICE: "{name}"}
  shop-agent:
    file: deploy/Dockerfile
    needs: [agent]
`

func imageFixture(t *testing.T, yaml string) (string, *config.Config) {
	t.Helper()
	root := repo(t, map[string]string{
		"svc/alpha/go.mod": "module a\n\ngo 1.27\n",
		"svc/beta/go.mod":  "module b\n\ngo 1.27\n",
		"arix.yaml":        yaml,
	})
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	return root, cfg
}

const sha = "0123456789abcdef0123456789abcdef01234567"

func TestImages(t *testing.T) {
	root, cfg := imageFixture(t, imagesYAML)
	p, err := Build(root, cfg, nil, Options{Publish: true, Main: true, Version: "1.4.2", SHA: sha, Owner: "CosminMilica", Source: "https://github.com/CosminMilica/shop"})
	if err != nil {
		t.Fatal(err)
	}
	var images []string
	for _, j := range p.Jobs {
		if j.Stage == "publish" || j.Stage == "images" {
			images = append(images, j.Stage+" "+j.ID+" "+j.Runner)
		}
	}
	want := []string{
		"publish image-shop-agent-amd64 ubuntu-latest",
		"publish image-shop-agent-arm64 ubuntu-24.04-arm",
		"publish image-shop-alpha-amd64 ubuntu-latest",
		"publish image-shop-alpha-arm64 ubuntu-24.04-arm",
		"publish image-shop-beta-amd64 ubuntu-latest",
		"publish image-shop-beta-arm64 ubuntu-24.04-arm",
		"images image-shop-agent ubuntu-latest",
		"images image-shop-alpha ubuntu-latest",
		"images image-shop-beta ubuntu-latest",
	}
	if !slices.Equal(images, want) {
		t.Fatalf("image jobs:\n%s\nwant\n%s", strings.Join(images, "\n"), strings.Join(want, "\n"))
	}
	img, err := p.Image("shop-alpha")
	if err != nil {
		t.Fatal(err)
	}
	if img.Repo != "ghcr.io/cosminmilica/shop-alpha" || img.Context != "svc/alpha" || img.File != "svc/alpha/Dockerfile" {
		t.Errorf("image: %+v", img)
	}
	if img.Args["SERVICE"] != "alpha" || img.Contexts["shared"] != "shared" {
		t.Errorf("args %v, contexts %v", img.Args, img.Contexts)
	}
	if got, want := img.Tags, []string{"sha-0123456", "edge", "1.4.2", "1.4", "latest"}; !slices.Equal(got, want) {
		t.Errorf("tags %v, want %v", got, want)
	}
	if img.Labels["org.opencontainers.image.version"] != "1.4.2" || img.Labels["org.opencontainers.image.source"] != "https://github.com/CosminMilica/shop" {
		t.Errorf("labels %v", img.Labels)
	}

	build, _ := p.Job("image-shop-agent-arm64")
	if !slices.Equal(build.Needs, []string{"agent"}) || !p.NeedsArtifacts(build) || build.Registry != "ghcr.io" {
		t.Errorf("agent build: needs %v, registry %q", build.Needs, build.Registry)
	}
	if build.Steps[0].Run != "arix image build 'shop-agent' linux/arm64" {
		t.Errorf("build step %q", build.Steps[0].Run)
	}
	pub, _ := p.Job("image-shop-agent")
	if pub.Image != "shop-agent" || !p.NeedsArtifacts(pub) || !slices.Equal(pub.Tools, ImageTools) ||
		pub.Outputs["digest"] != ".arix-images/shop-agent/index.digest" || img.Severity != "high" {
		t.Errorf("publish job: %+v", pub)
	}
	stages, err := p.Stages(testLock)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stages["images"], `"image":"shop-agent"`) || !strings.Contains(stages["publish"], `"registry":"ghcr.io"`) {
		t.Errorf("matrices: %v", stages)
	}
}

func TestImageTags(t *testing.T) {
	root, cfg := imageFixture(t, imagesYAML)
	for _, c := range []struct {
		name string
		o    Options
		want []string
	}{
		{"branch", Options{}, []string{"sha-0123456"}},
		{"main", Options{Main: true}, []string{"sha-0123456", "edge"}},
		{"release", Options{Main: true, Version: "2.0.0"}, []string{"sha-0123456", "edge", "2.0.0", "2.0", "latest"}},
	} {
		c.o.Publish, c.o.SHA, c.o.Owner = true, sha, "o"
		p, err := Build(root, cfg, nil, c.o)
		if err != nil {
			t.Fatal(err)
		}
		if got := p.Images[0].Tags; !slices.Equal(got, c.want) {
			t.Errorf("%s: tags %v, want %v", c.name, got, c.want)
		}
	}
}

func TestImagesSkipped(t *testing.T) {
	root, cfg := imageFixture(t, imagesYAML)
	p, err := Build(root, cfg, nil, Options{SHA: sha, Owner: "o"})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Images) != 0 || slices.ContainsFunc(p.Jobs, func(j Job) bool { return j.Stage == "publish" || j.Stage == "images" }) {
		t.Errorf("without publish: %v", ids(p))
	}

	root, cfg = imageFixture(t, strings.Replace(imagesYAML, "  tags: [edge]", "  tags: [edge]\n  release_only: true", 1))
	p, err = Build(root, cfg, nil, Options{Publish: true, Main: true, SHA: sha, Owner: "o"})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Images) != 0 {
		t.Errorf("release_only without a release: %v", ids(p))
	}
	p, err = Build(root, cfg, nil, Options{Publish: true, Main: true, Version: "1.0.0", SHA: sha, Owner: "o"})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Images) != 3 {
		t.Errorf("release_only with a release: %d images", len(p.Images))
	}
}

func TestImagesNeedRegistry(t *testing.T) {
	root, cfg := imageFixture(t, imagesYAML)
	if _, err := Build(root, cfg, nil, Options{Publish: true, SHA: sha}); err == nil || !strings.Contains(err.Error(), "publish.registry") {
		t.Errorf("no owner: %v", err)
	}
	cfg.Publish.Registry = "registry.example.com/team"
	p, err := Build(root, cfg, nil, Options{Publish: true, SHA: sha})
	if err != nil {
		t.Fatal(err)
	}
	if p.Images[0].Repo != "registry.example.com/team/shop-agent" || p.Images[0].Registry() != "registry.example.com" {
		t.Errorf("repo %s", p.Images[0].Repo)
	}
}

func TestRelease(t *testing.T) {
	yaml := imagesYAML + `charts:
  shop:
    path: deploy/helm/shop
`
	yaml = strings.Replace(yaml, "  release_tags: [latest]", "  release_tags: [latest]\n  environment: release\n  assets: [dist/*]", 1)
	root, cfg := imageFixture(t, yaml)

	p, err := Build(root, cfg, nil, Options{Publish: true, Main: true, SHA: sha, Owner: "o"})
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(p.Jobs, func(j Job) bool { return j.Stage == "release" || strings.HasPrefix(j.ID, "chart-") }) || p.Environment != "" {
		t.Fatalf("no release: %v, environment %q", ids(p), p.Environment)
	}

	p, err = Build(root, cfg, nil, Options{Publish: true, Main: true, Version: "1.2.0", SHA: sha, Owner: "o"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Environment != "release" {
		t.Errorf("environment %q", p.Environment)
	}
	chart, err := p.Job("chart-shop")
	if err != nil {
		t.Fatal(err)
	}
	if chart.Stage != "images" || !chart.Attest || chart.Registry != "ghcr.io" || chart.Steps[0].Run != "arix chart publish 'shop'" {
		t.Errorf("chart job: %+v", chart)
	}
	if c, _ := p.Chart("shop"); c == nil || c.Repo != "ghcr.io/o/charts" || c.File("1.2.0") != ".arix-charts/shop-1.2.0.tgz" {
		t.Errorf("chart: %+v", c)
	}
	rel, err := p.Job("release")
	if err != nil {
		t.Fatal(err)
	}
	if rel.Stage != "release" || !rel.Release || rel.Name != "release v1.2.0" || !p.NeedsArtifacts(rel) {
		t.Errorf("release job: %+v", rel)
	}
	for _, g := range []string{"agent", "image shop-alpha", "chart shop"} {
		if !slices.Contains(rel.Needs, g) {
			t.Errorf("release needs %v, want %s", rel.Needs, g)
		}
	}
	if want := []string{"dist/*", ".arix-images/sbom/*.spdx.json", ".arix-charts/shop-1.2.0.tgz"}; !slices.Equal(p.Assets, want) {
		t.Errorf("assets %v, want %v", p.Assets, want)
	}
	if last := p.Jobs[len(p.Jobs)-1]; last.ID != "release" {
		t.Errorf("last job %s", last.ID)
	}
}
