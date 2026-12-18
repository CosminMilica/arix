// Package plan turns the units and jobs of a repository into the jobs of one pipeline run.
package plan

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/CosminMilica/arix/internal/config"
	"github.com/CosminMilica/arix/internal/detect"
	"github.com/CosminMilica/arix/internal/lang"
	"github.com/CosminMilica/arix/internal/project"
)

var StepKinds = []string{"install", "lint", "build", "test", "audit"}

type Plan struct {
	// Changed lists the files the selection was made from; nil means every job was selected.
	Changed []string `json:"changed"`
	// Version is the version this run releases, empty when it releases nothing.
	Version string `json:"version,omitempty"`
	SHA     string `json:"sha,omitempty"`
	// Base is the commit the changes were found against, empty when every job was selected; Head is the
	// commit they end at.
	Base   string  `json:"base,omitempty"`
	Head   string  `json:"head,omitempty"`
	Jobs   []Job   `json:"jobs"`
	Images []Image `json:"images,omitempty"`
	Charts []Chart `json:"charts,omitempty"`
	// Assets are the globs of the files a release attaches; Environment the environment it waits in.
	Assets      []string `json:"assets,omitempty"`
	Environment string   `json:"environment,omitempty"`
}

type Options struct {
	// Publish keeps the publish and images stages.
	Publish bool
	Version string
	// Main is a run on the default branch: images get publish.tags.
	Main bool
	SHA  string
	Base string
	// Head is the pull request's last commit, HEAD when empty; Title its title.
	Head  string
	Title string
	// Owner names the default registry, ghcr.io/<owner>; Source is the repository URL images are labelled with.
	Owner  string
	Source string
}

type Job struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Stage     string            `json:"stage"`
	Dir       string            `json:"dir"`
	Steps     []Step            `json:"steps"`
	Env       map[string]string `json:"env,omitempty"`
	Services  []Service         `json:"services,omitempty"`
	Tools     []string          `json:"tools,omitempty"`
	Setup     lang.Setup        `json:"setup"`
	Runner    string            `json:"runner"`
	Timeout   int               `json:"timeout"`
	Needs     []string          `json:"needs,omitempty"`
	Artifacts []string          `json:"artifacts,omitempty"`
	Summary   string            `json:"summary,omitempty"`
	// Outputs are files, by output name, whose contents the job's result keeps.
	Outputs map[string]string `json:"outputs,omitempty"`
	// Group is the arix.yaml job this one comes from; needs name groups.
	Group string `json:"group,omitempty"`
	// Registry is the registry the job logs in to; Image the image whose publish job this is.
	Registry string `json:"registry,omitempty"`
	Image    string `json:"image,omitempty"`
	// History: the job's checkout has the whole history.
	History bool `json:"history,omitempty"`
	// Attest: the job publishes a subject and digest whose build provenance is attested.
	Attest bool `json:"attest,omitempty"`
	// Release: the job is the release, created once its checksums are attested.
	Release bool `json:"release,omitempty"`

	unit  *project.Unit
	paths []string
}

type Step struct {
	Name string `json:"name"`
	Run  string `json:"run"`
}

type Service struct {
	Name   string            `json:"name"`
	Image  string            `json:"image"`
	Env    map[string]string `json:"env,omitempty"`
	Ports  []int             `json:"ports,omitempty"`
	Health string            `json:"health,omitempty"`
}

// AlwaysGlobal are the files whose change runs every job.
var AlwaysGlobal = []string{config.FileName, ".github"}

