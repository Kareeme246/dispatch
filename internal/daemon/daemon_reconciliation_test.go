package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func TestDaemonRexRestartRecoveryAndResumeRun(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var stateMu sync.Mutex
	pollMode := "working"
	var resumedCmd string

	cfg, st, runner, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		switch name {
		case "resource-monitor-axi":
			return []byte(`{"local":{"host":"workstation.local","alias":"local","verdict":"free","cpuPct":10,"memPct":20}}`), nil, nil
		case "treehouse":
			if len(args) > 0 && args[0] == "get" {
				return []byte(`{"path":"/tmp/wt-recover","branch":"dispatch/77-rec"}`), nil, nil
			}
			return nil, nil, nil
		case "rex":
			if len(args) > 0 && args[0] == "hosts" {
				return []byte(`{"hosts":[]}`), nil, nil
			}
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[{"session_id":"sess-rec","label":"dispatch-dispatch"}]}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				joined := strings.Join(args, " ")
				if strings.Contains(joined, "--resume") {
					stateMu.Lock()
					resumedCmd = joined
					stateMu.Unlock()
					return []byte(`{"window_id":"win-resumed","block_id":"blk-resumed"}`), nil, nil
				}
				return []byte(`{"window_id":"win-orig","block_id":"blk-orig"}`), nil, nil
			}
			if len(args) >= 5 && args[0] == "block" && args[1] == "call" && args[4] == "program_status" {
				stateMu.Lock()
				mode := pollMode
				stateMu.Unlock()
				switch mode {
				case "working":
					return []byte(`{"records":[{"state":"working","app":"claude","msg":"editing","updated_at":"2026-12-11T17:10:00Z"}]}`), nil, nil
				case "unreachable":
					return nil, []byte("dial tcp: i/o timeout"), errors.New("exit 1")
				case "restarted":
					return nil, []byte("block blk-orig not found"), errors.New("exit 1")
				}
			}
			if len(args) >= 3 && args[0] == "block" && args[1] == "inspect" {
				stateMu.Lock()
				mode := pollMode
				stateMu.Unlock()
				if mode == "unreachable" {
					return nil, []byte("dial tcp: i/o timeout"), errors.New("exit 1")
				}
				return nil, []byte("Error: block blk-orig not found"), errors.New("exit 1")
			}
		}
		return nil, nil, nil
	})

	ctx := context.Background()
	run, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project: "dispatch",
		Source:  "github",
		IssueID: "77",
		Harness: "claude",
	})
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if err := d.TickScheduler(ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}

	stateMu.Lock()
	pollMode = "unreachable"
	stateMu.Unlock()
	if err := d.PollStatuses(ctx); err != nil {
		t.Fatalf("poll unreachable: %v", err)
	}
	got, _ := st.GetRun(run.ID)
	if got.Status != model.RunDisconnected || got.DisconnectedAt == nil || !strings.Contains(got.StatusMsg, "reconnecting") {
		t.Fatalf("expected run marked disconnected while unreachable, got status=%s msg=%q", got.Status, got.StatusMsg)
	}

	stateMu.Lock()
	pollMode = "restarted"
	stateMu.Unlock()
	if err := d.PollStatuses(ctx); err != nil {
		t.Fatalf("poll restarted: %v", err)
	}
	got, _ = st.GetRun(run.ID)
	if got.Status != model.RunParked || got.StatusMsg != "Rex terminal closed · worktree kept" || got.WorktreePath != "/tmp/wt-recover" || got.FinishedAt != nil {
		t.Fatalf("expected parked run with preserved worktree after rex restart, got %+v", got)
	}
	if runner.hasCall(func(c runnerCall) bool {
		return c.Name == "treehouse" && len(c.Args) > 0 && c.Args[0] == "return"
	}) {
		t.Fatalf("expected worktree NOT returned when rex server restarted")
	}

	resumed, err := d.ResumeRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("ResumeRun failed: %v", err)
	}
	if resumed.Status != model.RunWorking || resumed.StatusMsg != "resumed in preserved worktree" || resumed.RexBlockID != "blk-resumed" || resumed.RexWindowID != "win-resumed" || resumed.WorktreePath != "/tmp/wt-recover" || resumed.FinishedAt != nil {
		t.Fatalf("unexpected resumed run: %+v", resumed)
	}
	stateMu.Lock()
	gotCmd := resumedCmd
	stateMu.Unlock()
	if !strings.Contains(gotCmd, "--resume '"+run.HarnessSessionID+"'") || !strings.Contains(gotCmd, "DISPATCH_RUN_ID=") {
		t.Fatalf("expected resume command with --resume %s and DISPATCH env, got: %s", run.HarnessSessionID, gotCmd)
	}

	events, err := st.ReadEvents(resumed.RunDir)
	if err != nil {
		t.Fatalf("read events: %v", err)
	}
	sawResumed := false
	for _, ev := range events {
		if ev.Type == "resumed" && ev.Status == model.RunWorking {
			sawResumed = true
		}
	}
	if !sawResumed {
		t.Fatalf("expected resumed event in events.jsonl, got %+v", events)
	}

	_ = cfg
}

