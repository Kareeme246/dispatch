package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestIssueEditorDraftAutoSaveRestoreAndNoDraftBehavior(t *testing.T) {
	provider := &fakeCreatableProvider{
		name:        model.SourceGitHub,
		displayName: "GitHub",
		available:   true,
		schema:      issues.DefaultGitHubCreateSchema(),
		createFn: func(proj model.Project, req issues.CreateIssueRequest) (*model.IssueDetail, error) {
			return &model.IssueDetail{Issue: model.Issue{Source: model.SourceGitHub, ID: "77", Title: req.Title, Project: proj.Name}, Body: req.Body}, nil
		},
	}
	m := newEditorTestModel(t, provider)
	pumpCmd(m, sendKey(m, "N"))
	if m.issueEditor == nil {
		t.Fatal("expected issue editor open")
	}
	m.issueEditor.titleInput.SetValue("Draft title with x")
	m.issueEditor.bodyInput.SetValue("Draft body line")
	m.issueEditor.fields[0].input.SetValue("bug")
	sendKey(m, "esc")
	if m.issueEditor != nil {
		t.Fatal("expected Esc to close editor after auto-saving")
	}

	pumpCmd(m, sendKey(m, "N"))
	if m.issueEditor == nil {
		t.Fatal("expected editor reopen")
	}
	if m.issueEditor.titleInput.Value() != "Draft title with x" || m.issueEditor.bodyInput.Value() != "Draft body line" {
		t.Fatalf("draft not restored: title=%q body=%q", m.issueEditor.titleInput.Value(), m.issueEditor.bodyInput.Value())
	}
	if m.issueEditor.fields[0].value() != "bug" {
		t.Fatalf("dynamic field draft not restored: %q", m.issueEditor.fields[0].value())
	}
	if !m.issueEditor.draftRestored || !strings.Contains(viewText(m), "draft restored") {
		t.Fatalf("expected visible draft restored state:\n%s", viewText(m))
	}

	pumpCmd(m, sendKey(m, "ctrl+s"))
	if m.issueEditor != nil {
		t.Fatal("expected editor closed after create")
	}
	pumpCmd(m, sendKey(m, "N"))
	if m.issueEditor == nil {
		t.Fatal("expected editor reopen after create")
	}
	if m.issueEditor.draftRestored || strings.Contains(viewText(m), "draft restored") {
		t.Fatalf("expected successful create to clear the saved draft:\n%s", viewText(m))
	}
	sendKey(m, "esc")

	other := newEditorTestModel(t, provider)
	pumpCmd(other, sendKey(other, "N"))
	sendKey(other, "esc")
	pumpCmd(other, sendKey(other, "N"))
	if other.issueEditor.draftRestored || strings.Contains(viewText(other), "draft restored") {
		t.Fatalf("expected no draft restore for an untouched editor:\n%s", viewText(other))
	}
}

func TestNewIssueWizardDraftAutoSaveRestoreAndNoDraftBehavior(t *testing.T) {
	m, _, _, st := newTestHarnessModel(t)
	withDispatchSource(m, st)
	m.activePane = paneMain
	m.mainTab = tabAgents
	sendKey(m, "c")
	if m.wizard == nil {
		t.Fatal("expected new issue wizard")
	}
	m.Update(tea.PasteMsg{Content: "Saved wizard title with x"})
	sendKey(m, "tab")
	m.Update(tea.PasteMsg{Content: "Saved wizard body"})
	sendKey(m, "esc")
	if m.wizard != nil {
		t.Fatal("expected Esc to close wizard without losing draft")
	}

	sendKey(m, "c")
	if m.wizard == nil {
		t.Fatal("expected wizard reopen")
	}
	if m.wizard.titleInput.Value() != "Saved wizard title with x" || m.wizard.bodyInput.Value() != "Saved wizard body" {
		t.Fatalf("wizard draft not restored: title=%q body=%q", m.wizard.titleInput.Value(), m.wizard.bodyInput.Value())
	}
	if !m.wizard.draftRestored || !strings.Contains(viewText(m), "draft restored") {
		t.Fatalf("expected visible wizard draft restored state:\n%s", viewText(m))
	}
	sendKey(m, "esc")

	fresh, _, _, freshStore := newTestHarnessModel(t)
	withDispatchSource(fresh, freshStore)
	fresh.activePane = paneMain
	fresh.mainTab = tabAgents
	sendKey(fresh, "c")
	if fresh.wizard.draftRestored || strings.Contains(viewText(fresh), "draft restored") {
		t.Fatalf("expected no draft restore for an untouched wizard:\n%s", viewText(fresh))
	}
}

