// Package project resolves the units of a repository with their settings from arix.yaml.
package project

import (
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/CosminMilica/arix/internal/config"
	"github.com/CosminMilica/arix/internal/detect"
)

type Unit struct {
	ID       string
	Path     string
	Lang     string
	Settings config.Unit
}

// Name is the unit's last path element, or the repository's for the root.
func (u Unit) Name(repo string) string {
	if u.Path == "." {
		return repo
	}
	return path.Base(u.Path)
}

// Resolve lists the units with the settings of every arix.yaml key that matches them, globs first and
// exact paths last, so an exact path overrides a glob.
func Resolve(root string, cfg *config.Config) ([]Unit, error) {
	found, err := detect.Units(root, cfg)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(cfg.Units))
	for k := range cfg.Units {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		gi, gj := detect.IsGlob(keys[i]), detect.IsGlob(keys[j])
		if gi != gj {
			return gi
		}
		return keys[i] < keys[j]
	})
	paths := map[string]int{}
	for _, u := range found {
		paths[u.Path]++
	}
	units := make([]Unit, 0, len(found))
	for _, d := range found {
		u := Unit{Path: d.Path, Lang: d.Lang, ID: slug(d.Path)}
		if paths[d.Path] > 1 {
			u.ID += "-" + d.Lang
		}
		for _, k := range keys {
			if ok, _ := path.Match(k, d.Path); ok {
				u.Settings = merge(u.Settings, cfg.Units[k])
			}
		}
		units = append(units, u)
	}
	return units, nil
}

func merge(base, over config.Unit) config.Unit {
	pick := func(a, b *config.Step) *config.Step {
		if b != nil {
			return b
		}
		return a
	}
	base.Install = pick(base.Install, over.Install)
	base.Lint = pick(base.Lint, over.Lint)
	base.Build = pick(base.Build, over.Build)
	base.Test = pick(base.Test, over.Test)
	base.Audit = pick(base.Audit, over.Audit)
	if over.Lang != "" {
		base.Lang = over.Lang
	}
	if over.Runner != "" {
		base.Runner = over.Runner
	}
	if over.Timeout != 0 {
		base.Timeout = over.Timeout
	}
	if len(over.Env) > 0 {
		env := map[string]string{}
		for k, v := range base.Env {
			env[k] = v
		}
		for k, v := range over.Env {
			env[k] = v
		}
		base.Env = env
	}
	base.Services = union(base.Services, over.Services)
	base.Setup = union(base.Setup, over.Setup)
	base.Paths = union(base.Paths, over.Paths)
	return base
}

func union(a, b []string) []string {
	out := slices.Clone(a)
	for _, s := range b {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

var nonID = regexp.MustCompile(`[^a-z0-9]+`)

func slug(p string) string {
	if p == "." {
		return "root"
	}
	return Slug(p)
}

// Slug makes s usable as a job id and an artifact name.
func Slug(s string) string {
	return strings.Trim(nonID.ReplaceAllString(strings.ToLower(s), "-"), "-")
}
