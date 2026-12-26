package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

const (
	closedPR     = `[{"number":232,"url":"https://github.com/acme/dispatch/pull/232","state":"CLOSED","headRefOid":"abc123"}]`
	greenChecks  = `{"state":"OPEN","mergeStateStatus":"CLEAN","statusCheckRollup":[{"name":"verify","status":"COMPLETED","conclusion":"SUCCESS"}]}`
	failedChecks = `{"state":"OPEN","mergeStateStatus":"BLOCKED","statusCheckRollup":[{"name":"verify","status":"COMPLETED","conclusion":"FAILURE"}]}`
	waitingMsg   = "PR #232 open · waiting for human review"
)

type releaseWorld struct {
	lifecycleWorld
	checks string
}

func (w *releaseWorld) run(dir, name string, args []string) ([]byte, []byte, error) {
	w.mu.Lock()
	checks, offline, wt := w.checks, w.offline, w.worktree
	w.mu.Unlock()
	switch {
	case name == "gh" && len(args) > 1 && args[0] == "pr" && args[1] == "view":
		return []byte(checks), nil, nil
	case name == "ssh" && offline:
		return nil, []byte("ssh: connect to host box port 22: Operation timed out"), errors.New("exit status 255")
	case name == "ssh":
		return []byte(wt), nil, nil
	}
	if name == "rex" && len(args) > 2 && args[0] == "-S" {
		args = args[2:]
	}
	return w.lifecycleWorld.run(dir, name, args)
}

func newReleaseWorld() *releaseWorld {
	return &releaseWorld{
		lifecycleWorld: lifecycleWorld{prs: openPR, issueState: "OPEN", worktree: cleanWorktree, blockAlive: true, program: "idle"},
		checks:         greenChecks,
	}
}