func TestDaemonCrashDurableProvisioningAndStartupReconciliation(t *testing.T) {
	var stateMu sync.Mutex
	var st *store.Store
	var checkpointRunID string
	checkpointWTSavedBeforeRex := false
	checkpointSessSavedBeforeWin := false
	wtGetCalls := 0
	windowNewCalls := 0
	liveBlocks := map[string]bool{
		"blk-live-reconcile": true,
		"blk-live-guard":     true,
	}

	cfg, openedStore, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		switch name {
		case "resource-monitor-axi":
			return []byte(`{"local":{"host":"workstation.local","alias":"local","verdict":"free","cpuPct":10,"memPct":20}}`), nil, nil
		case "treehouse":
			if len(args) > 0 && args[0] == "get" {
				stateMu.Lock()
				wtGetCalls++
				idx := wtGetCalls
				stateMu.Unlock()
				return []byte(fmt.Sprintf(`{"path":"/tmp/wt-cp-%d","branch":"dispatch/cp-%d"}`, idx, idx)), nil, nil
			}
			return nil, nil, nil
		case "rex":
			if len(args) > 0 && args[0] == "hosts" {
				return []byte(`{"hosts":[]}`), nil, nil
			}
			if len(args) > 0 && args[0] == "ls" {
				stateMu.Lock()
				rid := checkpointRunID
				storeRef := st
				stateMu.Unlock()
				if rid != "" && storeRef != nil {
					if r, err := storeRef.GetRun(rid); err == nil && r.WorktreePath == "/tmp/wt-cp-1" && r.Branch == "dispatch/cp-1" {
						stateMu.Lock()
						checkpointWTSavedBeforeRex = true
						stateMu.Unlock()
					}
				}
				return []byte(`{"sessions":[{"session_id":"sess-cp","label":"dispatch-dispatch"}]}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				stateMu.Lock()
				windowNewCalls++
				idx := windowNewCalls
				rid := checkpointRunID
				storeRef := st
				stateMu.Unlock()
				if rid != "" && storeRef != nil {
					if r, err := storeRef.GetRun(rid); err == nil && r.RexSessionID == "sess-cp" {
						stateMu.Lock()
						checkpointSessSavedBeforeWin = true
						stateMu.Unlock()
					}
				}
				return []byte(fmt.Sprintf(`{"window_id":"win-cp-%d","block_id":"blk-cp-%d"}`, idx, idx)), nil, nil
			}
			if len(args) >= 3 && args[0] == "block" && args[1] == "inspect" {
				bid := args[2]
				stateMu.Lock()
				ok := liveBlocks[bid]
				stateMu.Unlock()
				if ok {
					return []byte(fmt.Sprintf(`{"block_id":"%s"}`, bid)), nil, nil
				}
				return nil, []byte("block not found"), errors.New("exit 1")
			}
		}
		return nil, nil, nil
	})
	st = openedStore
	cfg.Scheduler.MaxConcurrentPerHost = 10

	ctx := context.Background()
	cpRun, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project: "dispatch",
		Source:  "github",
		IssueID: "400",
		Harness: "claude",
	})
	if err != nil {
		t.Fatalf("dispatch checkpoint run: %v", err)
	}
	stateMu.Lock()
	checkpointRunID = cpRun.ID
	stateMu.Unlock()

	if err := d.TickScheduler(ctx); err != nil {
		t.Fatalf("tick checkpoint run: %v", err)
	}
	stateMu.Lock()
	wtBeforeRex := checkpointWTSavedBeforeRex
	sessBeforeWin := checkpointSessSavedBeforeWin
	checkpointRunID = ""
	stateMu.Unlock()
	if !wtBeforeRex {
		t.Fatalf("expected WorktreePath and Branch persisted to store BEFORE touching rex")
	}
	if !sessBeforeWin {
		t.Fatalf("expected RexSessionID persisted to store BEFORE opening rex window")
	}

	now := time.Now().UTC()
	interruptedLeaseRun, err := st.CreateRun(model.Run{
		Sandbox:       model.RunSandbox{Provider: model.SandboxNone},
		ID:            "20261214-060000-github401-c1",
		Project:       "dispatch",
		Source:        "github",
		IssueID:       "401",
		Task:          model.TaskImplement,
		Harness:       "claude",
		Subagents:     model.SubagentsNone,
		RequestedHost: "local",
		AssignedHost:  "local",
		Priority:      model.PriorityNormal,
		Status:        model.RunProvisioning,
		StatusMsg:     "provisioning on local",
		WorktreePath:  "/tmp/wt-preserved-401",
		Branch:        "dispatch/401-c1",
		CreatedAt:     now,
	})
	if err != nil {
		t.Fatalf("create interrupted lease run: %v", err)
	}
	if _, err := st.WritePrompt(interruptedLeaseRun, "test prompt"); err != nil {
		t.Fatalf("write prompt: %v", err)
	}

	interruptedLiveRun, err := st.CreateRun(model.Run{
		Sandbox:       model.RunSandbox{Provider: model.SandboxNone},
		ID:            "20261214-060001-github402-c2",
		Project:       "dispatch",
		Source:        "github",
		IssueID:       "402",
		Task:          model.TaskImplement,
		Harness:       "claude",
		Subagents:     model.SubagentsNone,
		RequestedHost: "local",
		AssignedHost:  "local",
		Priority:      model.PriorityNormal,
		Status:        model.RunProvisioning,
		StatusMsg:     "provisioning on local",
		WorktreePath:  "/tmp/wt-preserved-402",
		Branch:        "dispatch/402-c2",
		RexSessionID:  "sess-cp",
		RexWindowID:   "win-live-reconcile",
		RexBlockID:    "blk-live-reconcile",
		CreatedAt:     now.Add(time.Second),
	})
	if err != nil {
		t.Fatalf("create interrupted live run: %v", err)
	}

	if err := d.ReconcileInterruptedRuns(ctx); err != nil {
		t.Fatalf("reconcile interrupted runs: %v", err)
	}

	gotRequeued, err := st.GetRun(interruptedLeaseRun.ID)
	if err != nil {
		t.Fatalf("get requeued run: %v", err)
	}
	if gotRequeued.Status != model.RunQueued || gotRequeued.StatusMsg != "re-queued after daemon restart" || gotRequeued.WorktreePath != "/tmp/wt-preserved-401" || gotRequeued.Branch != "dispatch/401-c1" {
		t.Fatalf("unexpected requeued run state: %+v", gotRequeued)
	}

	gotAttached, err := st.GetRun(interruptedLiveRun.ID)
	if err != nil {
		t.Fatalf("get attached run: %v", err)
	}
	if gotAttached.Status != model.RunWorking || gotAttached.RexBlockID != "blk-live-reconcile" || gotAttached.StartedAt == nil {
		t.Fatalf("expected live provisioning run promoted directly to working, got %+v", gotAttached)
	}

	requeuedLogs, _ := debuglog.ReadFile(debuglog.RunLogPath(gotRequeued.RunDir), 0)
	attachedLogs, _ := debuglog.ReadFile(debuglog.RunLogPath(gotAttached.RunDir), 0)
	sawRequeuedLog := false
	for _, e := range requeuedLogs {
		if e.Action == "reconcile.requeued" {
			sawRequeuedLog = true
		}
	}
	sawAttachedLog := false
	for _, e := range attachedLogs {
		if e.Action == "reconcile.attached" {
			sawAttachedLog = true
		}
	}
	if !sawRequeuedLog || !sawAttachedLog {
		t.Fatalf("expected reconcile debug logs (requeued=%v attached=%v)", sawRequeuedLog, sawAttachedLog)
	}

	stateMu.Lock()
	wtBeforeTick := wtGetCalls
	winBeforeTick := windowNewCalls
	stateMu.Unlock()

	if err := d.TickScheduler(ctx); err != nil {
		t.Fatalf("tick after reconcile: %v", err)
	}

	gotRecovered, err := st.GetRun(interruptedLeaseRun.ID)
	if err != nil {
		t.Fatalf("get recovered run: %v", err)
	}
	if gotRecovered.Status != model.RunWorking || gotRecovered.WorktreePath != "/tmp/wt-preserved-401" || gotRecovered.Branch != "dispatch/401-c1" {
		t.Fatalf("expected recovered run working with reused worktree, got %+v", gotRecovered)
	}
	stateMu.Lock()
	wtAfterTick := wtGetCalls
	winAfterTick := windowNewCalls
	stateMu.Unlock()
	if wtAfterTick != wtBeforeTick {
		t.Fatalf("expected treehouse get NOT called when reusing leased worktree (before=%d after=%d)", wtBeforeTick, wtAfterTick)
	}
	if winAfterTick != winBeforeTick+1 {
		t.Fatalf("expected exactly 1 rex window opened for recovered run (before=%d after=%d)", winBeforeTick, winAfterTick)
	}

	guardRun, err := st.CreateRun(model.Run{
		Sandbox:       model.RunSandbox{Provider: model.SandboxNone},
		ID:            "20261214-060002-github403-c3",
		Project:       "dispatch",
		Source:        "github",
		IssueID:       "403",
		Task:          model.TaskImplement,
		Harness:       "claude",
		Subagents:     model.SubagentsNone,
		RequestedHost: "local",
		AssignedHost:  "local",
		Priority:      model.PriorityNormal,
		Status:        model.RunQueued,
		StatusMsg:     "queued",
		WorktreePath:  "/tmp/wt-preserved-403",
		Branch:        "dispatch/403-c3",
		RexSessionID:  "sess-cp",
		RexWindowID:   "win-live-guard",
		RexBlockID:    "blk-live-guard",
		CreatedAt:     now.Add(2 * time.Second),
	})
	if err != nil {
		t.Fatalf("create live-guard run: %v", err)
	}
	if _, err := st.WritePrompt(guardRun, "test prompt"); err != nil {
		t.Fatalf("write prompt: %v", err)
	}

	stateMu.Lock()
	wtBeforeGuard := wtGetCalls
	winBeforeGuard := windowNewCalls
	stateMu.Unlock()

	if err := d.TickScheduler(ctx); err != nil {
		t.Fatalf("tick live-guard run: %v", err)
	}

	gotGuard, err := st.GetRun(guardRun.ID)
	if err != nil {
		t.Fatalf("get live-guard run: %v", err)
	}
	if gotGuard.Status != model.RunWorking || gotGuard.RexBlockID != "blk-live-guard" {
		t.Fatalf("expected live-guard run promoted to working without duplicate window, got %+v", gotGuard)
	}
	stateMu.Lock()
	wtAfterGuard := wtGetCalls
	winAfterGuard := windowNewCalls
	stateMu.Unlock()
	if wtAfterGuard != wtBeforeGuard || winAfterGuard != winBeforeGuard {
		t.Fatalf("expected no duplicate worktree or rex window for live block guard (wt %d->%d, win %d->%d)", wtBeforeGuard, wtAfterGuard, winBeforeGuard, winAfterGuard)
	}
}
