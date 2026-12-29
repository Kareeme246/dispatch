package daemon

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

type lifecycleWorld struct {
	mu         sync.Mutex
	prs        string
	issueState string
	worktree   string
	blockAlive bool
	program    string
	ghCalls    int
	offline    bool
}

func (w *lifecycleWorld) set(fn func(w *lifecycleWorld)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	fn(w)
}

func (w *lifecycleWorld) run(_ string, name string, args []string) ([]byte, []byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch name {
	case "gh":
		w.ghCalls++
		if args[0] == "pr" {
			return []byte(w.prs), nil, nil
		}
		return []byte(`{"state":"` + w.issueState + `"}`), nil, nil
	case "sh":
		return []byte(w.worktree), nil, nil
	case "rex":
		if w.offline {
			return nil, []byte("dial tcp: i/o timeout"), errors.New("exit 1")
		}
		if len(args) >= 2 && args[0] == "block" && args[1] == "inspect" {
			if w.blockAlive {
				return []byte(`{"block":{}}`), nil, nil
			}
			return nil, []byte("Error: block not found"), errors.New("exit 1")
		}
		if len(args) >= 2 && args[0] == "block" && args[1] == "close" {
			w.blockAlive = false
			return nil, nil, nil
		}
		if len(args) >= 5 && args[0] == "block" && args[1] == "call" && args[4] == "program_status" {
			if !w.blockAlive {
				return nil, []byte("Error: block not found"), errors.New("exit 1")
			}
			return []byte(`{"records":[{"state":"` + w.program + `","app":"claude","msg":"","updated_at":"2026-12-18T10:00:00Z"}]}`), nil, nil
		}
	}
	return nil, nil, nil
}

const (
	cleanWorktree = "head=abc123\ndirty=0\nunpushed=1\ndelivered=1\n"
	dirtyWorktree = "head=abc123\ndirty=2\nunpushed=0\n"
	mergedPR      = `[{"number":232,"url":"https://github.com/acme/dispatch/pull/232","state":"MERGED","headRefOid":"abc123"}]`
	openPR        = `[{"number":232,"url":"https://github.com/acme/dispatch/pull/232","state":"OPEN","headRefOid":"abc123"}]`
)

func newLifecycleRun(t *testing.T, st *store.Store, id string, status model.RunStatus) model.Run {
	t.Helper()
	run, err := st.CreateRun(model.Run{
		Sandbox:      model.RunSandbox{Provider: model.SandboxNone},
		ID:           id,
		Project:      "dispatch",
		Source:       "github",
		IssueID:      "231",
		Task:         model.TaskImplement,
		Harness:      "claude",
		AssignedHost: "local",
		Status:       status,
		StatusMsg:    "done, waiting for you",
		Branch:       "dispatch/231-54e9",
		WorktreePath: "/tmp/wt-231",
		RexSessionID: "sess-231",
		RexWindowID:  "win-231",
		RexBlockID:   "blk-231",
	})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	return run
}

func treehouseReturned(r *fakeRunner, path string) bool {
	return r.hasCall(func(c runnerCall) bool {
		return c.Name == "treehouse" && len(c.Args) >= 2 && c.Args[0] == "return" && c.Args[1] == path
	})
}

func blockClosed(r *fakeRunner) bool {
	return r.hasCall(func(c runnerCall) bool {
		return c.Name == "rex" && len(c.Args) >= 3 && c.Args[0] == "block" && c.Args[1] == "close" && c.Args[2] == "blk-231"
	})
}

func eventTypes(t *testing.T, st *store.Store, run model.Run) []string {
	t.Helper()
	events, err := st.ReadEvents(run.RunDir)
	if err != nil {
		t.Fatalf("read events: %v", err)
	}
	out := make([]string, 0, len(events))
	for _, ev := range events {
		out = append(out, ev.Type)
	}
	return out
}

