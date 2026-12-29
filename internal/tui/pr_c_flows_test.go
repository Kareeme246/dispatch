package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/Kareeme246/dispatch/internal/tools"
)

func openConnectorsLinear(t *testing.T, m *Model) {
	t.Helper()
	sendKey(m, ",")
	if m.settingsModal == nil {
		t.Fatal("expected settings modal")
	}
	for i := 0; m.settingsModal.tab != settingsTabConnectors && i < 8; i++ {
		sendKey(m, "e")
	}
	if m.settingsModal.tab != settingsTabConnectors {
		t.Fatalf("expected connectors tab, got %v", m.settingsModal.tab)
	}
	for i, item := range m.settingsModal.connectors.items {
		if item.name == model.SourceLinear {
			m.settingsModal.connectors.cursor = i
			return
		}
	}
	t.Fatal("Linear connector missing")
}

func TestLinearOAuthShowsAuthorizeURLWithCopyAndOpenActions(t *testing.T) {
	t.Setenv(config.LinearAPIKeyEnv, "")
	t.Setenv(config.LinearOAuthClientIDEnv, "")
	m, _, _, _ := newTestHarnessModel(t)
	m.cfg.Linear.OAuthClientID = "linear-client-1"
	copied := []string{}
	m.copyText = func(text string) tea.Cmd {
		copied = append(copied, text)
		return func() tea.Msg { return copiedMsg{} }
	}
	openConnectorsLinear(t, m)
	sendKey(m, "o")
	url := m.settingsModal.connectors.lastAuthorizeURL
	if !strings.Contains(url, "client_id=linear-client-1") {
		t.Fatalf("expected OAuth client ID in generated URL, got %q", url)
	}
	view := viewText(m)
	for _, want := range []string{"authorize url", "https://linear.app/oauth/authorize?", "code_challenge_method=", "S256", " y  copy url", " ⇧O  open url", "Generated Linear OAuth authorize URL"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected %q in connector view:\n%s", want, view)
		}
	}
	sendKey(m, "y")
	if len(copied) != 1 || copied[0] != url {
		t.Fatalf("expected y to copy authorize URL, got %v", copied)
	}
	if cmd := sendKey(m, "O"); cmd == nil {
		t.Fatal("expected O to return an open URL command")
	}
}

func TestLinearClearCredentialsConfirmationAndAccurateMessages(t *testing.T) {
	t.Setenv(config.LinearAPIKeyEnv, "")
	t.Setenv(config.LinearOAuthClientIDEnv, "")
	m, _, _, _ := newTestHarnessModel(t)
	openConnectorsLinear(t, m)
	sendKey(m, "x")
	if !strings.Contains(m.settingsModal.statusMsg, "No stored Linear credentials to clear") {
		t.Fatalf("expected accurate empty-clear message, got %q", m.settingsModal.statusMsg)
	}

	t.Setenv(config.LinearAPIKeyEnv, "env-key")
	sendKey(m, "x")
	if !strings.Contains(m.settingsModal.statusMsg, "LINEAR_API_KEY env var is still set") {
		t.Fatalf("expected env note for empty clear, got %q", m.settingsModal.statusMsg)
	}

	t.Setenv(config.LinearAPIKeyEnv, "")
	if err := issues.SaveLinearOAuthToken(m.cfg.LinearOAuthTokenPath(), &issues.LinearOAuthToken{AccessToken: "token"}); err != nil {
		t.Fatal(err)
	}
	sendKey(m, "x")
	if !strings.Contains(m.settingsModal.statusMsg, "Press x again") {
		t.Fatalf("expected confirmation prompt, got %q", m.settingsModal.statusMsg)
	}
	if _, err := os.Stat(m.cfg.LinearOAuthTokenPath()); err != nil {
		t.Fatalf("token must still exist before confirmation, err=%v", err)
	}
	sendKey(m, "esc")
	if m.settingsModal == nil || m.settingsModal.connectors.confirmClear {
		t.Fatal("expected Esc to cancel clear confirmation while keeping settings open")
	}
	if _, err := os.Stat(m.cfg.LinearOAuthTokenPath()); err != nil {
		t.Fatalf("token must still exist after cancel, err=%v", err)
	}
	sendKey(m, "x")
	sendKey(m, "x")
	if _, err := os.Stat(m.cfg.LinearOAuthTokenPath()); !os.IsNotExist(err) {
		t.Fatalf("expected token cleared after second x, err=%v", err)
	}
	if !strings.Contains(m.settingsModal.statusMsg, "Cleared stored Linear OAuth token") {
		t.Fatalf("expected accurate token clear message, got %q", m.settingsModal.statusMsg)
	}
}

