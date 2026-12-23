package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/delivery"
	"github.com/Kareeme246/dispatch/internal/model"
)

func joinedCall(name string, args []string) string {
	return name + " " + strings.Join(args, " ")
}

func TestOfflineProvisionFailureStopsAgentOnReconnect(t *testing.T) {
	world := &remoteWorld{}
	_, st, _, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		switch call := joinedCall(name, args); {
		case strings.Contains(call, "window new"):
			world.set(func() { world.offline = true })
			return nil, []byte("rex window failure"), errors.New("exit 1")
		case name == "rex" && strings.Contains(call, "ls --json") && !strings.Contains(call, "window"):
			return []byte(`{"sessions":[{"session_id":"sess-231","label":"dispatch-dispatch"}]}`), nil, nil
		}
		return world.run(dir, name, args)
	})
	run := remoteRun(t, st, "run-prov-off", model.RunProvisioning)
	run.RexBlockID, run.RexWindowID = "", ""
	run, _ = st.UpdateRun(run)
	if err := os.MkdirAll(run.RunDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"prompt.md", "system_prompt.md", "task_prompt.md"} {
		if err := os.WriteFile(filepath.Join(run.RunDir, name), []byte("do it"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	d.provisionAndStart(context.Background(), run)
	failed, _ := st.GetRun(run.ID)
	if failed.Status != model.RunFailed || !failed.PendingCleanup || failed.PendingWorktreeCleanup || failed.WorktreePath == "" {
		t.Fatalf("expected a failed run with the remote stop pending, got %+v", failed)
	}

	world.set(func() {
		world.offline = false
		world.windows = `{"window_id":"win-late","label":"` + buildWindowName(failed) + `","focused_block_id":"blk-late"}`
	})
	d.attemptDeferredCleanup(context.Background(), run.ID, "pro16")
	got, _ := st.GetRun(run.ID)
	if got.PendingCleanup || !world.sawClose("blk-late") || got.WorktreePath == "" || world.returnCount() != 0 {
		t.Fatalf("expected the orphan stopped and the worktree kept, got %+v", got)
	}
	if got.Status != model.RunFailed || got.StatusMsg != failed.StatusMsg || got.ErrorMsg != failed.ErrorMsg {
		t.Fatalf("drain replaced the failure outcome: before %+v after %+v", failed, got)
	}
}

func TestOfflineWrapUpsDeferTheRemoteStop(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status model.RunStatus
		act    func(*Daemon, model.Run)
	}{
		{"delivered", model.RunWorking, func(d *Daemon, run model.Run) {
			d.wrapUpDelivered(context.Background(), run, delivery.State{}, "delivered: merged", "daemon")
		}},
		{"self close", model.RunFinished, func(d *Daemon, run model.Run) {
			d.finishSelfCloseCleanup(run.ID, run.RexBlockID, "", true)
		}},
		{"cancelled provision", model.RunCancelled, func(d *Daemon, run model.Run) {
			d.abortCancelledProvision(context.Background(), run, "pro16", "/repo", run.WorktreePath, "pro16", run.RexBlockID)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world := &remoteWorld{offline: true}
			_, st, _, d := setupTestEnv(t, world.run)
			run := remoteRun(t, st, "run-wrap", tc.status)
			tc.act(d, run)
			before, _ := st.GetRun(run.ID)
			if !before.PendingCleanup || before.WorktreePath == "" || !strings.Contains(before.StatusMsg, "worktree kept") {
				t.Fatalf("expected the remote stop pending, got %+v", before)
			}
			world.set(func() { world.offline = false })
			d.attemptDeferredCleanup(context.Background(), run.ID, "pro16")
			got, _ := st.GetRun(run.ID)
			if got.PendingCleanup || !world.sawClose("blk-231") || world.returnCount() != 0 || got.StatusMsg != before.StatusMsg {
				t.Fatalf("expected the agent stopped with the outcome intact, got %+v", got)
			}
		})
	}
}

func TestDeferredCleanupClosesReviewPaneBeforeWorktree(t *testing.T) {
	world := &remoteWorld{offline: true}
	reviewStuck := true
	var order []string
	_, st, _, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		call := joinedCall(name, args)
		out, stderr, err := world.run(dir, name, args)
		if err != nil {
			return out, stderr, err
		}
		switch {
		case strings.Contains(call, "block close blk-review"):
			if reviewStuck {
				return nil, []byte("unexpected EOF"), errors.New("exit 1")
			}
			order = append(order, "review")
		case strings.Contains(call, "treehouse return"):
			order = append(order, "worktree")
		}
		return out, stderr, err
	})
	run := remoteRun(t, st, "run-review-off", model.RunWorking)
	run.ReviewBlockID = "blk-review"
	run, _ = st.UpdateRun(run)

	if _, err := d.CloseRun(context.Background(), run.ID, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetRun(run.ID); !got.PendingCleanup || got.ReviewBlockID != "blk-review" {
		t.Fatalf("offline close forgot the review pane: %+v", got)
	}
	world.set(func() { world.offline = false })
	d.attemptDeferredCleanup(context.Background(), run.ID, "pro16")
	if got, _ := st.GetRun(run.ID); !got.PendingWorktreeCleanup || got.ReviewBlockID != "blk-review" || len(order) != 0 {
		t.Fatalf("worktree released while the review pane may be live: order=%v run=%+v", order, got)
	}
	reviewStuck = false
	d.attemptDeferredCleanup(context.Background(), run.ID, "pro16")
	got, _ := st.GetRun(run.ID)
	if !slices.Equal(order, []string{"review", "worktree"}) || got.PendingCleanup || got.ReviewBlockID != "" || got.WorktreePath != "" {
		t.Fatalf("expected review pane then worktree, got order=%v run=%+v", order, got)
	}
}

