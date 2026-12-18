// Package config loads and validates arix.yaml.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

const FileName = "arix.yaml"

var (
	DefaultTypes = []string{"build", "chore", "ci", "docs", "feat", "fix", "perf", "refactor", "revert", "style", "test"}
	Languages    = []string{"go", "rust", "python", "node"}
	Stages       = []string{"check", "build", "verify", "publish"}
)

const (
	DefaultScope     = `[^)]+`
	DefaultMaxHeader = 100
	DefaultRunner    = "ubuntu-latest"
	DefaultTimeout   = 15
	ImageTimeout     = 30
)

var DefaultPlatforms = []string{"linux/amd64", "linux/arm64"}

type Config struct {
	Version  int                `yaml:"version"`
	Commits  Commits            `yaml:"commits"`
	Ignore   []string           `yaml:"ignore"`
	Global   []string           `yaml:"global"`
	Units    map[string]Unit    `yaml:"units"`
	Jobs     map[string]Job     `yaml:"jobs"`
	Services map[string]Service `yaml:"services"`
	Gate     Gate               `yaml:"gate"`
	Publish  Publish            `yaml:"publish"`
	Images   map[string]Image   `yaml:"images"`
	Charts   map[string]Chart   `yaml:"charts"`
	Security Security           `yaml:"security"`
}

type Commits struct {
	Types     []string `yaml:"types"`
	Scope     string   `yaml:"scope"`
	MaxHeader int      `yaml:"max_header"`
	// Check is the commits job of a pull request; false turns it off.
	Check *bool `yaml:"check"`
}

// Unit settings apply to every unit whose path matches the key, a path or a glob.
type Unit struct {
	Lang     string            `yaml:"lang"`
	Install  *Step             `yaml:"install"`
	Lint     *Step             `yaml:"lint"`
	Build    *Step             `yaml:"build"`
	Test     *Step             `yaml:"test"`
	Audit    *Step             `yaml:"audit"`
	Env      map[string]string `yaml:"env"`
	Services []string          `yaml:"services"`
	Setup    []string          `yaml:"setup"`
	Paths    []string          `yaml:"paths"`
	Runner   string            `yaml:"runner"`
	Timeout  int               `yaml:"timeout"`
}

// Step is a shell script, or false to skip the step.
type Step struct {
	Run string
	Off bool
}

func (s *Step) UnmarshalYAML(n *yaml.Node) error {
	if n.Tag == "!!bool" {
		var b bool
		if err := n.Decode(&b); err != nil {
			return err
		}
		if b {
			return fmt.Errorf("line %d: a step is a command or false", n.Line)
		}
		s.Off = true
		return nil
	}
	if err := n.Decode(&s.Run); err != nil {
		return err
	}
	if strings.TrimSpace(s.Run) == "" {
		return fmt.Errorf("line %d: a step is a command or false", n.Line)
	}
	return nil
}

// Job is a job of its own. {name}, {path} and the matrix keys are replaced in its strings.
type Job struct {
	Name      string            `yaml:"name"`
	Stage     string            `yaml:"stage"`
	Needs     []string          `yaml:"needs"`
	ForEach   string            `yaml:"for_each"`
	Matrix    Matrix            `yaml:"matrix"`
	Dir       string            `yaml:"dir"`
	Run       string            `yaml:"run"`
	Env       map[string]string `yaml:"env"`
	Services  []string          `yaml:"services"`
	Setup     []string          `yaml:"setup"`
	Runner    string            `yaml:"runner"`
	Timeout   int               `yaml:"timeout"`
	Paths     []string          `yaml:"paths"`
	Artifacts []string          `yaml:"artifacts"`
	Summary   string            `yaml:"summary"`
	// History clones the whole history instead of the last commit.
	History bool `yaml:"history"`
}

// Matrix is a job's variants: a map of keys to values, one job per combination, or a list of the
// combinations themselves.
type Matrix struct {
	Keys []string
	Rows []map[string]string
}

func (m *Matrix) UnmarshalYAML(n *yaml.Node) error {
	var rows []map[string]string
	if n.Kind == yaml.SequenceNode {
		if err := n.Decode(&rows); err != nil {
			return err
		}
	} else {
		var values map[string][]string
		if err := n.Decode(&values); err != nil {
			return err
		}
		rows = []map[string]string{{}}
		for _, k := range slices.Sorted(maps.Keys(values)) {
			if len(values[k]) == 0 {
				return fmt.Errorf("line %d: matrix.%s has no values", n.Line, k)
			}
			var next []map[string]string
			for _, r := range rows {
				for _, v := range values[k] {
					c := maps.Clone(r)
					c[k] = v
					next = append(next, c)
				}
			}
			rows = next
		}
	}
	if len(rows) > 0 {
		m.Keys = slices.Sorted(maps.Keys(rows[0]))
	}
	for _, r := range rows {
		if !slices.Equal(slices.Sorted(maps.Keys(r)), m.Keys) {
			return fmt.Errorf("line %d: every matrix entry needs the keys %s", n.Line, strings.Join(m.Keys, ", "))
		}
	}
	m.Rows = rows
	return nil
}