func newHumanRun(t *testing.T, st *store.Store, id, host string) model.Run {
	t.Helper()
	run := newLifecycleRun(t, st, id, model.RunIdle)
	run.ReviewMethod, run.MergePolicy = model.ReviewSelf, model.MergeHuman
	if host != "local" {
		run.AssignedHost, run.RexHost = host, host
	}
	run, err := st.UpdateRun(run)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func mustRun(t *testing.T, st *store.Store, id string) model.Run {
	t.Helper()
	run, err := st.GetRun(id)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func mustRelease(t *testing.T, d *Daemon, id string, force bool) model.Run {
	t.Helper()
	res, err := d.ReleaseRun(context.Background(), ipc.ReleaseRunParams{ID: id, Force: force})
	if err != nil || res.NeedsForce {
		t.Fatalf("release: err=%v needsForce=%v reason=%q", err, res.NeedsForce, res.KeepReason)
	}
	return res.Run
}

func sweep(t *testing.T, d *Daemon) {
	t.Helper()
	if err := d.SweepDelivery(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestReleaseClosesAgentKeepsWorktreeAndFinishesOnMerge(t *testing.T) {
	world := newReleaseWorld()
	cfg, st, runner, d := setupTestEnv(t, world.run)
	run := newHumanRun(t, st, "run-release", "local")

	got := mustRelease(t, d, run.ID, false)
	if got.Status != model.RunAwaitingMerge || got.StatusMsg != waitingMsg || got.FinishedAt != nil {
		t.Fatalf("got status=%s msg=%q", got.Status, got.StatusMsg)
	}
	if !blockClosed(runner) || got.RexBlockID != "" || got.WorktreePath != "/tmp/wt-231" || treehouseReturned(runner, "/tmp/wt-231") {
		t.Fatalf("expected the agent closed and the worktree kept, got %+v", got)
	}
	if active, _ := st.ListActiveRuns(); len(active) != 0 {
		t.Fatal("a released run must free its host slot")
	}

	d = New(cfg, st, runner)
	if err := d.ReconcileInterruptedRuns(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatal(err)
	}
	sweep(t, d)
	if got = mustRun(t, st, run.ID); got.Status != model.RunAwaitingMerge || got.StatusMsg != waitingMsg {
		t.Fatalf("a daemon restart must keep tracking the PR, got status=%s msg=%q", got.Status, got.StatusMsg)
	}

	world.set(func(w *lifecycleWorld) { w.prs = mergedPR })
	sweep(t, d)
	got = mustRun(t, st, run.ID)
	if got.Status != model.RunFinished || got.StatusMsg != "delivered: PR #232 merged" || got.WorktreePath != "" || !treehouseReturned(runner, "/tmp/wt-231") {
		t.Fatalf("expected a finished run with its worktree returned, got status=%s msg=%q wt=%q", got.Status, got.StatusMsg, got.WorktreePath)
	}
	if types := strings.Join(eventTypes(t, st, got), ","); !strings.Contains(types, "released") || !strings.HasSuffix(types, "cleanup,delivered") {
		t.Fatalf("events = %s", types)
	}
}

func TestAwaitingMergeIsCancelledWhenPRClosesEvenIfIssueCloses(t *testing.T) {
	world := newReleaseWorld()
	_, st, runner, d := setupTestEnv(t, world.run)
	run := newHumanRun(t, st, "run-closed", "local")
	mustRelease(t, d, run.ID, false)

	world.set(func(w *lifecycleWorld) { w.prs = closedPR; w.issueState = "CLOSED" })
	sweep(t, d)
	got := mustRun(t, st, run.ID)
	if got.Status != model.RunCancelled || got.StatusMsg != "PR #232 closed without merging" || got.FinishedAt == nil {
		t.Fatalf("got status=%s msg=%q", got.Status, got.StatusMsg)
	}
	if !treehouseReturned(runner, "/tmp/wt-231") {
		t.Fatal("expected a clean, pushed worktree to be returned")
	}
}

func TestAwaitingMergeReportsFailingChecksAndRecovers(t *testing.T) {
	world := newReleaseWorld()
	_, st, _, d := setupTestEnv(t, world.run)
	run := newHumanRun(t, st, "run-checks", "local")
	mustRelease(t, d, run.ID, false)

	world.set(func(*lifecycleWorld) { world.checks = failedChecks })
	sweep(t, d)
	if got := mustRun(t, st, run.ID); got.PRProblem != "PR #232 has failing CI checks: verify" || got.StatusMsg != got.PRProblem {
		t.Fatalf("got problem=%q msg=%q", got.PRProblem, got.StatusMsg)
	}
	world.set(func(*lifecycleWorld) { world.checks = greenChecks })
	sweep(t, d)
	if got := mustRun(t, st, run.ID); got.PRProblem != "" || got.StatusMsg != waitingMsg {
		t.Fatalf("got problem=%q msg=%q", got.PRProblem, got.StatusMsg)
	}
}

func TestReleaseRefusesWhatItCannotTrack(t *testing.T) {
	cases := map[string]struct {
		prs    string
		change func(*model.Run)
		want   string
	}{
		"no pr":     {"[]", func(*model.Run) {}, "no open pull request"},
		"closed pr": {closedPR, func(*model.Run) {}, "no open pull request"},
		"queued":    {openPR, func(r *model.Run) { r.Status = model.RunQueued }, "not started yet"},
		"finished":  {openPR, func(r *model.Run) { r.Status = model.RunFinished }, "already finished"},
		"design":    {openPR, func(r *model.Run) { r.Task = model.TaskDesign }, "opens no pull request"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			world := newReleaseWorld()
			world.prs = tc.prs
			_, st, runner, d := setupTestEnv(t, world.run)
			run := newHumanRun(t, st, "run-refuse", "local")
			tc.change(&run)
			if _, err := st.UpdateRun(run); err != nil {
				t.Fatal(err)
			}
			_, err := d.ReleaseRun(context.Background(), ipc.ReleaseRunParams{ID: run.ID, Force: true})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
			if blockClosed(runner) {
				t.Fatal("a refused release must not touch the agent")
			}
		})
	}
}

func TestReleaseWithUnsavedWorkNeedsForceAndNeverDiscardsIt(t *testing.T) {
	world := newReleaseWorld()
	world.worktree = dirtyWorktree
	_, st, runner, d := setupTestEnv(t, world.run)
	run := newHumanRun(t, st, "run-dirty-release", "local")

	res, err := d.ReleaseRun(context.Background(), ipc.ReleaseRunParams{ID: run.ID})
	if err != nil || !res.NeedsForce || res.KeepReason != "uncommitted changes" || blockClosed(runner) {
		t.Fatalf("got %+v err=%v", res, err)
	}
	mustRelease(t, d, run.ID, true)
	world.set(func(w *lifecycleWorld) { w.prs = mergedPR })
	sweep(t, d)
	got := mustRun(t, st, run.ID)
	if got.Status != model.RunFinished || got.WorktreePath == "" || treehouseReturned(runner, "/tmp/wt-231") || !strings.Contains(got.StatusMsg, "worktree kept (uncommitted changes)") {
		t.Fatalf("got status=%s wt=%q msg=%q", got.Status, got.WorktreePath, got.StatusMsg)
	}
}

func TestReleaseOfAnAlreadyMergedRunFinishesIt(t *testing.T) {
	world := newReleaseWorld()
	world.prs = mergedPR
	_, st, _, d := setupTestEnv(t, world.run)
	run := newHumanRun(t, st, "run-merged", "local")
	if got := mustRelease(t, d, run.ID, false); got.Status != model.RunFinished {
		t.Fatalf("got %s", got.Status)
	}
}

func setupRemoteRelease(t *testing.T) (*releaseWorld, *store.Store, *fakeRunner, *Daemon, model.Run) {
	t.Helper()
	world := newReleaseWorld()
	cfg, st, runner, _ := setupTestEnv(t, world.run)
	cfg.Hosts = []config.HostConfig{{Alias: "box", SSH: "box", RexHost: "box"}}
	return world, st, runner, New(cfg, st, runner), newHumanRun(t, st, "run-remote", "box")
}

func TestReleaseOnUnreachableHostDefersTheStop(t *testing.T) {
	world, st, _, d, run := setupRemoteRelease(t)
	world.set(func(w *lifecycleWorld) { w.offline = true })

	res, err := d.ReleaseRun(context.Background(), ipc.ReleaseRunParams{ID: run.ID})
	if err != nil || !res.NeedsForce {
		t.Fatalf("expected confirmation for an unreachable host, got %+v err=%v", res, err)
	}
	got := mustRelease(t, d, run.ID, true)
	if got.Status != model.RunAwaitingMerge || !got.PendingCleanup || got.PendingWorktreeCleanup || got.RexBlockID == "" {
		t.Fatalf("got %+v", got)
	}

	world.set(func(w *lifecycleWorld) { w.offline = false })
	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatal(err)
	}
	got = mustRun(t, st, run.ID)
	if got.Status != model.RunAwaitingMerge || got.PendingCleanup || got.RexBlockID != "" || world.blockAlive || got.WorktreePath == "" {
		t.Fatalf("expected the agent stopped on reconnect with the worktree kept, got %+v", got)
	}
	if got.StatusMsg != waitingMsg+" · remote stop completed" {
		t.Fatalf("msg = %q", got.StatusMsg)
	}
}

func TestMergeWhileHostIsUnreachableCleansUpSafelyLater(t *testing.T) {
	for name, tc := range map[string]struct {
		worktree string
		kept     bool
		msg      string
	}{
		"clean": {cleanWorktree, false, "delivered: PR #232 merged; worktree cleaned up"},
		"dirty": {dirtyWorktree, true, "delivered: PR #232 merged; worktree kept (uncommitted changes)"},
	} {
		t.Run(name, func(t *testing.T) {
			world, st, _, d, run := setupRemoteRelease(t)
			mustRelease(t, d, run.ID, false)

			world.set(func(w *lifecycleWorld) { w.offline = true; w.prs = mergedPR })
			sweep(t, d)
			got := mustRun(t, st, run.ID)
			if got.Status != model.RunFinished || !got.PendingWorktreeCleanup || got.WorktreePath == "" {
				t.Fatalf("got status=%s pending=%v wt=%q msg=%q", got.Status, got.PendingWorktreeCleanup, got.WorktreePath, got.StatusMsg)
			}

			world.set(func(w *lifecycleWorld) { w.offline = false; w.worktree = tc.worktree })
			if err := d.PollStatuses(context.Background()); err != nil {
				t.Fatal(err)
			}
			got = mustRun(t, st, run.ID)
			if got.PendingCleanup || got.PendingWorktreeCleanup || (got.WorktreePath != "") != tc.kept || got.StatusMsg != tc.msg {
				t.Fatalf("got pending=%v wt=%q msg=%q", got.PendingCleanup, got.WorktreePath, got.StatusMsg)
			}
		})
	}
}

func TestAwaitingMergeSurvivesPruneCleanupSuspendAndFocus(t *testing.T) {
	world := newReleaseWorld()
	_, st, runner, d := setupTestEnv(t, world.run)
	run := newHumanRun(t, st, "run-protected", "local")
	mustRelease(t, d, run.ID, false)

	ctx := context.Background()
	res, err := d.Prune(ctx, ipc.PruneParams{Apply: true, All: true, IncludeParked: true, Force: true, SkipPools: true})
	if err != nil || len(res.Runs) != 0 {
		t.Fatalf("prune touched an awaiting-merge run: %+v err=%v", res.Runs, err)
	}
	if _, err := d.CleanupRun(ctx, run.ID); err == nil {
		t.Fatal("cleanup must not take the worktree of an awaiting-merge run")
	}
	if _, err := d.SuspendRun(ctx, run.ID); err == nil {
		t.Fatal("suspend must refuse a run without an agent")
	}
	if _, err := d.FocusRun(ctx, run.ID, ""); err == nil {
		t.Fatal("focus must refuse a run without an agent")
	}
	if got := mustRun(t, st, run.ID); got.Status != model.RunAwaitingMerge || got.WorktreePath == "" || treehouseReturned(runner, "/tmp/wt-231") {
		t.Fatalf("got %+v", got)
	}

	closed, err := d.CloseRun(ctx, run.ID, false)
	if err != nil || closed.Run.Status != model.RunCancelled || !treehouseReturned(runner, "/tmp/wt-231") {
		t.Fatalf("close must stop tracking and return the worktree, got %+v err=%v", closed, err)
	}
}

func TestResumeFromAwaitingMergeAsksForReviewFollowUp(t *testing.T) {
	world := newReleaseWorld()
	_, st, _, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		if name == "rex" && args[0] == "ls" {
			return []byte(`{"sessions":[{"session_id":"sess-231","label":"dispatch-dispatch"}]}`), nil, nil
		}
		if name == "rex" && args[0] == "window" && args[1] == "new" {
			return []byte(`{"window_id":"win-new","block_id":"blk-new"}`), nil, nil
		}
		return world.run(dir, name, args)
	})
	run := newHumanRun(t, st, "run-again", "local")
	mustRelease(t, d, run.ID, false)

	text := buildRecoveryPrompt(mustRun(t, st, run.ID))
	if !strings.Contains(text, "PR #232") || !strings.Contains(text, "review comments") || strings.Contains(text, "interrupted") {
		t.Fatalf("got %q", text)
	}
	got, err := d.ResumeRun(context.Background(), run.ID)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if got.Status != model.RunWorking || got.RexBlockID != "blk-new" || !got.HoldsHostSlot() || got.WorktreePath != "/tmp/wt-231" {
		t.Fatalf("got %+v", got)
	}
}

