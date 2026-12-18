package plan

import (
	"slices"
	"strings"

	"github.com/CosminMilica/arix/internal/config"
	"github.com/CosminMilica/arix/internal/project"
	"github.com/CosminMilica/arix/internal/security"
)

const SecurityJob = "security"

// securityJob runs every scanner that is on and has something to scan, one step each, then writes their
// table. With no path of its own it runs in every pipeline.
func securityJob(root string, cfg *config.Config, units []project.Unit) (*Job, error) {
	if cfg.Security.Off {
		return nil, nil
	}
	j := &Job{
		ID: SecurityJob, Name: SecurityJob, Stage: "check", Dir: ".",
		Runner: config.DefaultRunner, Timeout: config.DefaultTimeout,
		Artifacts: []string{security.Dir}, Summary: security.SummaryFile,
	}
	var names, setup []string
	for _, sc := range security.Scanners {
		if cfg.Security.Scanner(sc.Name).Off || (sc.Applies != nil && !sc.Applies(root)) {
			continue
		}
		if sc.Lang != "" {
			i := slices.IndexFunc(units, func(u project.Unit) bool { return u.Lang == sc.Lang })
			if i < 0 {
				continue
			}
			setup = append(setup, sc.Lang+":"+units[i].Path)
		}
		names = append(names, sc.Name)
		j.Steps = append(j.Steps, Step{Name: sc.Name, Run: "arix security scan " + sc.Name})
		j.Tools = append(j.Tools, sc.Tools...)
		j.History = j.History || sc.History
	}
	if len(names) == 0 {
		return nil, nil
	}
	s, tools, err := resolveSetup(root, ".", setup)
	if err != nil {
		return nil, err
	}
	j.Setup = s
	j.Tools = dedupe(append(j.Tools, tools...))
	j.Steps = append(j.Steps, Step{Name: "summary", Run: "arix security summary " + strings.Join(names, " ")})
	return j, nil
}
