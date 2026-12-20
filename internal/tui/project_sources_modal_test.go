package tui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
)

type scopeListingProvider struct {
	*scopedIssueProvider
	scopes []issues.ScopeOption
}

func (p *scopeListingProvider) ListScopes(context.Context) ([]issues.ScopeOption, error) {
	return append([]issues.ScopeOption(nil), p.scopes...), nil
}

func (p *scopeListingProvider) ValidateScope(_ context.Context, scope string) (string, error) {
	return strings.TrimSpace(scope), nil
}

func TestProjectSourcesModalScopesLinearProjectAndGitHub(t *testing.T) {
	m, _, runner, _ := newTestHarnessModel(t)
	linear := &scopeListingProvider{
		scopedIssueProvider: &scopedIssueProvider{fakeIssueProvider: &fakeIssueProvider{
			name:      "linear",
			available: true,
			note:      "Linear issues via the Linear API",
			items:     []model.Issue{{ID: "ENG-77", Title: "Scoped Linear project issue", State: "Todo"}},
		}},
		scopes: []issues.ScopeOption{
			{Scope: "ENG/dispatch", Label: "project: dispatch (ENG)", Kind: "project"},
			{Scope: "ENG", Label: "team: ENG — Engineering", Kind: "team"},
		},
	}
	m.issueProviders = []issues.Provider{issues.NewGitHubProvider(runner), linear}
	m.activePane = paneProjects
	m.projectCursor = 1

	openCmd := sendKey(m, "S")
	if m.sourcesModal == nil {
		t.Fatal("expected sourcesModal open after pressing S on a project")
	}
	pumpCmd(m, openCmd)

	ghView := viewText(m)
	for _, want := range []string{"project sources · alpha", "github", "linear", "default (acme/alpha from git remote)", "↵ apply", "esc close"} {
		if !strings.Contains(ghView, want) {
			t.Fatalf("expected %q in GitHub tab of project sources modal:\n%s", want, ghView)
		}
	}

	sendKey(m, "tab")
	linView := viewText(m)
	for _, want := range []string{"linear scope", "project: dispatch (ENG)", "team: ENG — Engineering", "none (disable linear)"} {
		if !strings.Contains(linView, want) {
			t.Fatalf("expected %q in Linear tab of project sources modal:\n%s", want, linView)
		}
	}

	for i, c := range m.sourcesModal.choicesForActive() {
		if c.scope == "ENG/dispatch" {
			m.sourcesModal.cursor = i
			break
		}
	}
	pumpCmd(m, sendKey(m, "enter"))

	saved, err := m.store.GetProject("alpha")
	if err != nil {
		t.Fatalf("GetProject: %v", err)
	}
	if scope, ok := saved.SourceScope(model.SourceLinear); !ok || scope != "ENG/dispatch" {
		t.Fatalf("expected linear=ENG/dispatch persisted to store, got %q (ok=%v)", scope, ok)
	}

	sendKey(m, "shift+tab")
	sendKey(m, "/")
	if !m.sourcesModal.editing {
		t.Fatal("expected / to open custom GitHub scope input")
	}
	m.sourcesModal.input.SetValue("")
	m.Update(tea.PasteMsg{Content: "other/issues-repo\n"})
	valCmd := sendKey(m, "enter")
	pumpCmd(m, valCmd)

	saved, err = m.store.GetProject("alpha")
	if err != nil {
		t.Fatalf("GetProject after GitHub override: %v", err)
	}
	if scope, ok := saved.SourceScope(model.SourceGitHub); !ok || scope != "other/issues-repo" {
		t.Fatalf("expected github=other/issues-repo persisted, got %q (ok=%v)", scope, ok)
	}

	sendKey(m, "esc")
	if m.sourcesModal != nil {
		t.Fatal("expected Esc to close project sources modal")
	}
}
