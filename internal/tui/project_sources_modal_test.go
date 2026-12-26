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

func TestUnifiedSettingsProjectTabScopesLinearAndGitHub(t *testing.T) {
	m, _, runner, _ := newTestHarnessModel(t)
	linear := &scopeListingProvider{
		scopedIssueProvider: &scopedIssueProvider{fakeIssueProvider: &fakeIssueProvider{
			name:      "linear",
			available: true,
			note:      "Linear issues via the Linear API",
			items:     []model.Issue{{ID: "OFF-77", Title: "Scoped Linear project issue", State: "Todo"}},
		}},
		scopes: []issues.ScopeOption{
			{Scope: "OFF/dispatch", Label: "project: dispatch · team OFF", Kind: "project"},
			{Scope: "OFF", Label: "team: OFF - Off", Kind: "team"},
		},
	}
	m.issueProviders = []issues.Provider{issues.NewGitHubProvider(runner), linear}
	m.activePane = paneProjects
	m.projectCursor = 1

	openCmd := sendKey(m, ",")
	if m.settingsModal == nil {
		t.Fatal("expected settingsModal open after pressing , on a project")
	}
	if m.settingsModal.tab != settingsTabProject {
		t.Fatalf("expected settingsModal to open on project tab when project is targeted, got %v", m.settingsModal.tab)
	}
	pumpCmd(m, openCmd)

	projView := viewText(m)
	for _, want := range []string{"settings", "project", "harnesses", "tools", "connectors", "project · alpha", "github", "default (acme/alpha)", "linear", "↵ configure", "esc close"} {
		if !strings.Contains(projView, want) {
			t.Fatalf("expected %q in Settings project tab:\n%s", want, projView)
		}
	}

	sendKey(m, "j")
	sendKey(m, "enter")
	linView := viewText(m)
	for _, want := range []string{"alpha · linear scope", "project: dispatch · team OFF", "team: OFF - Off", "none (disable linear)", "↵ apply", "esc back"} {
		if !strings.Contains(linView, want) {
			t.Fatalf("expected %q in Linear scope picker:\n%s", want, linView)
		}
	}

	for i, c := range m.settingsModal.project.choicesForSelected() {
		if c.scope == "OFF/dispatch" {
			m.settingsModal.project.choiceCursor = i
			break
		}
	}
	pumpCmd(m, sendKey(m, "enter"))

	saved, err := m.store.GetProject("alpha")
	if err != nil {
		t.Fatalf("GetProject: %v", err)
	}
	if scope, ok := saved.SourceScope(model.SourceLinear); !ok || scope != "OFF/dispatch" {
		t.Fatalf("expected linear=OFF/dispatch persisted to store, got %q (ok=%v)", scope, ok)
	}

	sendKey(m, "k")
	sendKey(m, "enter")
	sendKey(m, "/")
	if !m.settingsModal.project.editing {
		t.Fatal("expected / to open custom GitHub scope input")
	}
	m.settingsModal.project.input.SetValue("")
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
	if m.settingsModal != nil {
		t.Fatal("expected Esc to close settings modal")
	}
}
