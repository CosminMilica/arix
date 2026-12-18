// Package runner runs one job of a plan, the same way locally and in CI.
package runner

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/CosminMilica/arix/internal/gha"
	"github.com/CosminMilica/arix/internal/plan"
)

type Status string

const (
	Success Status = "success"
	Failure Status = "failure"
	Skipped Status = "skipped"
)

type StepResult struct {
	Name    string  `json:"name"`
	Status  Status  `json:"status"`
	Seconds float64 `json:"seconds"`
}

type Result struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Stage   string            `json:"stage"`
	Status  Status            `json:"status"`
	Seconds float64           `json:"seconds"`
	Steps   []StepResult      `json:"steps"`
	Summary string            `json:"summary,omitempty"`
	Outputs map[string]string `json:"outputs,omitempty"`
	Error   string            `json:"error,omitempty"`
}

// ToolInstaller puts a pinned tool in binDir.
type ToolInstaller interface {
	Install(name, binDir string) (string, error)
}

type Options struct {
	Root        string
	OutDir      string
	ArtifactsIn string
	Tools       ToolInstaller
	Stdout      io.Writer
	Stderr      io.Writer
}

const (
	ResultFile   = "result.json"
	ArtifactFile = "artifacts.tar.gz"
)

// Run runs job j and writes its result and artifacts to opt.OutDir. The error is about arix itself; a
// failed step only makes the result a failure.
func Run(ctx context.Context, j *plan.Job, opt Options) (*Result, error) {
	start := time.Now()
	res := &Result{ID: j.ID, Name: j.Name, Stage: j.Stage, Status: Success}
	if err := os.MkdirAll(opt.OutDir, 0o755); err != nil {
		return nil, err
	}
	finish := func(err error) (*Result, error) {
		if err != nil {
			res.Status = Failure
			res.Error = err.Error()
			gha.Errorf(opt.Stderr, "%s: %v", j.ID, err)
		}
		res.Seconds = time.Since(start).Seconds()
		return res, writeJSON(filepath.Join(opt.OutDir, ResultFile), res)
	}

	if opt.ArtifactsIn != "" {
		if err := UnpackAll(opt.ArtifactsIn, opt.Root); err != nil {
			return finish(fmt.Errorf("artifacts of the jobs it needs: %w", err))
		}
	}
	binDir := filepath.Join(opt.OutDir, "bin")
	for _, t := range j.Tools {
		if opt.Tools == nil {
			return finish(fmt.Errorf("no tool installer for %s", t))
		}
		if _, err := opt.Tools.Install(t, binDir); err != nil {
			return finish(err)
		}
	}
	env, err := environ(j, opt.Root, binDir)
	if err != nil {
		return finish(err)
	}
	stop, err := startServices(ctx, j, opt)
	defer stop()
	if err != nil {
		return finish(err)
	}

	dir := filepath.Join(opt.Root, filepath.FromSlash(j.Dir))
	for _, s := range j.Steps {
		sr := runStep(ctx, s, dir, env, opt)
		res.Steps = append(res.Steps, sr)
		if sr.Status != Success {
			res.Status = Failure
		}
	}
	if len(j.Artifacts) > 0 {
		if err := pack(opt.Root, j.Artifacts, filepath.Join(opt.OutDir, ArtifactFile)); err != nil {
			return finish(fmt.Errorf("artifacts: %w", err))
		}
	}
	for name, file := range j.Outputs {
		if data, err := os.ReadFile(filepath.Join(opt.Root, filepath.FromSlash(file))); err == nil {
			if res.Outputs == nil {
				res.Outputs = map[string]string{}
			}
			res.Outputs[name] = strings.TrimSpace(string(data))
		}
	}
	if j.Summary != "" {
		if data, err := os.ReadFile(filepath.Join(opt.Root, filepath.FromSlash(j.Summary))); err == nil {
			res.Summary = string(data)
			if err := gha.Summary(res.Summary + "\n"); err != nil {
				return finish(err)
			}
		}
	}
	return finish(nil)
}

