package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"

	"github.com/CosminMilica/arix"
	"github.com/CosminMilica/arix/internal/config"
	"github.com/CosminMilica/arix/internal/gate"
	"github.com/CosminMilica/arix/internal/gha"
	"github.com/CosminMilica/arix/internal/gitx"
	"github.com/CosminMilica/arix/internal/plan"
	"github.com/CosminMilica/arix/internal/runner"
	"github.com/CosminMilica/arix/internal/tools"
)

// changedFiles lists the files changed between base and HEAD, or nil (every job) when there is no base
// or it is not in the history.
func changedFiles(repo gitx.Repo, base string, stderr io.Writer) ([]string, error) {
	if base == "" || strings.Trim(base, "0") == "" {
		return nil, nil
	}
	if _, err := repo.Run("cat-file", "-e", base+"^{commit}"); err != nil {
		gha.Noticef(stderr, "base %s is not in the history: running every job", base)
		return nil, nil
	}
	out, err := repo.Run("diff", "--name-only", base+"...HEAD", "--")
	if err != nil {
		return nil, err
	}
	files := []string{}
	for _, f := range strings.Split(strings.TrimSpace(out), "\n") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}

func buildPlan(dir string, repo gitx.Repo, base string, stderr io.Writer) (*config.Config, *plan.Plan, error) {
	cfg, err := config.Load(dir)
	if err != nil {
		return nil, nil, err
	}
	changed, err := changedFiles(repo, base, stderr)
	if err != nil {
		return nil, nil, err
	}
	p, err := plan.Build(dir, cfg, changed)
	return cfg, p, err
}