func TestBlockGoneAfterMergeFinishesRunAndReturnsWorktree(t *testing.T) {
	world := &lifecycleWorld{prs: mergedPR, issueState: "CLOSED", worktree: cleanWorktree}
	_, st, runner, d := setupTestEnv(t, world.run)
	run := newLifecycleRun(t, st, "run-gone-merged", model.RunIdle)

	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatalf("poll: %v", err)
	}
	got, _ := st.GetRun(run.ID)
	if got.Status != model.RunFinished || got.FinishedAt == nil || got.StatusMsg != "delivered: PR #232 merged" {
		t.Fatalf("expected a delivered run once its PR merged and its tab closed, got status=%s msg=%q", got.Status, got.StatusMsg)
	}
	if got.PRNumber != 232 || got.PRState != "merged" || !strings.HasSuffix(got.PRURL, "/pull/232") {
		t.Fatalf("expected PR details recorded, got #%d %s %s", got.PRNumber, got.PRState, got.PRURL)
	}
	if got.WorktreePath != "" || !treehouseReturned(runner, "/tmp/wt-231") {
		t.Fatalf("expected the merged worktree returned, path=%q", got.WorktreePath)
	}
	if blockClosed(runner) {
		t.Fatalf("expected no close for a block that is already gone")
	}
	if types := strings.Join(eventTypes(t, st, got), ","); !strings.Contains(types, "cleanup,delivered") {
		t.Fatalf("expected cleanup then delivered events, got %s", types)
	}
}

func TestBlockGoneWithoutDeliveryParksRunUntilItMerges(t *testing.T) {
	world := &lifecycleWorld{prs: openPR, issueState: "OPEN", worktree: cleanWorktree}
	_, st, runner, d := setupTestEnv(t, world.run)
	run := newLifecycleRun(t, st, "run-gone-open", model.RunWorking)

	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatalf("poll: %v", err)
	}
	got, _ := st.GetRun(run.ID)
	if got.Status != model.RunParked || got.FinishedAt != nil || got.WorktreePath != "/tmp/wt-231" {
		t.Fatalf("expected a parked run that keeps its worktree, got %+v", got)
	}
	if got.StatusMsg != "Rex terminal closed · worktree kept" || got.ErrorMsg != "" {
		t.Fatalf("expected a calm parked message without an error, got msg=%q err=%q", got.StatusMsg, got.ErrorMsg)
	}
	if got.PRNumber != 232 || got.PRState != "open" {
		t.Fatalf("expected the open PR recorded on the parked run, got #%d %q", got.PRNumber, got.PRState)
	}
	if treehouseReturned(runner, "/tmp/wt-231") {
		t.Fatalf("expected a parked worktree to stay leased")
	}
	if active, _ := st.ListActiveRuns(); len(active) != 0 {
		t.Fatalf("expected a parked run not to hold a host slot, got %d active", len(active))
	}

	world.set(func(w *lifecycleWorld) { w.prs = mergedPR; w.issueState = "CLOSED" })
	if err := d.SweepDelivery(context.Background()); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	got, _ = st.GetRun(run.ID)
	if got.Status != model.RunFinished || got.WorktreePath != "" || !treehouseReturned(runner, "/tmp/wt-231") {
		t.Fatalf("expected the parked run finished and returned once merged, got status=%s wt=%q", got.Status, got.WorktreePath)
	}
}

func TestSweepWrapsUpIdleAgentAfterMerge(t *testing.T) {
	world := &lifecycleWorld{prs: openPR, issueState: "OPEN", worktree: cleanWorktree, blockAlive: true, program: "done"}
	_, st, runner, d := setupTestEnv(t, world.run)
	run := newLifecycleRun(t, st, "run-idle", model.RunIdle)

	if err := d.SweepDelivery(context.Background()); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	got, _ := st.GetRun(run.ID)
	if got.Status != model.RunIdle || got.PRNumber != 232 || got.PRState != "open" || blockClosed(runner) {
		t.Fatalf("expected an open PR recorded without touching the idle agent, got status=%s pr=#%d %q", got.Status, got.PRNumber, got.PRState)
	}

	world.set(func(w *lifecycleWorld) { w.prs = mergedPR })
	if err := d.SweepDelivery(context.Background()); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	got, _ = st.GetRun(run.ID)
	if got.Status != model.RunFinished || !blockClosed(runner) || got.WorktreePath != "" {
		t.Fatalf("expected the idle agent's block closed and the run finished after merge, got status=%s wt=%q", got.Status, got.WorktreePath)
	}
}