func TestReleasedDispatchIssueClosesOnMerge(t *testing.T) {
	world := newReleaseWorld()
	_, st, _, d := setupTestEnv(t, world.run)
	run := newDispatchIssueRun(t, st, "run-internal", model.RunIdle)
	run.Task, run.ReviewMethod, run.MergePolicy = model.TaskImplement, model.ReviewSelf, model.MergeHuman
	if _, err := st.UpdateRun(run); err != nil {
		t.Fatal(err)
	}
	mustRelease(t, d, run.ID, false)
	world.set(func(w *lifecycleWorld) { w.prs = mergedPR })
	sweep(t, d)
	issue, err := st.GetIssue(run.Project, run.IssueID)
	if err != nil || !issue.Closed() {
		t.Fatalf("expected the dispatch issue closed on merge, got %+v err=%v", issue, err)
	}
}

func TestDispatchNormalizesDeliveryFromOldAndNewClients(t *testing.T) {
	cases := map[string]struct {
		req    model.DispatchRequest
		want   model.Delivery
		legacy string
	}{
		"defaults":   {model.DispatchRequest{}, model.Delivery{Review: "adversarial", Merge: "yolo"}, "adversarial"},
		"old client": {model.DispatchRequest{DeliveryMethod: "human-review"}, model.Delivery{Review: "self", Merge: "human"}, "human-review"},
		"new client": {model.DispatchRequest{ReviewMethod: "adversarial", MergePolicy: "human", DeliveryMethod: "human-review"}, model.Delivery{Review: "adversarial", Merge: "human"}, "human-review"},
		"merge only": {model.DispatchRequest{MergePolicy: "human"}, model.Delivery{Review: "adversarial", Merge: "human"}, "human-review"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, _, d := setupTestEnv(t, nil)
			req := tc.req
			req.Project, req.Source, req.IssueID, req.Task, req.Harness = "dispatch", "github", "9", model.TaskImplement, "claude"
			run, err := d.DispatchRun(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			if run.Delivery() != tc.want || run.DeliveryMethod != tc.legacy {
				t.Fatalf("got %+v legacy=%q", run.Delivery(), run.DeliveryMethod)
			}
			env := d.buildRunDispatchEnv(run, model.Project{}, "", "", "")
			if env["DISPATCH_REVIEW_HOOK"] != tc.want.Review || env["DISPATCH_MERGE_POLICY"] != string(tc.want.Merge) || env["DISPATCH_DELIVERY_HOOK"] != tc.legacy {
				t.Fatalf("env = %v", env)
			}
		})
	}
	_, _, _, d := setupTestEnv(t, nil)
	if _, err := d.DispatchRun(context.Background(), model.DispatchRequest{Project: "dispatch", IssueID: "9", Task: model.TaskImplement, Harness: "claude", MergePolicy: "auto"}); err == nil {
		t.Fatal("expected an unknown merge policy to be refused")
	}
}

