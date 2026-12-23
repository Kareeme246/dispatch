package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestPruneDryRunAndApplyRespectsSafetyInvariants(t *testing.T) {
	var (
		mu             sync.Mutex
		returnedPaths  []string
		poolCalls      []string
		remoteRmCalls  []string
		dirtyWorktrees = map[string]bool{"/tmp/wt-dirty": true}
	)
	cfg, st, _, d := setupTestEnv(t, func(_ string, name string, args []string) ([]byte, []byte, error) {
		call := joinedCall(name, args)
		mu.Lock()
		defer mu.Unlock()
		if name == "sh" && len(args) >= 2 && args[0] == "-c" && strings.Contains(args[1], "git rev-parse HEAD") {
			for dirty := range dirtyWorktrees {
				if strings.Contains(args[1], dirty) {
					return []byte("head=deadbeef\ndirty=1\nunpushed=0\ndelivered=0\n"), nil, nil
				}
			}
			return []byte("head=deadbeef\ndirty=0\nunpushed=0\ndelivered=0\n"), nil, nil
		}
		if name == "treehouse" && len(args) > 0 && args[0] == "return" {
			returnedPaths = append(returnedPaths, args[len(args)-1])
			return nil, nil, nil
		}
		if name == "treehouse" && len(args) > 0 && args[0] == "prune" {
			poolCalls = append(poolCalls, call)
			if strings.Contains(call, "--yes") {
				return []byte("🌳 Pruned 1 stale worktree across 4 pools and reclaimed 512 MiB.\n"), nil, nil
			}
			return []byte("🌳 Dry run: would prune 1 stale worktree across 4 pools and reclaim 512 MiB.\n"), nil, nil
		}
		if name == "ssh" {
			if strings.Contains(call, "treehouse prune") {
				poolCalls = append(poolCalls, call)
				return nil, []byte("ssh: connect to host pro16: Connection refused"), errors.New("exit status 255")
			}
			if strings.Contains(call, "rm -rf --") {
				remoteRmCalls = append(remoteRmCalls, call)
				return nil, nil, nil
			}
		}
		return nil, nil, nil
	})
	cfg.Hosts = append(cfg.Hosts, config.HostConfig{Alias: "pro16", SSH: "pro16", RexHost: "pro16"})

	now := time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)
	d.recovery.nowFn = func() time.Time { return now }
	oldTime := now.Add(-10 * 24 * time.Hour)
	recentTime := now.Add(-2 * time.Hour)

	createAged := func(id string, status model.RunStatus, host, wt string, ref time.Time, pending bool) model.Run {
		r, err := st.CreateRun(model.Run{
			ID:             id,
			Project:        "dispatch",
			Source:         "github",
			IssueID:        "42",
			Task:           model.TaskImplement,
			Harness:        "claude",
			AssignedHost:   host,
			Status:         status,
			WorktreePath:   wt,
			PendingCleanup: pending,
			CreatedAt:      ref,
		})
		if err != nil {
			t.Fatal(err)
		}
		r.FinishedAt = &ref
		if err := os.WriteFile(filepath.Join(r.RunDir, "prompt.md"), []byte(strings.Repeat("x", 2048)), 0o644); err != nil {
			t.Fatal(err)
		}
		r, err = st.UpdateRun(r)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	oldClean := createAged("run-old-clean", model.RunFinished, "local", "/tmp/wt-clean", oldTime, false)
	oldDirty := createAged("run-old-dirty", model.RunFinished, "local", "/tmp/wt-dirty", oldTime, false)
	oldRemote := createAged("run-old-remote", model.RunCancelled, "pro16", "", oldTime, false)
	oldPending := createAged("run-old-pending", model.RunCancelled, "pro16", "", oldTime, true)
	oldParked := createAged("run-old-parked", model.RunParked, "local", "/tmp/wt-parked", oldTime, false)
	recentFin := createAged("run-recent", model.RunFinished, "local", "", recentTime, false)
	activeRun := createAged("run-active", model.RunWorking, "local", "/tmp/wt-active", oldTime, false)

	orphanDir := filepath.Join(st.RunsDir(), "dispatch", "run-orphan-ghost")
	if err := os.MkdirAll(orphanDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphanDir, "debug.jsonl"), []byte(strings.Repeat("z", 1024)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(orphanDir, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	logPath := debuglog.DaemonLogPath(cfg.BaseDir)
	bigLine := `{"timestamp":"2026-12-23T10:00:00Z","level":"info","component":"daemon","action":"tick"}` + "\n"
	bigLog := strings.Repeat(bigLine, 15000)
	if err := os.WriteFile(logPath, []byte(bigLog), 0o644); err != nil {
		t.Fatal(err)
	}

	dry, err := d.Prune(context.Background(), ipc.PruneParams{Apply: false, OlderThan: "7d"})
	if err != nil {
		t.Fatalf("dry-run Prune: %v", err)
	}
	if !dry.DryRun {
		t.Fatal("expected DryRun=true")
	}
	if len(dry.Runs) != 2 {
		t.Fatalf("expected 2 eligible old terminal runs (oldClean + oldRemote), got %+v", dry.Runs)
	}
	if len(dry.OrphanDirs) != 1 || dry.OrphanDirs[0].RunID != "run-orphan-ghost" {
		t.Fatalf("expected 1 orphan dir in preview, got %+v", dry.OrphanDirs)
	}
	if len(dry.Skipped) != 2 {
		t.Fatalf("expected 2 skipped runs (oldDirty + oldPending), got %+v", dry.Skipped)
	}
	if dry.DaemonLog.ReclaimedBytes <= 0 {
		t.Fatalf("expected daemon.log reclaim > 0, got %+v", dry.DaemonLog)
	}
	if len(returnedPaths) != 0 || len(remoteRmCalls) != 0 {
		t.Fatalf("dry-run must not mutate anything: returned=%v remoteRm=%v", returnedPaths, remoteRmCalls)
	}
	if _, err := st.GetRun(oldClean.ID); err != nil {
		t.Fatal("dry-run deleted oldClean")
	}

	applied, err := d.Prune(context.Background(), ipc.PruneParams{Apply: true, OlderThan: "7d"})
	if err != nil {
		t.Fatalf("apply Prune: %v", err)
	}
	if applied.DryRun || len(applied.Runs) != 2 || len(applied.OrphanDirs) != 1 {
		t.Fatalf("unexpected applied prune result: %+v", applied)
	}
	if _, err := st.GetRun(oldClean.ID); err == nil {
		t.Fatal("expected oldClean deleted")
	}
	if _, err := st.GetRun(oldRemote.ID); err == nil {
		t.Fatal("expected oldRemote deleted")
	}
	if _, err := os.Stat(oldClean.RunDir); !os.IsNotExist(err) {
		t.Fatalf("expected oldClean run dir deleted, err=%v", err)
	}
	if _, err := os.Stat(orphanDir); !os.IsNotExist(err) {
		t.Fatalf("expected orphanDir deleted, err=%v", err)
	}
	for _, preserved := range []string{oldDirty.ID, oldPending.ID, oldParked.ID, recentFin.ID, activeRun.ID} {
		if _, err := st.GetRun(preserved); err != nil {
			t.Fatalf("expected %s preserved, got err=%v", preserved, err)
		}
	}
	if len(returnedPaths) != 1 || returnedPaths[0] != "/tmp/wt-clean" {
		t.Fatalf("expected only /tmp/wt-clean returned, got %v", returnedPaths)
	}
	if len(remoteRmCalls) != 1 || !strings.Contains(remoteRmCalls[0], oldRemote.ID) {
		t.Fatalf("expected remote run dir cleanup for %s, got %v", oldRemote.ID, remoteRmCalls)
	}
	if len(applied.Pools) != 2 || !applied.Pools[0].Reachable || applied.Pools[0].Removed != 1 || applied.Pools[1].Reachable {
		t.Fatalf("expected local pool pruned (1 removed) and pro16 unreachable, got %+v", applied.Pools)
	}
	logInfo, err := os.Stat(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if applied.DaemonLog.AfterBytes > debuglog.DefaultPruneKeepBytes || applied.DaemonLog.ReclaimedBytes <= 0 || logInfo.Size() >= int64(len(bigLog)) {
		t.Fatalf("expected daemon.log trimmed from %d to <= %d bytes (plus audit log), got after=%d size=%d", len(bigLog), debuglog.DefaultPruneKeepBytes, applied.DaemonLog.AfterBytes, logInfo.Size())
	}

	allForce, err := d.Prune(context.Background(), ipc.PruneParams{
		Apply:         true,
		All:           true,
		IncludeParked: true,
		Force:         true,
		SkipPools:     true,
		SkipLogs:      true,
	})
	if err != nil {
		t.Fatalf("all+force+parked Prune: %v", err)
	}
	if len(allForce.Runs) != 3 {
		t.Fatalf("expected oldDirty, oldParked, recentFin pruned under --all --include-parked --force, got %+v", allForce.Runs)
	}
	if _, err := st.GetRun(activeRun.ID); err != nil {
		t.Fatal("active run must NEVER be pruned even with --all --force")
	}
	if _, err := st.GetRun(oldPending.ID); err != nil {
		t.Fatal("pending cleanup run must NEVER be pruned even with --all --force")
	}
}

func TestSaveProgressSnapshotsBranchForPruneCloseAndCleanup(t *testing.T) {
	var (
		mu            sync.Mutex
		snapCalls     int
		returnedForce []string
	)
	_, st, _, d := setupTestEnv(t, func(_ string, name string, args []string) ([]byte, []byte, error) {
		mu.Lock()
		defer mu.Unlock()
		if name == "sh" && len(args) >= 2 && args[0] == "-c" {
			if strings.Contains(args[1], "git commit-tree") {
				snapCalls++
				return []byte("branch=dispatch/saved/off-24-snap\ncommit=abc1234\ndirty=1\n"), nil, nil
			}
			if strings.Contains(args[1], "git rev-parse HEAD") {
				return []byte("head=deadbeef\ndirty=1\nunpushed=0\ndelivered=0\n"), nil, nil
			}
		}
		if name == "treehouse" && len(args) > 0 && args[0] == "return" {
			returnedForce = append(returnedForce, strings.Join(args, " "))
			return nil, nil, nil
		}
		return nil, nil, nil
	})

	now := time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)
	d.recovery.nowFn = func() time.Time { return now }
	oldTime := now.Add(-10 * 24 * time.Hour)

	rPrune, err := st.CreateRun(model.Run{
		ID:           "run-save-prune",
		Project:      "dispatch",
		Source:       "linear",
		IssueID:      "OFF-24",
		Task:         model.TaskImplement,
		Harness:      "claude",
		AssignedHost: "local",
		Status:       model.RunFinished,
		Branch:       "dispatch/off-24-snap",
		WorktreePath: "/tmp/wt-save-prune",
		CreatedAt:    oldTime,
	})
	if err != nil {
		t.Fatal(err)
	}
	rPrune.FinishedAt = &oldTime
	_, _ = st.UpdateRun(rPrune)

	dry, err := d.Prune(context.Background(), ipc.PruneParams{Apply: false, OlderThan: "7d", SaveProgress: true, SkipPools: true, SkipLogs: true})
	if err != nil {
		t.Fatalf("dry-run prune --save-progress: %v", err)
	}
	if len(dry.Runs) != 1 || dry.Runs[0].SavedBranch != "dispatch/saved/off-24-snap" || snapCalls != 0 {
		t.Fatalf("expected dry-run preview of saved branch without running snapshot, got %+v snapCalls=%d", dry.Runs, snapCalls)
	}

	applied, err := d.Prune(context.Background(), ipc.PruneParams{Apply: true, OlderThan: "7d", SaveProgress: true, SkipPools: true, SkipLogs: true})
	if err != nil {
		t.Fatalf("apply prune --save-progress: %v", err)
	}
	if len(applied.Runs) != 1 || applied.Runs[0].SavedBranch != "dispatch/saved/off-24-snap" || snapCalls != 1 {
		t.Fatalf("expected snapshot created and returned during prune, got %+v snapCalls=%d", applied.Runs, snapCalls)
	}

	rClose := newLifecycleRun(t, st, "run-save-close", model.RunParked)
	rClose.RexBlockID = ""
	rClose.Branch = "dispatch/off-24-close"
	rClose.WorktreePath = "/tmp/wt-save-close"
	_, _ = st.UpdateRun(rClose)

	closeRes, err := d.CloseRunWithOptions(context.Background(), ipc.CloseRunParams{ID: rClose.ID, SaveProgress: true})
	if err != nil {
		t.Fatalf("CloseRunWithOptions --save-progress: %v", err)
	}
	if closeRes.SavedBranch != "dispatch/saved/off-24-snap" || closeRes.Run.SavedBranch != "dispatch/saved/off-24-snap" || closeRes.Run.WorktreePath != "" {
		t.Fatalf("expected SavedBranch recorded and worktree returned on close, got %+v", closeRes)
	}

	rClean := newLifecycleRun(t, st, "run-save-cleanup", model.RunParked)
	rClean.RexBlockID = ""
	rClean.Branch = "dispatch/off-24-clean"
	rClean.WorktreePath = "/tmp/wt-save-clean"
	_, _ = st.UpdateRun(rClean)

	cleaned, err := d.CleanupRunWithOptions(context.Background(), ipc.CleanupRunParams{ID: rClean.ID, SaveProgress: true})
	if err != nil {
		t.Fatalf("CleanupRunWithOptions --save-progress: %v", err)
	}
	if cleaned.SavedBranch != "dispatch/saved/off-24-snap" || cleaned.WorktreePath != "" || !strings.Contains(cleaned.StatusMsg, "dispatch/saved/off-24-snap") {
		t.Fatalf("expected SavedBranch recorded on cleanup, got %+v", cleaned)
	}
	if len(returnedForce) != 3 {
		t.Fatalf("expected 3 force returns after verified snapshots, got %v", returnedForce)
	}
}

func TestPruneSaveProgressTakesPrecedenceOverForce(t *testing.T) {
	var (
		mu          sync.Mutex
		snapCalls   int
		returnCalls []string
	)
	_, st, _, d := setupTestEnv(t, func(_ string, name string, args []string) ([]byte, []byte, error) {
		mu.Lock()
		defer mu.Unlock()
		if name == "sh" && len(args) >= 2 && args[0] == "-c" {
			if strings.Contains(args[1], "git commit-tree") {
				snapCalls++
				return []byte("branch=dispatch/saved/off-24-both\ncommit=def5678\ndirty=1\n"), nil, nil
			}
			if strings.Contains(args[1], "git rev-parse HEAD") {
				return []byte("head=deadbeef\ndirty=1\nunpushed=0\ndelivered=0\n"), nil, nil
			}
		}
		if name == "treehouse" && len(args) > 0 && args[0] == "return" {
			returnCalls = append(returnCalls, strings.Join(args, " "))
			return nil, nil, nil
		}
		return nil, nil, nil
	})

	now := time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)
	d.recovery.nowFn = func() time.Time { return now }
	oldTime := now.Add(-10 * 24 * time.Hour)

	r, err := st.CreateRun(model.Run{
		ID:           "run-force-and-save",
		Project:      "dispatch",
		Source:       "linear",
		IssueID:      "OFF-24",
		Task:         model.TaskImplement,
		Harness:      "claude",
		AssignedHost: "local",
		Status:       model.RunFinished,
		Branch:       "dispatch/off-24-both",
		WorktreePath: "/tmp/wt-force-and-save",
		CreatedAt:    oldTime,
	})
	if err != nil {
		t.Fatal(err)
	}
	r.FinishedAt = &oldTime
	if _, err := st.UpdateRun(r); err != nil {
		t.Fatal(err)
	}

	dry, err := d.Prune(context.Background(), ipc.PruneParams{
		Apply:        false,
		OlderThan:    "7d",
		Force:        true,
		SaveProgress: true,
		SkipPools:    true,
		SkipLogs:     true,
	})
	if err != nil {
		t.Fatalf("dry-run Prune(Force+SaveProgress): %v", err)
	}
	if len(dry.Runs) != 1 || dry.Runs[0].SavedBranch != "dispatch/saved/off-24-both" || snapCalls != 0 {
		t.Fatalf("expected dry-run to preview SavedBranch even when Force is set, got %+v snapCalls=%d", dry.Runs, snapCalls)
	}

	applied, err := d.Prune(context.Background(), ipc.PruneParams{
		Apply:        true,
		OlderThan:    "7d",
		Force:        true,
		SaveProgress: true,
		SkipPools:    true,
		SkipLogs:     true,
	})
	if err != nil {
		t.Fatalf("apply Prune(Force+SaveProgress): %v", err)
	}
	if len(applied.Runs) != 1 || applied.Runs[0].SavedBranch != "dispatch/saved/off-24-both" || snapCalls != 1 {
		t.Fatalf("expected snapshot created when Force and SaveProgress are both true, got %+v snapCalls=%d", applied.Runs, snapCalls)
	}
	if len(returnCalls) != 1 || !strings.Contains(returnCalls[0], "--force") {
		t.Fatalf("expected force return after snapshot, got %v", returnCalls)
	}
}

func TestCloseSaveProgressQueuedRunAndSnapshotFailureRecovery(t *testing.T) {
	var (
		mu       sync.Mutex
		failSnap bool
	)
	_, st, _, d := setupTestEnv(t, func(_ string, name string, args []string) ([]byte, []byte, error) {
		mu.Lock()
		shouldFail := failSnap
		mu.Unlock()
		if name == "sh" && len(args) >= 2 && args[0] == "-c" && strings.Contains(args[1], "git commit-tree") {
			if shouldFail {
				return nil, []byte("fatal: unable to write tree"), errors.New("exit status 128")
			}
			return []byte("branch=dispatch/saved/off-24-queued\ncommit=abc1234\ndirty=1\n"), nil, nil
		}
		return nil, nil, nil
	})

	queued := newLifecycleRun(t, st, "run-queued-save", model.RunQueued)
	queued.RexBlockID = ""
	queued.RexWindowID = ""
	queued.Branch = "dispatch/off-24-queued"
	queued.WorktreePath = "/tmp/wt-queued-save"
	if _, err := st.UpdateRun(queued); err != nil {
		t.Fatal(err)
	}

	res, err := d.CloseRunWithOptions(context.Background(), ipc.CloseRunParams{ID: queued.ID, SaveProgress: true})
	if err != nil {
		t.Fatalf("CloseRunWithOptions queued + SaveProgress: %v", err)
	}
	if res.Run.Status != model.RunCancelled {
		t.Fatalf("expected Status=cancelled, got %s", res.Run.Status)
	}
	if res.SavedBranch != "dispatch/saved/off-24-queued" || res.Run.SavedBranch != "dispatch/saved/off-24-queued" {
		t.Fatalf("expected SavedBranch recorded on result and run, got res=%q run=%q", res.SavedBranch, res.Run.SavedBranch)
	}
	if !strings.Contains(res.Run.StatusMsg, "closed by user") || !strings.Contains(res.Run.StatusMsg, "dispatch/saved/off-24-queued") {
		t.Fatalf("expected StatusMsg to keep 'closed by user' and saved branch, got %q", res.Run.StatusMsg)
	}
	events, err := st.ReadEvents(res.Run.RunDir)
	if err != nil {
		t.Fatalf("ReadEvents: %v", err)
	}
	hasClosedEvent := false
	for _, ev := range events {
		if ev.Type == "closed" {
			hasClosedEvent = true
			break
		}
	}
	if !hasClosedEvent {
		t.Fatalf("expected 'closed' event for queued run (not misclassified as already terminal), got %+v", events)
	}

	mu.Lock()
	failSnap = true
	mu.Unlock()

	working := newLifecycleRun(t, st, "run-working-snap-fail", model.RunWorking)
	working.RexBlockID = "blk-live-1"
	working.RexWindowID = "win-live-1"
	working.ReviewBlockID = "rev-live-1"
	working.WorktreePath = "/tmp/wt-working-snap-fail"
	if _, err := st.UpdateRun(working); err != nil {
		t.Fatal(err)
	}

	if _, err := d.CloseRunWithOptions(context.Background(), ipc.CloseRunParams{ID: working.ID, SaveProgress: true}); err == nil {
		t.Fatal("expected CloseRunWithOptions to fail when snapshot fails")
	}
	afterFail, err := st.GetRun(working.ID)
	if err != nil {
		t.Fatalf("GetRun after snapshot failure: %v", err)
	}
	if afterFail.RexBlockID != "" || afterFail.RexWindowID != "" || afterFail.ReviewBlockID != "" {
		t.Fatalf("expected closed pane IDs cleared after snapshot failure, got block=%q window=%q review=%q", afterFail.RexBlockID, afterFail.RexWindowID, afterFail.ReviewBlockID)
	}
	if afterFail.Status != model.RunParked || afterFail.WorktreePath != "/tmp/wt-working-snap-fail" {
		t.Fatalf("expected live run parked with preserved worktree after pane close + snapshot failure, got status=%s wt=%q", afterFail.Status, afterFail.WorktreePath)
	}
}

func TestPruneWithProjectFilterSkipsGlobalPools(t *testing.T) {
	var (
		mu        sync.Mutex
		poolCalls []string
	)
	_, st, _, d := setupTestEnv(t, func(_ string, name string, args []string) ([]byte, []byte, error) {
		mu.Lock()
		defer mu.Unlock()
		if name == "treehouse" && len(args) > 0 && args[0] == "prune" {
			poolCalls = append(poolCalls, joinedCall(name, args))
			return []byte("🌳 Pruned 1 stale worktree across 4 pools and reclaimed 512 MiB.\n"), nil, nil
		}
		return nil, nil, nil
	})

	now := time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)
	d.recovery.nowFn = func() time.Time { return now }
	oldTime := now.Add(-10 * 24 * time.Hour)

	for _, pair := range [][2]string{{"run-proj-dispatch", "dispatch"}, {"run-proj-other", "other"}} {
		r, err := st.CreateRun(model.Run{
			ID:           pair[0],
			Project:      pair[1],
			Source:       "github",
			IssueID:      "7",
			Task:         model.TaskImplement,
			Harness:      "claude",
			AssignedHost: "local",
			Status:       model.RunFinished,
			CreatedAt:    oldTime,
		})
		if err != nil {
			t.Fatal(err)
		}
		r.FinishedAt = &oldTime
		if _, err := st.UpdateRun(r); err != nil {
			t.Fatal(err)
		}
	}

	res, err := d.Prune(context.Background(), ipc.PruneParams{
		Apply:     true,
		OlderThan: "7d",
		Project:   "dispatch",
	})
	if err != nil {
		t.Fatalf("Prune(Project=dispatch): %v", err)
	}
	if len(poolCalls) != 0 || len(res.Pools) != 0 {
		t.Fatalf("expected global treehouse prune --all skipped when Project filter is set, got calls=%v pools=%+v", poolCalls, res.Pools)
	}
	if len(res.Runs) != 1 || res.Runs[0].ID != "run-proj-dispatch" {
		t.Fatalf("expected only dispatch run pruned, got %+v", res.Runs)
	}
	if _, err := st.GetRun("run-proj-other"); err != nil {
		t.Fatalf("expected unrelated project run preserved, got err=%v", err)
	}
}