func TestSweepLeavesWorkingAgentAloneAfterMerge(t *testing.T) {
	world := &lifecycleWorld{prs: mergedPR, issueState: "CLOSED", worktree: cleanWorktree, blockAlive: true, program: "working"}
	_, st, runner, d := setupTestEnv(t, world.run)
	run := newLifecycleRun(t, st, "run-busy", model.RunWorking)

	if err := d.SweepDelivery(context.Background()); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	got, _ := st.GetRun(run.ID)
	if got.Status != model.RunWorking || blockClosed(runner) || got.PRState != "merged" {
		t.Fatalf("expected a working agent kept running with its merged PR noted, got status=%s pr=%q", got.Status, got.PRState)
	}
}

func TestDeliveredRunKeepsDirtyWorktree(t *testing.T) {
	world := &lifecycleWorld{prs: mergedPR, issueState: "CLOSED", worktree: dirtyWorktree}
	_, st, runner, d := setupTestEnv(t, world.run)
	run := newLifecycleRun(t, st, "run-dirty", model.RunParked)

	if err := d.SweepDelivery(context.Background()); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	got, _ := st.GetRun(run.ID)
	if got.Status != model.RunFinished || got.WorktreePath != "/tmp/wt-231" || treehouseReturned(runner, "/tmp/wt-231") {
		t.Fatalf("expected a finished run that keeps a dirty worktree, got status=%s wt=%q", got.Status, got.WorktreePath)
	}
	if got.StatusMsg != "delivered: PR #232 merged; worktree kept (uncommitted changes)" {
		t.Fatalf("expected the kept reason in the message, got %q", got.StatusMsg)
	}
}

func TestIssueClosedWithoutPRCountsAsDelivered(t *testing.T) {
	world := &lifecycleWorld{prs: "[]", issueState: "CLOSED", worktree: "head=abc123\ndirty=0\nunpushed=0\n"}
	_, st, runner, d := setupTestEnv(t, world.run)
	run := newLifecycleRun(t, st, "run-issue", model.RunParked)

	if err := d.SweepDelivery(context.Background()); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	got, _ := st.GetRun(run.ID)
	if got.Status != model.RunFinished || got.StatusMsg != "delivered: issue closed" || !treehouseReturned(runner, "/tmp/wt-231") {
		t.Fatalf("expected a closed issue with nothing unpushed to finish and return, got status=%s msg=%q", got.Status, got.StatusMsg)
	}
}

func TestUnpushedCommitsKeepWorktreeWithoutAMatchingPR(t *testing.T) {
	world := &lifecycleWorld{prs: "[]", issueState: "CLOSED", worktree: "head=abc123\ndirty=0\nunpushed=1\ndelivered=0\n"}
	_, st, _, d := setupTestEnv(t, world.run)
	run := newLifecycleRun(t, st, "run-unpushed", model.RunParked)

	if err := d.SweepDelivery(context.Background()); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	got, _ := st.GetRun(run.ID)
	if got.WorktreePath == "" || !strings.Contains(got.StatusMsg, "1 unpushed commit(s)") {
		t.Fatalf("expected unpushed work kept, got wt=%q msg=%q", got.WorktreePath, got.StatusMsg)
	}
}

func TestAgentReportedFinishedWrapsUp(t *testing.T) {
	world := &lifecycleWorld{prs: "[]", issueState: "OPEN", worktree: "head=abc123\ndirty=0\nunpushed=0\n", blockAlive: true, program: "finished"}
	_, st, runner, d := setupTestEnv(t, world.run)
	run := newLifecycleRun(t, st, "run-reported", model.RunWorking)

	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatalf("poll: %v", err)
	}
	got, _ := st.GetRun(run.ID)
	if got.Status != model.RunFinished || got.StatusMsg != "agent reported it finished" || !blockClosed(runner) || got.WorktreePath != "" {
		t.Fatalf("expected an agent-reported finish to wrap up, got status=%s msg=%q wt=%q", got.Status, got.StatusMsg, got.WorktreePath)
	}
}

