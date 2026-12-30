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
	suspendedIDs     []string
	closed           []fakeCloseCall
	reviews          []ipc.StartReviewParams
	reviewAlready    bool
	needsForce       bool
	needsForceStatus model.RunStatus
	keepReason       string
	closeStatus      model.RunStatus
	releases         fakeReleases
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
		pendingStatus := st.needsForceStatus
		if pendingStatus == "" {
			pendingStatus = model.RunWorking
		}
		return ipc.CloseRunResult{
			Run: model.Run{
				ID:           id,
				Project:      "alpha",
				Source:       "github",
				IssueID:      "42",
				Status:       pendingStatus,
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
	selectAgentByID(t, m, "run-1")

	view := viewText(m)
	if !strings.Contains(view, "jump enter · message w · suspend s · close x") {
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
	selectAgentByID(t, m, "run-1")
	daemon.sessionState().needsForce = true
	daemon.sessionState().keepReason = "uncommitted changes"

	pumpCmd(m, sendKey(m, "x"))
	if m.closeConfirm == nil {
		t.Fatalf("expected dirty close to open closeConfirmModal")
	}
	modalView := viewText(m)
	for _, want := range []string{"worktree has unsaved work", "uncommitted changes", "↵ close & discard", "Suspend and keep the worktree  s"} {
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

func TestProvisioningRunForceClosesThroughConfirmModal(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTab = tabAgents
	m.runs[0].Status = model.RunProvisioning
	selectAgentByID(t, m, "run-1")
	daemon.sessionState().needsForce = true
	daemon.sessionState().needsForceStatus = model.RunProvisioning
	daemon.sessionState().keepReason = "still provisioning"

	if !strings.Contains(viewText(m), "close x") {
		t.Fatalf("expected close hint for provisioning run:\n%s", viewText(m))
	}
	pumpCmd(m, sendKey(m, "s"))
	if ids := daemon.suspendedIDs(); len(ids) != 0 {
		t.Fatalf("expected provisioning run not to be suspended, got %v", ids)
	}

	pumpCmd(m, sendKey(m, "x"))
	if m.closeConfirm == nil {
		t.Fatalf("expected x on provisioning run to open the confirm modal")
	}
	modalView := viewText(m)
	for _, want := range []string{"run is still provisioning", "↵ cancel & close"} {
		if !strings.Contains(modalView, want) {
			t.Fatalf("expected %q in provisioning confirm modal:\n%s", want, modalView)
		}
	}
	if strings.Contains(modalView, "Suspend and keep") {
		t.Fatalf("expected no suspend option for provisioning run:\n%s", modalView)
	}
	pumpCmd(m, sendKey(m, "s"))
	if m.closeConfirm == nil || len(daemon.suspendedIDs()) != 0 {
		t.Fatalf("expected s to do nothing in provisioning confirm modal")
	}

	pumpCmd(m, sendKey(m, "x"))
	calls := daemon.closedCalls()
	if len(calls) != 2 || calls[0].force || !calls[1].force || calls[1].id != "run-1" {
		t.Fatalf("expected unforced then forced close of run-1, got %+v", calls)
	}
}

func TestDelayedCloseConfirmationDoesNotHijackOpenModal(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTab = tabAgents
	m.agentCursor = 0
	daemon.sessionState().needsForce = true
	daemon.sessionState().keepReason = "uncommitted changes"

	closeCmd := m.closeSelectedRun()
	if closeCmd == nil {
		t.Fatalf("expected close to start")
	}
	m.openSettings()
	if m.settingsModal == nil {
		t.Fatalf("expected settings modal open")
	}
	m.Update(closeCmd())
	if m.closeConfirm != nil {
		t.Fatalf("expected delayed confirmation not to open behind the settings modal")
	}
	if !strings.Contains(m.toastText, "close it again") {
		t.Fatalf("expected toast asking to retry close, got %q", m.toastText)
	}
	sendKey(m, "enter")
	sendKey(m, "x")
	for _, c := range daemon.closedCalls() {
		if c.force {
			t.Fatalf("expected no forced close while another modal is open, got %+v", daemon.closedCalls())
		}
	}
}