func TestCleanupSaveProgressPreservesDeliveredStatusOnParkedRun(t *testing.T) {
	world := &lifecycleWorld{prs: mergedPR, issueState: "CLOSED", worktree: dirtyWorktree}
	_, st, _, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		if name == "sh" && len(args) >= 2 && args[0] == "-c" && strings.Contains(args[1], "git commit-tree") {
			return []byte("branch=dispatch/saved/off-24-delivered\ncommit=abc1234\ndirty=1\n"), nil, nil
		}
		return world.run(dir, name, args)
	})

	run := newLifecycleRun(t, st, "run-parked-delivered-save", model.RunParked)
	run.RexBlockID = ""
	run.RexWindowID = ""
	run.Branch = "dispatch/off-24-delivered"
	run.WorktreePath = "/tmp/wt-parked-delivered"
	if _, err := st.UpdateRun(run); err != nil {
		t.Fatal(err)
	}

	cleaned, err := d.CleanupRunWithOptions(context.Background(), ipc.CleanupRunParams{ID: run.ID, SaveProgress: true})
	if err != nil {
		t.Fatalf("CleanupRunWithOptions: %v", err)
	}
	if cleaned.Status != model.RunFinished {
		t.Fatalf("expected parked run with merged PR to finish, got status=%s msg=%q", cleaned.Status, cleaned.StatusMsg)
	}
	if !strings.Contains(cleaned.StatusMsg, "delivered:") || !strings.Contains(cleaned.StatusMsg, "PR #232") || !strings.Contains(cleaned.StatusMsg, "dispatch/saved/off-24-delivered") {
		t.Fatalf("expected delivered summary preserved alongside saved branch, got %q", cleaned.StatusMsg)
	}
}

