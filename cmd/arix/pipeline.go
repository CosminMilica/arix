package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/CosminMilica/arix"
	"github.com/CosminMilica/arix/internal/commits"
	"github.com/CosminMilica/arix/internal/config"
	"github.com/CosminMilica/arix/internal/gate"
	"github.com/CosminMilica/arix/internal/gha"
	"github.com/CosminMilica/arix/internal/gitx"
	"github.com/CosminMilica/arix/internal/image"
	"github.com/CosminMilica/arix/internal/plan"
	"github.com/CosminMilica/arix/internal/release"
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

// localChanges are the files that differ from base, the merge base with origin's default branch unless
// given, in the working tree: committed, staged, unstaged and untracked. nil (every job) with all.
func localChanges(repo gitx.Repo, base string, all bool, stderr io.Writer) ([]string, string, error) {
	if all {
		return nil, "", nil
	}
	if base == "" {
		def := "origin/main"
		if ref, err := repo.Run("symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
			def = strings.TrimSpace(ref)
		}
		mb, err := repo.Run("merge-base", "HEAD", def)
		if err != nil {
			return nil, "", fmt.Errorf("no merge base with %s to compare with: pass --base <sha> or --all", def)
		}
		base = strings.TrimSpace(mb)
		fmt.Fprintf(stderr, "changes since %s, where this branch left %s\n", base[:min(len(base), 12)], def)
	}
	files := []string{}
	for _, args := range [][]string{{"diff", "--name-only", base, "--"}, {"ls-files", "--others", "--exclude-standard"}} {
		out, err := repo.Run(args...)
		if err != nil {
			return nil, "", err
		}
		for _, f := range strings.Split(strings.TrimSpace(out), "\n") {
			if f != "" && !strings.HasPrefix(f, ".arix") && !slices.Contains(files, f) {
				files = append(files, f)
			}
		}
	}
	slices.Sort(files)
	return files, base, nil
}

type planFlags struct {
	base string
	// local plans this checkout as a pull request would: against the merge base with the default branch
	// unless all is set, with the uncommitted files too.
	local   bool
	all     bool
	publish bool
	main    bool
	// release takes the version from the commits; version forces one.
	release bool
	version string
	// head and title are the pull request's last commit and title.
	head  string
	title string
}

func buildPlan(dir string, repo gitx.Repo, f planFlags, stderr io.Writer) (*config.Config, *plan.Plan, error) {
	cfg, err := config.Load(dir)
	if err != nil {
		return nil, nil, err
	}
	var changed []string
	base := f.base
	if f.local {
		changed, base, err = localChanges(repo, f.base, f.all, stderr)
	} else {
		changed, err = changedFiles(repo, f.base, stderr)
	}
	if err != nil {
		return nil, nil, err
	}
	if changed == nil {
		base = ""
	}
	o := plan.Options{Publish: f.publish, Main: f.main, Base: base, Head: f.head, Title: f.title}
	if sha, err := repo.Run("rev-parse", "HEAD"); err == nil {
		o.SHA = strings.TrimSpace(sha)
	}
	o.Owner, o.Source = repoIdentity(repo)
	if f.release || f.version != "" {
		r, err := commits.NewRules(cfg.Commits)
		if err != nil {
			return nil, nil, err
		}
		if o.Version, err = release.Version(repo, r, f.version); err != nil {
			return nil, nil, err
		}
	}
	p, err := plan.Build(dir, cfg, changed, o)
	return cfg, p, err
}

var githubRemote = regexp.MustCompile(`github\.com[:/]([^/]+)/([^/]+?)(\.git)?$`)

// repoIdentity is the repository's owner and URL, from the Actions environment or the origin remote.
func repoIdentity(repo gitx.Repo) (owner, source string) {
	if r := os.Getenv("GITHUB_REPOSITORY"); r != "" {
		return os.Getenv("GITHUB_REPOSITORY_OWNER"), cmpOr(os.Getenv("GITHUB_SERVER_URL"), "https://github.com") + "/" + r
	}
	url, err := repo.Run("remote", "get-url", "origin")
	if err != nil {
		return "", ""
	}
	m := githubRemote.FindStringSubmatch(strings.TrimSpace(url))
	if m == nil {
		return "", ""
	}
	return m[1], "https://github.com/" + m[1] + "/" + m[2]
}