func TestToolsManualURLAndRowZeroLabelMatchEnterAction(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.version = "0.2.0"
	m.toolMgr.SetDetectOptionsFn(func(ver string) tools.DetectOptions {
		return tools.DetectOptions{
			ExePath:        "/opt/homebrew/bin/dispatch",
			ResolvedPath:   "/opt/homebrew/Cellar/dispatch/0.2.0/bin/dispatch",
			CurrentVersion: ver,
		}
	})
	copied := []string{}
	m.copyText = func(text string) tea.Cmd {
		copied = append(copied, text)
		return func() tea.Msg { return copiedMsg{} }
	}
	sendKey(m, ",")
	for i := 0; m.settingsModal.tab != settingsTabTools && i < 8; i++ {
		sendKey(m, "e")
	}
	view := viewText(m)
	if !strings.Contains(view, "↵ copy command") {
		t.Fatalf("expected row 0 label to match Enter copying the command:\n%s", view)
	}
	sendKey(m, "enter")
	if len(copied) != 1 || !strings.Contains(copied[0], "brew upgrade dispatch") {
		t.Fatalf("expected Enter on row 0 to copy update command, got %v", copied)
	}
	if !strings.Contains(m.settingsModal.statusMsg, "Copied update command") {
		t.Fatalf("expected copied status, got %q", m.settingsModal.statusMsg)
	}

	manualIdx := -1
	var manualURL string
	for i, tool := range m.settingsModal.tools {
		if !tool.Installed && !tool.CanInstall && strings.TrimSpace(tool.ManualURL) != "" {
			manualIdx, manualURL = i, tool.ManualURL
			break
		}
	}
	if manualIdx < 0 {
		t.Fatalf("expected a manual-only tool in test fixtures: %+v", m.settingsModal.tools)
	}
	m.settingsModal.toolCursor = manualIdx + 1
	if v := viewText(m); !strings.Contains(v, "↵ show manual url") {
		t.Fatalf("expected manual-url label:\n%s", v)
	}
	sendKey(m, "enter")
	if m.settingsModal.manualURL != manualURL {
		t.Fatalf("expected Enter to reveal manual URL %q, got %q", manualURL, m.settingsModal.manualURL)
	}
	revealed := viewText(m)
	if !strings.Contains(revealed, manualURL) || !strings.Contains(revealed, " y  copy url   ⇧O  open url") {
		t.Fatalf("expected full manual URL with copy/open actions:\n%s", revealed)
	}
	sendKey(m, "y")
	if len(copied) != 2 || copied[1] != manualURL {
		t.Fatalf("expected y to copy manual URL, got %v", copied)
	}
	if cmd := sendKey(m, "O"); cmd == nil {
		t.Fatal("expected O to return open URL command")
	}
}

func TestAddProjectEmptyDirectoryLoadErrorAndClearManualError(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	root := t.TempDir()
	emptyDir := filepath.Join(root, "empty")
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "stale"), 0o755); err != nil {
		t.Fatal(err)
	}
	modal := newAddProjectModalAt(m.runner, m.store, emptyDir)
	view := modal.view(m.styles, 100, 40)
	if !strings.Contains(view, "empty directory - no git repositories here") {
		t.Fatalf("expected reachable empty-directory message despite parent row:\n%s", view)
	}
	modal.loadDir(root, "")
	if !strings.Contains(modal.view(m.styles, 100, 40), "stale") {
		t.Fatalf("expected stale directory visible before failed load")
	}
	filePath := filepath.Join(root, "not-a-dir")
	if err := os.WriteFile(filePath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	modal.loadDir(filePath, "")
	failedView := modal.view(m.styles, 100, 40)
	if !strings.Contains(failedView, "Cannot read") || strings.Contains(failedView, "stale") {
		t.Fatalf("expected failed load to clear stale listing and show error:\n%s", failedView)
	}
	modal.manualMode = true
	modal.errText = "Not a git repository"
	modal.update(keyPress("a"))
	if modal.errText != "" {
		t.Fatalf("expected manual typing to clear path error, got %q", modal.errText)
	}
	modal.errText = "old error"
	modal.update(tea.PasteMsg{Content: "path"})
	if modal.errText != "" {
		t.Fatalf("expected manual paste to clear path error, got %q", modal.errText)
	}
}

