package issues

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/Kareeme246/dispatch/internal/model"
)

var githubIssueURLPattern = regexp.MustCompile(`https?://[^\s/]+/[^\s/]+/[^\s/]+/issues/([0-9]+)`)

func DefaultGitHubCreateSchema() CreateSchema {
	return CreateSchema{
		SchemaVersion: CreateSchemaVersion,
		Source:        model.SourceGitHub,
		DisplayName:   "GitHub",
		Fields: []CreateFieldSpec{
			{
				Key:         "labels",
				Label:       "Labels",
				Type:        FieldTypeLabels,
				Placeholder: "bug, enhancement",
			},
			{
				Key:         "assignees",
				Label:       "Assignees",
				Type:        FieldTypeText,
				Placeholder: "octocat, @me",
			},
			{
				Key:         "milestone",
				Label:       "Milestone",
				Type:        FieldTypeText,
				Placeholder: "v1.0",
			},
			{
				Key:         "type",
				Label:       "Type",
				Type:        FieldTypeText,
				Placeholder: "bug, feature, task",
			},
		},
	}
}

func (g *GitHubProvider) CreateSchema(_ context.Context, _ model.Project) (CreateSchema, error) {
	return DefaultGitHubCreateSchema(), nil
}

func (g *GitHubProvider) Create(ctx context.Context, project model.Project, req CreateIssueRequest) (*model.IssueDetail, error) {
	owner, repo, ok := githubTargetRepo(project)
	if !ok {
		return nil, fmt.Errorf("project %q is missing GitHub owner/repo metadata", project.Name)
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		return nil, fmt.Errorf("issue title is required")
	}

	labels := mergeListField(req.Labels, req.Fields["labels"])
	assignees := mergeListField(req.Assignees, req.Fields["assignees"])
	milestone := strings.TrimSpace(req.Fields["milestone"])
	issueType := strings.TrimSpace(req.Fields["type"])

	args := []string{
		"issue", "create",
		"-R", owner + "/" + repo,
		"--title=" + title,
	}
	if strings.TrimSpace(req.Body) != "" {
		args = append(args, "--body="+req.Body)
	}
	for _, label := range labels {
		args = append(args, "--label="+label)
	}
	for _, assignee := range assignees {
		args = append(args, "--assignee="+assignee)
	}
	if milestone != "" {
		args = append(args, "--milestone="+milestone)
	}
	if issueType != "" {
		args = append(args, "--type="+issueType)
	}
	if project.GitHost != "" && !strings.EqualFold(project.GitHost, "github.com") {
		args = append(args, "--hostname", project.GitHost)
	}

	stdout, stderr, err := g.runner.Run(ctx, "", g.binary, args...)
	if err != nil {
		msg := strings.TrimSpace(string(stderr))
		if msg != "" {
			return nil, fmt.Errorf("gh-axi issue create failed: %s: %w", msg, err)
		}
		return nil, fmt.Errorf("gh-axi issue create failed: %w", err)
	}

	return parseCreatedGitHubIssue(string(stdout), project, req, labels, issueType)
}

func parseCreatedGitHubIssue(raw string, project model.Project, req CreateIssueRequest, labels []string, issueType string) (*model.IssueDetail, error) {
	detail, err := parseIssueDetail(raw, project, "")
	if err != nil || githubIssueNumber(detail.ID) == "" {
		detail = &model.IssueDetail{
			Issue: model.Issue{
				Source:  model.SourceGitHub,
				Project: project.Name,
			},
		}
		for _, line := range splitLines(raw) {
			trimmed := strings.TrimSpace(line)
			if k, v, ok := splitKV(trimmed); ok {
				switch k {
				case "number", "id":
					if n := githubIssueNumber(unquoteTOONValue(v)); n != "" {
						detail.ID = n
					}
				case "title":
					detail.Title = unquoteTOONValue(v)
				case "state":
					detail.State = unquoteTOONValue(v)
				case "url":
					detail.URL = unquoteTOONValue(v)
				case "type":
					detail.Type = unquoteTOONValue(v)
				}
			}
			if m := githubIssueURLPattern.FindStringSubmatch(trimmed); len(m) == 2 {
				if detail.URL == "" {
					detail.URL = m[0]
				}
				if detail.ID == "" {
					detail.ID = m[1]
				}
			}
		}
	}
	detail.ID = githubIssueNumber(detail.ID)
	if detail.ID == "" {
		return nil, fmt.Errorf("unexpected gh-axi issue create output: could not find created issue number")
	}
	if strings.TrimSpace(detail.Title) == "" {
		detail.Title = req.Title
	}
	if strings.TrimSpace(detail.State) == "" {
		detail.State = "open"
	}
	if strings.TrimSpace(detail.Body) == "" {
		detail.Body = req.Body
	}
	if len(detail.Labels) == 0 && len(labels) > 0 {
		detail.Labels = append([]string(nil), labels...)
	}
	if strings.TrimSpace(detail.Type) == "" && issueType != "" {
		detail.Type = issueType
	}
	if strings.TrimSpace(detail.URL) == "" {
		detail.URL = issueURL(project, detail.ID)
	}
	detail.Source = model.SourceGitHub
	detail.Project = project.Name
	return detail, nil
}
