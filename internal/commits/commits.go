// Package commits checks Conventional Commits and takes the next version from them.
package commits

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/CosminMilica/arix/internal/config"
	"github.com/CosminMilica/arix/internal/gitx"
)

const TagPattern = "v[0-9]*.[0-9]*.[0-9]*"

type Commit struct {
	SHA    string
	Header string
	Body   string
}

type Rules struct {
	types     []string
	header    *regexp.Regexp
	breaking  *regexp.Regexp
	maxHeader int
}

var (
	featHeader  = regexp.MustCompile(`^feat(\([^)]*\))?: `)
	fixHeader   = regexp.MustCompile(`^(fix|perf|revert)(\([^)]*\))?: `)
	breakingRef = regexp.MustCompile(`(?m)^BREAKING[ -]CHANGE: `)
	version     = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)$`)
)

func NewRules(c config.Commits) (*Rules, error) {
	types := strings.Join(c.Types, "|")
	header, err := regexp.Compile(`^(` + types + `)(\((?:` + c.Scope + `)\))?(!)?: [^ ].*`)
	if err != nil {
		return nil, fmt.Errorf("commit header pattern: %w", err)
	}
	return &Rules{
		types:     c.Types,
		header:    header,
		breaking:  regexp.MustCompile(`^(` + types + `)(\([^)]*\))?!: `),
		maxHeader: c.MaxHeader,
	}, nil
}

// CheckHeader returns why header is not a Conventional Commits header, or "" when it is one.
func (r *Rules) CheckHeader(header string) string {
	if !r.header.MatchString(header) {
		return fmt.Sprintf("%q is not \"type(scope): subject\" with a type out of %s", header, strings.Join(r.types, ", "))
	}
	if n := len([]rune(header)); n > r.maxHeader {
		return fmt.Sprintf("%q is longer than %d characters", header, r.maxHeader)
	}
	return ""
}

// Bump is 3 for a major, 2 for a minor, 1 for a patch and 0 for no release.
func (r *Rules) Bump(commits []Commit) int {
	bump := 0
	for _, c := range commits {
		switch {
		case r.breaking.MatchString(c.Header) || breakingRef.MatchString(c.Body):
			return 3
		case featHeader.MatchString(c.Header):
			bump = max(bump, 2)
		case fixHeader.MatchString(c.Header):
			bump = max(bump, 1)
		}
	}
	return bump
}

// NextVersion is last (vX.Y.Z or X.Y.Z) raised by bump, or "" for bump 0.
func NextVersion(last string, bump int) (string, error) {
	m := version.FindStringSubmatch(last)
	if m == nil {
		return "", fmt.Errorf("%q is not vX.Y.Z", last)
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	patch, _ := strconv.Atoi(m[3])
	switch bump {
	case 3:
		return fmt.Sprintf("%d.0.0", major+1), nil
	case 2:
		return fmt.Sprintf("%d.%d.0", major, minor+1), nil
	case 1:
		return fmt.Sprintf("%d.%d.%d", major, minor, patch+1), nil
	}
	return "", nil
}

func IsVersion(v string) bool {
	return version.MatchString(v) && !strings.HasPrefix(v, "v")
}

// Log lists the non-merge commits of revs (a range such as base..head, or a single rev).
func Log(repo gitx.Repo, revs string) ([]Commit, error) {
	out, err := repo.Run("log", "--no-merges", "--format=%h %s%x1f%b%x1e", revs, "--")
	if err != nil {
		return nil, err
	}
	var commits []Commit
	for record := range strings.SplitSeq(out, "\x1e") {
		record = strings.TrimPrefix(record, "\n")
		if record == "" {
			continue
		}
		sha, rest, _ := strings.Cut(record, " ")
		header, body, _ := strings.Cut(rest, "\x1f")
		commits = append(commits, Commit{SHA: sha, Header: header, Body: body})
	}
	return commits, nil
}

// Next is the version after the last vX.Y.Z tag reachable from HEAD, from the commits since it; "" when
// none of them is a feat, fix, perf, revert or breaking change.
func (r *Rules) Next(repo gitx.Repo) (string, error) {
	last, err := repo.LastTag(TagPattern)
	if err != nil {
		return "", err
	}
	revs := "HEAD"
	if last != "" {
		revs = last + "..HEAD"
	} else {
		last = "v0.0.0"
	}
	commits, err := Log(repo, revs)
	if err != nil {
		return "", err
	}
	return NextVersion(last, r.Bump(commits))
}