// Build makes the plan of the repository at root. changed is the list of changed files, or nil to run
// every job.
func Build(root string, cfg *config.Config, changed []string, o Options) (*Plan, error) {
	units, err := project.Resolve(root, cfg)
	if err != nil {
		return nil, err
	}
	repo := filepath.Base(mustAbs(root))
	var jobs []Job
	for i := range units {
		j, err := unitJob(root, &units[i], cfg)
		if err != nil {
			return nil, err
		}
		if j != nil {
			jobs = append(jobs, *j)
		}
	}
	if j := commitsJob(cfg, o); j != nil {
		jobs = append(jobs, *j)
	}
	sec, err := securityJob(root, cfg, units)
	if err != nil {
		return nil, err
	}
	if sec != nil {
		jobs = append(jobs, *sec)
	}
	names := slices.Sorted(maps.Keys(cfg.Jobs))
	for _, name := range names {
		js, err := customJobs(root, repo, name, cfg.Jobs[name], units, cfg)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, js...)
	}
	p := &Plan{Changed: changed, Version: o.Version, SHA: o.SHA, Base: o.Base, Head: orDefault(o.Head, "HEAD"), Jobs: jobs}
	if o.Publish {
		if err := buildPublish(p, cfg, units, repo, o); err != nil {
			return nil, err
		}
	} else {
		p.Jobs = slices.DeleteFunc(p.Jobs, func(j Job) bool { return j.Stage == "publish" })
	}
	if err := uniqueIDs(p.Jobs); err != nil {
		return nil, err
	}
	if changed != nil {
		p.Jobs = selectJobs(p.Jobs, units, changed, cfg.Global)
	}
	sort.SliceStable(p.Jobs, func(a, b int) bool {
		return StageIndex(p.Jobs[a].Stage) < StageIndex(p.Jobs[b].Stage)
	})
	return p, nil
}

func mustAbs(p string) string {
	a, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return a
}

func unitJob(root string, u *project.Unit, cfg *config.Config) (*Job, error) {
	d, err := lang.For(root, u.Path, u.Lang)
	if err != nil {
		return nil, fmt.Errorf("unit %s: %w", u.Path, err)
	}
	s := u.Settings
	overrides := map[string]*config.Step{"install": s.Install, "lint": s.Lint, "build": s.Build, "test": s.Test, "audit": s.Audit}
	var steps []Step
	var tools []string
	for _, kind := range StepKinds {
		run, ok := d.Steps[kind]
		if o := overrides[kind]; o != nil {
			run, ok = o.Run, !o.Off
		}
		if ok {
			steps = append(steps, Step{Name: kind, Run: run})
		}
	}
	if len(steps) == 0 {
		return nil, nil
	}
	if usesDefault(overrides) {
		tools = d.Tools
	}
	setup := d.Setup
	extra, more, err := resolveSetup(root, u.Path, s.Setup)
	if err != nil {
		return nil, fmt.Errorf("unit %s: %w", u.Path, err)
	}
	setup.Merge(extra)
	tools = append(tools, more...)
	services, err := resolveServices(cfg, s.Services, nil)
	if err != nil {
		return nil, err
	}
	return &Job{
		ID:       "check-" + u.ID,
		Name:     "check " + u.Lang + " " + u.Path,
		Stage:    "check",
		Dir:      u.Path,
		Steps:    steps,
		Env:      s.Env,
		Services: services,
		Tools:    dedupe(tools),
		Setup:    setup,
		Runner:   orDefault(s.Runner, config.DefaultRunner),
		Timeout:  orDefaultInt(s.Timeout, config.DefaultTimeout),
		unit:     u,
		paths:    s.Paths,
	}, nil
}

// usesDefault reports whether a default step that may need a pinned tool is kept.
func usesDefault(overrides map[string]*config.Step) bool {
	for _, kind := range []string{"lint", "audit"} {
		if overrides[kind] == nil {
			return true
		}
	}
	return false
}

type instance struct {
	unit *project.Unit
	vars map[string]string
}

