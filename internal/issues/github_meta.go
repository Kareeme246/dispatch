package issues

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	githubMetaBinary = "gh"
	githubMetaFields = "number,state,assignees,labels"
)

type githubMeta struct {
	Number    int    `json:"number"`
	State     string `json:"state"`
	Assignees []struct {
		Login string `json:"login"`
	} `json:"assignees"`
	Labels []struct {
		Name  string `json:"name"`
		Color string `json:"color"`
	} `json:"labels"`
}

func (m githubMeta) apply(issue *model.Issue) {
	issue.StateType = strings.ToLower(m.State)
	if len(m.Assignees) > 0 {
		issue.Assignee = m.Assignees[0].Login
	}
	if len(m.Labels) == 0 {
		return
	}
	issue.Labels = nil
	for _, label := range m.Labels {
		issue.Labels = append(issue.Labels, label.Name)
		setLabelColor(issue, label.Name, label.Color)
	}
}

func githubMetaRepo(project model.Project) (string, bool) {
	owner, repo, ok := githubTargetRepo(project)
	if !ok {
		return "", false
	}
	slug := owner + "/" + repo
	if project.GitHost != "" && !strings.EqualFold(project.GitHost, "github.com") {
		slug = project.GitHost + "/" + slug
	}
	return slug, true
}

func (g *GitHubProvider) fetchMeta(ctx context.Context, project model.Project, out any, args ...string) bool {
	repo, ok := githubMetaRepo(project)
	if !ok {
		return false
	}
	if _, err := g.runner.LookPath(githubMetaBinary); err != nil {
		return false
	}
	stdout, _, err := g.runner.Run(ctx, "", githubMetaBinary, append(args, "-R", repo)...)
	return err == nil && json.Unmarshal(stdout, out) == nil
}

func (g *GitHubProvider) listMeta(ctx context.Context, project model.Project, state string, limit int) []githubMeta {
	var metas []githubMeta
	if !g.fetchMeta(ctx, project, &metas, "issue", "list", "--state", state, "--limit", strconv.Itoa(limit), "--json", githubMetaFields) {
		return nil
	}
	return metas
}

func applyListMeta(issues []model.Issue, metas []githubMeta) {
	byID := make(map[string]githubMeta, len(metas))
	for _, m := range metas {
		byID[strconv.Itoa(m.Number)] = m
	}
	for i := range issues {
		if m, ok := byID[issues[i].ID]; ok {
			m.apply(&issues[i])
		}
	}
}

func (g *GitHubProvider) enrichDetail(ctx context.Context, project model.Project, id string, detail *model.IssueDetail) {
	var meta githubMeta
	if g.fetchMeta(ctx, project, &meta, "issue", "view", id, "--json", githubMetaFields) {
		meta.apply(&detail.Issue)
	}
}
