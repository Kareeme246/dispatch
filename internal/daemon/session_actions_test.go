package daemon

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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
	if forced.Run.WorktreePath != "" || forced.Run.RexBlockID != "" || !blockClosed(runner) || !treehouseForceReturned(runner, "/tmp/wt-231") {
		t.Fatalf("expected forced close to close block and return worktree with --force, got %+v", forced.Run)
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
	if treehouseForceReturned(runner, "/tmp/wt-231") {
		t.Fatalf("expected clean close to return the worktree without --force")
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
	if res.Run.RexBlockID != "blk-231" {
		t.Fatalf("expected self-close FinishRun to keep the block recorded until it is closed, got block=%q", res.Run.RexBlockID)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := st.GetRun(run.ID)
		if got.WorktreePath == "" && got.RexBlockID == "" && blockClosed(runner) {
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
	if forced.Run.WorktreePath != "" || !treehouseForceReturned(runner, "/tmp/wt-231") {
		t.Fatalf("expected forced close without a live provisioner to force-return the worktree, got wt=%q", forced.Run.WorktreePath)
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
	if got.WorktreePath != "" || !(treehouseReturned(runner, "/tmp/wt-231") || treehouseForceReturned(runner, "/tmp/wt-231")) {
		t.Fatalf("expected provisioning to return the worktree of the cancelled run, got wt=%q", got.WorktreePath)
	}
}

func treehouseForceReturned(r *fakeRunner, path string) bool {
	return r.hasCall(func(c runnerCall) bool {
		return c.Name == "treehouse" && len(c.Args) >= 3 && c.Args[0] == "return" && c.Args[1] == "--force" && c.Args[2] == path
	})
}

func TestSuspendAndCloseKeepRunWhenBlockCannotBeClosed(t *testing.T) {
	world := &lifecycleWorld{prs: openPR, issueState: "OPEN", worktree: cleanWorktree, blockAlive: true, program: "working"}
	_, st, runner, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		if name == "rex" && len(args) >= 2 && args[0] == "block" && args[1] == "close" {
			return nil, []byte("dial tcp: i/o timeout"), errors.New("exit 1")
		}
		return world.run(dir, name, args)
	})
	run := newLifecycleRun(t, st, "run-close-fails", model.RunWorking)

	if _, err := d.SuspendRun(context.Background(), run.ID); err == nil {
		t.Fatalf("expected SuspendRun to fail when the agent terminal cannot be closed")
	}
	if _, err := d.CloseRun(context.Background(), run.ID, true); err == nil {
		t.Fatalf("expected CloseRun to fail when the agent terminal cannot be closed")
	}
	got, _ := st.GetRun(run.ID)
	if got.Status != model.RunWorking || got.RexBlockID != "blk-231" || got.WorktreePath != "/tmp/wt-231" {
		t.Fatalf("expected run untouched after failed block close, got status=%s block=%q wt=%q", got.Status, got.RexBlockID, got.WorktreePath)
	}
	if treehouseReturned(runner, "/tmp/wt-231") || treehouseForceReturned(runner, "/tmp/wt-231") {
		t.Fatalf("expected worktree kept while the agent terminal may still be alive")
	}
}

func TestSchedulerSkipsQueuedRunClosedWhileAnotherProvisions(t *testing.T) {
	var (
		d        *Daemon
		closeID  string
		closeErr error
		closed   bool
		windows  int
	)
	_, st, _, dd := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		switch name {
		case "resource-monitor-axi":
			return []byte(`{"local":{"host":"workstation.local","alias":"local","verdict":"free","cpuPct":10,"memPct":20}}`), nil, nil
		case "treehouse":
			if len(args) > 0 && args[0] == "get" {
				if !closed {
					closed = true
					_, closeErr = d.CloseRun(context.Background(), closeID, false)
				}
				return []byte(`{"path":"/tmp/wt-sched","branch":"dispatch/1-beef"}`), nil, nil
			}
		case "rex":
			if len(args) > 0 && args[0] == "hosts" {
				return []byte(`{"hosts":[]}`), nil, nil
			}
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[{"session_id":"sess-1","label":"dispatch-dispatch"}]}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				windows++
				return []byte(`{"window_id":"win-1","block_id":"blk-1"}`), nil, nil
			}
		}
		return nil, nil, nil
	})
	d = dd
	ctx := context.Background()
	first, err := d.DispatchRun(ctx, model.DispatchRequest{Project: "dispatch", IssueID: "1", Harness: "claude", Priority: model.PriorityHigh})
	if err != nil {
		t.Fatal(err)
	}
	second, err := d.DispatchRun(ctx, model.DispatchRequest{Project: "dispatch", IssueID: "2", Harness: "claude", Priority: model.PriorityLow})
	if err != nil {
		t.Fatal(err)
	}
	closeID = second.ID

	if err := d.TickScheduler(ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if !closed || closeErr != nil {
		t.Fatalf("expected second run to be closed while the first provisioned, closed=%v err=%v", closed, closeErr)
	}
	gotFirst, _ := st.GetRun(first.ID)
	gotSecond, _ := st.GetRun(second.ID)
	if gotFirst.Status != model.RunWorking {
		t.Fatalf("expected first run started, got %s", gotFirst.Status)
	}
	if gotSecond.Status != model.RunCancelled || gotSecond.StatusMsg != "closed by user" || windows != 1 {
		t.Fatalf("expected closed queued run to stay cancelled without an agent, got status=%s msg=%q windows=%d", gotSecond.Status, gotSecond.StatusMsg, windows)
	}
}

