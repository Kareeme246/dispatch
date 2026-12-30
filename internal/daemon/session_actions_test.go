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
	if got.WorktreePath != "" || (!treehouseReturned(runner, "/tmp/wt-231") && !treehouseForceReturned(runner, "/tmp/wt-231")) {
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
	first, err := d.DispatchRun(ctx, model.DispatchRequest{Project: "dispatch", Source: "github", IssueID: "1", Harness: "claude", Priority: model.PriorityHigh})
	if err != nil {
		t.Fatal(err)
	}
	second, err := d.DispatchRun(ctx, model.DispatchRequest{Project: "dispatch", Source: "github", IssueID: "2", Harness: "claude", Priority: model.PriorityLow})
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
	jqPath, err := exec.LookPath("jq")
	if err != nil {
		t.Skip("jq is required to evaluate the gh --jq expressions used by finish.sh")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(jqPath, filepath.Join(bin, "jq")); err != nil {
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
  "pr list") payload="$PR_LIST" ;;
  "pr view") payload="$PR_VIEW" ;;
esac
if [ "$payload" = FAIL ]; then
  echo "gh: HTTP 502" >&2
  exit 1
fi
expr=""
while [ $# -gt 0 ]; do
  if [ "$1" = "--jq" ]; then
    expr="$2"
  fi
  shift
done
printf '%s' "$payload" | jq -r "$expr"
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

const (
	finishOpenPRList   = `[{"number":3,"state":"CLOSED","headRefOid":"old"},{"number":7,"state":"OPEN","headRefOid":"abc123"}]`
	finishMergedPRList = `[{"number":7,"state":"OPEN","headRefOid":"abc123"},{"number":9,"state":"MERGED","headRefOid":"def456"}]`
)

func TestFinishScriptFallbackChecksCIAndMergeState(t *testing.T) {
	cases := []struct {
		name     string
		view     string
		args     []string
		wantCode bool
		want     []string
	}{
		{"failing check fails fast", `{"state":"OPEN","mergeStateStatus":"UNSTABLE","statusCheckRollup":[{"name":"unit","status":"COMPLETED","conclusion":"FAILURE"},{"name":"lint","status":"COMPLETED","conclusion":"SUCCESS"}]}`, []string{"--wait", "--timeout=15m", "--interval=1s"}, false, []string{"failing CI checks"}},
		{"status context error fails fast", `{"state":"OPEN","mergeStateStatus":"UNSTABLE","statusCheckRollup":[{"context":"sec","state":"ERROR"}]}`, []string{"--wait", "--timeout", "15m"}, false, []string{"failing CI checks"}},
		{"merge conflict fails fast", `{"state":"OPEN","mergeStateStatus":"DIRTY","statusCheckRollup":[{"name":"ci","status":"COMPLETED","conclusion":"SUCCESS"}]}`, []string{"--wait", "--timeout", "15m"}, false, []string{"merge conflicts"}},
		{"pending checks wait until timeout", `{"state":"OPEN","mergeStateStatus":"BLOCKED","statusCheckRollup":[{"name":"ci","status":"QUEUED"}]}`, []string{"--wait", "--timeout=1s", "--interval", "1s"}, false, []string{"timed out waiting", "CI checks still running"}},
		{"no checks yet wait until timeout", `{"state":"OPEN","mergeStateStatus":"BLOCKED","statusCheckRollup":[]}`, []string{"--wait", "--timeout=1s", "--interval=1s"}, false, []string{"timed out waiting", "no checks reported yet"}},
		{"green unmerged fails without wait", `{"state":"OPEN","mergeStateStatus":"CLEAN","statusCheckRollup":[{"name":"ci","status":"COMPLETED","conclusion":"SUCCESS"},{"name":"skip","status":"COMPLETED","conclusion":"SKIPPED"}]}`, nil, false, []string{"waiting for it to merge"}},
		{"merged after list said open", `{"state":"MERGED","mergeStateStatus":"UNKNOWN","statusCheckRollup":[]}`, nil, true, []string{"verified merged PR #7"}},
		{"closed fails", `{"state":"CLOSED","mergeStateStatus":"UNKNOWN","statusCheckRollup":[]}`, nil, false, []string{"closed without merging"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			out, code, _ := runFinishScript(t, finishOpenPRList, tc.view, tc.args...)
			if (code == 0) != tc.wantCode {
				t.Fatalf("exit code %d, want success=%v: %s", code, tc.wantCode, out)
			}
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Fatalf("expected %q in output: %s", w, out)
				}
			}
			if time.Since(start) > 10*time.Second {
				t.Fatalf("expected finish.sh to decide without waiting for the 15m timeout")
			}
		})
	}

	out, code, _ := runFinishScript(t, "", "", "--timeout=abc")
	if code == 0 || !strings.Contains(out, "invalid duration") {
		t.Fatalf("expected invalid duration to be rejected, code=%d out=%s", code, out)
	}
}

