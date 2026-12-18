package commits

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/CosminMilica/arix/internal/config"
	"github.com/CosminMilica/arix/internal/gitx"
)

func defaultRules(t *testing.T, scope string) *Rules {
	t.Helper()
	cfg, err := config.Parse([]byte("version: 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	if scope != "" {
		cfg.Commits.Scope = scope
	}
	r, err := NewRules(cfg.Commits)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCheckHeader(t *testing.T) {
	r := defaultRules(t, "")
	strict := defaultRules(t, `[a-z0-9][a-z0-9._/-]*`)
	cases := []struct {
		header       string
		ok, okStrict bool
	}{
		{"feat: add x", true, true},
		{"fix(agent): handle y", true, true},
		{"feat(P.5)!: publish the chart", true, false},
		{"fix(cv,profile): both", true, false},
		{"style: gofmt", true, true},
		{"feature: nope", false, false},
		{"feat:missing space", false, false},
		{"feat:  double space", false, false},
		{"feat(): empty scope", false, false},
		{"Merge branch 'main'", false, false},
		{"feat: " + strings.Repeat("x", 94), true, true},
		{"feat: " + strings.Repeat("x", 95), false, false},
		{"feat: " + strings.Repeat("é", 94), true, true},
	}
	for _, c := range cases {
		if got := r.CheckHeader(c.header) == ""; got != c.ok {
			t.Errorf("default %q: ok=%v, want %v", c.header, got, c.ok)
		}
		if got := strict.CheckHeader(c.header) == ""; got != c.okStrict {
			t.Errorf("strict %q: ok=%v, want %v", c.header, got, c.okStrict)
		}
	}
}

func TestBump(t *testing.T) {
	r := defaultRules(t, "")
	cases := []struct {
		name    string
		commits []Commit
		want    int
	}{
		{"none", []Commit{{Header: "docs: x"}, {Header: "chore(deps): y"}}, 0},
		{"fix", []Commit{{Header: "docs: x"}, {Header: "fix: y"}}, 1},
		{"perf", []Commit{{Header: "perf(agent): y"}}, 1},
		{"revert", []Commit{{Header: "revert: y"}}, 1},
		{"feat beats fix", []Commit{{Header: "fix: y"}, {Header: "feat(x): z"}, {Header: "fix: w"}}, 2},
		{"bang", []Commit{{Header: "feat: y"}, {Header: "refactor(api)!: drop v1"}}, 3},
		{"footer", []Commit{{Header: "fix: y", Body: "details\nBREAKING CHANGE: gone\n"}}, 3},
		{"footer dash", []Commit{{Header: "chore: y", Body: "BREAKING-CHANGE: gone"}}, 3},
		{"footer mid-line", []Commit{{Header: "chore: y", Body: "no BREAKING CHANGE: here"}}, 0},
	}
	for _, c := range cases {
		if got := r.Bump(c.commits); got != c.want {
			t.Errorf("%s: bump %d, want %d", c.name, got, c.want)
		}
	}
}

func TestNextVersion(t *testing.T) {
	cases := []struct {
		last string
		bump int
		want string
	}{
		{"v1.2.3", 0, ""},
		{"v1.2.3", 1, "1.2.4"},
		{"v1.2.3", 2, "1.3.0"},
		{"v1.2.3", 3, "2.0.0"},
		{"0.0.0", 2, "0.1.0"},
	}
	for _, c := range cases {
		got, err := NextVersion(c.last, c.bump)
		if err != nil || got != c.want {
			t.Errorf("NextVersion(%s, %d) = %q, %v; want %q", c.last, c.bump, got, err, c.want)
		}
	}
	if _, err := NextVersion("v1.2.3-rc1", 1); err == nil {
		t.Error("v1.2.3-rc1: want an error")
	}
}

func TestIsVersion(t *testing.T) {
	for v, want := range map[string]bool{"1.2.3": true, "v1.2.3": false, "1.2": false, "1.2.3-rc1": false, "": false} {
		if IsVersion(v) != want {
			t.Errorf("IsVersion(%q) != %v", v, want)
		}
	}
}

type testRepo struct {
	t *testing.T
	gitx.Repo
}

func newRepo(t *testing.T) testRepo {
	t.Helper()
	r := testRepo{t, gitx.Repo{Dir: t.TempDir()}}
	r.git("init", "-q", "-b", "main")
	return r
}

func (r testRepo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.Dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r testRepo) commit(msg string) {
	r.t.Helper()
	r.git("commit", "-q", "--allow-empty", "-m", msg)
}

func TestNextFromRepo(t *testing.T) {
	r := newRepo(t)
	rules := defaultRules(t, "")

	r.commit("chore: init")
	if v, err := rules.Next(r.Repo); err != nil || v != "" {
		t.Fatalf("no release commits: %q, %v", v, err)
	}
	r.commit("feat: first")
	if v, err := rules.Next(r.Repo); err != nil || v != "0.1.0" {
		t.Fatalf("untagged feat: %q, %v", v, err)
	}
	r.git("tag", "v0.1.0")
	r.git("tag", "not-a-version")
	if v, err := rules.Next(r.Repo); err != nil || v != "" {
		t.Fatalf("right after the tag: %q, %v", v, err)
	}
	r.commit("fix: bug")
	if v, _ := rules.Next(r.Repo); v != "0.1.1" {
		t.Fatalf("fix: %q", v)
	}

	r.git("checkout", "-q", "-b", "topic")
	r.commit("feat(x)!: breaking on a branch")
	r.git("checkout", "-q", "main")
	r.git("merge", "-q", "--no-ff", "-m", "Merge branch 'topic'", "topic")
	if v, _ := rules.Next(r.Repo); v != "1.0.0" {
		t.Fatalf("breaking change through a merge: %q", v)
	}
}

func TestLog(t *testing.T) {
	r := newRepo(t)
	r.commit("feat: one\n\nbody line\nBREAKING CHANGE: x")
	r.commit("fix: two")
	list, err := Log(r.Repo, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Header != "fix: two" || list[1].Header != "feat: one" {
		t.Fatalf("log: %+v", list)
	}
	if !strings.Contains(list[1].Body, "BREAKING CHANGE: x") || list[1].SHA == "" {
		t.Fatalf("body/sha: %+v", list[1])
	}
}
