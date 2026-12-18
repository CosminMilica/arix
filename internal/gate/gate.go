// Package gate checks that every job of a plan passed and renders the results as one table.
package gate

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/CosminMilica/arix/internal/plan"
	"github.com/CosminMilica/arix/internal/runner"
)

// Collect reads every result.json under dir, by job id.
func Collect(dir string) (map[string]*runner.Result, error) {
	out := map[string]*runner.Result{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || d.Name() != runner.ResultFile {
			return nil
		}
		r, err := runner.ReadResult(p)
		if err != nil {
			return err
		}
		out[r.ID] = r
		return nil
	})
	return out, err
}

// Table renders one row per planned job and reports whether every one of them passed. A job without a
// result did not run, which fails the gate.
func Table(p *plan.Plan, results map[string]*runner.Result) (string, bool) {
	var b strings.Builder
	ok := true
	b.WriteString("## arix\n\n")
	if p.Changed != nil {
		fmt.Fprintf(&b, "%d of the jobs ran: the ones whose files changed.\n\n", len(p.Jobs))
	}
	b.WriteString("| Stage | Job | Result | Time | Failed steps |\n|---|---|---|---|---|\n")
	for _, stage := range plan.Stages {
		for _, j := range p.Jobs {
			if j.Stage != stage {
				continue
			}
			r, found := results[j.ID]
			icon, secs, failed := "⏭️ did not run", "", ""
			switch {
			case !found:
				ok = false
			case r.Status == runner.Success:
				icon = "✅ pass"
				secs = fmt.Sprintf("%.0fs", r.Seconds)
			default:
				ok = false
				icon = "❌ fail"
				secs = fmt.Sprintf("%.0fs", r.Seconds)
				var names []string
				for _, s := range r.Steps {
					if s.Status != runner.Success {
						names = append(names, s.Name)
					}
				}
				if r.Error != "" {
					names = append(names, r.Error)
				}
				failed = strings.Join(names, ", ")
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", stage, j.Name, icon, secs, escape(failed))
		}
	}
	if len(p.Jobs) == 0 {
		b.WriteString("| | no job: nothing changed | ✅ | | |\n")
	}
	return b.String(), ok
}

func escape(s string) string {
	return strings.NewReplacer("|", `\|`, "\n", " ").Replace(s)
}

// Images are the images this run published, by name: repository@digest.
func Images(p *plan.Plan, results map[string]*runner.Result) (map[string]string, error) {
	out := map[string]string{}
	for _, j := range p.Jobs {
		r := results[j.ID]
		if j.Image == "" || r == nil || r.Status != runner.Success || r.Outputs["digest"] == "" {
			continue
		}
		img, err := p.Image(j.Image)
		if err != nil {
			return nil, err
		}
		out[img.Name] = img.Repo + "@" + r.Outputs["digest"]
	}
	return out, nil
}
