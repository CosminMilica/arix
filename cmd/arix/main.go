// Command arix runs the CI/CD pipeline of a repository, the same way locally and in GitHub Actions.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"

	"github.com/CosminMilica/arix"
	"github.com/CosminMilica/arix/internal/commits"
	"github.com/CosminMilica/arix/internal/config"
	"github.com/CosminMilica/arix/internal/detect"
	"github.com/CosminMilica/arix/internal/gha"
	"github.com/CosminMilica/arix/internal/gitx"
	"github.com/CosminMilica/arix/internal/plan"
	"github.com/CosminMilica/arix/internal/release"
	"github.com/CosminMilica/arix/internal/tools"
)

var version = ""

const usage = `usage: arix [-C dir] <command>

  version                                 print the arix version
  doctor                                  validate arix.yaml and list the units found
  plan [--base <sha> [--head <sha>] [--title t]] [--publish=false] [--main] [--release] [--version X.Y.Z]
       [--out f] [--github]               the jobs of this run, only those whose files changed with --base;
                                          --head and --title are the pull request's, for its commits job;
                                          --release takes the version to release from the commits
  run [--plan f] [--out dir] [--artifacts-in dir] <job>
                                          run one job of the plan
  gate --plan f --results dir [--artifacts-in dir]
                                          the table of every job's result; fails unless all passed
  ci [--base <sha> | --all] [--publish] [--stage s]
                                          run the plan here, stage by stage: the jobs whose files changed
                                          since this branch left the default branch, every job with --all
  image build <name> <platform>           build and push one platform of an image by digest
  image publish <name>                    merge its platforms, trivy gate, SBOMs, cosign signature
  image tag <name>                        add the image's tags to the published digest
  chart publish <name>                    package, push and sign a chart at the release version
  security scan <scanner>                 run one scanner of the security job; fails at security.severity
  security summary <scanner>...           the table of the scanners' results
  commits check <range>                   every commit in range is a Conventional Commit
  commits title <title>                   a PR title is a Conventional Commit header
  commits next-version                    the next version from the commits since the last vX.Y.Z tag
  release version [--force X.Y.Z]         the version to release, checked; outputs version and sha
  release create --version X.Y.Z --target <sha> [files...]
                                          tag and publish the GitHub release
  release assets                          the release's files, their checksums and the cosign signature
  release publish                         tag and publish the plan's release with those files
  tools list                              the tools pinned in tools.lock
  tools install [--bin-dir dir] <name>... install pinned tools, checked against their sha256
  tools pin [--file f] [--platforms p,...] <name>...
                                          record the sha256 of each platform's download
`

type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

func main() {
	err := run(os.Args[1:], os.Stdout, os.Stderr)
	var ue usageError
	switch {
	case err == nil:
	case errors.As(err, &ue):
		fmt.Fprintf(os.Stderr, "arix: %s\n\n%s", ue.msg, usage)
		os.Exit(2)
	case errors.Is(err, errFailed):
		os.Exit(1)
	default:
		gha.Errorf(os.Stderr, "%v", err)
		os.Exit(1)
	}
}

// errFailed means the failures were already reported.
var errFailed = errors.New("failed")

func run(args []string, stdout, stderr io.Writer) error {
	dir := "."
	if len(args) >= 2 && args[0] == "-C" {
		dir, args = args[1], args[2:]
	}
	if len(args) == 0 {
		return usageError{"no command"}
	}
	repo := gitx.Repo{Dir: dir}
	switch cmd, rest := args[0], args[1:]; cmd {
	case "version":
		fmt.Fprintln(stdout, arixVersion())
		return nil
	case "doctor":
		return doctor(dir, stdout)
	case "commits":
		return commitsCmd(dir, repo, rest, stdout, stderr)
	case "release":
		return releaseCmd(dir, repo, rest, stdout, stderr)
	case "tools":
		return toolsCmd(rest, stdout)
	case "plan":
		return planCmd(dir, repo, rest, stdout, stderr)
	case "run":
		return runCmd(dir, repo, rest, stdout, stderr)
	case "gate":
		return gateCmd(dir, rest, stdout, stderr)
	case "ci":
		return ciCmd(dir, repo, rest, stdout, stderr)
	case "image":
		return imageCmd(dir, repo, rest, stdout, stderr)
	case "chart":
		return chartCmd(dir, repo, rest, stdout, stderr)
	case "security":
		return securityCmd(dir, repo, rest, stdout, stderr)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return nil
	default:
		return usageError{fmt.Sprintf("unknown command %q", cmd)}
	}
}

func arixVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		if info.Main.Version != "" && info.Main.Version != "(devel)" {
			return info.Main.Version
		}
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" {
				return "dev-" + s.Value
			}
		}
	}
	return "dev"
}

func rules(dir string) (*commits.Rules, error) {
	cfg, err := config.Load(dir)
	if err != nil {
		return nil, err
	}
	return commits.NewRules(cfg.Commits)
}

func doctor(dir string, stdout io.Writer) error {
	cfg, err := config.Load(dir)
	if err != nil {
		return err
	}
	if _, err := commits.NewRules(cfg.Commits); err != nil {
		return err
	}
	units, err := detect.Units(dir, cfg)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "arix %s\n", arixVersion())
	for _, bin := range []string{"git", "gh", "docker"} {
		if p, err := exec.LookPath(bin); err == nil {
			fmt.Fprintf(stdout, "  %-7s %s\n", bin, p)
		} else {
			fmt.Fprintf(stdout, "  %-7s not found\n", bin)
		}
	}
	fmt.Fprintf(stdout, "%s: valid\nunits:\n", config.FileName)
	if len(units) == 0 {
		fmt.Fprintln(stdout, "  none")
	}
	for _, u := range units {
		fmt.Fprintf(stdout, "  %-7s %s\n", u.Lang, u.Path)
	}
	return nil
}

func commitsCmd(dir string, repo gitx.Repo, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return usageError{"commits: missing subcommand"}
	}
	r, err := rules(dir)
	if err != nil {
		return err
	}
	switch args[0] {
	case "check":
		if len(args) != 2 {
			return usageError{"commits check takes one range, e.g. base..head"}
		}
		list, err := commits.Log(repo, args[1])
		if err != nil {
			return err
		}
		failed := false
		for _, c := range list {
			if why := r.CheckHeader(c.Header); why != "" {
				gha.Errorf(stderr, "%s %s", c.SHA, why)
				failed = true
			}
		}
		if failed {
			return errFailed
		}
		fmt.Fprintf(stdout, "Every commit in %s follows Conventional Commits.\n", args[1])
		return nil
	case "title":
		if len(args) != 2 {
			return usageError{"commits title takes the title as one argument"}
		}
		if why := r.CheckHeader(args[1]); why != "" {
			gha.Errorf(stderr, "PR title %s; squash merges use it as the commit message", why)
			return errFailed
		}
		fmt.Fprintln(stdout, "The PR title follows Conventional Commits.")
		return nil
	case "next-version":
		if len(args) != 1 {
			return usageError{"commits next-version takes no arguments"}
		}
		v, err := r.Next(repo)
		if err != nil {
			return err
		}
		if v != "" {
			fmt.Fprintln(stdout, v)
		}
		return nil
	default:
		return usageError{fmt.Sprintf("commits: unknown subcommand %q", args[0])}
	}
}

func releaseCmd(dir string, repo gitx.Repo, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return usageError{"release: missing subcommand"}
	}
	switch args[0] {
	case "version":
		fs := flag.NewFlagSet("release version", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		force := fs.String("force", "", "")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
			return usageError{"release version takes only --force X.Y.Z"}
		}
		r, err := rules(dir)
		if err != nil {
			return err
		}
		v, err := release.Version(repo, r, *force)
		if err != nil {
			return err
		}
		sha, err := repo.Run("rev-parse", "HEAD")
		if err != nil {
			return err
		}
		if v == "" {
			fmt.Fprintln(stdout, "No feat, fix, perf, revert or breaking change since the last release: nothing to release.")
		} else {
			fmt.Fprintf(stdout, "Release: %s\n", v)
		}
		for _, err := range []error{
			gha.SetOutput("version", v),
			gha.SetOutput("sha", strings.TrimSpace(sha)),
			gha.Summary(fmt.Sprintf("Release: %s\n", cmpOr(v, "none"))),
		} {
			if err != nil {
				return err
			}
		}
		return nil
	case "create":
		fs := flag.NewFlagSet("release create", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		v := fs.String("version", "", "")
		target := fs.String("target", "", "")
		if err := fs.Parse(args[1:]); err != nil || *v == "" || *target == "" {
			return usageError{"release create needs --version X.Y.Z and --target <sha>"}
		}
		return release.Create(dir, *v, *target, fs.Args())
	case "assets", "publish":
		fs := flag.NewFlagSet("release "+args[0], flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		planFile := fs.String("plan", "", "")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
			return usageError{"release " + args[0] + " takes only --plan plan.json"}
		}
		p, _, err := loadPlan(dir, repo, *planFile, stderr)
		if err != nil {
			return err
		}
		if p.Version == "" {
			return fmt.Errorf("the plan releases no version")
		}
		out := filepath.Join(dir, plan.ReleaseDir)
		if args[0] == "assets" {
			return releaseAssets(dir, p, out, stdout, stderr)
		}
		entries, err := os.ReadDir(out)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		var files []string
		for _, e := range entries {
			files = append(files, filepath.Join(plan.ReleaseDir, e.Name()))
		}
		return release.Create(dir, p.Version, p.SHA, files)
	default:
		return usageError{fmt.Sprintf("release: unknown subcommand %q", args[0])}
	}
}

