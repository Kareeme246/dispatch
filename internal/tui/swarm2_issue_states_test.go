package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	xansi "github.com/charmbracelet/x/ansi"
)

func flatText(s string) string {
	return strings.Join(strings.Fields(xansi.Strip(s)), " ")
}

func mainPaneFlat(m *Model) string {
	return flatText(m.renderMainPane(m.computeLayout()))
}

func newIssueStateModel(t *testing.T, prov issues.Provider) *Model {
	t.Helper()
	m, _, _, _ := newTestHarnessModel(t)
	m.issueProviders = []issues.Provider{prov}
	m.issuesCache = map[string][]model.Issue{}
	m.issuesErrs = map[string]string{}
	m.issuesPending = map[string]bool{}
	m.issues = nil
	m.issueCursor = 0
	m.activePane = paneMain
	m.mainTab = tabIssues
	return m
}

type scriptedDetailProvider struct {
	*fakeIssueProvider
	detailMu sync.Mutex
	getCalls int
	getErr   error
}

func (p *scriptedDetailProvider) Get(ctx context.Context, proj model.Project, id string) (*model.IssueDetail, error) {
	p.detailMu.Lock()
	p.getCalls++
	err := p.getErr
	p.detailMu.Unlock()
	if err != nil {
		return nil, err
	}
	return p.fakeIssueProvider.Get(ctx, proj, id)
}

func (p *scriptedDetailProvider) setGetErr(err error) {
	p.detailMu.Lock()
	p.getErr = err
	p.detailMu.Unlock()
}

func runTestCmd(m *Model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	msg := cmd()
	if msg == nil {
		return
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			runTestCmd(m, c)
		}
		return
	}
	_, next := m.Update(msg)
	if next != nil {
		runTestCmd(m, next)
	}
}

