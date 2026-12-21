package daemon

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestSuspendRunParksActiveRunAndKeepsWorktree(t *testing.T) {
	world := &lifecycleWorld{blockAlive: true, program: "working"}
	_, st, runner, d := setupTestEnv(t, world.run)
	run := newLifecycleRun(t, st, "run-suspend-1", model.RunWorking)

	got, err := d.SuspendRun(context.Background(), run.ID)
	if err != nil {
		t.Fatalf("SuspendRun: %v", err)
	}
	if got.Status != model.RunParked || got.StatusMsg != "suspended · worktree kept" {
		t.Fatalf("expected parked suspended status, got status=%s msg=%q", got.Status, got.StatusMsg)
	}
	if got.WorktreePath != "/tmp/wt-231" || got.RexBlockID != "" || got.RexWindowID != "" || got.FinishedAt != nil {
		t.Fatalf("expected worktree kept and block cleared, got %+v", got)
	}
	if !blockClosed(runner) {
		t.Fatalf("expected Rex block to be closed on suspend")
	}
	if treehouseReturned(runner, "/tmp/wt-231") {
		t.Fatalf("expected worktree NOT returned on suspend")
	}
	if active, _ := st.ListActiveRuns(); len(active) != 0 {
		t.Fatalf("expected suspended run to free host concurrency slot, got %d active", len(active))
	}

	again, err := d.SuspendRun(context.Background(), run.ID)
	if err != nil || again.Status != model.RunParked {
		t.Fatalf("expected idempotent SuspendRun on parked run, got %+v err=%v", again, err)
	}
}

func TestSuspendRunRejectsQueuedAndTerminalRuns(t *testing.T) {
	world := &lifecycleWorld{}
	_, st, _, d := setupTestEnv(t, world.run)
	queued := newLifecycleRun(t, st, "run-q", model.RunQueued)
	queued.WorktreePath = ""
	_, _ = st.UpdateRun(queued)

	if _, err := d.SuspendRun(context.Background(), queued.ID); err == nil {
		t.Fatalf("expected error suspending queued run")
	}

	done := newLifecycleRun(t, st, "run-fin", model.RunFinished)
	if _, err := d.SuspendRun(context.Background(), done.ID); err == nil {
		t.Fatalf("expected error suspending finished run")
	}
}

func TestCloseRunSafetyGuardAndForce(t *testing.T) {
	world := &lifecycleWorld{prs: openPR, issueState: "OPEN", worktree: dirtyWorktree, blockAlive: true, program: "idle"}
	_, st, runner, d := setupTestEnv(t, world.run)
	run := newLifecycleRun(t, st, "run-dirty-close", model.RunIdle)

	res, err := d.CloseRun(context.Background(), run.ID, false)
	if err != nil {
		t.Fatalf("CloseRun(force=false): %v", err)
	}
	if !res.NeedsForce || res.KeepReason != "uncommitted changes" {
		t.Fatalf("expected NeedsForce with uncommitted changes, got %+v", res)
	}
	if blockClosed(runner) || treehouseReturned(runner, "/tmp/wt-231") {
		t.Fatalf("expected dirty close guard to abort before killing block or returning worktree")
	}
	still, _ := st.GetRun(run.ID)
	if still.Status != model.RunIdle || still.RexBlockID != "blk-231" {
		t.Fatalf("expected run untouched when NeedsForce returned, got %+v", still)
	}

	forced, err := d.CloseRun(context.Background(), run.ID, true)
	if err != nil {
		t.Fatalf("CloseRun(force=true): %v", err)
	}
	if forced.NeedsForce || forced.Run.Status != model.RunCancelled || forced.Run.StatusMsg != "closed by user" {
		t.Fatalf("expected forced close to cancel run, got %+v", forced)
	}
	if forced.Run.WorktreePath != "" || forced.Run.RexBlockID != "" || !blockClosed(runner) || !treehouseReturned(runner, "/tmp/wt-231") {
		t.Fatalf("expected forced close to close block and return worktree, got %+v", forced.Run)
	}
}

