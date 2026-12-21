package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

type fakeCloseCall struct {
	id    string
	force bool
}

type fakeSessionState struct {
	suspendedIDs []string
	closed       []fakeCloseCall
	needsForce   bool
	keepReason   string
	closeStatus  model.RunStatus
}

func (d *fakeDaemon) sessionState() *fakeSessionState {
	if d.session == nil {
		d.session = &fakeSessionState{}
	}
	return d.session
}

func (d *fakeDaemon) closedCalls() []fakeCloseCall {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.session == nil {
		return nil
	}
	out := make([]fakeCloseCall, len(d.session.closed))
	copy(out, d.session.closed)
	return out
}

func (d *fakeDaemon) suspendedIDs() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.session == nil {
		return nil
	}
	out := make([]string, len(d.session.suspendedIDs))
	copy(out, d.session.suspendedIDs)
	return out
}

func (d *fakeDaemon) SuspendRun(_ context.Context, id string) (model.Run, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.sessionState()
	st.suspendedIDs = append(st.suspendedIDs, id)
	return model.Run{
		ID:           id,
		Project:      "alpha",
		Source:       "github",
		IssueID:      "42",
		Status:       model.RunParked,
		StatusMsg:    "suspended · worktree kept",
		WorktreePath: "/tmp/wt-" + id,
	}, nil
}

func (d *fakeDaemon) CloseRun(_ context.Context, id string, force bool) (ipc.CloseRunResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.sessionState()
	st.closed = append(st.closed, fakeCloseCall{id: id, force: force})
	if st.needsForce && !force {
		return ipc.CloseRunResult{
			Run: model.Run{
				ID:           id,
				Project:      "alpha",
				Source:       "github",
				IssueID:      "42",
				Status:       model.RunWorking,
				WorktreePath: "/tmp/wt-" + id,
			},
			NeedsForce: true,
			KeepReason: st.keepReason,
		}, nil
	}
	status := st.closeStatus
	if status == "" {
		status = model.RunCancelled
	}
	return ipc.CloseRunResult{
		Run: model.Run{
			ID:        id,
			Project:   "alpha",
			Source:    "github",
			IssueID:   "42",
			Status:    status,
			StatusMsg: "closed by user",
		},
	}, nil
}

func TestSuspendAndCloseHintsAndFlows(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTab = tabAgents
	m.agentCursor = 0

	view := viewText(m)
	if !strings.Contains(view, "b jump · s suspend · x close") {
		t.Fatalf("expected active agent footer hints, got:\n%s", view)
	}

	pumpCmd(m, sendKey(m, "s"))
	if ids := daemon.suspendedIDs(); len(ids) != 1 || ids[0] != "run-1" {
		t.Fatalf("expected s to suspend run-1, got %v", ids)
	}
	if !strings.Contains(m.toastText, "Suspended run run-1 (parked)") {
		t.Fatalf("expected suspended toast, got %q", m.toastText)
	}
}

func TestCloseConfirmModalDiscardSuspendAndCancel(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTab = tabAgents
	m.agentCursor = 0
	daemon.sessionState().needsForce = true
	daemon.sessionState().keepReason = "uncommitted changes"

	pumpCmd(m, sendKey(m, "x"))
	if m.closeConfirm == nil {
		t.Fatalf("expected dirty close to open closeConfirmModal")
	}
	modalView := viewText(m)
	for _, want := range []string{"worktree has unsaved work", "uncommitted changes", "Close & discard worktree", "Suspend & keep worktree"} {
		if !strings.Contains(modalView, want) {
			t.Fatalf("expected %q in close confirm modal:\n%s", want, modalView)
		}
	}

	sendKey(m, "esc")
	if m.closeConfirm != nil {
		t.Fatalf("expected esc to dismiss closeConfirmModal")
	}
	if calls := daemon.closedCalls(); len(calls) != 1 || calls[0].force {
		t.Fatalf("expected esc not to force close, got %+v", calls)
	}

	pumpCmd(m, sendKey(m, "x"))
	if m.closeConfirm == nil {
		t.Fatalf("expected modal to reopen on second dirty close attempt")
	}
	pumpCmd(m, sendKey(m, "s"))
	if m.closeConfirm != nil {
		t.Fatalf("expected s in modal to close overlay")
	}
	if ids := daemon.suspendedIDs(); len(ids) != 1 || ids[0] != "run-1" {
		t.Fatalf("expected s in modal to suspend run-1, got %v", ids)
	}

	m.runs[0].Status = model.RunWorking
	selectAgentByID(t, m, "run-1")
	pumpCmd(m, sendKey(m, "x"))
	if m.closeConfirm == nil {
		t.Fatalf("expected modal to open before forced close")
	}
	pumpCmd(m, sendKey(m, "enter"))
	calls := daemon.closedCalls()
	if len(calls) != 4 || !calls[3].force || calls[3].id != "run-1" {
		t.Fatalf("expected enter in modal to force close run-1, got %+v", calls)
	}
}

func TestLegacyCancelOrCleanupKeyAliasMapsToClose(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keys.toml")
	if err := os.WriteFile(path, []byte("[keys.main]\nC = \"cancel_or_cleanup\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	km, warnings := loadKeyMap(path)
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings for legacy cancel_or_cleanup alias, got %v", warnings)
	}
	if got := km.action(ctxMain, "C"); got != actClose {
		t.Fatalf("expected legacy alias to map to actClose, got %q", got)
	}
}

func TestSuspendAndCloseIgnoredOutsideRunsList(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)
	m.agentCursor = 0

	m.activePane = paneProjects
	m.mainTab = tabAgents
	m.suspendSelectedRun()
	m.closeSelectedRun()
	if !strings.Contains(m.toastText, "Select a run on the Agents or History tab") {
		t.Fatalf("expected guidance toast when the projects pane is focused, got %q", m.toastText)
	}

	m.activePane = paneMain
	m.projectCursor = 1
	m.mainTab = tabIssues
	if !m.isIssuesTab() {
		t.Fatalf("expected Issues tab to be active with a project selected")
	}
	m.suspendSelectedRun()
	m.closeSelectedRun()

	if ids := daemon.suspendedIDs(); len(ids) != 0 {
		t.Fatalf("expected no suspend outside the runs list, got %v", ids)
	}
	if calls := daemon.closedCalls(); len(calls) != 0 {
		t.Fatalf("expected no close outside the runs list, got %v", calls)
	}
}

func TestProvisioningRunCannotBeSuspendedOrClosed(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)
	run := model.Run{ID: "run-prov", Project: "alpha", Status: model.RunProvisioning, WorktreePath: "/tmp/wt-prov"}

	if runCanSuspend(run) {
		t.Fatalf("expected provisioning run to be non-suspendable even with a worktree")
	}
	if cmd := m.suspendRun(run); cmd != nil {
		t.Fatalf("expected no suspend command for provisioning run")
	}
	if cmd := m.closeRun(run, false); cmd != nil {
		t.Fatalf("expected no close command for provisioning run")
	}
	if !strings.Contains(m.toastText, "still provisioning") {
		t.Fatalf("expected provisioning toast, got %q", m.toastText)
	}
	if len(daemon.suspendedIDs()) != 0 || len(daemon.closedCalls()) != 0 {
		t.Fatalf("expected daemon untouched for provisioning run")
	}
}