func writeStub(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func runFinishScript(t *testing.T, prList, prView string, args ...string) (string, int, string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "finish.sh")
	if err := os.WriteFile(script, []byte(finishScriptContent()), 0o755); err != nil {
		t.Fatal(err)
	}
	rexLog := filepath.Join(dir, "rex.log")
	writeStub(t, bin, "git", `case "$1" in
  status) exit 0 ;;
  merge-base) exit 0 ;;
  rev-list) echo 0 ;;
  rev-parse) echo dispatch/7-beef ;;
esac
`)
	writeStub(t, bin, "gh", `case "$1 $2" in
  "pr list") printf '%s\n' "$PR_LIST" ;;
  "pr view") printf '%s\n' "$PR_VIEW" ;;
esac
`)
	writeStub(t, bin, "rex", `echo "$@" >> "`+rexLog+`"
`)
	cmd := exec.Command("/bin/sh", append([]string{script}, args...)...)
	cmd.Env = []string{
		"PATH=" + bin + ":/usr/bin:/bin",
		"PR_LIST=" + prList,
		"PR_VIEW=" + prView,
		"REX_BLOCK=blk-finish",
		"DISPATCH_REPO=acme/app",
	}
	out, err := cmd.CombinedOutput()
	code := 0
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code = exitErr.ExitCode()
	} else if err != nil {
		t.Fatalf("run finish.sh: %v", err)
	}
	return string(out), code, rexLog
}

func TestFinishScriptFallbackChecksCIAndMergeState(t *testing.T) {
	start := time.Now()
	out, code, _ := runFinishScript(t, "7 OPEN abc123", "OPEN UNSTABLE 2 1 0", "--wait", "--timeout=15m", "--interval=1s")
	if code == 0 || !strings.Contains(out, "failing CI checks") {
		t.Fatalf("expected failing CI to fail fast, code=%d out=%s", code, out)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("expected failing CI to fail without waiting for the timeout")
	}

	out, code, _ = runFinishScript(t, "7 OPEN abc123", "OPEN DIRTY 1 0 0", "--wait", "--timeout", "15m")
	if code == 0 || !strings.Contains(out, "merge conflicts") {
		t.Fatalf("expected merge conflicts to fail fast, code=%d out=%s", code, out)
	}

	out, code, _ = runFinishScript(t, "7 OPEN abc123", "OPEN BLOCKED 0 0 0", "--wait", "--timeout=1s", "--interval", "1s")
	if code == 0 || !strings.Contains(out, "timed out waiting") || !strings.Contains(out, "no checks reported yet") {
		t.Fatalf("expected open PR without checks to wait until timeout, code=%d out=%s", code, out)
	}

	out, code, _ = runFinishScript(t, "7 OPEN abc123", "OPEN CLEAN 1 0 0")
	if code == 0 || !strings.Contains(out, "waiting for it to merge") {
		t.Fatalf("expected unmerged PR without --wait to fail, code=%d out=%s", code, out)
	}

	out, code, _ = runFinishScript(t, "", "", "--timeout=abc")
	if code == 0 || !strings.Contains(out, "invalid duration") {
		t.Fatalf("expected invalid duration to be rejected, code=%d out=%s", code, out)
	}
}

func TestFinishScriptFallbackClosesBlockWhenMerged(t *testing.T) {
	out, code, rexLog := runFinishScript(t, "7 MERGED abc123", "", "--wait", "--timeout=15m", "--interval=1s")
	if code != 0 || !strings.Contains(out, "verified merged PR #7") {
		t.Fatalf("expected merged PR to finish, code=%d out=%s", code, out)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if data, _ := os.ReadFile(rexLog); strings.Contains(string(data), "block close blk-finish") {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("expected finish.sh to close REX_BLOCK after verifying the merge")
}
