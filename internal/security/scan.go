package security

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/CosminMilica/arix/internal/config"
	"github.com/CosminMilica/arix/internal/gha"
	"github.com/CosminMilica/arix/internal/project"
)

// ErrFindings: a scanner whose findings fail the job found some.
var ErrFindings = errors.New("findings at or above the severity that fails the job")

// Result is what a scanner found, kept for the summary.
type Result struct {
	Scanner  string         `json:"scanner"`
	Severity string         `json:"severity"`
	Fails    bool           `json:"fails"`
	Counts   map[string]int `json:"counts"`
	Failing  int            `json:"failing"`
	Ignored  int            `json:"ignored"`
}

type Scan struct {
	Root   string
	Config *config.Config
	Units  []project.Unit
	Base   string
	Head   string
	Stdout io.Writer
	Stderr io.Writer
}

// Dirs are where the scanner runs: every unit of its language, or the root.
func (s *Scan) Dirs(sc *Scanner) []string {
	if sc.Lang == "" {
		return []string{"."}
	}
	var dirs []string
	for _, u := range s.Units {
		if u.Lang == sc.Lang {
			dirs = append(dirs, u.Path)
		}
	}
	return dirs
}

// Run runs one scanner and prints what it found; it fails with ErrFindings when the findings fail the job.
func (s *Scan) Run(ctx context.Context, name string) error {
	sc, ok := Lookup(name)
	if !ok {
		return fmt.Errorf("no scanner %q", name)
	}
	set := s.Config.Security.Scanner(name)
	out := filepath.Join(s.Root, Dir)
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	res := Result{Scanner: name, Severity: set.Severity, Fails: set.Fails(), Counts: map[string]int{}}
	resultFile := filepath.Join(out, name+".json")
	if err := os.Remove(resultFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var findings []Finding
	for _, dir := range s.Dirs(sc) {
		sarif, err := filepath.Abs(filepath.Join(out, name+sarifSuffix(dir)))
		if err != nil {
			return err
		}
		if err := os.Remove(sarif); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := s.exec(ctx, sc, dir, sarif, Settings{Base: s.Base, Head: cmp.Or(s.Head, "HEAD"), Args: set.Args}); err != nil {
			return err
		}
		fs, err := Read(sarif, dir, sc.Severity)
		if err != nil {
			return err
		}
		findings = append(findings, fs...)
	}
	var failing []Finding
	for _, f := range findings {
		if Ignored(f.File, s.Config.Security.Ignore) {
			res.Ignored++
			continue
		}
		res.Counts[f.Severity]++
		if AtLeast(f.Severity, set.Severity) {
			failing = append(failing, f)
		}
	}
	res.Failing = len(failing)
	for _, f := range failing {
		fmt.Fprintf(s.Stdout, "%-8s %s:%d %s: %s\n", strings.ToUpper(f.Severity), f.File, f.Line, f.Rule, f.Message)
		if res.Fails {
			gha.Annotate(s.Stdout, "error", f.File, f.Line, f.Rule, f.Message)
		}
	}
	fmt.Fprintf(s.Stdout, "%s: %d at %s or worse, %s; %d ignored\n", name, len(failing), set.Severity, counts(res.Counts), res.Ignored)
	data, err := json.Marshal(res)
	if err != nil {
		return err
	}
	if err := os.WriteFile(resultFile, data, 0o644); err != nil {
		return err
	}
	if len(failing) > 0 && res.Fails {
		return ErrFindings
	}
	return nil
}

func (s *Scan) exec(ctx context.Context, sc *Scanner, dir, sarif string, set Settings) error {
	argv := sc.Command(sarif, set)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = filepath.Join(s.Root, filepath.FromSlash(dir))
	cmd.Stderr = s.Stderr
	cmd.Stdout = s.Stdout
	if sc.Stdout {
		f, err := os.Create(sarif)
		if err != nil {
			return err
		}
		defer f.Close()
		cmd.Stdout = f
	}
	fmt.Fprintf(s.Stdout, "%s in %s: %s\n", sc.Name, dir, strings.Join(argv, " "))
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s in %s: %w", argv[0], dir, err)
	}
	return nil
}

func sarifSuffix(dir string) string {
	if dir == "." {
		return ".sarif"
	}
	return "-" + project.Slug(dir) + ".sarif"
}

func counts(c map[string]int) string {
	var parts []string
	for i := len(config.Severities) - 1; i >= 0; i-- {
		if n := c[config.Severities[i]]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, config.Severities[i]))
		}
	}
	if len(parts) == 0 {
		return "nothing found"
	}
	return strings.Join(parts, ", ")
}

// Summary writes the table of the scanners' results to SummaryFile.
func Summary(root string, names []string) error {
	var b strings.Builder
	b.WriteString("### Security\n\n| Scanner | Critical | High | Medium | Low | Fails at | Result |\n|---|---|---|---|---|---|---|\n")
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(root, Dir, name+".json"))
		if err != nil {
			fmt.Fprintf(&b, "| %s | | | | | | ⚠️ did not finish |\n", name)
			continue
		}
		var r Result
		if err := json.Unmarshal(data, &r); err != nil {
			return err
		}
		gate, result := r.Severity, "✅ pass"
		switch {
		case !r.Fails:
			gate = "report only"
			if r.Failing > 0 {
				result = fmt.Sprintf("⚠️ %d reported", r.Failing)
			}
		case r.Failing > 0:
			result = fmt.Sprintf("❌ %d", r.Failing)
		}
		fmt.Fprintf(&b, "| %s | %d | %d | %d | %d | %s | %s |\n", name,
			r.Counts["critical"], r.Counts["high"], r.Counts["medium"], r.Counts["low"], gate, result)
	}
	return os.WriteFile(filepath.Join(root, filepath.FromSlash(SummaryFile)), []byte(b.String()), 0o644)
}