// releaseAssets gathers the release's files with their checksums and signs the checksums with cosign.
func releaseAssets(dir string, p *plan.Plan, out string, stdout, stderr io.Writer) error {
	names, err := release.Collect(dir, p.Assets, out)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		fmt.Fprintf(stdout, "v%s attaches no files\n", p.Version)
		return nil
	}
	sums := filepath.Join(plan.ReleaseDir, release.Checksums)
	cmd := exec.Command("cosign", "sign-blob", "--yes", "--bundle", sums+".sigstore.json", sums)
	cmd.Dir = dir
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("cosign sign-blob: %w", err)
	}
	fmt.Fprintf(stdout, "v%s attaches %s\n", p.Version, strings.Join(names, ", "))
	return gha.SetOutput("checksums", sums)
}

func cmpOr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

func toolsCmd(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return usageError{"tools: missing subcommand"}
	}
	switch args[0] {
	case "list":
		lock, err := tools.ParseLock(arix.ToolsLock)
		if err != nil {
			return err
		}
		for _, name := range lock.Names() {
			fmt.Fprintf(stdout, "%-16s %s\n", name, lock.Tools[name].Version)
		}
		return nil
	case "install":
		fs := flag.NewFlagSet("tools install", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		binDir := fs.String("bin-dir", "", "")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() == 0 {
			return usageError{"tools install [--bin-dir dir] <name>..."}
		}
		lock, err := tools.ParseLock(arix.ToolsLock)
		if err != nil {
			return err
		}
		cache, err := tools.DefaultCacheDir()
		if err != nil {
			return err
		}
		if *binDir == "" {
			*binDir = filepath.Join(cache, "bin")
		}
		in := &tools.Installer{Lock: lock, CacheDir: cache}
		for _, name := range fs.Args() {
			p, err := in.Install(name, *binDir)
			if err != nil {
				return err
			}
			fmt.Fprintf(stdout, "%s %s -> %s\n", name, lock.Tools[name].Version, p)
		}
		abs, err := filepath.Abs(*binDir)
		if err != nil {
			return err
		}
		if gha.InActions() {
			fmt.Fprintf(stdout, "On PATH from the next step; in this step run them from %s.\n", abs)
		}
		return gha.AddPath(abs)
	case "pin":
		fs := flag.NewFlagSet("tools pin", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		file := fs.String("file", "tools.lock", "")
		platforms := fs.String("platforms", "", "")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() == 0 {
			return usageError{"tools pin [--file f] [--platforms p,...] <name>..."}
		}
		data, err := os.ReadFile(*file)
		if err != nil {
			return err
		}
		lock, err := tools.ParseLock(data)
		if err != nil {
			return err
		}
		in := &tools.Installer{Lock: lock}
		for _, name := range fs.Args() {
			var only []string
			if *platforms != "" {
				only = strings.Split(*platforms, ",")
			}
			if err := in.Pin(name, only); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "pinned %s %s\n", name, lock.Tools[name].Version)
		}
		out, err := lock.Marshal()
		if err != nil {
			return err
		}
		return os.WriteFile(*file, out, 0o644)
	default:
		return usageError{fmt.Sprintf("tools: unknown subcommand %q", args[0])}
	}
}