func TestHostDiscoveryReportsFailureAndRetries(t *testing.T) {
	m, _, runner, _ := newTestHarnessModel(t)
	runner.runFn = func(context.Context, string, string, ...string) ([]byte, []byte, error) {
		return nil, nil, errors.New("network offline")
	}
	m.addHostModal = newRegisterHostModal(m.hostsMgr)
	cmd := m.addHostModal.discoverCmd(nil)
	if cmd == nil {
		t.Fatal("expected discovery cmd")
	}
	m.Update(cmd())
	view := viewText(m)
	if !strings.Contains(view, "discovery failed") || !strings.Contains(view, " r  retry") {
		t.Fatalf("expected discovery failure and retry hint:\n%s", view)
	}
	runner.runFn = func(_ context.Context, _ string, name string, _ ...string) ([]byte, []byte, error) {
		if name == "tailscale" {
			return []byte(`{"Peer":{"gpu-box":{"HostName":"gpu-box","DNSName":"gpu-box.tail.ts.net.","OS":"linux","Online":true}}}`), nil, nil
		}
		return []byte("[]"), nil, nil
	}
	retryCmd := sendKey(m, "r")
	if retryCmd == nil || !m.addHostModal.discovering {
		t.Fatal("expected r to restart discovery")
	}
	pumpCmd(m, retryCmd)
	if got := viewText(m); !strings.Contains(got, "gpu-box") {
		t.Fatalf("expected retried discovery to show gpu-box:\n%s", got)
	}
}

func TestDuplicateHarnessProfileWarnsInsteadOfOverwriting(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	sendKey(m, ",")
	sendKey(m, "e")
	sendKey(m, "n")
	m.settingsModal.nameInput.SetValue("claude")
	m.settingsModal.envInput.SetValue("")
	m.settingsModal.formField = 2
	sendKey(m, "enter")
	if !strings.Contains(m.settingsModal.errText, "already exists") {
		t.Fatalf("expected duplicate profile warning, got %q", m.settingsModal.errText)
	}
	if !m.settingsModal.adding {
		t.Fatal("expected duplicate add to keep the form open")
	}
}

func TestAwaitingMergeReleaseHasOneEscLabel(t *testing.T) {
	m, _ := releaseModel(t)
	m.runs[0].Status = model.RunAwaitingMerge
	selectAgentByID(t, m, m.runs[0].ID)
	sendKey(m, "x")
	view := viewText(m)
	if strings.Contains(strings.ToLower(view), "esc cancel") {
		t.Fatalf("awaiting merge release must not show conflicting esc cancel:\n%s", view)
	}
	if !strings.Contains(view, "↵/esc keep tracking") {
		t.Fatalf("expected one enter/esc keep tracking label:\n%s", view)
	}
}

func TestWizardModelRefreshHintsAndNoHarnessSettingsHint(t *testing.T) {
	runner := &fakeRunner{paths: map[string]string{"agy": "/bin/agy"}}
	runErr := errors.New("offline")
	stdout := ""
	runner.runFn = func(context.Context, string, string, ...string) ([]byte, []byte, error) {
		return []byte(stdout), nil, runErr
	}
	reg := harness.NewRegistry(config.DefaultConfig(t.TempDir()), runner)
	info := agyInfo()
	info.Models = nil
	w := newOptionsWizard(t, info)
	w.harnessReg = reg
	pickOption(t, w, string(model.TaskImplement))
	pickOption(t, w, "agy")
	if cmd := w.loadModels(); cmd != nil {
		w.update(cmd())
	}
	view := strings.Join(w.renderVerticalAccordion(defaultStyles(), 80, 24, "⠋"), "\n")
	if !strings.Contains(view, "could not refresh models - showing cached") {
		t.Fatalf("expected refresh failure hint:\n%s", view)
	}
	runErr = nil
	stdout = ""
	cmd := w.loadModels()
	if cmd == nil {
		t.Fatal("expected refresh cmd")
	}
	w.update(cmd())
	view = strings.Join(w.renderVerticalAccordion(defaultStyles(), 80, 24, "⠋"), "\n")
	if !strings.Contains(view, "no models discovered - pick Custom model") {
		t.Fatalf("expected empty discovery hint:\n%s", view)
	}

	empty := newOptionsWizard(t, harness.HarnessInfo{Name: "claude", Enabled: true})
	pickOption(t, empty, string(model.TaskImplement))
	empty.update(keyPress("enter"))
	emptyView := strings.Join(empty.renderVerticalAccordion(defaultStyles(), 80, 24, "⠋"), "\n")
	if !strings.Contains(emptyView, "no installed harness") || !strings.Contains(emptyView, "turn one on in Settings") {
		t.Fatalf("expected no-harness settings hint:\n%s", emptyView)
	}
}