func TestCleanupKeepsWorktreeWhileReviewPaneIsOpen(t *testing.T) {
	_, st, runner, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		if joinedCall(name, args) == "rex block close blk-review" {
			return nil, []byte("internal error"), errors.New("exit 1")
		}
		return nil, nil, nil
	})
	run := newLifecycleRun(t, st, "run-review-stuck", model.RunFinished)
	run.ReviewBlockID = "blk-review"
	_, _ = st.UpdateRun(run)
	if _, err := d.CleanupRun(context.Background(), run.ID); err == nil {
		t.Fatal("expected cleanup to report the open review pane")
	}
	got, _ := st.GetRun(run.ID)
	if got.ReviewBlockID != "blk-review" || got.WorktreePath == "" || treehouseReturned(runner, "/tmp/wt-231") {
		t.Fatalf("worktree returned under a live review pane: %+v", got)
	}
}

func TestForceCloseDefersOnAnyUncertainRemoteFailure(t *testing.T) {
	for _, stderr := range []string{
		"pro16: Permission denied (publickey).",
		"Host key verification failed.",
		"unexpected EOF",
		"internal error",
	} {
		t.Run(stderr, func(t *testing.T) {
			broken := true
			world := &remoteWorld{}
			_, st, _, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
				if broken && (name == "rex" || name == "ssh") {
					return nil, []byte(stderr), errors.New("exit 1")
				}
				return world.run(dir, name, args)
			})
			run := remoteRun(t, st, "run-uncertain", model.RunDisconnected)
			if _, err := d.CloseRun(context.Background(), run.ID, true); err != nil {
				t.Fatal(err)
			}
			d.attemptDeferredCleanup(context.Background(), run.ID, "pro16")
			if got, _ := st.GetRun(run.ID); !got.PendingCleanup || !got.PendingWorktreeCleanup {
				t.Fatalf("cleanup gave up while the host was unreachable: %+v", got)
			}
			broken = false
			d.attemptDeferredCleanup(context.Background(), run.ID, "pro16")
			if got, _ := st.GetRun(run.ID); got.PendingCleanup || !world.sawClose("blk-231") || world.returnCount() != 1 {
				t.Fatalf("expected cleanup after recovery, got %+v", got)
			}
		})
	}
}

func TestDeferredWorktreeReturnRetriesAfterAuthFailure(t *testing.T) {
	_, st, _, d := setupTestEnv(t, func(_, name string, _ []string) ([]byte, []byte, error) {
		if name == "ssh" {
			return nil, []byte("pro16: Permission denied (publickey,password)."), errors.New("exit 1")
		}
		return nil, nil, nil
	})
	run := remoteRun(t, st, "run-auth", model.RunCancelled)
	run.PendingCleanup, run.PendingWorktreeCleanup = true, true
	_, _ = st.UpdateRun(run)
	if unreachable := d.attemptDeferredCleanup(context.Background(), run.ID, "pro16"); !unreachable {
		t.Fatal("an ssh auth failure was not treated as unreachable")
	}
	if got, _ := st.GetRun(run.ID); !got.PendingCleanup || !got.PendingWorktreeCleanup || got.WorktreePath == "" {
		t.Fatalf("expected the worktree return kept pending, got %+v", got)
	}
}

func TestUninspectablePaneIsNotMistakenForNoAgent(t *testing.T) {
	inspectFails := true
	world := &remoteWorld{windows: `{"window_id":"win-own","label":"231-claude-panes","layers":[{"blocks":[{"block_id":"blk-agent"},{"block_id":"blk-shell"}]}]}`}
	_, st, _, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		if inspectFails && name == "rex" && args[len(args)-1] == "program_status" {
			return nil, []byte("Host key verification failed."), errors.New("exit 1")
		}
		return world.run(dir, name, args)
	})
	d.recovery.nowFn = func() time.Time { return time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC) }
	run := remoteRun(t, st, "run-panes", model.RunDisconnected)
	run.RexBlockID, run.RexWindowID = "", ""
	_, _ = st.UpdateRun(run)
	res, err := d.CloseRun(context.Background(), run.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Run.PendingCleanup || world.returnCount() != 0 {
		t.Fatalf("worktree released under a possibly live agent: %+v", res.Run)
	}
	inspectFails = false
	d.attemptDeferredCleanup(context.Background(), run.ID, "pro16")
	if !world.sawClose("blk-agent") || world.returnCount() != 1 {
		t.Fatal("expected the agent pane closed once it could be inspected")
	}
}