func TestPruneRecordsWarningAndZeroBytesWhenRemoveRunDirFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root bypasses directory write permission restrictions")
	}
	_, st, _, d := setupTestEnv(t, func(_ string, _ string, _ []string) ([]byte, []byte, error) {
		return nil, nil, nil
	})

	now := time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)
	d.recovery.nowFn = func() time.Time { return now }
	oldTime := now.Add(-10 * 24 * time.Hour)

	r, err := st.CreateRun(model.Run{
		ID:           "run-unremovable-dir",
		Project:      "dispatch",
		Source:       "github",
		IssueID:      "88",
		Task:         model.TaskImplement,
		Harness:      "claude",
		AssignedHost: "local",
		Status:       model.RunFinished,
		CreatedAt:    oldTime,
	})
	if err != nil {
		t.Fatal(err)
	}
	r.FinishedAt = &oldTime
	if err := os.WriteFile(filepath.Join(r.RunDir, "prompt.md"), []byte(strings.Repeat("x", 2048)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateRun(r); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(r.RunDir, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	parentDir := filepath.Dir(r.RunDir)
	if err := os.Chmod(r.RunDir, 0o555); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parentDir, 0o555); err != nil {
		_ = os.Chmod(r.RunDir, 0o755)
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(parentDir, 0o755)
		_ = os.Chmod(r.RunDir, 0o755)
	})

	res, err := d.Prune(context.Background(), ipc.PruneParams{
		Apply:     true,
		OlderThan: "7d",
		SkipPools: true,
		SkipLogs:  true,
	})
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if len(res.Runs) != 1 {
		t.Fatalf("expected 1 pruned run record, got %+v", res.Runs)
	}
	if res.Runs[0].LocalBytes != 0 || res.ReclaimedBytes != 0 {
		t.Fatalf("expected LocalBytes=0 and ReclaimedBytes=0 when RemoveRunDir fails, got item=%+v total=%d", res.Runs[0], res.ReclaimedBytes)
	}
	if len(res.OrphanDirs) != 0 {
		t.Fatalf("expected failed run dir not reprocessed as orphan, got %+v", res.OrphanDirs)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], r.RunDir) {
		t.Fatalf("expected exactly 1 warning mentioning %s (no duplicate orphan retry), got warnings=%v", r.RunDir, res.Warnings)
	}
}

