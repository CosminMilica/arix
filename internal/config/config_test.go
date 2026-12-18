package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseDefaults(t *testing.T) {
	cfg, err := Parse([]byte("version: 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.Commits.Types, DefaultTypes) || cfg.Commits.Scope != DefaultScope || cfg.Commits.MaxHeader != DefaultMaxHeader {
		t.Fatalf("defaults: %+v", cfg.Commits)
	}
}

func TestSecurity(t *testing.T) {
	cfg, err := Parse([]byte("version: 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	if s := cfg.Security; s.Off || s.Severity != "high" || s.Scanner("go").Off || !s.Scanner("go").Fails() {
		t.Fatalf("defaults: %+v", s)
	}
	cfg, err = Parse([]byte(`version: 1
security:
  severity: medium
  scanners:
    workflows: false
    go: {severity: critical, fail: false, args: [-exclude=G115]}
`))
	if err != nil {
		t.Fatal(err)
	}
	s := cfg.Security
	if s.Scanner("config").Severity != "medium" || !s.Scanner("workflows").Off || s.Scanner("secrets").Off {
		t.Errorf("scanners: %+v", s)
	}
	if g := s.Scanner("go"); g.Severity != "critical" || g.Fails() || !slices.Equal(g.Args, []string{"-exclude=G115"}) {
		t.Errorf("go: %+v", g)
	}
	if cfg, err := Parse([]byte("version: 1\nsecurity: false\n")); err != nil || !cfg.Security.Off {
		t.Errorf("security: false: %+v, %v", cfg, err)
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string]string{
		"version: 2\n":             "version",
		"":                         "version",
		"version: 1\nunknown: x\n": "unknown",
		"version: 1\ncommits:\n  types: [Feat]\n":                                           "lowercase",
		"version: 1\ncommits:\n  scope: '[a-'\n":                                            "commits.scope",
		"version: 1\nunits:\n  ../x: {lang: go}\n":                                          "clean path",
		"version: 1\nunits:\n  a/./b: {lang: go}\n":                                         "clean path",
		"version: 1\nunits:\n  bpf: {lang: zig}\n":                                          "not one of",
		"version: 1\nunits:\n  bpf: {image: x}\n":                                           "image",
		"version: 1\nignore: ['[']\n":                                                       "ignore",
		"version: 1\ncommits:\n  max_header: -1\n":                                          "max_header",
		"version: 1\njobs:\n  k: {run: x, matrix: [{a: 1}, {b: 2}]}\n":                      "every matrix entry",
		"version: 1\njobs:\n  k: {run: x, matrix: {a: []}}\n":                               "no values",
		"version: 1\njobs:\n  k: {run: x, matrix: [{A: 1}]}\n":                              "matrix.A",
		"version: 1\ncharts:\n  shop: {path: ../x}\n":                                       "charts.shop.path",
		"version: 1\ncharts:\n  Shop: {path: x}\n":                                          "charts.Shop",
		"version: 1\npublish:\n  assets: [/etc/x]\n":                                        "publish.assets",
		"version: 1\npublish:\n  registry: GHCR.io/x\n":                                     "publish.registry",
		"version: 1\npublish:\n  platforms: [linux/s390x]\n":                                "publish.platforms",
		"version: 1\npublish:\n  tags: ['-edge']\n":                                         "image tag",
		"version: 1\nimages:\n  Shop: {}\n":                                                 "images.Shop",
		"version: 1\nimages:\n  shop-{name}: {}\n":                                          "needs for_each",
		"version: 1\nimages:\n  shop: {needs: [nope]}\n":                                    "no job",
		"version: 1\njobs:\n  p: {stage: publish, run: x}\nimages:\n  shop: {needs: [p]}\n": "stage publish",
		"version: 1\nsecurity: {severity: urgent}\n":                                        "security.severity",
		"version: 1\nsecurity: {ignore: [/x]}\n":                                            "security.ignore",
		"version: 1\nsecurity: {scanners: {sast: true}}\n":                                  "no scanner",
		"version: 1\nsecurity: {scanners: {go: {severity: x}}}\n":                           "scanners.go.severity",
		"version: 1\nsecurity: {scanners: {go: {fails: false}}}\n":                          "fails",
		"version: 1\nsecurity: on\n":                                                        "true, false or a map",
	}
	for doc, want := range cases {
		_, err := Parse([]byte(doc))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: error %v, want it to mention %q", doc, err, want)
		}
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	cfg, err := Load(dir)
	if err != nil || cfg.Version != 1 || cfg.Commits.Scope != DefaultScope {
		t.Fatalf("no arix.yaml: %+v, %v", cfg, err)
	}
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(dir, FileName), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("version: 1\nunits:\n  bpf: {lang: rust}\n")
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "units.bpf") {
		t.Fatalf("missing unit dir: %v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "bpf"), 0o755); err != nil {
		t.Fatal(err)
	}
	if cfg, err := Load(dir); err != nil || cfg.Units["bpf"].Lang != "rust" {
		t.Fatalf("unit: %+v, %v", cfg, err)
	}
}

func TestExamples(t *testing.T) {
	files, err := filepath.Glob("../../docs/examples/*.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no examples: %v", err)
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Parse(data); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}