func TestWizardCancelXAndTextSafety(t *testing.T) {
	w := newOptionsWizard(t, agyInfo())
	if _, cancelled, _, _ := w.update(keyPress("x")); !cancelled {
		t.Fatal("expected x to cancel on a non-text option step")
	}
	dirty := newOptionsWizard(t, agyInfo())
	pickOption(t, dirty, string(model.TaskImplement))
	dirty.update(keyPress("x"))
	if !strings.Contains(dirty.contextInput.Value(), "x") {
		t.Fatalf("expected x typed into context, got %q", dirty.contextInput.Value())
	}
	dirty.update(keyPress("esc"))
	if dirty.currentStep() != stepTask {
		t.Fatalf("expected esc back to task, got %q", dirty.stepTitle(dirty.currentStep()))
	}
	if hint := dirty.stepHint(120); !strings.Contains(hint, "x/esc cancel") {
		t.Fatalf("expected x cancel hint, got %q", hint)
	}
	if _, cancelled, _, _ := dirty.update(keyPress("x")); cancelled || !dirty.cancelArmed {
		t.Fatal("expected dirty x to arm confirmation instead of discarding")
	}
	if hint := dirty.stepHint(120); !strings.Contains(hint, "press x again") {
		t.Fatalf("expected confirmation hint, got %q", hint)
	}
	if _, cancelled, _, _ := dirty.update(keyPress("x")); !cancelled {
		t.Fatal("expected second x to cancel after confirmation")
	}
}

func TestIssueEditorSelectOptionsFitNarrowWidth(t *testing.T) {
	st := defaultStyles()
	opts := make([]issues.CreateFieldOption, 0, 12)
	for _, label := range []string{"Alpha Platform Team", "Beta Infrastructure Team", "Gamma Product Team", "Delta Design Team", "Epsilon Security Team"} {
		opts = append(opts, issues.CreateFieldOption{Value: strings.ToLower(label), Label: label})
	}
	f := &editorDynamicField{spec: issues.CreateFieldSpec{Key: "team", Label: "Team", Type: issues.FieldTypeSelect, Options: opts}, optionIdx: 3}
	for _, width := range []int{30, 40, 60} {
		row := renderSelectFieldRow(st, f, width, true)
		if w := lipgloss.Width(row); w > width {
			t.Fatalf("width %d select row overflowed (%d): %q", width, w, ansi.Strip(row))
		}
		if plain := ansi.Strip(row); !strings.Contains(plain, "Delta Design") && !strings.Contains(plain, "…") {
			t.Fatalf("width %d row lost selected option marker: %q", width, plain)
		}
	}
}

func TestIssueEditorSchemaRetryAndBlockBeforeCreate(t *testing.T) {
	provider := &fakeCreatableProvider{
		name:        "tracker",
		displayName: "Tracker",
		available:   true,
		schemaErr:   errors.New("schema offline"),
		schema: issues.CreateSchema{
			SchemaVersion: issues.CreateSchemaVersion,
			Source:        "tracker",
			DisplayName:   "Tracker",
			Fields: []issues.CreateFieldSpec{
				{Key: "component", Label: "Component", Type: issues.FieldTypeText, Required: true},
			},
		},
	}
	m := newEditorTestModel(t, provider)
	pumpCmd(m, sendKey(m, "N"))
	if view := viewText(m); !strings.Contains(view, "schema offline") || !strings.Contains(view, "^R retry fields") {
		t.Fatalf("expected schema error with retry key:\n%s", view)
	}
	m.issueEditor.titleInput.SetValue("Retry issue")
	pumpCmd(m, sendKey(m, "ctrl+s"))
	if m.issueEditor == nil || !strings.Contains(m.issueEditor.errText, "before creating") {
		t.Fatalf("expected create blocked while schema failed, editor=%v err=%q", m.issueEditor != nil, m.issueEditor.errText)
	}
	if len(provider.createdReqs) != 0 {
		t.Fatalf("expected no create request while schema failed: %+v", provider.createdReqs)
	}
	provider.schemaErr = nil
	pumpCmd(m, sendKey(m, "ctrl+r"))
	if m.issueEditor.schemaErr["tracker"] != "" || len(m.issueEditor.fields) != 1 {
		t.Fatalf("expected r to retry schema and load fields, err=%q fields=%d", m.issueEditor.schemaErr["tracker"], len(m.issueEditor.fields))
	}
	m.issueEditor.fields[0].input.SetValue("api")
	pumpCmd(m, sendKey(m, "ctrl+s"))
	if m.issueEditor != nil || len(provider.createdReqs) != 1 {
		t.Fatalf("expected create after schema retry: editor=%v reqs=%d", m.issueEditor != nil, len(provider.createdReqs))
	}
}

