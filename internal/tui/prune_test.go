package tui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/worktree"
)

type fakePruneState struct {
	calls        []ipc.PruneParams
	closeOptions []ipc.CloseRunParams
	result       ipc.PruneResult
	err          error
}

var fakePruneByDaemon = map[*fakeDaemon]*fakePruneState{}

func (d *fakeDaemon) pruneState() *fakePruneState {
	st, ok := fakePruneByDaemon[d]
	if !ok {
		st = &fakePruneState{
			result: ipc.PruneResult{
				DryRun:    true,
				OlderThan: "7d",
				Runs: []ipc.PrunedRunItem{
					{ID: "run-old-1", Project: "alpha", Status: model.RunFinished, Host: "local", WorktreePath: "/tmp/wt-1", WorktreeReturned: true, LocalBytes: 2048},
				},
				Pools: []worktree.PoolPruneResult{
					{Host: "local", Reachable: true, Candidates: 1, Removed: 1, Summary: "would prune 1 stale worktree"},
				},
				DaemonLog:      ipc.PruneLogResult{ReclaimedBytes: 4096},
				ReclaimedBytes: 6144,
			},
		}
		fakePruneByDaemon[d] = st
	}
	return st
}

func (d *fakeDaemon) Prune(_ context.Context, params ipc.PruneParams) (ipc.PruneResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.pruneState()
	st.calls = append(st.calls, params)
	res := st.result
	res.DryRun = !params.Apply
	return res, st.err
}

func (d *fakeDaemon) CloseRunWithOptions(_ context.Context, params ipc.CloseRunParams) (ipc.CloseRunResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.pruneState()
	st.closeOptions = append(st.closeOptions, params)
	return ipc.CloseRunResult{
		Run: model.Run{
			ID:          params.ID,
			Project:     "alpha",
			Status:      model.RunCancelled,
			SavedBranch: "dispatch/saved/off-24-test",
		},
		SavedBranch: "dispatch/saved/off-24-test",
	}, nil
}

func TestTUIPruneModalPreviewToggleAndExecute(t *testing.T) {
	m, fd, _, _ := newTestHarnessModel(t)
	m.width = 120
	m.height = 40
	m.activePane = paneMain

	_, cmd := m.Update(tea.KeyPressMsg{Code: 'P', Text: "P"})
	if m.pruneModal == nil {
		t.Fatal("expected Shift+P to open prune modal")
	}
	if cmd == nil {
		t.Fatal("expected opening prune modal to trigger dry-run preview command")
	}

	previewMsg := cmd()
	m.Update(previewMsg)
	if m.pruneModal.loading || m.pruneModal.preview == nil {
		t.Fatalf("expected preview loaded, got %+v", m.pruneModal)
	}
	rendered := m.render()
	if !strings.Contains(rendered, "prune storage") || !strings.Contains(rendered, "Runs to remove: 1") {
		t.Fatalf("expected prune modal preview rendered, got:\n%s", rendered)
	}

	_, toggleCmd := m.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	if !m.pruneModal.allAges || toggleCmd == nil {
		t.Fatal("expected 'a' to toggle allAges and refresh preview")
	}
	m.Update(pruneResultMsg{seq: 1, apply: false, res: ipc.PruneResult{}})
	if !m.pruneModal.loading {
		t.Fatal("expected stale preview response with old seq to be ignored")
	}
	m.Update(toggleCmd())
	if m.pruneModal.loading || !m.pruneModal.canExecute() {
		t.Fatalf("expected fresh preview loaded and executable, got %+v", m.pruneModal)
	}

	_, applyCmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if applyCmd == nil || !m.pruneModal.applying {
		t.Fatal("expected Enter to start applying prune")
	}
	m.Update(applyCmd())
	if m.pruneModal != nil {
		t.Fatal("expected prune modal to close after successful apply")
	}
	if !strings.Contains(m.toastText, "Pruned 1 run(s)") {
		t.Fatalf("expected prune summary toast, got %q", m.toastText)
	}

	fd.mu.Lock()
	calls := append([]ipc.PruneParams(nil), fd.pruneState().calls...)
	fd.mu.Unlock()
	if len(calls) != 3 {
		t.Fatalf("expected 3 prune IPC calls (initial preview, toggle preview, apply), got %d: %+v", len(calls), calls)
	}
	if calls[0].Apply || calls[0].All || calls[0].OlderThan != "7d" {
		t.Fatalf("unexpected initial preview params: %+v", calls[0])
	}
	if calls[1].Apply || !calls[1].All {
		t.Fatalf("unexpected toggled preview params: %+v", calls[1])
	}
	if !calls[2].Apply || !calls[2].All {
		t.Fatalf("unexpected apply params: %+v", calls[2])
	}

	m.Update(tea.KeyPressMsg{Code: 'P', Text: "P"})
	if m.pruneModal == nil {
		t.Fatal("expected Shift+P to reopen prune modal")
	}
	_, saveToggleCmd := m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	if !m.pruneModal.saveProgress || m.pruneModal.force || saveToggleCmd == nil {
		t.Fatal("expected 's' to enable saveProgress with force cleared in prune modal")
	}
	_, forceToggleCmd := m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	if !m.pruneModal.force || m.pruneModal.saveProgress || forceToggleCmd == nil {
		t.Fatal("expected 'f' to enable force and clear saveProgress in prune modal")
	}
	_, saveAgainCmd := m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	if !m.pruneModal.saveProgress || m.pruneModal.force || saveAgainCmd == nil {
		t.Fatal("expected 's' to enable saveProgress and clear force in prune modal")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.pruneModal != nil {
		t.Fatal("expected Esc to dismiss prune modal")
	}

	dirtyRun := model.Run{
		ID:           "run-dirty-tui",
		Project:      "alpha",
		Status:       model.RunParked,
		WorktreePath: "/tmp/wt-dirty-tui",
	}
	m.closeConfirm = newCloseConfirmModal(dirtyRun, "uncommitted changes")
	if !m.closeConfirm.canSave {
		t.Fatal("expected closeConfirmModal to allow saving progress to branch for dirty worktree")
	}
	_, saveCloseCmd := m.Update(tea.KeyPressMsg{Code: 'b', Text: "b"})
	if m.closeConfirm != nil || saveCloseCmd == nil {
		t.Fatal("expected 'b' in closeConfirmModal to trigger save-progress close")
	}
	m.Update(saveCloseCmd())
	if !strings.Contains(m.toastText, "dispatch/saved/off-24-test") {
		t.Fatalf("expected saved branch in close toast, got %q", m.toastText)
	}
	fd.mu.Lock()
	closeOpts := append([]ipc.CloseRunParams(nil), fd.pruneState().closeOptions...)
	fd.mu.Unlock()
	if len(closeOpts) != 1 || !closeOpts[0].SaveProgress || closeOpts[0].ID != dirtyRun.ID {
		t.Fatalf("expected CloseRunWithOptions(SaveProgress:true), got %+v", closeOpts)
	}
}