func TestFinishScriptFallbackRetriesFailedPRLookup(t *testing.T) {
	out, code, _ := runFinishScript(t, "FAIL", "", "--wait", "--timeout=1s", "--interval=1s")
	if code == 0 || !strings.Contains(out, "timed out waiting: could not check delivery") || !strings.Contains(out, "HTTP 502") || strings.Contains(out, "no merged PR found") {
		t.Fatalf("expected failed gh lookup to be retried until timeout, code=%d out=%s", code, out)
	}
	out, code, _ = runFinishScript(t, "[]", "")
	if code == 0 || !strings.Contains(out, "no merged PR found") {
		t.Fatalf("expected an empty PR list to report no merged PR, code=%d out=%s", code, out)
	}
}

func TestFinishScriptFallbackClosesBlockWhenMerged(t *testing.T) {
	out, code, rexLog := runFinishScript(t, finishMergedPRList, "", "--wait", "--timeout=15m", "--interval=1s")
	if code != 0 || !strings.Contains(out, "verified merged PR #9") {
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

func TestCancelledProvisionKeepsWorktreeWhenReturnFails(t *testing.T) {
	world := &lifecycleWorld{blockAlive: true, program: "working"}
	_, st, _, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		if name == "treehouse" && len(args) > 0 && args[0] == "return" {
			return nil, []byte("ssh: connection reset"), errors.New("exit 255")
		}
		return world.run(dir, name, args)
	})
	run := newLifecycleRun(t, st, "run-lease-after-cancel", model.RunCancelled)
	run.WorktreePath = ""
	run.RexBlockID = ""
	run.StatusMsg = "cancelled while provisioning"
	run, _ = st.UpdateRun(run)

	d.abortCancelledProvision(context.Background(), run, "/tmp/repo", "/tmp/wt-leased", "", "", false)

	got, _ := st.GetRun(run.ID)
	if got.Status != model.RunCancelled || got.WorktreePath != "/tmp/wt-leased" || !strings.Contains(got.StatusMsg, "worktree kept") {
		t.Fatalf("expected leased worktree recorded as kept on the cancelled run, got status=%s wt=%q msg=%q", got.Status, got.WorktreePath, got.StatusMsg)
	}
}

func TestCancelledProvisionKeepsRecoveredWorktree(t *testing.T) {
	world := &lifecycleWorld{blockAlive: true, program: "working"}
	_, st, runner, d := setupTestEnv(t, world.run)
	run := newLifecycleRun(t, st, "run-recovered-cancel", model.RunCancelled)
	run.WorktreePath = "/tmp/wt-recovered"
	run.RexBlockID = "blk-open"
	run.StatusMsg = "cancelled while provisioning"
	run, _ = st.UpdateRun(run)

	d.abortCancelledProvision(context.Background(), run, "/tmp/repo", "/tmp/wt-recovered", "", "blk-open", true)

	got, _ := st.GetRun(run.ID)
	if got.Status != model.RunCancelled || got.WorktreePath != "/tmp/wt-recovered" || !strings.Contains(got.StatusMsg, "worktree kept") {
		t.Fatalf("expected recovered worktree preserved on cancelled provision, got status=%s wt=%q msg=%q", got.Status, got.WorktreePath, got.StatusMsg)
	}
	if !runner.hasCall(func(c runnerCall) bool {
		return c.Name == "rex" && len(c.Args) >= 3 && c.Args[0] == "block" && c.Args[1] == "close" && c.Args[2] == "blk-open"
	}) {
		t.Fatal("expected opened rex block closed on cancelled recovered provision")
	}
	if runner.hasCall(func(c runnerCall) bool {
		return c.Name == "treehouse" && len(c.Args) >= 1 && c.Args[0] == "return"
	}) {
		t.Fatal("expected recovered worktree not returned on cancelled provision")
	}
}

func TestFinishScriptFallbackFailsFastWithoutGH(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "finish.sh")
	if err := os.WriteFile(script, []byte(finishScriptContent()), 0o755); err != nil {
		t.Fatal(err)
	}
	writeStub(t, bin, "git", `case "$1" in
  status) exit 0 ;;
  rev-parse) echo dispatch/7-beef ;;
esac
`)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", script, "--wait", "--timeout=15m")
	cmd.Env = []string{"PATH=" + bin}
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("expected finish.sh to fail without waiting for the timeout, out=%s", out)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || !strings.Contains(string(out), "gh (GitHub CLI) is not installed") {
		t.Fatalf("expected finish.sh to fail fast without gh, err=%v out=%s", err, out)
	}
}