func TestCreateAndDispatchSelectsCreatedProjectAndOpensWizard(t *testing.T) {
	provider := &fakeCreatableProvider{
		name:        model.SourceGitHub,
		displayName: "GitHub",
		available:   true,
		schema:      issues.DefaultGitHubCreateSchema(),
		createFn: func(proj model.Project, req issues.CreateIssueRequest) (*model.IssueDetail, error) {
			return &model.IssueDetail{Issue: model.Issue{Source: model.SourceGitHub, ID: "77", Title: req.Title, State: "open", Project: proj.Name}, Body: req.Body}, nil
		},
	}
	m := newEditorTestModel(t, provider)
	m.selectedProjectName = ""
	m.activePane = paneProjects
	m.projectCursor = 2
	pumpCmd(m, sendKey(m, "N"))
	if m.issueEditor == nil || m.issueEditor.project.Name != "beta" {
		t.Fatalf("expected editor to open for sidebar project beta, got %+v", m.issueEditor)
	}
	m.issueEditor.titleInput.SetValue("Beta issue")
	pumpCmd(m, sendKey(m, "ctrl+d"))
	if m.wizard == nil || m.wizard.req.Project != "beta" {
		t.Fatalf("expected create+dispatch wizard for beta, got wizard=%+v", m.wizard)
	}
	if sel, ok := m.selectedProject(); !ok || sel.Name != "beta" {
		t.Fatalf("expected created project selected, got %+v ok=%v", sel, ok)
	}
	found := false
	for _, it := range m.issues {
		if it.ID == "77" && it.Title == "Beta issue" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected created issue visible in main list, got %+v", m.issues)
	}
}

func TestOnboardingMarksCompletedAfterAddProjectSucceeds(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.DefaultConfig(tmp)
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	m := newModelWithDeps(cfg, st, &fakeRunner{}, &fakeDaemon{}, nil)
	if m.onboardingModal == nil {
		t.Fatal("expected onboarding modal")
	}
	m.onboardingModal.step = onboardStepProject
	sendKey(m, "enter")
	if m.addProjModal == nil || !m.onboardingAddProject {
		t.Fatal("expected onboarding add-project handoff")
	}
	proj := model.Project{Name: "gamma", LocalPath: filepath.Join(tmp, "gamma"), Repo: "gamma"}
	if _, err := st.UpsertProject(proj); err != nil {
		t.Fatal(err)
	}
	m.Update(projectAddedMsg{project: proj})
	loaded, err := config.Load(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.OnboardingCompleted {
		t.Fatal("expected OnboardingCompleted after add-project succeeded")
	}
	if m.addProjModal != nil {
		t.Fatal("expected add-project modal closed after success")
	}
}

type flakyScopeProvider struct {
	*scopedIssueProvider
	fail  bool
	calls int
}

func (p *flakyScopeProvider) ListScopes(context.Context) ([]issues.ScopeOption, error) {
	p.calls++
	if p.fail {
		return nil, errors.New("linear scope request failed")
	}
	return []issues.ScopeOption{{Scope: "OFF", Label: "team: OFF", Kind: "team"}}, nil
}

func (p *flakyScopeProvider) ValidateScope(_ context.Context, scope string) (string, error) {
	return strings.TrimSpace(scope), nil
}

func TestProjectScopeLoadFailureCanRetryWithR(t *testing.T) {
	flaky := &flakyScopeProvider{scopedIssueProvider: &scopedIssueProvider{fakeIssueProvider: &fakeIssueProvider{name: "linear", available: true}}, fail: true}
	m, _, _, _ := newTestHarnessModel(t)
	proj, _ := m.selectedProject()
	m.settingsModal = newSettingsModalWithConnectors(m.harnessReg, m.toolMgr, m.cfg, m.runner, m.issueReg, &proj, []issues.Provider{flaky})
	m.settingsModal.tab = settingsTabProject
	ps := m.settingsModal.project
	ps.providers = issues.ConfigurableOnly([]issues.Provider{flaky})
	ps.picking = true
	ps.syncChoiceCursor()
	pumpCmd(m, ps.initCmd())
	if !strings.Contains(viewText(m), "could not load scopes") || !strings.Contains(viewText(m), "r retry") {
		t.Fatalf("expected scope load error with retry hint:\n%s", viewText(m))
	}
	flaky.fail = false
	retryCmd := sendKey(m, "r")
	if retryCmd == nil {
		t.Fatal("expected r to retry scope loading")
	}
	pumpCmd(m, retryCmd)
	if flaky.calls < 2 || !strings.Contains(viewText(m), "team: OFF") {
		t.Fatalf("expected retried scope listing, calls=%d view:\n%s", flaky.calls, viewText(m))
	}
}
