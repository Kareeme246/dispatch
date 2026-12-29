package daemon

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/delivery"
	"github.com/Kareeme246/dispatch/internal/model"
)

func joinedCall(name string, args []string) string {
	return name + " " + strings.Join(args, " ")
}

func TestWrapUpsKeepTheWorktreeWhileTheAgentIsOpen(t *testing.T) {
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
			d.abortCancelledProvision(context.Background(), run, "/repo", run.WorktreePath, "", run.RexBlockID, false)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world := &rexWorld{offline: true}
			_, st, _, d := setupTestEnv(t, world.run)
			run := newLifecycleRun(t, st, "run-wrap", tc.status)
			tc.act(d, run)
			got, _ := st.GetRun(run.ID)
			if got.WorktreePath == "" || world.returnCount() != 0 || !strings.Contains(got.StatusMsg, "worktree kept") {
				t.Fatalf("worktree released under a possibly live agent: %+v", got)
			}
		})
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

func TestUninspectablePaneIsNotMistakenForNoAgent(t *testing.T) {
	inspectFails := true
	world := &rexWorld{windows: `{"window_id":"win-own","label":"231-claude-panes","layers":[{"blocks":[{"block_id":"blk-agent"},{"block_id":"blk-shell"}]}]}`}
	_, st, _, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		if inspectFails && name == "rex" && args[len(args)-1] == "program_status" {
			return nil, []byte("internal error"), errors.New("exit 1")
		}
		return world.run(dir, name, args)
	})
	d.recovery.nowFn = func() time.Time { return time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC) }
	run := newLifecycleRun(t, st, "run-panes", model.RunDisconnected)
	run.RexBlockID, run.RexWindowID = "", ""
	_, _ = st.UpdateRun(run)
	if _, err := d.CloseRun(context.Background(), run.ID, true); err == nil || world.returnCount() != 0 {
		t.Fatalf("worktree released under a possibly live agent: %v", err)
	}
	inspectFails = false
	if _, err := d.CloseRun(context.Background(), run.ID, true); err != nil {
		t.Fatal(err)
	}
	if !world.sawClose("blk-agent") || world.returnCount() != 1 {
		t.Fatal("expected the agent pane closed once it could be inspected")
	}
}