func TestCleanupOfParkedRunDiscardsOrDelivers(t *testing.T) {
	world := &lifecycleWorld{prs: openPR, issueState: "OPEN", worktree: cleanWorktree}
	_, st, runner, d := setupTestEnv(t, world.run)
	discarded := newLifecycleRun(t, st, "run-discard", model.RunParked)

	got, err := d.CleanupRun(context.Background(), discarded.ID)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if got.Status != model.RunCancelled || got.StatusMsg != "discarded: worktree cleaned up" || got.FinishedAt == nil || !treehouseReturned(runner, "/tmp/wt-231") {
		t.Fatalf("expected an undelivered parked run discarded, got status=%s msg=%q", got.Status, got.StatusMsg)
	}

	world.set(func(w *lifecycleWorld) { w.prs = mergedPR })
	merged := newLifecycleRun(t, st, "run-merged-cleanup", model.RunParked)
	got, err = d.CleanupRun(context.Background(), merged.ID)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if got.Status != model.RunFinished || got.StatusMsg != "delivered: PR #232 merged" {
		t.Fatalf("expected a merged parked run finished on cleanup, got status=%s msg=%q", got.Status, got.StatusMsg)
	}
}

func TestMigrateLegacyFailedRunsWithWorktreeToParked(t *testing.T) {
	world := &lifecycleWorld{}
	_, st, _, d := setupTestEnv(t, world.run)
	finished := time.Now().UTC()
	legacy := newLifecycleRun(t, st, "run-legacy", model.RunFailed)
	legacy.StatusMsg = "rex server restarted - worktree preserved"
	legacy.ErrorMsg = "rex block no longer exists; worktree preserved for resume"
	legacy.FinishedAt = &finished
	if _, err := st.UpdateRun(legacy); err != nil {
		t.Fatalf("update: %v", err)
	}
	provisionFail, err := st.CreateRun(model.Run{Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: "run-provision", Project: "dispatch", Status: model.RunFailed, ErrorMsg: "acquire worktree: boom"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	d.migrateLegacyRuns()

	got, _ := st.GetRun(legacy.ID)
	if got.Status != model.RunParked || got.FinishedAt != nil || got.ErrorMsg != "" || got.StatusMsg != "Rex terminal closed · worktree kept" {
		t.Fatalf("expected the legacy run parked, got %+v", got)
	}
	if other, _ := st.GetRun(provisionFail.ID); other.Status != model.RunFailed {
		t.Fatalf("expected a failure without a worktree to stay failed, got %s", other.Status)
	}
}

func TestReconnectClearsStaleReconnectingMessage(t *testing.T) {
	world := &lifecycleWorld{blockAlive: true, program: "working", offline: true}
	_, st, _, d := setupTestEnv(t, world.run)
	run := newLifecycleRun(t, st, "run-flaky", model.RunWorking)

	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatalf("poll: %v", err)
	}
	if got, _ := st.GetRun(run.ID); got.Status != model.RunDisconnected || got.DisconnectedAt == nil || !strings.Contains(got.StatusMsg, "reconnecting") {
		t.Fatalf("expected a disconnected run kept live while unreachable, got status=%s msg=%q", got.Status, got.StatusMsg)
	}

	world.set(func(w *lifecycleWorld) { w.offline = false })
	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatalf("poll: %v", err)
	}
	if got, _ := st.GetRun(run.ID); got.StatusMsg != "working" || got.Status != model.RunWorking || got.DisconnectedAt != nil {
		t.Fatalf("expected the disconnected state cleared once Rex answers, got status=%s msg=%q", got.Status, got.StatusMsg)
	}
}

func TestRestartedDaemonClearsReconnectingMessageLeftOnDisk(t *testing.T) {
	world := &lifecycleWorld{blockAlive: true, program: "working"}
	_, st, _, d := setupTestEnv(t, world.run)
	run := newLifecycleRun(t, st, "run-restarted", model.RunWorking)
	run.StatusMsg = reconnectingMsg
	if _, err := st.UpdateRun(run); err != nil {
		t.Fatal(err)
	}

	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatalf("poll: %v", err)
	}
	if got, _ := st.GetRun(run.ID); got.StatusMsg != "working" {
		t.Fatalf("expected a fresh daemon to clear the stale reconnecting message, got %q", got.StatusMsg)
	}
}
