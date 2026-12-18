package security

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CosminMilica/arix/internal/config"
	"github.com/CosminMilica/arix/internal/project"
)

// sarif has one finding per way a scanner states its severity.
const sarif = `{"runs": [{
  "tool": {"driver": {"rules": [
    {"id": "KSV-1", "properties": {"security-severity": "8.0"}},
    {"id": "G115", "properties": {"tags": ["security", "MEDIUM"]}, "defaultConfiguration": {"level": "error"}},
    {"id": "W1", "defaultConfiguration": {"level": "warning"}}
  ]}},
  "results": [
    {"ruleId": "KSV-1", "message": {"text": "Artifact: k8s/a.yaml\nMessage: runs as root"},
     "locations": [{"physicalLocation": {"artifactLocation": {"uri": "k8s/a.yaml"}, "region": {"startLine": 3}}}]},
    {"ruleId": "zizmor/unpinned-uses", "level": "warning", "properties": {"zizmor/severity": "High"}, "message": {"text": "unpinned"},
     "locations": [{"physicalLocation": {"artifactLocation": {"uri": "file://.github/workflows/ci.yml"}, "region": {"startLine": 9}}}]},
    {"ruleId": "G115", "message": {"text": "overflow"},
     "locations": [{"physicalLocation": {"artifactLocation": {"uri": "./x.go"}, "region": {"startLine": 1}}}]},
    {"ruleId": "B101", "properties": {"issue_severity": "LOW"}, "message": {"text": "assert"},
     "locations": [{"physicalLocation": {"artifactLocation": {"uri": "testdata/t.py"}}}]},
    {"ruleId": "W1", "message": {"text": "plain"}},
    {"ruleId": "Z", "level": "note", "properties": {"zizmor/severity": "Informational"}, "message": {"text": "info"}}
  ]}]}`

