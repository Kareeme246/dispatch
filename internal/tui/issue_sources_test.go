package tui

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	xansi "github.com/charmbracelet/x/ansi"
)

func (p *fakeIssueProvider) DisplayName() string { return providerDisplayName(p.name) }

func (p *fakeIssueProvider) Enabled(model.Project) bool { return true }

func (p *fakeIssueProvider) MatchesID(string) bool { return true }

func (p *fakeIssueProvider) IssueClosed(context.Context, model.Project, string) (bool, error) {
	return false, issues.ErrUnsupported
}

func (p *fakeIssueProvider) ValidateScope(context.Context, string) (string, error) {
	return "", issues.ErrUnsupported
}

type scopedIssueProvider struct {
	*fakeIssueProvider
	lists atomic.Int32
}

func (p *scopedIssueProvider) Enabled(project model.Project) bool {
	scope, _ := project.SourceScope(p.name)
	return scope != ""
}

func (p *scopedIssueProvider) List(ctx context.Context, project model.Project, state string, limit int) ([]model.Issue, error) {
	p.lists.Add(1)
	return p.fakeIssueProvider.List(ctx, project, state, limit)
}

func setSelectedProjectSource(m *Model, source, scope string) {
	for i, p := range m.projects {
		if p.Name == m.selectedProjectName {
			m.projects[i] = p.WithSource(source, scope)
		}
	}
}

func TestLinearIssuesShowOnlyForProjectsWithATeam(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	linear := &scopedIssueProvider{fakeIssueProvider: &fakeIssueProvider{
		name:      "linear",
		available: true,
		note:      "Linear issues via the Linear API",
		items:     []model.Issue{{ID: "ENG-12", Title: "Linear sourced issue", State: "In Progress"}},
	}}
	m.issueProviders = append(m.issueProviders, linear)
	m.activePane = paneMain
	m.mainTab = tabAgents
	pumpCmd(m, sendKey(m, "e"))

	if linear.lists.Load() != 0 {
		t.Fatal("expected no Linear request for a project without a Linear team")
	}
	if view := viewText(m); strings.Contains(view, "ENG-12") || strings.Contains(view, "Linear:") {
		t.Fatalf("expected no Linear issues or errors on a GitHub-only project:\n%s", view)
	}

	setSelectedProjectSource(m, "linear", "ENG")
	pumpCmd(m, m.loadIssuesCmd())
	if linear.lists.Load() != 1 {
		t.Fatalf("expected one Linear request once the project has a team, got %d", linear.lists.Load())
	}
	view := viewText(m)
	for _, want := range []string{"◇ gh#42", "◆ ENG-12", "Linear sourced issue"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected %q on the Issues tab:\n%s", want, view)
		}
	}
	if strings.Contains(view, "lin#") || strings.Contains(view, "#ENG-12") {
		t.Fatalf("expected Linear IDs without a gh-style prefix:\n%s", view)
	}
}

func TestMixedSourceBadgesLineUp(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.issues = []model.Issue{
		{Source: "github", ID: "7", Title: "Short"},
		{Source: "linear", ID: "ENG-12", Title: "Linear"},
		{Source: "tracker", ID: "T-1", Title: "Tracker"},
	}
	col := -1
	for _, it := range m.issues {
		row := xansi.Strip(m.renderIssueRow(it, 80, false, false))
		wantTag, _ := m.styles.sourceMark(it.Source)
		if !strings.Contains(row, wantTag) {
			t.Fatalf("expected source icon %q in row %q", wantTag, row)
		}
		before, _, _ := strings.Cut(row, it.Title)
		idx := lipgloss.Width(before)
		if col >= 0 && idx != col {
			t.Fatalf("expected titles to start in one column, got %d and %d in %q", col, idx, row)
		}
		col = idx
	}
}

func TestUnavailableSourceIsFlaggedNextToOtherIssues(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	linear := &scopedIssueProvider{fakeIssueProvider: &fakeIssueProvider{name: "linear", available: false, note: "set LINEAR_API_KEY"}}
	m.issueProviders = append(m.issueProviders, linear)
	setSelectedProjectSource(m, "linear", "ENG")
	m.activePane = paneMain
	m.mainTab = tabAgents
	pumpCmd(m, sendKey(m, "e"))

	view := viewText(m)
	if !strings.Contains(view, "gh#42") || !strings.Contains(view, "Linear unavailable") {
		t.Fatalf("expected GitHub issues plus a Linear warning in the header:\n%s", view)
	}
	if got := m.issuesErrText(); !strings.Contains(got, "Linear skipped: set LINEAR_API_KEY") {
		t.Fatalf("expected the skipped source in the error text, got %q", got)
	}
}

func TestIssueSourceNotesExplainHowToSetUpAProject(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	linear := &scopedIssueProvider{fakeIssueProvider: &fakeIssueProvider{name: "linear", available: true}}
	m.issueProviders = []issues.Provider{linear}
	note := m.noIssueSourcesNote()
	if !strings.Contains(note, "dispatch project set alpha --source linear=TEAM") {
		t.Fatalf("expected a setup hint for a project without sources, got %q", note)
	}
	if got := projectSourcesLabel(model.Project{Owner: "acme", Repo: "app", Sources: map[string]string{"linear": "ENG", "jira": ""}}); got != "github jira linear=ENG" {
		t.Fatalf("unexpected sources label %q", got)
	}
	if got := formatIssueBadge("linear", "ENG-12"); got != "ENG-12" {
		t.Fatalf("expected a bare Linear identifier, got %q", got)
	}
	if got := m.sourceDisplayName("linear"); got != "Linear" {
		t.Fatalf("expected the provider display name, got %q", got)
	}
}

type namedIssueProvider struct {
	*scopedIssueProvider
	displayName string
}

func (p *namedIssueProvider) DisplayName() string { return p.displayName }

func TestIssueDetailHeaderUsesProviderDisplayName(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	jira := &namedIssueProvider{
		scopedIssueProvider: &scopedIssueProvider{fakeIssueProvider: &fakeIssueProvider{
			name:      "jira",
			available: true,
			note:      "Jira Cloud",
			items:     []model.Issue{{Source: "jira", ID: "PROJ-12", Title: "External tracker issue", State: "Open"}},
			details: map[string]*model.IssueDetail{
				"PROJ-12": {
					Issue: model.Issue{Source: "jira", ID: "PROJ-12", Title: "External tracker issue", State: "Open"},
					Body:  "Details from Jira Cloud",
				},
			},
		}},
		displayName: "Jira Cloud",
	}
	m.issueProviders = []issues.Provider{jira}
	setSelectedProjectSource(m, "jira", "PROJ")
	m.activePane = paneMain
	m.mainTab = tabAgents
	pumpCmd(m, sendKey(m, "e"))
	pumpCmd(m, sendKey(m, "I"))

	if m.issueDetail == nil {
		t.Fatal("expected Shift+I on issue to open issueDetailView")
	}
	view := viewText(m)
	if !strings.Contains(view, "PROJ-12 · Jira Cloud") {
		t.Fatalf("expected provider display name in detail header:\n%s", view)
	}
}
