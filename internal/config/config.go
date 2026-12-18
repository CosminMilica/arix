// Package config loads and validates arix.yaml.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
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
)

const (
	DefaultScope     = `[^)]+`
	DefaultMaxHeader = 100
)

type Config struct {
	Version int             `yaml:"version"`
	Commits Commits         `yaml:"commits"`
	Ignore  []string        `yaml:"ignore"`
	Units   map[string]Unit `yaml:"units"`
}

type Commits struct {
	Types     []string `yaml:"types"`
	Scope     string   `yaml:"scope"`
	MaxHeader int      `yaml:"max_header"`
}

type Unit struct {
	Lang string `yaml:"lang"`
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
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(p))); err != nil {
			return nil, fmt.Errorf("%s: units.%s: %w", FileName, p, err)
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
}

var typeName = regexp.MustCompile(`^[a-z]+$`)

func (c *Config) validate() error {
	var errs []error
	if c.Version != 1 {
		errs = append(errs, fmt.Errorf("version: must be 1, got %d", c.Version))
	}
	for _, t := range c.Commits.Types {
		if !typeName.MatchString(t) {
			errs = append(errs, fmt.Errorf("commits.types: %q is not a lowercase word", t))
		}
	}
	if _, err := regexp.Compile(c.Commits.Scope); err != nil {
		errs = append(errs, fmt.Errorf("commits.scope: %w", err))
	}
	if c.Commits.MaxHeader < 0 {
		errs = append(errs, fmt.Errorf("commits.max_header: must be positive"))
	}
	for _, g := range c.Ignore {
		if _, err := path.Match(g, ""); err != nil {
			errs = append(errs, fmt.Errorf("ignore: %q: %w", g, err))
		}
	}
	for p, u := range c.Units {
		if p == "" || path.IsAbs(p) || path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") {
			errs = append(errs, fmt.Errorf("units: %q must be a clean path inside the repository", p))
		}
		if u.Lang != "" && !slices.Contains(Languages, u.Lang) {
			errs = append(errs, fmt.Errorf("units.%s.lang: %q is not one of %s", p, u.Lang, strings.Join(Languages, ", ")))
		}
	}
	return errors.Join(errs...)
}