func TestInboxAttentionDotsShowWaitingRunsInOtherProjects(t *testing.T) {
	working := model.Run{ID: "run-alpha", Project: "alpha", Source: "github", IssueID: "1", Status: model.RunWorking, StatusMsg: "working", UpdatedAt: time.Now()}
	waiting := permissionRun("run-beta", "OFF-99", testPrompt, "hb", time.Minute)
	waiting.Project = "beta"
	m, _ := inboxModel(t, 140, 40, working, waiting)
	if got := len(m.inboxRuns()); got != 0 {
		t.Fatalf("expected project-scoped inbox to hide beta's waiting run while alpha is selected, got %d", got)
	}
	view := viewText(m)
	if !strings.Contains(view, "beta ●") {
		t.Fatalf("expected per-project attention dot next to beta in sidebar:\n%s", view)
	}
	m.selectProjectByName("beta")
	m.syncInbox(true)
	if got := len(m.inboxRuns()); got != 1 {
		t.Fatalf("expected beta inbox to show its waiting run after selecting beta, got %d", got)
	}
}

func TestWideInboxAutoOpensAt140ColumnsNotBefore(t *testing.T) {
	m, _ := inboxModel(t, 139, 45, permissionRun("run-a", "OFF-21", testPrompt, "h1", time.Minute))
	if m.inboxWide() || strings.Contains(viewText(m), "┌") {
		t.Fatalf("expected narrow inbox below 140 columns: width=%d wide=%v focused=%v\n%s", m.width, m.inboxWide(), m.inboxFocused(), viewText(m))
	}
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 45})
	if !m.inboxWide() || !strings.Contains(viewText(m), "┌") || !strings.Contains(viewText(m), "NEEDS YOU 1") {
		t.Fatalf("expected wide inbox at 140 columns:\n%s", viewText(m))
	}
}

func designRunFixture(t *testing.T) (model.Run, string) {
	t.Helper()
	dir := t.TempDir()
	summary := "Add a dark mode toggle\nKeep contrast readable"
	if err := os.WriteFile(filepath.Join(dir, "design-summary.md"), []byte(summary), 0o644); err != nil {
		t.Fatal(err)
	}
	since := time.Now().Add(-time.Minute)
	run := model.Run{
		ID: "run-design", Project: "alpha", Source: "linear", IssueID: "OFF-44", IssueTitle: "Design toggle",
		Task: model.TaskDesignImplement, DesignHook: "lavish-axi", Harness: "claude", Model: "opus",
		AssignedHost: "local", Status: model.RunIdle, StatusMsg: "design ready", ArtifactDir: dir, UpdatedAt: since,
		Actions: []model.RunAction{
			{Kind: model.ActionApproveDesign, Label: "approve design", Pending: true, Since: since},
			{Kind: model.ActionOpenBoard, Label: "open board", URL: "http://127.0.0.1:4387/design/1", Since: since},
		},
	}
	return run, summary
}

func TestDesignApprovalShowsContentAndRequiresSecondExplicitApprove(t *testing.T) {
	run, _ := designRunFixture(t)
	m, acts := inboxModel(t, 160, 45, run)
	sendKey(m, "tab")
	view := viewText(m)
	for _, want := range []string{"design summary", "Add a dark mode toggle", "Keep contrast readable", "http://127.0.0.1:4387/design/1", "approve design"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected %q in inbox design card:\n%s", want, view)
		}
	}
	acts.result.Message = "Approved design"
	sendKey(m, "a")
	if len(acts.acted) != 0 {
		t.Fatalf("first a approved before explicit confirmation: %+v", acts.acted)
	}
	if !strings.Contains(m.toastText, "Review the design summary") {
		t.Fatalf("expected review/confirm toast, got %q", m.toastText)
	}
	cmd := sendKey(m, "a")
	pumpCmd(m, cmd)
	if len(acts.acted) != 1 || acts.acted[0].Kind != model.ActionApproveDesign {
		t.Fatalf("expected second a to approve design, got %+v", acts.acted)
	}

	m2, acts2 := inboxModel(t, 160, 45, run)
	m2.openRunDetail(run, "")
	detail := viewText(m2)
	for _, want := range []string{"◆ DESIGN", "Add a dark mode toggle", "Keep contrast readable", "http://127.0.0.1:4387/design/1", "open in needs-you"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("expected %q in run detail design view:\n%s", want, detail)
		}
	}
	if strings.Contains(detail, "approve the design") {
		t.Fatalf("run detail must not promise Enter approves the design:\n%s", detail)
	}
	sendKey(m2, "enter")
	if m2.runDetail != nil || !m2.inboxFocused() {
		t.Fatal("expected Enter in design run detail to open in needs-you")
	}
	if len(acts2.acted) != 0 {
		t.Fatalf("Enter must not silently approve design: %+v", acts2.acted)
	}
}
