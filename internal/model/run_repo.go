package model

import "strings"

type RunRepo struct {
	Name      string `json:"name,omitempty"`
	Path      string `json:"path,omitempty"`
	RemoteURL string `json:"remote_url,omitempty"`
	GitHost   string `json:"git_host,omitempty"`
	Owner     string `json:"owner,omitempty"`
	Repo      string `json:"repo,omitempty"`
}

type HookPrompt struct {
	Name   string `json:"name"`
	Label  string `json:"label,omitempty"`
	Prompt string `json:"prompt"`
}

type HookPrompts struct {
	Design *HookPrompt `json:"design,omitempty"`
	Review *HookPrompt `json:"review,omitempty"`
}

type HandoffState string

const (
	HandoffSending     HandoffState = "sending"
	HandoffWithdrawing HandoffState = "withdrawing"
)

func (p Project) RunRepo() RunRepo {
	return RunRepo{
		Name:      p.Name,
		Path:      p.LocalPath,
		RemoteURL: p.RemoteURL,
		GitHost:   p.GitHost,
		Owner:     p.Owner,
		Repo:      p.Repo,
	}
}

func (r Run) RepoProject() (Project, bool) {
	if strings.TrimSpace(r.Repo.Name) == "" {
		return Project{}, false
	}
	return Project{
		Name:      r.Repo.Name,
		LocalPath: r.Repo.Path,
		RemoteURL: r.Repo.RemoteURL,
		GitHost:   r.Repo.GitHost,
		Owner:     r.Repo.Owner,
		Repo:      r.Repo.Repo,
	}, true
}

func (r Run) IsMirror() bool {
	return r.Owner != ""
}

func (r Run) RunsHere() bool {
	host := strings.TrimSpace(r.AssignedHost)
	return r.Owner == "" && (host == "" || strings.EqualFold(host, "local"))
}