func customJobs(root, repo, name string, j config.Job, units []project.Unit, cfg *config.Config) ([]Job, error) {
	insts := []instance{{vars: map[string]string{}}}
	if j.ForEach != "" {
		insts = unitInstances(j.ForEach, units, repo)
		if len(insts) == 0 {
			return nil, fmt.Errorf("jobs.%s.for_each: %q matches no unit", name, j.ForEach)
		}
	}
	if len(j.Matrix.Rows) > 0 {
		var next []instance
		for _, in := range insts {
			for _, row := range j.Matrix.Rows {
				vars := maps.Clone(in.vars)
				maps.Copy(vars, row)
				next = append(next, instance{unit: in.unit, vars: vars})
			}
		}
		insts = next
	}
	var jobs []Job
	for _, in := range insts {
		x := func(s string) string { return expand(s, in.vars) }
		id, label := name, j.Name
		var suffix, shown []string
		if in.unit != nil {
			suffix = append(suffix, in.unit.ID)
			shown = append(shown, in.unit.Path)
		}
		for _, key := range j.Matrix.Keys {
			suffix = append(suffix, in.vars[key])
			shown = append(shown, in.vars[key])
		}
		if len(suffix) > 0 {
			id += "-" + project.Slug(strings.Join(suffix, "-"))
			if !strings.Contains(j.Name, "{") {
				label += " " + strings.Join(shown, " ")
			}
		}
		dir := "."
		if j.Dir != "" {
			dir = path.Clean(x(j.Dir))
		}
		env := map[string]string{}
		for k, v := range j.Env {
			env[k] = x(v)
		}
		services, err := resolveServices(cfg, j.Services, x)
		if err != nil {
			return nil, err
		}
		setup, tools, err := resolveSetup(root, dir, j.Setup)
		if err != nil {
			return nil, fmt.Errorf("jobs.%s: %w", name, err)
		}
		var artifacts []string
		for _, a := range j.Artifacts {
			artifacts = append(artifacts, x(a))
		}
		jobs = append(jobs, Job{
			ID:        id,
			Name:      x(label),
			Stage:     j.Stage,
			Dir:       dir,
			Steps:     []Step{{Name: name, Run: x(j.Run)}},
			Env:       env,
			Services:  services,
			Tools:     dedupe(tools),
			Setup:     setup,
			Runner:    orDefault(x(j.Runner), config.DefaultRunner),
			Timeout:   orDefaultInt(j.Timeout, config.DefaultTimeout),
			Needs:     j.Needs,
			Artifacts: artifacts,
			Summary:   x(j.Summary),
			Group:     name,
			History:   j.History,
			unit:      in.unit,
			paths:     j.Paths,
		})
	}
	return jobs, nil
}

// resolveSetup splits setup entries into toolchains and tools of tools.lock. A toolchain is a language,
// looked up from dir, or lang:subdir to look it up from another directory.
func resolveSetup(root, dir string, entries []string) (lang.Setup, []string, error) {
	var setup lang.Setup
	var tools []string
	for _, e := range entries {
		l, sub, hasDir := strings.Cut(e, ":")
		if !slices.Contains(config.Languages, l) {
			tools = append(tools, e)
			continue
		}
		from := dir
		if hasDir {
			from = path.Clean(sub)
		}
		ls, err := lang.SetupFor(root, from, l)
		if err != nil {
			return setup, nil, fmt.Errorf("setup %s: %w", e, err)
		}
		setup.Merge(ls)
	}
	return setup, tools, nil
}

func expand(s string, vars map[string]string) string {
	for k, v := range vars {
		s = strings.ReplaceAll(s, "{"+k+"}", v)
	}
	return s
}

func resolveServices(cfg *config.Config, names []string, x func(string) string) ([]Service, error) {
	if x == nil {
		x = func(s string) string { return s }
	}
	var out []Service
	for _, n := range names {
		s, ok := cfg.Services[n]
		if !ok {
			return nil, fmt.Errorf("no service %q", n)
		}
		env := map[string]string{}
		for k, v := range s.Env {
			env[k] = x(v)
		}
		out = append(out, Service{Name: n, Image: x(s.Image), Env: env, Ports: s.Ports, Health: x(s.Health)})
	}
	return out, nil
}

