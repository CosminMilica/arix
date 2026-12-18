package plan

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"

	"github.com/CosminMilica/arix/internal/lang"
	"github.com/CosminMilica/arix/internal/tools"
)

// GitHubJob is what a stage's matrix needs to start a job's runner; the steps come from the plan file.
type GitHubJob struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Runner    string     `json:"runner"`
	Timeout   int        `json:"timeout"`
	Setup     lang.Setup `json:"setup"`
	Download  bool       `json:"download"`
	Artifacts bool       `json:"artifacts"`
	Registry  string     `json:"registry"`
	Image     string     `json:"image"`
	History   bool       `json:"history"`
	Attest    bool       `json:"attest"`
	Release   bool       `json:"release"`
	// Tools keys the cache of the job's pinned tools: it changes when the set of tools or a version does.
	Tools string `json:"tools"`
}

// Stages is each stage's matrix as JSON, "[]" for an empty stage.
func (p *Plan) Stages(lock *tools.Lock) (map[string]string, error) {
	out := map[string]string{}
	for _, stage := range Stages {
		jobs := []GitHubJob{}
		for i := range p.Jobs {
			j := &p.Jobs[i]
			if j.Stage != stage {
				continue
			}
			jobs = append(jobs, GitHubJob{
				ID: j.ID, Name: j.Name, Runner: j.Runner, Timeout: j.Timeout, Setup: j.Setup,
				Download: p.NeedsArtifacts(j), Artifacts: len(j.Artifacts) > 0, Registry: j.Registry, Image: j.Image, History: j.History,
				Attest: j.Attest, Release: j.Release, Tools: toolsKey(lock, j.Tools),
			})
		}
		data, err := json.Marshal(jobs)
		if err != nil {
			return nil, err
		}
		out[stage] = string(data)
	}
	return out, nil
}

func toolsKey(lock *tools.Lock, names []string) string {
	if len(names) == 0 {
		return ""
	}
	names = slices.Sorted(slices.Values(names))
	h := sha256.New()
	for _, n := range names {
		v := ""
		if t := lock.Tools[n]; t != nil {
			v = t.Version
		}
		h.Write([]byte(n + "@" + v + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}