func environ(j *plan.Job, root, binDir string) ([]string, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	env := os.Environ()
	set := func(k, v string) {
		prefix := k + "="
		for i, e := range env {
			if strings.HasPrefix(e, prefix) {
				env[i] = prefix + v
				return
			}
		}
		env = append(env, prefix+v)
	}
	set("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	set("ARIX_ROOT", abs)
	set("ARIX_JOB", j.ID)
	// setup-uv sets it in CI; here it makes uv pick the same Python.
	if j.Setup.Python != "" && os.Getenv("UV_PYTHON") == "" {
		set("UV_PYTHON", j.Setup.Python)
	}
	for k, v := range j.Env {
		set(k, v)
	}
	return env, nil
}

func runStep(ctx context.Context, s plan.Step, dir string, env []string, opt Options) StepResult {
	start := time.Now()
	if gha.InActions() {
		fmt.Fprintf(opt.Stdout, "::group::%s\n", s.Name)
	} else {
		fmt.Fprintf(opt.Stdout, "==> %s\n", s.Name)
	}
	cmd := exec.CommandContext(ctx, "bash", "-eo", "pipefail", "-c", s.Run)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdout = opt.Stdout
	cmd.Stderr = opt.Stderr
	err := cmd.Run()
	if gha.InActions() {
		fmt.Fprintln(opt.Stdout, "::endgroup::")
	}
	sr := StepResult{Name: s.Name, Status: Success, Seconds: time.Since(start).Seconds()}
	if err != nil {
		sr.Status = Failure
		gha.Errorf(opt.Stderr, "step %s: %v", s.Name, err)
	}
	return sr
}

func startServices(ctx context.Context, j *plan.Job, opt Options) (func(), error) {
	var names []string
	stop := func() {
		for _, n := range names {
			_ = exec.Command("docker", "rm", "-f", "-v", n).Run()
		}
	}
	for _, s := range j.Services {
		name := "arix-" + j.ID + "-" + s.Name
		_ = exec.Command("docker", "rm", "-f", "-v", name).Run()
		args := []string{"run", "-d", "--name", name}
		for _, p := range s.Ports {
			args = append(args, "-p", "127.0.0.1:"+strconv.Itoa(p)+":"+strconv.Itoa(p))
		}
		for k, v := range s.Env {
			args = append(args, "-e", k+"="+v)
		}
		args = append(args, s.Image)
		fmt.Fprintf(opt.Stdout, "service %s: %s\n", s.Name, s.Image)
		if out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput(); err != nil {
			return stop, fmt.Errorf("service %s: docker run: %v: %s", s.Name, err, strings.TrimSpace(string(out)))
		}
		names = append(names, name)
		if s.Health == "" {
			continue
		}
		if err := waitHealthy(ctx, name, s.Health, 2*time.Minute); err != nil {
			return stop, fmt.Errorf("service %s: %w", s.Name, err)
		}
	}
	return stop, nil
}

func waitHealthy(ctx context.Context, container, check string, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	for {
		err := exec.CommandContext(ctx, "docker", "exec", container, "sh", "-c", check).Run()
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			logs, _ := exec.Command("docker", "logs", "--tail", "50", container).CombinedOutput()
			return fmt.Errorf("not healthy after %s (%s): %v\n%s", limit, check, err, logs)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// pack writes the files matching patterns, relative to root, into a gzipped tar that keeps their paths.
func pack(root string, patterns []string, out string) error {
	var files []string
	for _, p := range patterns {
		matches, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			return err
		}
		for _, m := range matches {
			err := filepath.WalkDir(m, func(f string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if d.Type().IsRegular() {
					files = append(files, f)
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
	}
	if len(files) == 0 {
		return nil
	}
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, file := range files {
		rel, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		if err := addFile(tw, file, filepath.ToSlash(rel)); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	return f.Close()
}

func addFile(tw *tar.Writer, file, name string) error {
	st, err := os.Stat(file)
	if err != nil {
		return err
	}
	hdr, err := tar.FileInfoHeader(st, "")
	if err != nil {
		return err
	}
	hdr.Name = name
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	src, err := os.Open(file)
	if err != nil {
		return err
	}
	defer src.Close()
	_, err = io.Copy(tw, src)
	return err
}

// UnpackAll extracts every artifacts.tar.gz under dir into root, refusing paths that leave root.
func UnpackAll(dir, root string) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if d.IsDir() || d.Name() != ArtifactFile {
			return nil
		}
		return unpack(p, root)
	})
}

func unpack(file, root string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := path.Clean(hdr.Name)
		if hdr.Typeflag != tar.TypeReg || path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
			return fmt.Errorf("%s: refusing %s", file, hdr.Name)
		}
		dest := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		out, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, fs.FileMode(hdr.Mode&0o777))
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, tr); err != nil {
			out.Close()
			return err
		}
		if err := out.Close(); err != nil {
			return err
		}
	}
}

func writeJSON(file string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(file, append(data, '\n'), 0o644)
}

func ReadResult(file string) (*Result, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var r Result
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return &r, nil
}