type Service struct {
	Image  string            `yaml:"image"`
	Env    map[string]string `yaml:"env"`
	Ports  []int             `yaml:"ports"`
	Health string            `yaml:"health"`
}

// Gate is what the final job adds to its table: a script whose output is appended to the summary.
type Gate struct {
	Summary string `yaml:"summary"`
}

// Publish is how images are published: the registry, the platforms and the tags they get.
type Publish struct {
	Registry    string   `yaml:"registry"`
	Platforms   []string `yaml:"platforms"`
	Tags        []string `yaml:"tags"`
	ReleaseTags []string `yaml:"release_tags"`
	ReleaseOnly bool     `yaml:"release_only"`
	// Environment is the GitHub environment a release waits in for approval.
	Environment string `yaml:"environment"`
	// Assets are files the release attaches, from the artifacts of the jobs that leave them.
	Assets []string `yaml:"assets"`
}

// Chart is a Helm chart pushed to <registry>/charts on a release.
type Chart struct {
	Path string `yaml:"path"`
}

type Image struct {
	ForEach  string            `yaml:"for_each"`
	Context  string            `yaml:"context"`
	File     string            `yaml:"file"`
	Contexts map[string]string `yaml:"contexts"`
	Args     map[string]string `yaml:"args"`
	Needs    []string          `yaml:"needs"`
	Timeout  int               `yaml:"timeout"`
}

// Load reads <dir>/arix.yaml; a repository without one gets the defaults.
func Load(dir string) (*Config, error) {
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if errors.Is(err, os.ErrNotExist) {
		cfg := &Config{Version: 1}
		cfg.applyDefaults()
		return cfg, nil
	}
	if err != nil {
		return nil, err
	}
	cfg, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", FileName, err)
	}
	for p := range cfg.Units {
		matches, err := filepath.Glob(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil || len(matches) == 0 {
			return nil, fmt.Errorf("%s: units.%s: no such path", FileName, p)
		}
	}
	return cfg, nil
}

