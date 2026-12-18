package plan

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/CosminMilica/arix/internal/config"
	"github.com/CosminMilica/arix/internal/project"
)

// Stages are the stages of a run: those of arix.yaml, then images, where each image pushed for every
// platform in publish is merged, scanned, signed and tagged.
var Stages = slices.Concat(config.Stages, []string{"images"})

func StageIndex(stage string) int {
	return slices.Index(Stages, stage)
}

// ImageDir holds what the image jobs hand on: the digest of each platform, the index digest and the SBOMs.
const ImageDir = ".arix-images"

var ImageTools = []string{"cosign", "syft", "trivy"}

var archRunners = map[string]string{"amd64": "ubuntu-latest", "arm64": "ubuntu-24.04-arm"}

type Image struct {
	Name      string            `json:"name"`
	Repo      string            `json:"repo"`
	Context   string            `json:"context"`
	File      string            `json:"file"`
	Contexts  map[string]string `json:"contexts,omitempty"`
	Args      map[string]string `json:"args,omitempty"`
	Labels    map[string]string `json:"labels"`
	Platforms []string          `json:"platforms"`
	// Tags: the first is pushed with the merged image, the rest only once it is scanned, signed and attested.
	Tags []string `json:"tags"`
}

func (i *Image) Slug() string { return project.Slug(i.Name) }

func (i *Image) DigestFile(platform string) string {
	return path.Join(ImageDir, i.Slug(), Arch(platform)+".digest")
}

func (i *Image) IndexFile() string { return path.Join(ImageDir, i.Slug(), "index.digest") }

func (i *Image) SBOMFile(platform string) string {
	return path.Join(ImageDir, "sbom", i.Slug()+"-"+Arch(platform)+".spdx.json")
}

func (i *Image) SummaryFile() string { return path.Join(ImageDir, i.Slug(), "summary.md") }

// Registry is the host the image is pushed to.
func (i *Image) Registry() string {
	host, _, _ := strings.Cut(i.Repo, "/")
	return host
}

func Arch(platform string) string {
	return strings.TrimPrefix(platform, "linux/")
}

func (p *Plan) Image(name string) (*Image, error) {
	for i := range p.Images {
		if p.Images[i].Name == name {
			return &p.Images[i], nil
		}
	}
	return nil, fmt.Errorf("no image %q in the plan", name)
}

// buildImages adds the images of arix.yaml to the plan with one job per platform in publish and one job
// per image in images.
func buildImages(p *Plan, cfg *config.Config, units []project.Unit, repo string, o Options) error {
	pub := cfg.Publish
	if len(cfg.Images) == 0 || (pub.ReleaseOnly && o.Version == "") {
		return nil
	}
	reg := pub.Registry
	if reg == "" {
		if o.Owner == "" {
			return fmt.Errorf("publish.registry is not set and the repository owner is unknown")
		}
		reg = "ghcr.io/" + strings.ToLower(o.Owner)
	}
	if len(o.SHA) < 7 {
		return fmt.Errorf("images need the commit SHA")
	}
	tags := []string{"sha-" + o.SHA[:7]}
	if o.Main {
		tags = append(tags, pub.Tags...)
	}
	if o.Version != "" {
		major, rest, _ := strings.Cut(o.Version, ".")
		minor, _, _ := strings.Cut(rest, ".")
		tags = append(tags, o.Version, major+"."+minor)
		tags = append(tags, pub.ReleaseTags...)
	}
	labels := map[string]string{"org.opencontainers.image.revision": o.SHA}
	if o.Source != "" {
		labels["org.opencontainers.image.source"] = o.Source
	}
	if o.Version != "" {
		labels["org.opencontainers.image.version"] = o.Version
	}
	for _, key := range slices.Sorted(maps.Keys(cfg.Images)) {
		def := cfg.Images[key]
		insts := []instance{{vars: map[string]string{}}}
		if def.ForEach != "" {
			insts = unitInstances(def.ForEach, units, repo)
			if len(insts) == 0 {
				return fmt.Errorf("images.%s.for_each: %q matches no unit", key, def.ForEach)
			}
		}
		for _, in := range insts {
			x := func(s string) string { return expand(s, in.vars) }
			ctx := path.Clean(orDefault(x(def.Context), "."))
			img := Image{
				Name:      x(key),
				Context:   ctx,
				File:      path.Clean(orDefault(x(def.File), path.Join(ctx, "Dockerfile"))),
				Contexts:  expandMap(def.Contexts, x),
				Args:      expandMap(def.Args, x),
				Labels:    labels,
				Platforms: pub.Platforms,
				Tags:      dedupe(tags),
			}
			img.Repo = reg + "/" + img.Name
			p.Images = append(p.Images, img)
			builds := "image " + img.Name + " builds"
			timeout := orDefaultInt(def.Timeout, config.ImageTimeout)
			for _, pl := range img.Platforms {
				p.Jobs = append(p.Jobs, Job{
					ID:        "image-" + img.Slug() + "-" + Arch(pl),
					Name:      "image " + img.Name + " " + Arch(pl),
					Stage:     "publish",
					Dir:       ".",
					Steps:     []Step{{Name: "build", Run: "arix image build " + shellQuote(img.Name) + " " + pl}},
					Runner:    archRunners[Arch(pl)],
					Timeout:   timeout,
					Needs:     def.Needs,
					Artifacts: []string{img.DigestFile(pl)},
					Group:     builds,
					Registry:  img.Registry(),
					unit:      in.unit,
				})
			}
			var sboms []string
			for _, pl := range img.Platforms {
				sboms = append(sboms, img.SBOMFile(pl))
			}
			p.Jobs = append(p.Jobs, Job{
				ID:        "image-" + img.Slug(),
				Name:      "image " + img.Name,
				Stage:     "images",
				Dir:       ".",
				Steps:     []Step{{Name: "publish", Run: "arix image publish " + shellQuote(img.Name)}},
				Tools:     ImageTools,
				Runner:    config.DefaultRunner,
				Timeout:   config.ImageTimeout,
				Needs:     []string{builds},
				Artifacts: sboms,
				Summary:   img.SummaryFile(),
				Group:     "image " + img.Name,
				Registry:  img.Registry(),
				Image:     img.Name,
				unit:      in.unit,
			})
		}
	}
	return nil
}

func unitInstances(pattern string, units []project.Unit, repo string) []instance {
	var insts []instance
	for i := range units {
		if ok, _ := path.Match(pattern, units[i].Path); ok {
			u := &units[i]
			insts = append(insts, instance{unit: u, vars: map[string]string{"name": u.Name(repo), "path": u.Path}})
		}
	}
	return insts
}

func expandMap(m map[string]string, x func(string) string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = x(v)
	}
	return out
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