func TestRead(t *testing.T) {
	file := filepath.Join(t.TempDir(), "x.sarif")
	if err := os.WriteFile(file, []byte(sarif), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Read(file, "svc", "")
	if err != nil {
		t.Fatal(err)
	}
	want := []Finding{
		{Rule: "KSV-1", Severity: "high", File: "svc/k8s/a.yaml", Line: 3, Message: "runs as root"},
		{Rule: "zizmor/unpinned-uses", Severity: "high", File: "svc/.github/workflows/ci.yml", Line: 9, Message: "unpinned"},
		{Rule: "G115", Severity: "medium", File: "svc/x.go", Line: 1, Message: "overflow"},
		{Rule: "B101", Severity: "low", File: "svc/testdata/t.py", Message: "assert"},
		{Rule: "W1", Severity: "medium", Message: "plain"},
		{Rule: "Z", Severity: "low", Message: "info"},
	}
	if len(got) != len(want) {
		t.Fatalf("findings %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("finding %d: %+v, want %+v", i, got[i], want[i])
		}
	}
	fixed, err := Read(file, ".", "critical")
	if err != nil || fixed[3].Severity != "critical" || fixed[3].File != "testdata/t.py" {
		t.Errorf("fixed severity: %+v, %v", fixed, err)
	}
}

func TestIgnored(t *testing.T) {
	for file, want := range map[string]bool{
		"testdata/a.yaml":           true,
		"svc/testdata/deep/a.yaml":  true,
		"tests/testbed/x.yaml":      true,
		"deploy/k8s/a.yaml":         false,
		"deploy/lab/a.yaml":         true,
		"console/k8s/frontend.yaml": false,
		"testdatax/a.yaml":          false,
	} {
		if got := Ignored(file, []string{"testdata", "tests/**", "deploy/lab/*.yaml"}); got != want {
			t.Errorf("%s: ignored %v, want %v", file, got, want)
		}
	}
}

// stub puts a fake scanner on PATH that copies fixture to its SARIF output or prints it.
func stub(t *testing.T, name, script string) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func scan(t *testing.T, yaml string, units []project.Unit) (*Scan, *bytes.Buffer) {
	t.Helper()
	t.Setenv("GITHUB_ACTIONS", "")
	cfg, err := config.Parse([]byte(yaml))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	return &Scan{Root: t.TempDir(), Config: cfg, Units: units, Base: "abc", Stdout: &out, Stderr: &out}, &out
}

func TestScanAndSummary(t *testing.T) {
	fixture := filepath.Join(t.TempDir(), "fixture.sarif")
	if err := os.WriteFile(fixture, []byte(sarif), 0o644); err != nil {
		t.Fatal(err)
	}
	stub(t, "trivy", `while [ "$1" != --output ]; do shift; done; cp "`+fixture+`" "$2"`+"\n")
	stub(t, "gosec", `while [ "$1" != -out ]; do shift; done; pwd > "$2.dir"; cp "`+fixture+`" "$2"`+"\n")
	stub(t, "zizmor", `cat "`+fixture+`"`+"\n")
	stub(t, "gitleaks", `args="$*"; while [ "$1" != --report-path ]; do shift; done; echo "$args" > "$(dirname "$2")/gitleaks.args"; echo '{"runs": []}' > "$2"`+"\n")

	s, out := scan(t, `version: 1
security:
  ignore: [testdata]
  scanners:
    go: {severity: critical}
    workflows: {fail: false}
`, []project.Unit{{Path: "svc/a", Lang: "go"}, {Path: "web", Lang: "node"}, {Path: "svc/b", Lang: "go"}})
	ctx := context.Background()
	for _, d := range []string{"svc/a", "svc/b", "web"} {
		if err := os.MkdirAll(filepath.Join(s.Root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if err := s.Run(ctx, "config"); !errors.Is(err, ErrFindings) {
		t.Fatalf("config: %v\n%s", err, out)
	}
	if !strings.Contains(out.String(), "HIGH     k8s/a.yaml:3 KSV-1: runs as root") ||
		!strings.Contains(out.String(), "config: 2 at high or worse, 2 high, 2 medium, 1 low; 1 ignored") {
		t.Errorf("config output:\n%s", out)
	}
	if err := s.Run(ctx, "go"); err != nil {
		t.Errorf("go fails at critical only: %v\n%s", err, out)
	}
	for _, u := range []string{"svc-a", "svc-b"} {
		dir, err := os.ReadFile(filepath.Join(s.Root, Dir, "go-"+u+".sarif.dir"))
		if err != nil || !strings.HasSuffix(strings.TrimSpace(string(dir)), filepath.FromSlash(strings.Replace(u, "-", "/", 1))) {
			t.Errorf("gosec in %s: %q, %v", u, dir, err)
		}
	}
	if err := s.Run(ctx, "workflows"); err != nil {
		t.Errorf("workflows only reports: %v", err)
	}
	if err := s.Run(ctx, "secrets"); err != nil {
		t.Errorf("secrets: %v\n%s", err, out)
	}
	if args, _ := os.ReadFile(filepath.Join(s.Root, Dir, "gitleaks.args")); !strings.Contains(string(args), "--log-opts abc..HEAD") {
		t.Errorf("gitleaks args %q", args)
	}

	if err := Summary(s.Root, []string{"secrets", "config", "workflows", "go", "python"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(s.Root, SummaryFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []string{
		"| secrets | 0 | 0 | 0 | 0 | high | ✅ pass |",
		"| config | 0 | 2 | 2 | 1 | high | ❌ 2 |",
		"| workflows | 0 | 2 | 2 | 1 | report only | ⚠️ 2 reported |",
		"| go | 0 | 4 | 4 | 2 | critical | ✅ pass |",
		"| python | | | | | | ⚠️ did not finish |",
	} {
		if !strings.Contains(string(data), row) {
			t.Errorf("summary lacks %q:\n%s", row, data)
		}
	}
}

func TestScanToolFailure(t *testing.T) {
	stub(t, "trivy", "echo broken >&2; exit 2\n")
	s, _ := scan(t, "version: 1\n", nil)
	err := s.Run(context.Background(), "config")
	if err == nil || errors.Is(err, ErrFindings) || !strings.Contains(err.Error(), "trivy in .") {
		t.Errorf("a scanner that fails to run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.Root, Dir, "config.json")); err == nil {
		t.Error("a result for a scan that did not finish")
	}
}