func TestV040StateKeepsWorkingAfterUpgrade(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "v0.4.0-state.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig(shortTempDir(t))
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.StatePath(), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatal(err)
	}
	world := newReleaseWorld()
	var runner execx.Runner = &fakeRunner{fn: world.run}
	d := New(cfg, st, runner)

	want := map[string]struct {
		status   model.RunStatus
		delivery model.Delivery
	}{
		"run-adversarial": {model.RunWorking, model.Delivery{Review: "adversarial", Merge: "yolo"}},
		"run-human":       {model.RunIdle, model.Delivery{Review: "self", Merge: "human"}},
		"run-direct":      {model.RunFinished, model.Delivery{Review: "self", Merge: "yolo"}},
		"run-custom":      {model.RunQueued, model.Delivery{Review: "ship-it", Merge: "human"}},
		"run-design":      {model.RunParked, model.Delivery{}},
	}
	for id, w := range want {
		run := mustRun(t, st, id)
		if run.Status != w.status || run.Delivery() != w.delivery {
			t.Errorf("%s: status=%s delivery=%+v", id, run.Status, run.Delivery())
		}
	}

	if got := mustRelease(t, d, "run-human", false); got.Status != model.RunAwaitingMerge || got.DeliveryMethod != "human-review" || got.ReviewMethod != "" {
		t.Fatalf("an old human-review run must be releasable without rewriting its delivery, got %+v", got)
	}

	var stored struct {
		Runs map[string]map[string]any `json:"runs"`
	}
	after, err := os.ReadFile(cfg.StatePath())
	if err != nil || json.Unmarshal(after, &stored) != nil {
		t.Fatalf("read state: %v", err)
	}
	if stored.Runs["run-custom"]["delivery_method"] != "ship-it" {
		t.Fatalf("delivery_method was rewritten: %v", stored.Runs["run-custom"])
	}
}