func planCmd(dir string, repo gitx.Repo, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("plan", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	base := fs.String("base", "", "")
	out := fs.String("out", "", "")
	github := fs.Bool("github", false, "")
	publish := fs.Bool("publish", true, "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return usageError{"plan [--base <sha>] [--publish=false] [--out plan.json] [--github]"}
	}
	_, p, err := buildPlan(dir, repo, *base, stderr)
	if err != nil {
		return err
	}
	if !*publish {
		p.Jobs = slices.DeleteFunc(p.Jobs, func(j plan.Job) bool { return j.Stage == "publish" })
	}
	if *out != "" {
		data, err := json.MarshalIndent(p, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(*out, append(data, '\n'), 0o644); err != nil {
			return err
		}
	}
	if *github {
		stages, err := p.Stages()
		if err != nil {
			return err
		}
		for _, stage := range config.Stages {
			if err := gha.SetOutput(stage, stages[stage]); err != nil {
				return err
			}
		}
	}
	if p.Changed != nil {
		fmt.Fprintf(stdout, "%d files changed since %s\n", len(p.Changed), *base)
	}
	for _, j := range p.Jobs {
		fmt.Fprintf(stdout, "%-8s %-40s %s\n", j.Stage, j.ID, j.Name)
	}
	if len(p.Jobs) == 0 {
		fmt.Fprintln(stdout, "no job: nothing that a job covers changed")
	}
	return nil
}

func installer() (*tools.Installer, error) {
	lock, err := tools.ParseLock(arix.ToolsLock)
	if err != nil {
		return nil, err
	}
	cache, err := tools.DefaultCacheDir()
	if err != nil {
		return nil, err
	}
	return &tools.Installer{Lock: lock, CacheDir: cache}, nil
}

func defaultOut(dir, id string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	return filepath.Join(os.TempDir(), "arix", filepath.Base(abs), id)
}

func runCmd(dir string, repo gitx.Repo, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	planFile := fs.String("plan", "", "")
	out := fs.String("out", "", "")
	in := fs.String("artifacts-in", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		return usageError{"run [--plan plan.json] [--out dir] [--artifacts-in dir] <job>"}
	}
	var p *plan.Plan
	var err error
	if *planFile != "" {
		p, err = plan.Read(*planFile)
	} else {
		_, p, err = buildPlan(dir, repo, "", stderr)
	}
	if err != nil {
		return err
	}
	j, err := p.Job(fs.Arg(0))
	if err != nil {
		return err
	}
	if *out == "" {
		*out = defaultOut(dir, j.ID)
	}
	in2, err := installer()
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	res, err := runner.Run(ctx, j, runner.Options{
		Root: dir, OutDir: *out, ArtifactsIn: *in, Tools: in2, Stdout: stdout, Stderr: stderr,
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%s: %s in %.0fs\n", j.ID, res.Status, res.Seconds)
	if res.Status != runner.Success {
		return errFailed
	}
	return nil
}

func gateCmd(dir string, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("gate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	planFile := fs.String("plan", "", "")
	results := fs.String("results", "", "")
	in := fs.String("artifacts-in", "", "")
	if err := fs.Parse(args); err != nil || *planFile == "" || *results == "" || fs.NArg() != 0 {
		return usageError{"gate --plan plan.json --results dir [--artifacts-in dir]"}
	}
	if *in != "" {
		if err := runner.UnpackAll(*in, dir); err != nil {
			return err
		}
	}
	cfg, err := config.Load(dir)
	if err != nil {
		return err
	}
	p, err := plan.Read(*planFile)
	if err != nil {
		return err
	}
	rs, err := gate.Collect(*results)
	if err != nil {
		return err
	}
	return report(dir, cfg, p, rs, stdout, stderr)
}

func report(dir string, cfg *config.Config, p *plan.Plan, rs map[string]*runner.Result, stdout, stderr io.Writer) error {
	table, ok := gate.Table(p, rs)
	if cfg.Gate.Summary != "" {
		cmd := exec.Command("bash", "-eo", "pipefail", "-c", cfg.Gate.Summary)
		cmd.Dir = dir
		cmd.Stderr = stderr
		extra, err := cmd.Output()
		if err != nil {
			gha.Errorf(stderr, "gate summary: %v", err)
			ok = false
		}
		table += "\n" + string(extra)
	}
	fmt.Fprint(stdout, table)
	if err := gha.Summary(table); err != nil {
		return err
	}
	if !ok {
		gha.Errorf(stderr, "one or more jobs did not pass")
		return errFailed
	}
	return nil
}

// ciCmd runs the whole plan here, one job after another in stage order; a job whose needs failed is
// skipped. The jobs share this checkout, so artifacts need no packing.
func ciCmd(dir string, repo gitx.Repo, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("ci", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	base := fs.String("base", "", "")
	only := fs.String("stage", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return usageError{"ci [--base <sha>] [--stage check|build|verify|publish]"}
	}
	cfg, p, err := buildPlan(dir, repo, *base, stderr)
	if err != nil {
		return err
	}
	in, err := installer()
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	results := map[string]*runner.Result{}
	failedGroups := map[string]bool{}
	var ran []plan.Job
	for i := range p.Jobs {
		j := &p.Jobs[i]
		if *only != "" && j.Stage != *only {
			continue
		}
		ran = append(ran, *j)
		blocked := false
		for _, n := range j.Needs {
			blocked = blocked || failedGroups[n]
		}
		if blocked {
			fmt.Fprintf(stdout, "\n### %s: skipped, a job it needs failed\n", j.ID)
			continue
		}
		fmt.Fprintf(stdout, "\n### %s (%s)\n", j.ID, j.Stage)
		res, err := runner.Run(ctx, j, runner.Options{
			Root: dir, OutDir: defaultOut(dir, j.ID), Tools: in, Stdout: stdout, Stderr: stderr,
		})
		if err != nil {
			return err
		}
		results[j.ID] = res
		if res.Status != runner.Success && j.Group != "" {
			failedGroups[j.Group] = true
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	fmt.Fprintln(stdout)
	return report(dir, cfg, &plan.Plan{Changed: p.Changed, Jobs: ran}, results, stdout, stderr)
}