func TestIssueEmptyLoadingAndErrorStatesWrapFullPaneAt60x20(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		gh := &fakeIssueProvider{name: "github", available: true}
		m := newIssueStateModel(t, gh)
		m.Update(tea.WindowSizeMsg{Width: 60, Height: 20})
		m.rebuildIssueList()
		view := viewText(m)
		flat := mainPaneFlat(m)
		if !strings.Contains(flat, "No open issues. Press c to start an agent without one.") {
			t.Fatalf("expected wrapped full recovery copy at 60 columns:\n%s", view)
		}
		if strings.Contains(view, "Select an issue") {
			t.Fatalf("empty issues must not show issue preview hint:\n%s", view)
		}
		if preview := m.renderIssuePreview(m.computeLayout().mainInnerW, 10); len(preview) != 0 {
			t.Fatalf("expected no preview for empty issues, got %v", preview)
		}
		main := xansi.Strip(m.renderMainPane(m.computeLayout()))
		divider := strings.Repeat("─", m.computeLayout().mainInnerW)
		if got := strings.Count(main, divider); got != 1 {
			t.Fatalf("expected only the header divider without a preview divider, got %d in:\n%s", got, main)
		}
	})

	t.Run("loading", func(t *testing.T) {
		gh := &fakeIssueProvider{name: "github", available: true}
		m := newIssueStateModel(t, gh)
		m.Update(tea.WindowSizeMsg{Width: 60, Height: 20})
		m.issuesPending[issuesCacheKey("alpha", "github")] = true
		view := viewText(m)
		flat := mainPaneFlat(m)
		if !strings.Contains(flat, "Loading issues...") {
			t.Fatalf("expected loading state:\n%s", view)
		}
		if strings.Contains(view, "Select an issue") {
			t.Fatalf("loading issues must not show issue preview hint:\n%s", view)
		}
	})

	t.Run("error", func(t *testing.T) {
		gh := &fakeIssueProvider{name: "github", available: true}
		m := newIssueStateModel(t, gh)
		m.Update(tea.WindowSizeMsg{Width: 60, Height: 20})
		m.issuesErrs[issuesCacheKey("alpha", "github")] = "API rate limit exceeded while listing issues"
		view := viewText(m)
		flat := mainPaneFlat(m)
		for _, want := range []string{
			"GitHub: API rate limit exceeded while listing issues",
			"Press r to retry.",
		} {
			if !strings.Contains(flat, want) {
				t.Fatalf("expected %q in wrapped error state:\n%s", want, view)
			}
		}
		if strings.Contains(view, "Select an issue") {
			t.Fatalf("error state must not show issue preview hint:\n%s", view)
		}
	})

	t.Run("no source command on own line and derives settings key", func(t *testing.T) {
		m := newIssueStateModel(t, &fakeIssueProvider{name: "github", available: false})
		m.issueProviders = nil
		keysPath := filepath.Join(t.TempDir(), "keys.toml")
		if err := os.WriteFile(keysPath, []byte("[keys.main]\ns = \"settings\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		km, warnings := loadKeyMap(keysPath)
		if len(warnings) != 0 {
			t.Fatalf("unexpected key warnings: %v", warnings)
		}
		m.keys = km
		m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
		view := viewText(m)
		flat := mainPaneFlat(m)
		if !strings.Contains(flat, "Press s for Settings (project tab), or run:") {
			t.Fatalf("expected settings key from keymap:\n%s", view)
		}
		if !strings.Contains(flat, "dispatch project set alpha --source linear=TEAM") {
			t.Fatalf("expected CLI recovery command:\n%s", view)
		}
		if strings.Contains(flat, "Press , for Settings") {
			t.Fatalf("hardcoded comma leaked into no-source copy:\n%s", view)
		}
		main := xansi.Strip(m.renderMainPane(m.computeLayout()))
		for _, line := range strings.Split(main, "\n") {
			if strings.Contains(line, "dispatch project set alpha") && strings.Contains(line, "No issue source") {
				t.Fatalf("expected CLI recovery command on its own line, got %q", line)
			}
		}
	})
}

func TestIssuePreviewShowsLoadingAndFailureWithRetry(t *testing.T) {
	issue := model.Issue{Source: "github", ID: "42", Title: "Implement TUI dashboard", State: "open"}
	prov := &scriptedDetailProvider{fakeIssueProvider: &fakeIssueProvider{
		name:      "github",
		available: true,
		note:      "GitHub issues via gh-axi",
		items:     []model.Issue{issue},
	}}
	m := newIssueStateModel(t, prov)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.issuesCache[issuesCacheKey("alpha", "github")] = []model.Issue{issue}
	m.rebuildIssueList()

	cmd := m.maybeLoadIssueDetailCmd()
	if cmd == nil {
		t.Fatal("expected detail fetch command")
	}
	loadingView := viewText(m)
	if !strings.Contains(mainPaneFlat(m), "loading details...") {
		t.Fatalf("expected loading line in preview:\n%s", loadingView)
	}

	prov.setGetErr(errors.New("rate limited"))
	runTestCmd(m, cmd)
	failedView := viewText(m)
	flat := mainPaneFlat(m)
	for _, want := range []string{"details failed: rate limited", "r retry"} {
		if !strings.Contains(flat, want) {
			t.Fatalf("expected %q in preview failure:\n%s", want, failedView)
		}
	}
	if next := m.maybeLoadIssueDetailCmd(); next != nil {
		t.Fatal("failed detail fetch must not silently retry on cursor moves")
	}

	prov.setGetErr(nil)
	refreshCmd := sendKey(m, "r")
	runTestCmd(m, refreshCmd)
	loadedView := viewText(m)
	loadedFlat := mainPaneFlat(m)
	if !strings.Contains(loadedFlat, "Detailed issue body for 42") || strings.Contains(loadedFlat, "details failed") {
		t.Fatalf("expected manual refresh to retry and load details:\n%s", loadedView)
	}
	prov.detailMu.Lock()
	calls := prov.getCalls
	prov.detailMu.Unlock()
	if calls < 2 {
		t.Fatalf("expected detail get to be retried, got %d calls", calls)
	}
}

func TestIssueExploreShowsFailureRetryAndProviderStatusNote(t *testing.T) {
	issue := model.Issue{Source: "github", ID: "42", Title: "Implement TUI dashboard", State: "open", URL: "https://example.com/42"}
	prov := &scriptedDetailProvider{fakeIssueProvider: &fakeIssueProvider{
		name:      "github",
		available: true,
		items:     []model.Issue{issue},
	}}
	m := newIssueStateModel(t, prov)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.issuesCache[issuesCacheKey("alpha", "github")] = []model.Issue{issue}
	m.rebuildIssueList()
	m.issueCursor = 0
	prov.setGetErr(errors.New("boom detail"))
	cmd := sendKey(m, "I")
	runTestCmd(m, cmd)
	if m.issueDetail == nil {
		t.Fatal("expected explore view open")
	}
	flat := mainPaneFlat(m)
	for _, want := range []string{"Detail fetch failed: boom detail", "r retry"} {
		if !strings.Contains(flat, want) {
			t.Fatalf("expected %q in explore failure:\n%s", want, viewText(m))
		}
	}

	unavailable := &fakeIssueProvider{name: "linear", available: false, note: "set LINEAR_API_KEY"}
	m2 := newIssueStateModel(t, unavailable)
	m2.issueProviders = []issues.Provider{unavailable}
	m2.issues = []model.Issue{{Source: "linear", ID: "ENG-12", Title: "Linear issue"}}
	m2.issueCursor = 0
	m2.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m2.openSelectedIssueDetail()
	if m2.issueDetail == nil {
		t.Fatal("expected explore view open for unavailable provider")
	}
	flat2 := mainPaneFlat(m2)
	if !strings.Contains(flat2, "(Full description unavailable: set LINEAR_API_KEY)") {
		t.Fatalf("expected provider StatusNote in explore view:\n%s", viewText(m2))
	}
}

func TestManualRefreshInvalidatesCacheAndSyncsOpenExploreIssue(t *testing.T) {
	issue := model.Issue{Source: "github", ID: "42", Title: "Original title", State: "open"}
	prov := &scriptedDetailProvider{fakeIssueProvider: &fakeIssueProvider{
		name:      "github",
		available: true,
		items:     []model.Issue{issue},
		details: map[string]*model.IssueDetail{
			"42": {
				Issue: model.Issue{Source: "github", ID: "42"},
				Body:  "Fresh body",
			},
		},
	}}
	m := newIssueStateModel(t, prov)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.issuesCache[issuesCacheKey("alpha", "github")] = []model.Issue{issue}
	m.rebuildIssueList()
	m.issueCursor = 0
	key := issueDetailKey("alpha", "github", "42")
	m.issueDetailCache[key] = &model.IssueDetail{
		Issue: model.Issue{Source: "github", ID: "42"},
		Body:  "Old cached body",
	}
	sendKey(m, "I")
	if view := viewText(m); !strings.Contains(mainPaneFlat(m), "Old cached body") {
		t.Fatalf("expected cached detail before refresh:\n%s", view)
	}
	prov.items = []model.Issue{{Source: "github", ID: "42", Title: "Updated title", State: "open"}}
	cmd := sendKey(m, "r")
	if _, exists := m.issueDetailCache[key]; exists {
		t.Fatal("expected manual refresh to invalidate project detail cache")
	}
	runTestCmd(m, cmd)
	if m.issueDetail == nil {
		t.Fatal("expected explore view to stay open")
	}
	if m.issueDetail.issue.Title != "Updated title" {
		t.Fatalf("expected explore issue synced from refreshed list, got %q", m.issueDetail.issue.Title)
	}
	flat := mainPaneFlat(m)
	if !strings.Contains(flat, "Fresh body") || strings.Contains(flat, "Old cached body") {
		t.Fatalf("expected freshly loaded detail:\n%s", viewText(m))
	}
}

func TestWizardContextShowsDetailLoadingFailureAndUnavailableNote(t *testing.T) {
	issue := model.Issue{Source: "github", ID: "42", Title: "Wizard context issue", State: "open"}
	prov := &scriptedDetailProvider{fakeIssueProvider: &fakeIssueProvider{
		name:      "github",
		available: true,
		items:     []model.Issue{issue},
	}}
	m := newIssueStateModel(t, prov)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.issuesCache[issuesCacheKey("alpha", "github")] = []model.Issue{issue}
	m.rebuildIssueList()
	m.issueCursor = 0

	cmd := m.openDispatchWizardForIssue(issue)
	if m.wizard == nil {
		t.Fatal("expected wizard open")
	}
	if cmd == nil {
		t.Fatal("expected detail fetch command for wizard")
	}
	contextFlat := func() string {
		return flatText(strings.Join(m.wizard.contextLines(m.styles, 44, m.spinner.View(), m.issueDetailRetryHint()), "\n"))
	}
	if got := contextFlat(); !strings.Contains(got, "loading details...") || strings.Contains(got, "(no description)") {
		t.Fatalf("expected loading line in wizard context, got %q", got)
	}
	key := issueDetailKey("alpha", "github", "42")
	m.Update(issueDetailLoadedMsg{key: key, err: errors.New("wizard boom")})
	failedFlat := contextFlat()
	for _, want := range []string{"details failed: wizard boom", "r retry"} {
		if !strings.Contains(failedFlat, want) {
			t.Fatalf("expected %q in wizard context failure, got %q", want, failedFlat)
		}
	}

	unavailable := &fakeIssueProvider{name: "linear", available: false, note: "set LINEAR_API_KEY"}
	m2 := newIssueStateModel(t, unavailable)
	m2.issueProviders = []issues.Provider{unavailable}
	m2.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	linearIssue := model.Issue{Source: "linear", ID: "ENG-12", Title: "Linear issue"}
	m2.issues = []model.Issue{linearIssue}
	m2.issueCursor = 0
	m2.openDispatchWizardForIssue(linearIssue)
	if m2.wizard == nil {
		t.Fatal("expected wizard open for unavailable provider")
	}
	contextFlat2 := flatText(strings.Join(m2.wizard.contextLines(m2.styles, 44, "", ""), "\n"))
	if !strings.Contains(contextFlat2, "(full description unavailable: set LINEAR_API_KEY)") {
		t.Fatalf("expected provider StatusNote in wizard context, got %q", contextFlat2)
	}
}

func TestWizardDetailStateIgnoresForeignKeysClearsNilAndGatesRetryHint(t *testing.T) {
	issue1 := model.Issue{Source: "github", ID: "41", Title: "Unrelated hovered issue", State: "open"}
	issue2 := model.Issue{Source: "github", ID: "42", Title: "Selected wizard issue", State: "open"}
	prov := &scriptedDetailProvider{fakeIssueProvider: &fakeIssueProvider{
		name:      "github",
		available: true,
		items:     []model.Issue{issue1, issue2},
	}}
	m := newIssueStateModel(t, prov)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.issuesCache[issuesCacheKey("alpha", "github")] = []model.Issue{issue1, issue2}
	m.rebuildIssueList()

	m.openDispatchWizardForIssue(issue2)
	if m.wizard == nil {
		t.Fatal("expected wizard open")
	}

	foreignKey := issueDetailKey("alpha", "github", "41")
	ownKey := issueDetailKey("alpha", "github", "42")
	m.Update(issueDetailLoadedMsg{key: foreignKey, err: errors.New("stale hover error")})
	if m.wizard.hasFailedIssueDetails() {
		t.Fatal("foreign issue detail failure must not mark wizard as failed")
	}
	if state := m.wizard.issueDetailStateFor(foreignKey); state.err != "" {
		t.Fatalf("foreign key must not be recorded in wizard states: %+v", state)
	}

	m.Update(issueDetailLoadedMsg{key: ownKey, detail: nil, err: nil})
	if state := m.wizard.issueDetailStateFor(ownKey); state.loading || state.err != "" {
		t.Fatalf("(nil, nil) response must clear wizard loading state, got %+v", state)
	}

	m.Update(issueDetailLoadedMsg{key: ownKey, err: errors.New("boom")})
	if !m.wizard.canRetryIssueDetails() {
		t.Fatal("expected retry enabled on stepTask")
	}
	if flat := mainPaneFlat(m); !strings.Contains(flat, "r retry") {
		t.Fatalf("expected retry hint on stepTask:\n%s", flat)
	}

	for i, step := range m.wizard.steps {
		if step == stepContext {
			m.wizard.stepIdx = i
			m.wizard.syncCursorForCurrentStep()
			break
		}
	}
	if m.wizard.canRetryIssueDetails() {
		t.Fatal("retry must be disabled while typing in stepContext")
	}
	if flat := mainPaneFlat(m); strings.Contains(flat, "r retry") {
		t.Fatalf("stepContext must not advertise r retry:\n%s", flat)
	}
	sendKey(m, "r")
	if got := m.wizard.typedContext(); got != "r" {
		t.Fatalf("pressing r on stepContext must type into context input, got %q", got)
	}

	for i, step := range m.wizard.steps {
		if step == stepModel {
			m.wizard.stepIdx = i
			m.wizard.syncCursorForCurrentStep()
			m.wizard.editingCustomModel = true
			break
		}
	}
	if m.wizard.canRetryIssueDetails() {
		t.Fatal("retry must be disabled while editingCustomModel")
	}
	if flat := mainPaneFlat(m); strings.Contains(flat, "r retry") {
		t.Fatalf("editingCustomModel must not advertise r retry:\n%s", flat)
	}

	multiLines := buildMultiIssueContextLinesWithState(
		m.styles,
		[]model.Issue{issue1, issue2},
		map[string]*model.IssueDetail{
			ownKey: {Issue: issue2, Body: ""},
		},
		map[string]issueDetailFetchState{
			ownKey: {err: "stale error"},
		},
		"alpha",
		"",
		"r retry",
		60,
	)
	multiFlat := flatText(strings.Join(multiLines, "\n"))
	if strings.Contains(multiFlat, "stale error") || !strings.Contains(multiFlat, "(no description)") {
		t.Fatalf("loaded empty-body detail in multi-issue context must render (no description) without stale error, got %q", multiFlat)
	}
}

func TestIssueExploreHeaderHidesListBadgesForCrumb(t *testing.T) {
	gh := &fakeIssueProvider{
		name:      "github",
		available: true,
		items:     []model.Issue{{Source: "github", ID: "42", Title: "Issue title", State: "open"}},
	}
	lin := &fakeIssueProvider{
		name:      "linear",
		available: false,
		note:      "missing LINEAR_API_KEY",
	}
	m := newIssueStateModel(t, gh)
	m.issueProviders = []issues.Provider{gh, lin}
	m.projects[0].Sources = map[string]string{"github": "acme/alpha", "linear": "ENG"}
	m.Update(tea.WindowSizeMsg{Width: 96, Height: 28})
	m.issuesCache[issuesCacheKey("alpha", "github")] = gh.items
	m.rebuildIssueList()
	m.toggleCurrentIssueSelection()

	listHeader := xansi.Strip(m.renderMainHeader(m.computeLayout(), true, 1))
	for _, want := range []string{"Linear unavailable", "1 selected"} {
		if !strings.Contains(listHeader, want) {
			t.Fatalf("expected list badge %q before opening explore, got %q", want, listHeader)
		}
	}

	m.openSelectedIssueDetail()
	focusHeader := xansi.Strip(m.renderMainHeader(m.computeLayout(), true, 1))
	if !strings.Contains(focusHeader, "› Issue gh#42") {
		t.Fatalf("expected focus breadcrumb in header, got %q", focusHeader)
	}
	for _, unwanted := range []string{"1 selected", "Linear unavailable", "syncing"} {
		if strings.Contains(focusHeader, unwanted) {
			t.Fatalf("focus view header must not include list badge %q: %q", unwanted, focusHeader)
		}
	}
}
