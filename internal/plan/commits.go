package plan

import "github.com/CosminMilica/arix/internal/config"

const CommitsJob = "commits"

// commitsJob checks a pull request's title and every commit in it against the commit rules. Runs with
// no base, on the default branch, have no commits of their own to check.
func commitsJob(cfg *config.Config, o Options) *Job {
	if o.Base == "" || (cfg.Commits.Check != nil && !*cfg.Commits.Check) {
		return nil
	}
	j := &Job{
		ID: CommitsJob, Name: CommitsJob, Stage: "check", Dir: ".",
		Runner: config.DefaultRunner, Timeout: 5, History: true,
		Env: map[string]string{"ARIX_BASE": o.Base, "ARIX_HEAD": orDefault(o.Head, "HEAD")},
	}
	if o.Title != "" {
		j.Env["ARIX_PR_TITLE"] = o.Title
		j.Steps = append(j.Steps, Step{Name: "title", Run: `arix commits title "$ARIX_PR_TITLE"`})
	}
	j.Steps = append(j.Steps, Step{Name: "commits", Run: `arix commits check "$ARIX_BASE..$ARIX_HEAD"`})
	return j
}