func TestPruneInspectsBeforeClosingPanesAndClosesParkedOrphans(t *testing.T) {
	var (
		mu             sync.Mutex
		actions        []string
		failReturnFor  = map[string]bool{"/tmp/wt-partial-prune": true, "/tmp/wt-partial-cleanup": true}
		dirtyWorktrees = map[string]bool{
			"/tmp/wt-dirty-review":    true,
			"/tmp/wt-partial-prune":   true,
			"/tmp/wt-partial-cleanup": true,
		}
	)
	_, st, _, d := setupTestEnv(t, func(_ string, name string, args []string) ([]byte, []byte, error) {
		mu.Lock()
		defer mu.Unlock()
		if name == "sh" && len(args) >= 2 && args[0] == "-c" {
			if strings.Contains(args[1], "git commit-tree") {
				actions = append(actions, "snapshot")
				return []byte("branch=dispatch/saved/off-24-partial\ncommit=abc1234\ndirty=1\n"), nil, nil
			}
			if strings.Contains(args[1], "git rev-parse HEAD") {
				for wt := range dirtyWorktrees {
					if strings.Contains(args[1], wt) {
						return []byte("head=deadbeef\ndirty=1\nunpushed=0\ndelivered=0\n"), nil, nil
					}
				}
				return []byte("head=deadbeef\ndirty=0\nunpushed=0\ndelivered=0\n"), nil, nil
			}
		}
		if name == "rex" {
			if len(args) >= 2 && args[0] == "window" && args[1] == "ls" {
				return []byte(`{"windows":[{"window_id":"win-orphan","name":"42-claude-ab12","layers":[{"blocks":[{"block_id":"blk-orphan","label":"agent"}]}]}]}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "block" && args[1] == "call" {
				return []byte(`{"running":true}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "block" && args[1] == "info" {
				return []byte(`{"block_id":"blk-orphan"}`), nil, nil
			}
			if len(args) >= 3 && args[0] == "block" && args[1] == "close" {
				actions = append(actions, "close:"+args[2])
				return nil, nil, nil
			}
		}
		if name == "treehouse" && len(args) > 0 && args[0] == "return" {
			wt := args[len(args)-1]
			actions = append(actions, "return:"+wt)
			if failReturnFor[wt] {
				return nil, []byte("treehouse return failed"), errors.New("exit status 1")
			}
			return nil, nil, nil
		}
		return nil, nil, nil
	})

	now := time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)
	d.recovery.nowFn = func() time.Time { return now }
	oldTime := now.Add(-10 * 24 * time.Hour)

	dirtyReview, err := st.CreateRun(model.Run{
		ID:            "run-dirty-review",
		Project:       "dispatch",
		Source:        "github",
		IssueID:       "11",
		Task:          model.TaskImplement,
		Harness:       "claude",
		AssignedHost:  "local",
		Status:        model.RunFinished,
		ReviewBlockID: "rev-keep",
		WorktreePath:  "/tmp/wt-dirty-review",
		CreatedAt:     oldTime,
	})
	if err != nil {
		t.Fatal(err)
	}
	dirtyReview.FinishedAt = &oldTime
	if _, err := st.UpdateRun(dirtyReview); err != nil {
		t.Fatal(err)
	}

	orphanParked, err := st.CreateRun(model.Run{
		ID:           "run-parked-ab12",
		Project:      "dispatch",
		Source:       "github",
		IssueID:      "42",
		Task:         model.TaskImplement,
		Harness:      "claude",
		AssignedHost: "local",
		Status:       model.RunParked,
		RexSessionID: "sess-orphan",
		WorktreePath: "/tmp/wt-clean-orphan",
		CreatedAt:    oldTime,
	})
	if err != nil {
		t.Fatal(err)
	}
	orphanParked.UpdatedAt = oldTime
	if _, err := st.UpdateRun(orphanParked); err != nil {
		t.Fatal(err)
	}

	res, err := d.Prune(context.Background(), ipc.PruneParams{
		Apply:         true,
		All:           true,
		IncludeParked: true,
		SkipPools:     true,
		SkipLogs:      true,
	})
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].ID != dirtyReview.ID {
		t.Fatalf("expected dirtyReview skipped, got %+v", res.Skipped)
	}
	keptDirty, err := st.GetRun(dirtyReview.ID)
	if err != nil || keptDirty.ReviewBlockID != "rev-keep" {
		t.Fatalf("expected dirtyReview ReviewBlockID preserved, got run=%+v err=%v", keptDirty, err)
	}
	if len(res.Runs) != 1 || res.Runs[0].ID != orphanParked.ID {
		t.Fatalf("expected orphanParked pruned, got %+v", res.Runs)
	}

	mu.Lock()
	gotActions := append([]string(nil), actions...)
	actions = nil
	mu.Unlock()
	closeIdx, returnIdx := -1, -1
	for i, act := range gotActions {
		if act == "close:rev-keep" {
			t.Fatalf("expected review pane rev-keep NOT closed when dirty worktree is skipped, actions=%v", gotActions)
		}
		if act == "close:blk-orphan" {
			closeIdx = i
		}
		if act == "return:/tmp/wt-clean-orphan" {
			returnIdx = i
		}
	}
	if closeIdx == -1 || returnIdx == -1 || closeIdx >= returnIdx {
		t.Fatalf("expected orphan block closed before returning worktree, got actions=%v", gotActions)
	}

	partialPrune, err := st.CreateRun(model.Run{
		ID:            "run-partial-prune",
		Project:       "dispatch",
		Source:        "linear",
		IssueID:       "OFF-24",
		Task:          model.TaskImplement,
		Harness:       "claude",
		AssignedHost:  "local",
		Status:        model.RunParked,
		Branch:        "dispatch/off-24-partial",
		ReviewBlockID: "rev-partial-prune",
		WorktreePath:  "/tmp/wt-partial-prune",
		CreatedAt:     oldTime,
	})
	if err != nil {
		t.Fatal(err)
	}
	partialPrune.FinishedAt = &oldTime
	if _, err := st.UpdateRun(partialPrune); err != nil {
		t.Fatal(err)
	}

	partialRes, err := d.Prune(context.Background(), ipc.PruneParams{
		Apply:         true,
		All:           true,
		IncludeParked: true,
		SaveProgress:  true,
		SkipPools:     true,
		SkipLogs:      true,
	})
	if err != nil {
		t.Fatalf("Prune partial: %v", err)
	}
	if len(partialRes.Skipped) == 0 {
		t.Fatalf("expected partialPrune skipped on failed worktree return, got %+v", partialRes)
	}
	afterPrune, err := st.GetRun(partialPrune.ID)
	if err != nil {
		t.Fatalf("GetRun partialPrune: %v", err)
	}
	if afterPrune.ReviewBlockID != "" || afterPrune.SavedBranch != "dispatch/saved/off-24-partial" || !strings.Contains(afterPrune.StatusMsg, "dispatch/saved/off-24-partial") {
		t.Fatalf("expected cleared pane ID and saved branch persisted on failed prune, got %+v", afterPrune)
	}

	partialCleanup := newLifecycleRun(t, st, "run-partial-cleanup", model.RunParked)
	partialCleanup.RexBlockID = ""
	partialCleanup.RexWindowID = ""
	partialCleanup.ReviewBlockID = "rev-partial-cleanup"
	partialCleanup.Branch = "dispatch/off-24-partial"
	partialCleanup.WorktreePath = "/tmp/wt-partial-cleanup"
	if _, err := st.UpdateRun(partialCleanup); err != nil {
		t.Fatal(err)
	}

	if _, err := d.CleanupRunWithOptions(context.Background(), ipc.CleanupRunParams{ID: partialCleanup.ID, SaveProgress: true}); err == nil {
		t.Fatal("expected CleanupRunWithOptions to fail when treehouse return fails")
	}
	afterCleanup, err := st.GetRun(partialCleanup.ID)
	if err != nil {
		t.Fatalf("GetRun partialCleanup: %v", err)
	}
	if afterCleanup.ReviewBlockID != "" || afterCleanup.SavedBranch != "dispatch/saved/off-24-partial" || !strings.Contains(afterCleanup.StatusMsg, "dispatch/saved/off-24-partial") {
		t.Fatalf("expected cleared pane ID and saved branch persisted on failed cleanup, got %+v", afterCleanup)
	}
}