func uniqueIDs(jobs []Job) error {
	seen := map[string]bool{}
	for _, j := range jobs {
		if seen[j.ID] {
			return fmt.Errorf("two jobs have the id %s; rename one of them", j.ID)
		}
		seen[j.ID] = true
	}
	return nil
}

// selectJobs keeps the jobs whose files changed, and the jobs they need.
func selectJobs(jobs []Job, units []project.Unit, changed, global []string) []Job {
	for _, f := range changed {
		if matchAny(append(slices.Clone(AlwaysGlobal), global...), f) {
			return jobs
		}
	}
	keep := map[string]bool{}
	for _, j := range jobs {
		switch {
		case anyChanged(changed, j.paths):
			keep[j.ID] = true
		case j.unit != nil:
			keep[j.ID] = unitChanged(*j.unit, units, changed)
		case len(j.paths) == 0 && len(j.Needs) == 0:
			keep[j.ID] = true
		}
	}
	groupKept := func(g string) bool {
		return slices.ContainsFunc(jobs, func(d Job) bool { return d.Group == g && keep[d.ID] })
	}
	// A job with neither paths nor a unit follows the jobs it needs.
	for grew := true; grew; {
		grew = false
		for _, j := range jobs {
			if keep[j.ID] || j.unit != nil || len(j.paths) > 0 {
				continue
			}
			if slices.ContainsFunc(j.Needs, groupKept) {
				keep[j.ID] = true
				grew = true
			}
		}
	}
	// And a kept job gets the jobs it needs.
	for grew := true; grew; {
		grew = false
		for _, j := range jobs {
			if !keep[j.ID] {
				continue
			}
			for _, d := range jobs {
				if slices.Contains(j.Needs, d.Group) && !keep[d.ID] {
					keep[d.ID] = true
					grew = true
				}
			}
		}
	}
	var out []Job
	for _, j := range jobs {
		if keep[j.ID] {
			out = append(out, j)
		}
	}
	return out
}

func anyChanged(changed, patterns []string) bool {
	for _, f := range changed {
		if matchAny(patterns, f) {
			return true
		}
	}
	return false
}

// unitChanged: a file inside the unit's directory or its paths changed, or, for the root unit, a file
// outside every other unit.
func unitChanged(u project.Unit, units []project.Unit, changed []string) bool {
	if anyChanged(changed, u.Settings.Paths) {
		return true
	}
	for _, f := range changed {
		if u.Path != "." {
			if within(f, u.Path) {
				return true
			}
			continue
		}
		inOther := slices.ContainsFunc(units, func(o project.Unit) bool { return o.Path != "." && within(f, o.Path) })
		if !inOther {
			return true
		}
	}
	return false
}

func within(file, dir string) bool {
	return dir == "." || file == dir || strings.HasPrefix(file, dir+"/")
}

// matchAny: a plain pattern matches itself and everything under it; a glob matches a file or any of its
// parent directories.
func matchAny(patterns []string, file string) bool {
	for _, p := range patterns {
		if !detect.IsGlob(p) {
			if within(file, p) {
				return true
			}
			continue
		}
		for f := file; f != "." && f != "/"; f = path.Dir(f) {
			if ok, _ := path.Match(p, f); ok {
				return true
			}
		}
	}
	return false
}

func dedupe(s []string) []string {
	var out []string
	for _, v := range s {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func orDefaultInt(n, d int) int {
	if n == 0 {
		return d
	}
	return n
}

func (p *Plan) Job(id string) (*Job, error) {
	for i := range p.Jobs {
		if p.Jobs[i].ID == id {
			return &p.Jobs[i], nil
		}
	}
	return nil, fmt.Errorf("no job %q in the plan", id)
}

// NeedsArtifacts reports whether a job it needs leaves artifacts.
func (p *Plan) NeedsArtifacts(j *Job) bool {
	for _, n := range j.Needs {
		for _, d := range p.Jobs {
			if d.Group == n && len(d.Artifacts) > 0 {
				return true
			}
		}
	}
	return false
}

func Read(file string) (*Plan, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var p Plan
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return &p, nil
}
