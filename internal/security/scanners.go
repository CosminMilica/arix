// Package security runs the security job's scanners and gates the job on the SARIF they write.
package security

import (
	"os"
	"path/filepath"
	"slices"
)

const (
	Dir         = ".arix-security"
	SummaryFile = Dir + "/summary.md"
	BanditSpec  = "bandit[sarif]==1.9.4"
)

// Scanner is one row of the security job. Adding a scanner is a row here, its name in config.Scanners
// and its tool pinned in tools.lock.
type Scanner struct {
	Name  string
	About string
	// Tools are pinned in tools.lock.
	Tools []string
	// Lang runs the scanner once in every unit of the language; empty runs it once at the root.
	Lang string
	// Severity is given to every finding of a scanner whose findings carry none.
	Severity string
	// History: the scanner reads the git history.
	History bool
	// Applies reports whether the repository has anything for the scanner; nil means always.
	Applies func(root string) bool
	// Command runs in the unit's directory and writes SARIF to out, or to stdout with Stdout.
	Command func(out string, s Settings) []string
	Stdout  bool
}

// Settings are what a scanner's command depends on besides arix.yaml.
type Settings struct {
	// Base..Head are the run's commits; an empty Base scans the whole history.
	Base string
	Head string
	Args []string
}

var Scanners = []Scanner{
	{
		Name: "secrets", About: "gitleaks: secrets in the run's commits", Tools: []string{"gitleaks"},
		Severity: "critical", History: true,
		Command: func(out string, s Settings) []string {
			args := []string{"gitleaks", "git", "--no-banner", "--redact", "--exit-code", "0",
				"--report-format", "sarif", "--report-path", out}
			if s.Base != "" {
				args = append(args, "--log-opts", s.Base+".."+s.Head)
			}
			return append(append(args, s.Args...), ".")
		},
	},
	{
		Name: "config", About: "trivy config: Dockerfiles, Kubernetes, Helm, Terraform", Tools: []string{"trivy"},
		Command: func(out string, s Settings) []string {
			args := []string{"trivy", "config", "--quiet", "--exit-code", "0", "--format", "sarif", "--output", out,
				"--skip-dirs", ".arix"}
			return append(append(args, s.Args...), ".")
		},
	},
	{
		Name: "workflows", About: "zizmor: GitHub Actions workflows", Tools: []string{"zizmor"}, Stdout: true,
		Applies: func(root string) bool { return exists(filepath.Join(root, ".github")) },
		Command: func(_ string, s Settings) []string {
			args := []string{"zizmor", "--offline", "--no-exit-codes", "--no-progress", "--format", "sarif"}
			return append(append(args, s.Args...), ".")
		},
	},
	{
		Name: "go", About: "gosec: Go code", Tools: []string{"gosec"}, Lang: "go",
		Command: func(out string, s Settings) []string {
			args := []string{"gosec", "-quiet", "-no-fail", "-fmt", "sarif", "-out", out}
			return append(append(args, s.Args...), "./...")
		},
	},
	{
		Name: "python", About: "bandit: Python code", Lang: "python",
		Command: func(out string, s Settings) []string {
			args := []string{"uvx", "--from", BanditSpec, "bandit", "-q", "-r", "-f", "sarif", "-o", out, "--exit-zero",
				"-x", "./.venv,./.git,./node_modules,./build,./dist"}
			return append(append(args, s.Args...), ".")
		},
	},
}

// Lookup returns the scanner called name.
func Lookup(name string) (*Scanner, bool) {
	i := slices.IndexFunc(Scanners, func(s Scanner) bool { return s.Name == name })
	if i < 0 {
		return nil, false
	}
	return &Scanners[i], true
}

// Names are the scanners config knows of, in the table's order.
func Names() []string {
	var names []string
	for _, s := range Scanners {
		names = append(names, s.Name)
	}
	return names
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
