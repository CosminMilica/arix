package config

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

var (
	// Scanners are the security job's scanners, in the order it runs them.
	Scanners   = []string{"secrets", "config", "workflows", "go", "python"}
	Severities = []string{"low", "medium", "high", "critical"}
)

const DefaultSeverity = "high"

// Security is the security job: on unless security: false.
type Security struct {
	Off bool `yaml:"-"`
	// Severity is the lowest severity that fails the job; image scans fail at it too.
	Severity string `yaml:"severity"`
	// Ignore are the paths whose findings are left out.
	Ignore   []string           `yaml:"ignore"`
	Scanners map[string]Scanner `yaml:"scanners"`
}

// Scanner is true, false, or the scanner's own settings.
type Scanner struct {
	Off      bool     `yaml:"-"`
	Severity string   `yaml:"severity"`
	Fail     *bool    `yaml:"fail"`
	Args     []string `yaml:"args"`
}

func (s *Security) UnmarshalYAML(n *yaml.Node) error {
	type plain Security
	return onOff(n, &s.Off, (*plain)(s))
}

func (s *Scanner) UnmarshalYAML(n *yaml.Node) error {
	type plain Scanner
	return onOff(n, &s.Off, (*plain)(s))
}

func onOff(n *yaml.Node, off *bool, v any) error {
	if n.Tag == "!!bool" {
		var on bool
		if err := n.Decode(&on); err != nil {
			return err
		}
		*off = !on
		return nil
	}
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: true, false or a map", n.Line)
	}
	return decodeStrict(n, v)
}

func decodeStrict(n *yaml.Node, v any) error {
	data, err := yaml.Marshal(n)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	return dec.Decode(v)
}

// Scanner returns name's settings, with the job's severity when it has none of its own.
func (s Security) Scanner(name string) Scanner {
	sc := s.Scanners[name]
	if sc.Severity == "" {
		sc.Severity = s.Severity
	}
	return sc
}

// Fails reports whether the scanner's findings fail the job.
func (s Scanner) Fails() bool { return s.Fail == nil || *s.Fail }

func (s *Security) applyDefaults() {
	if s.Severity == "" {
		s.Severity = DefaultSeverity
	}
}

func (s *Security) validate() []error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if !slices.Contains(Severities, s.Severity) {
		add("security.severity: %q is not one of %s", s.Severity, strings.Join(Severities, ", "))
	}
	for _, g := range s.Ignore {
		if _, err := path.Match(g, ""); err != nil || path.IsAbs(g) {
			add("security.ignore: %q is not a relative path or glob", g)
		}
	}
	for name, sc := range s.Scanners {
		if !slices.Contains(Scanners, name) {
			add("security.scanners: no scanner %q; there are %s", name, strings.Join(Scanners, ", "))
		}
		if sc.Severity != "" && !slices.Contains(Severities, sc.Severity) {
			add("security.scanners.%s.severity: %q is not one of %s", name, sc.Severity, strings.Join(Severities, ", "))
		}
	}
	return errs
}