func TestPruneIgnoresYoungPendingRunsOutsideAgeWindow(t *testing.T) {
	_, st, _, d := setupTestEnv(t, func(_ string, _ string, _ []string) ([]byte, []byte, error) {
		return nil, nil, nil
	})

	now := time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)
	d.recovery.nowFn = func() time.Time { return now }
	youngTime := now.Add(-1 * time.Minute)
	oldTime := now.Add(-10 * 24 * time.Hour)

	for _, tc := range []struct {
		id  string
		ref time.Time
	}{
		{id: "run-young-pending", ref: youngTime},
		{id: "run-old-pending", ref: oldTime},
	} {
		r, err := st.CreateRun(model.Run{
			ID:             tc.id,
			Project:        "dispatch",
			Source:         "github",
			IssueID:        "77",
			Task:           model.TaskImplement,
			Harness:        "claude",
			AssignedHost:   "pro16",
			Status:         model.RunCancelled,
			PendingCleanup: true,
			CreatedAt:      tc.ref,
		})
		if err != nil {
			t.Fatal(err)
		}
		r.FinishedAt = &tc.ref
		if _, err := st.UpdateRun(r); err != nil {
			t.Fatal(err)
		}
	}

	aged, err := d.Prune(context.Background(), ipc.PruneParams{
		Apply:     false,
		OlderThan: "7d",
		SkipPools: true,
		SkipLogs:  true,
	})
	if err != nil {
		t.Fatalf("Prune(7d): %v", err)
	}
	if len(aged.Skipped) != 1 || aged.Skipped[0].ID != "run-old-pending" {
		t.Fatalf("expected only old pending run in Skipped for 7d window, got %+v", aged.Skipped)
	}

	all, err := d.Prune(context.Background(), ipc.PruneParams{
		Apply:     false,
		All:       true,
		SkipPools: true,
		SkipLogs:  true,
	})
	if err != nil {
		t.Fatalf("Prune(All): %v", err)
	}
	if len(all.Skipped) != 2 {
		t.Fatalf("expected both pending runs in Skipped for --all, got %+v", all.Skipped)
	}
}
