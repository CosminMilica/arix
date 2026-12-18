package security

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/CosminMilica/arix/internal/config"
)

type Finding struct {
	Rule     string `json:"rule"`
	Severity string `json:"severity"`
	File     string `json:"file"`
	Line     int    `json:"line"`
	Message  string `json:"message"`
}

type sarifLog struct {
	Runs []struct {
		Tool struct {
			Driver struct {
				Rules []sarifRule `json:"rules"`
			} `json:"driver"`
		} `json:"tool"`
		Results []struct {
			RuleID     string                `json:"ruleId"`
			Level      string                `json:"level"`
			Message    struct{ Text string } `json:"message"`
			Properties map[string]any        `json:"properties"`
			Locations  []struct {
				PhysicalLocation struct {
					ArtifactLocation struct {
						URI string `json:"uri"`
					} `json:"artifactLocation"`
					Region struct {
						StartLine int `json:"startLine"`
					} `json:"region"`
				} `json:"physicalLocation"`
			} `json:"locations"`
		} `json:"results"`
	} `json:"runs"`
}

type sarifRule struct {
	ID                   string         `json:"id"`
	Properties           map[string]any `json:"properties"`
	DefaultConfiguration struct {
		Level string `json:"level"`
	} `json:"defaultConfiguration"`
}

// Read returns the findings of a SARIF file, their paths relative to the repository: dir is where the
// scanner ran. fixed, when set, is the severity of every finding.
func Read(file, dir, fixed string) ([]Finding, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var log sarifLog
	if err := json.Unmarshal(data, &log); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	var out []Finding
	for _, run := range log.Runs {
		rules := map[string]sarifRule{}
		for _, r := range run.Tool.Driver.Rules {
			rules[r.ID] = r
		}
		for _, res := range run.Results {
			f := Finding{Rule: res.RuleID, Message: firstLine(res.Message.Text), Severity: fixed}
			if f.Severity == "" {
				f.Severity = severity(res.Properties, res.Level, rules[res.RuleID])
			}
			if len(res.Locations) > 0 {
				loc := res.Locations[0].PhysicalLocation
				f.File = repoPath(dir, loc.ArtifactLocation.URI)
				f.Line = loc.Region.StartLine
			}
			out = append(out, f)
		}
	}
	return out, nil
}

// severity is the first of: a CVSS-like security-severity score (trivy), a severity property (zizmor,
// bandit), a severity tag (gosec), the SARIF level.
func severity(props map[string]any, level string, rule sarifRule) string {
	for _, p := range []map[string]any{props, rule.Properties} {
		if s, ok := p["security-severity"].(string); ok {
			if score, err := strconv.ParseFloat(s, 64); err == nil {
				switch {
				case score >= 9:
					return "critical"
				case score >= 7:
					return "high"
				case score >= 4:
					return "medium"
				}
				return "low"
			}
		}
	}
	for k, v := range props {
		if s, ok := v.(string); ok && strings.HasSuffix(strings.ToLower(k), "severity") {
			if sev := named(s); sev != "" {
				return sev
			}
		}
	}
	if tags, ok := rule.Properties["tags"].([]any); ok {
		for _, t := range tags {
			if s, ok := t.(string); ok && named(s) != "" {
				return named(s)
			}
		}
	}
	if level == "" {
		level = rule.DefaultConfiguration.Level
	}
	switch level {
	case "error":
		return "high"
	case "warning":
		return "medium"
	}
	return "low"
}

func named(s string) string {
	s = strings.ToLower(s)
	if s == "informational" || s == "info" {
		return "low"
	}
	if slices.Contains(config.Severities, s) {
		return s
	}
	return ""
}

func repoPath(dir, uri string) string {
	uri = strings.TrimPrefix(uri, "file://")
	if path.IsAbs(uri) {
		return uri
	}
	return path.Join(dir, uri)
}

// firstLine is the message's "Message:" line, where trivy puts it, or else its first line.
func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if m, ok := strings.CutPrefix(strings.TrimSpace(l), "Message: "); ok {
			return m
		}
	}
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// AtLeast reports whether sev is min or worse.
func AtLeast(sev, min string) bool {
	return slices.Index(config.Severities, sev) >= slices.Index(config.Severities, min)
}

// Ignored reports whether file is under one of the globs: a glob matches a path or any of its parent
// directories, and one without a slash, like a .gitignore line, matches a name at any depth.
func Ignored(file string, globs []string) bool {
	for _, g := range globs {
		g = strings.TrimSuffix(strings.TrimPrefix(g, "**/"), "/**")
		anywhere := !strings.Contains(g, "/")
		for f := file; f != "." && f != "/" && f != ""; f = path.Dir(f) {
			if ok, _ := path.Match(g, f); ok {
				return true
			}
			if ok, _ := path.Match(g, path.Base(f)); ok && anywhere {
				return true
			}
		}
	}
	return false
}