func TestCloseRunDeliveredMarksFinished(t *testing.T) {
	world := &lifecycleWorld{prs: mergedPR, issueState: "CLOSED", worktree: cleanWorktree, blockAlive: true, program: "done"}
	_, st, runner, d := setupTestEnv(t, world.run)
	run := newLifecycleRun(t, st, "run-close-delivered", model.RunIdle)

	res, err := d.CloseRun(context.Background(), run.ID, false)
	if err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	if res.NeedsForce {
		t.Fatalf("expected clean merged run to close without force, got %+v", res)
	}
	if res.Run.Status != model.RunFinished || res.Run.StatusMsg != "delivered: PR #232 merged" {
		t.Fatalf("expected finished delivered run, got status=%s msg=%q", res.Run.Status, res.Run.StatusMsg)
	}
	if res.Run.WorktreePath != "" || !blockClosed(runner) || !treehouseReturned(runner, "/tmp/wt-231") {
		t.Fatalf("expected block closed and worktree returned, got %+v", res.Run)
	}
}

func TestFinishRunChecksGateAndSelfClose(t *testing.T) {
	prChecksPending := `{"state":"OPEN","mergeStateStatus":"UNKNOWN","statusCheckRollup":[{"name":"ci/test","status":"IN_PROGRESS","conclusion":""}]}`
	prChecksFailed := `{"state":"OPEN","mergeStateStatus":"UNSTABLE","statusCheckRollup":[{"name":"ci/test","status":"COMPLETED","conclusion":"FAILURE"}]}`

	world := &lifecycleWorld{prs: openPR, issueState: "OPEN", worktree: cleanWorktree, blockAlive: true, program: "working"}
	prViewPayload := prChecksPending
	_, st, runner, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		if name == "gh" && len(args) >= 2 && args[0] == "pr" && args[1] == "view" {
			return []byte(prViewPayload), nil, nil
		}
		return world.run(dir, name, args)
	})
	run := newLifecycleRun(t, st, "run-finish-1", model.RunWorking)

	res, err := d.FinishRun(context.Background(), ipc.FinishRunParams{ID: run.ID})
	if err != nil {
		t.Fatalf("FinishRun pending: %v", err)
	}
	if res.Closed || !res.Waiting || !strings.Contains(res.Reason, "CI checks still running") {
		t.Fatalf("expected Waiting=true for pending checks, got %+v", res)
	}

	prViewPayload = prChecksFailed
	res, err = d.FinishRun(context.Background(), ipc.FinishRunParams{ID: run.ID})
	if err != nil {
		t.Fatalf("FinishRun failed: %v", err)
	}
	if res.Closed || res.Waiting || !strings.Contains(res.Reason, "failing CI checks: ci/test") {
		t.Fatalf("expected Waiting=false for failing checks, got %+v", res)
	}

	world.set(func(w *lifecycleWorld) { w.prs = mergedPR; w.worktree = dirtyWorktree })
	res, err = d.FinishRun(context.Background(), ipc.FinishRunParams{ID: run.ID})
	if err != nil {
		t.Fatalf("FinishRun dirty: %v", err)
	}
	if res.Closed || res.Waiting || !strings.Contains(res.Reason, "uncommitted changes") {
		t.Fatalf("expected dirty worktree refusal, got %+v", res)
	}

	world.set(func(w *lifecycleWorld) { w.worktree = cleanWorktree })
	res, err = d.FinishRun(context.Background(), ipc.FinishRunParams{
		ID:          run.ID,
		CallerBlock: "blk-231",
	})
	if err != nil {
		t.Fatalf("FinishRun self-close: %v", err)
	}
	if !res.Closed || res.Run.Status != model.RunFinished || res.Run.StatusMsg != "delivered: PR #232 merged" {
		t.Fatalf("expected self-close FinishRun to mark finished, got %+v", res)
	}
	if res.Run.RexBlockID != "" || res.Run.RexWindowID != "" {
		t.Fatalf("expected self-close FinishRun to record the block as gone immediately, got block=%q window=%q", res.Run.RexBlockID, res.Run.RexWindowID)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := st.GetRun(run.ID)
		if got.WorktreePath == "" && blockClosed(runner) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	got, _ := st.GetRun(run.ID)
	t.Fatalf("expected async self-close cleanup to close block and return worktree, got wt=%q closed=%v", got.WorktreePath, blockClosed(runner))
}