func Parse(data []byte) (*Config, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var cfg Config
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	cfg.applyDefaults()
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (c *Config) applyDefaults() {
	if len(c.Commits.Types) == 0 {
		c.Commits.Types = slices.Clone(DefaultTypes)
	}
	if c.Commits.Scope == "" {
		c.Commits.Scope = DefaultScope
	}
	if c.Commits.MaxHeader == 0 {
		c.Commits.MaxHeader = DefaultMaxHeader
	}
	if len(c.Publish.Platforms) == 0 {
		c.Publish.Platforms = slices.Clone(DefaultPlatforms)
	}
	c.Security.applyDefaults()
	for name, j := range c.Jobs {
		if j.Stage == "" {
			j.Stage = "verify"
		}
		if j.Name == "" {
			j.Name = name
		}
		c.Jobs[name] = j
	}
}

var (
	typeName  = regexp.MustCompile(`^[a-z]+$`)
	idName    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	imageName = regexp.MustCompile(`^[a-z0-9]+([._/-][a-z0-9]+)*$`)
	tagName   = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	registry  = regexp.MustCompile(`^[a-z0-9.-]+(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)*$`)
)

func StageIndex(stage string) int {
	return slices.Index(Stages, stage)
}

func (c *Config) validate() error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if c.Version != 1 {
		add("version: must be 1, got %d", c.Version)
	}
	for _, t := range c.Commits.Types {
		if !typeName.MatchString(t) {
			add("commits.types: %q is not a lowercase word", t)
		}
	}
	if _, err := regexp.Compile(c.Commits.Scope); err != nil {
		add("commits.scope: %w", err)
	}
	if c.Commits.MaxHeader < 0 {
		add("commits.max_header: must be positive")
	}
	for _, list := range [][]string{c.Ignore, c.Global} {
		for _, g := range list {
			if _, err := path.Match(g, ""); err != nil {
				add("ignore/global: %q: %w", g, err)
			}
		}
	}
	for p, u := range c.Units {
		if !cleanPath(p) {
			add("units: %q must be a clean path or glob inside the repository", p)
		} else if _, err := path.Match(p, ""); err != nil {
			add("units: %q: %w", p, err)
		}
		if u.Lang != "" && !slices.Contains(Languages, u.Lang) {
			add("units.%s.lang: %q is not one of %s", p, u.Lang, strings.Join(Languages, ", "))
		}
		if u.Timeout < 0 {
			add("units.%s.timeout: must be positive minutes", p)
		}
		errs = append(errs, c.checkServices("units."+p, u.Services)...)
	}
	for name, j := range c.Jobs {
		where := "jobs." + name
		if !idName.MatchString(name) {
			add("%s: the name must be lowercase letters, digits and dashes", where)
		}
		if StageIndex(j.Stage) < 0 {
			add("%s.stage: %q is not one of %s", where, j.Stage, strings.Join(Stages, ", "))
		}
		if strings.TrimSpace(j.Run) == "" {
			add("%s.run: is required", where)
		}
		if j.Timeout < 0 {
			add("%s.timeout: must be positive minutes", where)
		}
		if j.ForEach != "" {
			if _, err := path.Match(j.ForEach, ""); err != nil {
				add("%s.for_each: %w", where, err)
			}
		}
		for _, k := range j.Matrix.Keys {
			if !idName.MatchString(k) {
				add("%s.matrix.%s: keys are lowercase letters, digits and dashes", where, k)
			}
		}
		for _, n := range j.Needs {
			dep, ok := c.Jobs[n]
			switch {
			case !ok:
				add("%s.needs: no job %q", where, n)
			case StageIndex(dep.Stage) >= StageIndex(j.Stage):
				add("%s.needs: %s runs in stage %s, which is not before %s", where, n, dep.Stage, j.Stage)
			}
		}
		errs = append(errs, c.checkServices(where, j.Services)...)
	}
	errs = append(errs, c.validateImages()...)
	errs = append(errs, c.Security.validate()...)
	for name, s := range c.Services {
		if !idName.MatchString(name) {
			add("services.%s: the name must be lowercase letters, digits and dashes", name)
		}
		if s.Image == "" {
			add("services.%s.image: is required", name)
		}
	}
	return errors.Join(errs...)
}

func (c *Config) validateImages() []error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	p := c.Publish
	if p.Registry != "" && !registry.MatchString(p.Registry) {
		add("publish.registry: %q is not a lowercase registry/namespace", p.Registry)
	}
	for _, pl := range p.Platforms {
		if !slices.Contains(DefaultPlatforms, pl) {
			add("publish.platforms: %q is not one of %s", pl, strings.Join(DefaultPlatforms, ", "))
		}
	}
	for _, t := range slices.Concat(p.Tags, p.ReleaseTags) {
		if !tagName.MatchString(t) {
			add("publish: %q is not a valid image tag", t)
		}
	}
	for _, a := range p.Assets {
		if _, err := path.Match(a, ""); err != nil || !cleanPath(a) {
			add("publish.assets: %q must be a clean path or glob inside the repository", a)
		}
	}
	for name, ch := range c.Charts {
		if !imageName.MatchString(name) {
			add("charts.%s: the name must be a lowercase chart name", name)
		}
		if !cleanPath(ch.Path) {
			add("charts.%s.path: must be the chart's directory inside the repository", name)
		}
	}
	for name, img := range c.Images {
		where := "images." + name
		if !imageName.MatchString(strings.ReplaceAll(name, "{name}", "x")) {
			add("%s: the name must be a lowercase image name", where)
		}
		if strings.Contains(name, "{") && img.ForEach == "" {
			add("%s: {name} needs for_each", where)
		}
		if img.ForEach != "" {
			if _, err := path.Match(img.ForEach, ""); err != nil {
				add("%s.for_each: %w", where, err)
			}
		}
		if img.Timeout < 0 {
			add("%s.timeout: must be positive minutes", where)
		}
		for _, n := range img.Needs {
			dep, ok := c.Jobs[n]
			switch {
			case !ok:
				add("%s.needs: no job %q", where, n)
			case dep.Stage == "publish":
				add("%s.needs: %s runs in stage publish, as the images do", where, n)
			}
		}
	}
	return errs
}

func (c *Config) checkServices(where string, names []string) []error {
	var errs []error
	for _, s := range names {
		if _, ok := c.Services[s]; !ok {
			errs = append(errs, fmt.Errorf("%s.services: no service %q", where, s))
		}
	}
	return errs
}

func cleanPath(p string) bool {
	return p != "" && !path.IsAbs(p) && path.Clean(p) == p && p != ".." && !strings.HasPrefix(p, "../")
}