func planCmd(dir string, repo gitx.Repo, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("plan", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var f planFlags
	fs.StringVar(&f.base, "base", "", "")
	fs.BoolVar(&f.publish, "publish", true, "")
	fs.BoolVar(&f.main, "main", false, "")
	fs.BoolVar(&f.release, "release", false, "")
	fs.StringVar(&f.version, "version", "", "")
	fs.StringVar(&f.head, "head", "", "")
	fs.StringVar(&f.title, "title", "", "")
	out := fs.String("out", "", "")
	github := fs.Bool("github", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return usageError{"plan [--base <sha> [--head <sha>] [--title t]] [--publish=false] [--main] [--release] [--version X.Y.Z] [--out plan.json] [--github]"}
	}
	_, p, err := buildPlan(dir, repo, f, stderr)
	if err != nil {
		return err
	}
	if *out != "" {
		if err := writePlan(p, *out); err != nil {
			return err
		}
	}
	if *github {
		lock, err := tools.ParseLock(arix.ToolsLock)
		if err != nil {
			return err
		}
		stages, err := p.Stages(lock)
		if err != nil {
			return err
		}
		for _, stage := range plan.Stages {
			if err := gha.SetOutput(stage, stages[stage]); err != nil {
				return err
			}
		}
		if err := gha.SetOutput("version", p.Version); err != nil {
			return err
		}
		if err := gha.SetOutput("environment", p.Environment); err != nil {
			return err
		}
	}
	if p.Version != "" {
		fmt.Fprintf(stdout, "release %s\n", p.Version)
	}
	if p.Changed != nil {
		fmt.Fprintf(stdout, "%d files changed since %s\n", len(p.Changed), f.base)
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
	p, planPath, err := loadPlan(dir, repo, *planFile, stderr)
	if err != nil {
		return err
	}
	j, err := p.Job(fs.Arg(0))
	if err != nil {
		return err
	}
	setJobEnv(j, p, planPath)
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

// setJobEnv gives a job's steps the plan, for its own arix commands, and the version the run releases.
func setJobEnv(j *plan.Job, p *plan.Plan, planPath string) {
	j.Env = maps.Clone(j.Env)
	if j.Env == nil {
		j.Env = map[string]string{}
	}
	j.Env["ARIX_PLAN"] = planPath
	j.Env["ARIX_VERSION"] = p.Version
}

// loadPlan reads the plan file, or $ARIX_PLAN, or plans here and writes the plan to a file that the
// job's own arix commands read.
func loadPlan(dir string, repo gitx.Repo, file string, stderr io.Writer) (*plan.Plan, string, error) {
	if file == "" {
		file = os.Getenv("ARIX_PLAN")
	}
	if file != "" {
		abs, err := filepath.Abs(file)
		if err != nil {
			return nil, "", err
		}
		p, err := plan.Read(abs)
		return p, abs, err
	}
	_, p, err := buildPlan(dir, repo, planFlags{publish: true}, stderr)
	if err != nil {
		return nil, "", err
	}
	out := filepath.Join(defaultOut(dir, "plan"), "plan.json")
	return p, out, writePlan(p, out)
}

func writePlan(p *plan.Plan, file string) error {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, append(data, '\n'), 0o644)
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
	images, err := gate.Images(p, rs)
	if err != nil {
		return err
	}
	data, err := json.Marshal(images)
	if err != nil {
		return err
	}
	if err := gha.SetOutput("images", string(data)); err != nil {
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
	f := planFlags{local: true}
	fs.StringVar(&f.base, "base", "", "")
	fs.BoolVar(&f.all, "all", false, "")
	fs.BoolVar(&f.publish, "publish", false, "")
	only := fs.String("stage", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return usageError{"ci [--base <sha> | --all] [--publish] [--stage check|build|verify|publish|images]"}
	}
	cfg, p, err := buildPlan(dir, repo, f, stderr)
	if err != nil {
		return err
	}
	if len(p.Jobs) == 0 {
		fmt.Fprintln(stdout, "no job: nothing that a job covers changed; --all runs every job")
		return nil
	}
	planPath := filepath.Join(defaultOut(dir, "plan"), "plan.json")
	if err := writePlan(p, planPath); err != nil {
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
	warned := map[string]bool{}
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
		toolchainWarnings(dir, j, warned, stderr)
		setJobEnv(j, p, planPath)
		res, err := runner.Run(ctx, j, runner.Options{
			Root: dir, OutDir: defaultOut(dir, j.ID), Tools: in, Stdout: stdout, Stderr: stderr,
		})
		if err != nil {
			return err
		}
		if res.Status == runner.Success && j.Image != "" {
			img, err := p.Image(j.Image)
			if err != nil {
				return err
			}
			t := &image.Tool{Root: dir, Stdout: stdout, Stderr: stderr}
			if err := t.Tag(ctx, img); err != nil {
				gha.Errorf(stderr, "%v", err)
				res.Status = runner.Failure
			}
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