func TestIdleTransitionTriggersDeliveryCheckForThatRunOnly(t *testing.T) {
	world := &lifecycleWorld{prs: openPR, issueState: "OPEN", worktree: cleanWorktree, blockAlive: true, program: "done"}
	_, st, _, d := setupTestEnv(t, world.run)
	transitioned := newLifecycleRun(t, st, "run-idle-trigger", model.RunWorking)
	_ = newLifecycleRun(t, st, "run-already-idle", model.RunIdle)

	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatalf("PollStatuses: %v", err)
	}

	select {
	case id := <-d.deliveryCh:
		if id != transitioned.ID {
			t.Fatalf("expected delivery check for %s, got %s", transitioned.ID, id)
		}
	default:
		t.Fatalf("expected transition from working to idle to signal deliveryCh")
	}
	select {
	case id := <-d.deliveryCh:
		t.Fatalf("expected only the transitioned run to be checked, also got %s", id)
	default:
	}
}

func TestProvisioningRunRefusesSuspendAndNeedsForceToClose(t *testing.T) {
	world := &lifecycleWorld{prs: openPR, issueState: "OPEN", worktree: cleanWorktree, blockAlive: true, program: "working"}
	_, st, runner, d := setupTestEnv(t, world.run)
	run := newLifecycleRun(t, st, "run-provisioning", model.RunProvisioning)

	if _, err := d.SuspendRun(context.Background(), run.ID); err == nil || !strings.Contains(err.Error(), "still provisioning") {
		t.Fatalf("expected SuspendRun to refuse provisioning run, got err=%v", err)
	}
	res, err := d.CloseRun(context.Background(), run.ID, false)
	if err != nil {
		t.Fatalf("CloseRun(force=false): %v", err)
	}
	if !res.NeedsForce || res.Run.Status != model.RunProvisioning {
		t.Fatalf("expected provisioning close without force to ask for force, got %+v", res)
	}
	if blockClosed(runner) || treehouseReturned(runner, "/tmp/wt-231") {
		t.Fatalf("expected unforced close to leave provisioning run alone")
	}
	still, _ := st.GetRun(run.ID)
	if still.Status != model.RunProvisioning {
		t.Fatalf("expected provisioning run untouched, got %+v", still)
	}

	forced, err := d.CloseRun(context.Background(), run.ID, true)
	if err != nil {
		t.Fatalf("CloseRun(force=true): %v", err)
	}
	if forced.NeedsForce || forced.Run.Status != model.RunCancelled || forced.Run.FinishedAt == nil || forced.Run.RexBlockID != "" {
		t.Fatalf("expected forced close to cancel provisioning run, got %+v", forced.Run)
	}
	if !blockClosed(runner) {
		t.Fatalf("expected forced close to close any recorded block")
	}
}

func TestProvisionAndStartStopsWhenClosedMidProvision(t *testing.T) {
	world := &lifecycleWorld{blockAlive: true, program: "working"}
	var (
		d      *Daemon
		runID  = "run-cancel-mid-provision"
		closed bool
	)
	_, st, runner, dd := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		if name == "rex" && !closed {
			closed = true
			if _, err := d.CloseRun(context.Background(), runID, true); err != nil {
				t.Errorf("CloseRun mid-provision: %v", err)
			}
		}
		return world.run(dir, name, args)
	})
	d = dd
	run := newLifecycleRun(t, st, runID, model.RunProvisioning)
	run.RexBlockID = ""
	run.RexWindowID = ""
	run, _ = st.UpdateRun(run)

	if d.provisionAndStart(context.Background(), run) {
		t.Fatalf("expected provisioning to report it did not start a cancelled run")
	}
	if !closed {
		t.Fatalf("expected test to close the run while it was provisioning")
	}
	got, _ := st.GetRun(runID)
	if got.Status != model.RunCancelled || got.StatusMsg != "cancelled while provisioning" {
		t.Fatalf("expected cancelled run to stay cancelled, got status=%s msg=%q", got.Status, got.StatusMsg)
	}
	if got.WorktreePath != "" || !treehouseReturned(runner, "/tmp/wt-231") {
		t.Fatalf("expected provisioning to return the worktree of the cancelled run, got wt=%q", got.WorktreePath)
	}
}
