package plan

import (
	"encoding/json"

	"github.com/CosminMilica/arix/internal/lang"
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
}

// Stages is each stage's matrix as JSON, "[]" for an empty stage.
func (p *Plan) Stages() (map[string]string, error) {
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
				Attest: j.Attest, Release: j.Release,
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
