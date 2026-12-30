package daemon

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func TestDaemonDispatchIdempotencyAndDeduplication(t *testing.T) {
	var stateMu sync.Mutex
	wtGetCount := 0
	windowNewCount := 0

	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		switch name {
		case "resource-monitor-axi":
			return []byte(`{"local":{"host":"workstation.local","alias":"local","verdict":"free","cpuPct":10,"memPct":20}}`), nil, nil
		case "treehouse":
			if len(args) > 0 && args[0] == "get" {
				stateMu.Lock()
				wtGetCount++
				idx := wtGetCount
				stateMu.Unlock()
				return []byte(fmt.Sprintf(`{"path":"/tmp/wt-idem-%d","branch":"dispatch/idem-%d"}`, idx, idx)), nil, nil
			}
			return nil, nil, nil
		case "rex":
			if len(args) > 0 && args[0] == "hosts" {
				return []byte(`{"hosts":[]}`), nil, nil
			}
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[{"session_id":"sess-idem","label":"dispatch-dispatch"}]}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				stateMu.Lock()
				windowNewCount++
				idx := windowNewCount
				stateMu.Unlock()
				return []byte(fmt.Sprintf(`{"window_id":"win-idem-%d","block_id":"blk-idem-%d"}`, idx, idx)), nil, nil
			}
			if len(args) > 0 && args[0] == "send-key" {
				return nil, nil, nil
			}
		}
		return nil, nil, nil
	})

	ctx := context.Background()
	first, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project: "dispatch",
		Source:  "github",
		IssueID: "301",
		Task:    model.TaskImplement,
		Harness: "claude",
	})
	if err != nil {
		t.Fatalf("first dispatch: %v", err)
	}

	dupQueued, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project: "dispatch",
		Source:  "github",
		IssueID: "301",
		Task:    model.TaskImplement,
		Harness: "claude",
	})
	if err != nil {
		t.Fatalf("duplicate queued dispatch: %v", err)
	}
	if dupQueued.ID != first.ID {
		t.Fatalf("expected duplicate queued dispatch to return %s, got %s", first.ID, dupQueued.ID)
	}

	if err := d.TickScheduler(ctx); err != nil {
		t.Fatalf("tick scheduler: %v", err)
	}

	dupWorking, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project: "dispatch",
		Source:  "github",
		IssueID: "301",
		Task:    model.TaskImplement,
		Harness: "claude",
	})
	if err != nil {
		t.Fatalf("duplicate working dispatch: %v", err)
	}
	if dupWorking.ID != first.ID || dupWorking.Status != model.RunWorking {
		t.Fatalf("expected duplicate working dispatch to return active run %s, got %+v", first.ID, dupWorking)
	}

	stateMu.Lock()
	gotWT, gotWin := wtGetCount, windowNewCount
	stateMu.Unlock()
	if gotWT != 1 || gotWin != 1 {
		t.Fatalf("expected 1 worktree and 1 rex window after duplicate dispatches, got wt=%d win=%d", gotWT, gotWin)
	}

	entries, err := debuglog.ReadFile(debuglog.RunLogPath(first.RunDir), 0)
	if err != nil {
		t.Fatalf("read debug log: %v", err)
	}
	sawDedup := false
	for _, e := range entries {
		if e.Action == "run.deduplicated" {
			sawDedup = true
		}
	}
	if !sawDedup {
		t.Fatalf("expected run.deduplicated entry in debug.jsonl, got %+v", entries)
	}

	diffTask, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project: "dispatch",
		Source:  "github",
		IssueID: "301",
		Task:    model.TaskDesign,
		Harness: "claude",
	})
	if err != nil {
		t.Fatalf("different task dispatch: %v", err)
	}
	if diffTask.ID == first.ID {
		t.Fatalf("expected different task type to create a separate run")
	}

	forced, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project: "dispatch",
		Source:  "github",
		IssueID: "301",
		Task:    model.TaskImplement,
		Harness: "claude",
		Force:   true,
	})
	if err != nil {
		t.Fatalf("forced dispatch: %v", err)
	}
	if forced.ID == first.ID {
		t.Fatalf("expected Force=true to create a second run, got same id %s", forced.ID)
	}

	keyed, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project:        "dispatch",
		Source:         "github",
		IssueID:        "302",
		Task:           model.TaskImplement,
		Harness:        "claude",
		IdempotencyKey: "idem-key-302",
	})
	if err != nil {
		t.Fatalf("keyed dispatch: %v", err)
	}
	if keyed.IdempotencyKey != "idem-key-302" {
		t.Fatalf("expected idempotency_key persisted on run, got %q", keyed.IdempotencyKey)
	}
	if _, err := d.CancelRun(ctx, keyed.ID); err != nil {
		t.Fatalf("cancel keyed run: %v", err)
	}

	keyedRetry, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project:        "dispatch",
		Source:         "github",
		IssueID:        "302",
		Task:           model.TaskImplement,
		Harness:        "claude",
		IdempotencyKey: "idem-key-302",
	})
	if err != nil {
		t.Fatalf("keyed retry after terminal state: %v", err)
	}
	if keyedRetry.ID != keyed.ID || keyedRetry.Status != model.RunCancelled {
		t.Fatalf("expected idempotency key retry to return original terminal run %s, got %+v", keyed.ID, keyedRetry)
	}

	afterTerminal, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project: "dispatch",
		Source:  "github",
		IssueID: "302",
		Task:    model.TaskImplement,
		Harness: "claude",
	})
	if err != nil {
		t.Fatalf("dispatch after terminal without key: %v", err)
	}
	if afterTerminal.ID == keyed.ID {
		t.Fatalf("expected new run after terminal state when no idempotency key provided")
	}

	allRuns, err := st.ListRuns(store.RunFilter{})
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(allRuns) != 5 {
		t.Fatalf("expected 5 total runs, got %d", len(allRuns))
	}
}

func TestDaemonIdempotentLifecycleOperations(t *testing.T) {
	var stateMu sync.Mutex
	windowNewCalls := 0
	closeCalls := 0
	returnMode := "not_found"

	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		switch name {
		case "treehouse":
			if len(args) > 0 && args[0] == "return" {
				stateMu.Lock()
				mode := returnMode
				stateMu.Unlock()
				switch mode {
				case "not_found":
					return nil, []byte("error: worktree not found or already returned"), errors.New("exit 1")
				case "perm_denied":
					return nil, []byte("permission denied"), errors.New("exit 1")
				default:
					return nil, nil, nil
				}
			}
		case "rex":
			if len(args) >= 3 && args[0] == "block" && args[1] == "inspect" && args[2] == "blk-still-live" {
				return []byte(`{"block_id":"blk-still-live"}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				stateMu.Lock()
				windowNewCalls++
				stateMu.Unlock()
				return []byte(`{"window_id":"win-dup","block_id":"blk-dup"}`), nil, nil
			}
			if len(args) > 0 && args[0] == "send-key" {
				stateMu.Lock()
				closeCalls++
				stateMu.Unlock()
				return nil, nil, nil
			}
		}
		return nil, nil, nil
	})

	ctx := context.Background()
	now := time.Now().UTC()

	liveRun, err := st.CreateRun(model.Run{
		Sandbox:       model.RunSandbox{Provider: model.SandboxNone},
		ID:            "20261214-070000-github501-r1",
		Project:       "dispatch",
		Source:        "github",
		IssueID:       "501",
		Task:          model.TaskImplement,
		Harness:       "claude",
		Subagents:     model.SubagentsNone,
		RequestedHost: "local",
		AssignedHost:  "local",
		Priority:      model.PriorityNormal,
		Status:        model.RunFailed,
		StatusMsg:     "stale failure",
		WorktreePath:  "/tmp/wt-live-501",
		Branch:        "dispatch/501-r1",
		RexSessionID:  "sess-live",
		RexWindowID:   "win-live",
		RexBlockID:    "blk-still-live",
		CreatedAt:     now,
	})
	if err != nil {
		t.Fatalf("create live run: %v", err)
	}

	resumed, err := d.ResumeRun(ctx, liveRun.ID)
	if err != nil {
		t.Fatalf("idempotent ResumeRun failed: %v", err)
	}
	if resumed.Status != model.RunWorking || resumed.StatusMsg != "already running in rex" || resumed.RexBlockID != "blk-still-live" {
		t.Fatalf("unexpected idempotent resume result: %+v", resumed)
	}
	stateMu.Lock()
	gotWinCalls := windowNewCalls
	stateMu.Unlock()
	if gotWinCalls != 0 {
		t.Fatalf("expected 0 rex window new calls when block is already live, got %d", gotWinCalls)
	}
	resumeLogs, _ := debuglog.ReadFile(debuglog.RunLogPath(resumed.RunDir), 0)
	sawAlreadyRunning := false
	for _, e := range resumeLogs {
		if e.Action == "resume.already_running" {
			sawAlreadyRunning = true
		}
	}
	if !sawAlreadyRunning {
		t.Fatalf("expected resume.already_running log entry, got %+v", resumeLogs)
	}

	finishedRun, err := st.CreateRun(model.Run{
		Sandbox:       model.RunSandbox{Provider: model.SandboxNone},
		ID:            "20261214-070001-github502-r2",
		Project:       "dispatch",
		Source:        "github",
		IssueID:       "502",
		Task:          model.TaskImplement,
		Harness:       "claude",
		Subagents:     model.SubagentsNone,
		RequestedHost: "local",
		AssignedHost:  "local",
		Priority:      model.PriorityNormal,
		Status:        model.RunFinished,
		StatusMsg:     "done",
		FinishedAt:    &now,
		WorktreePath:  "/tmp/wt-clean-502",
		CreatedAt:     now.Add(time.Second),
	})
	if err != nil {
		t.Fatalf("create finished run: %v", err)
	}

	cancelledFin, err := d.CancelRun(ctx, finishedRun.ID)
	if err != nil {
		t.Fatalf("expected CancelRun on finished run to succeed idempotently, got %v", err)
	}
	if cancelledFin.Status != model.RunFinished {
		t.Fatalf("expected finished run status unchanged on CancelRun, got %s", cancelledFin.Status)
	}

	queuedRun, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project: "dispatch",
		Source:  "github",
		IssueID: "503",
		Harness: "claude",
	})
	if err != nil {
		t.Fatalf("dispatch queued run: %v", err)
	}
	c1, err := d.CancelRun(ctx, queuedRun.ID)
	if err != nil || c1.Status != model.RunCancelled {
		t.Fatalf("first cancel failed: %+v err=%v", c1, err)
	}
	c2, err := d.CancelRun(ctx, queuedRun.ID)
	if err != nil || c2.Status != model.RunCancelled {
		t.Fatalf("second cancel failed: %+v err=%v", c2, err)
	}
	stateMu.Lock()
	gotCloseCalls := closeCalls
	stateMu.Unlock()
	if gotCloseCalls != 0 {
		t.Fatalf("expected 0 rex close calls for terminal/queued cancels, got %d", gotCloseCalls)
	}

	cleanedAlreadyGone, err := d.CleanupRun(ctx, finishedRun.ID)
	if err != nil {
		t.Fatalf("expected CleanupRun to succeed idempotently when treehouse reports not found, got %v", err)
	}
	if cleanedAlreadyGone.WorktreePath != "" {
		t.Fatalf("expected WorktreePath cleared after idempotent cleanup, got %q", cleanedAlreadyGone.WorktreePath)
	}

	cleanedAgain, err := d.CleanupRun(ctx, finishedRun.ID)
	if err != nil || cleanedAgain.WorktreePath != "" {
		t.Fatalf("expected second CleanupRun with empty WorktreePath to be clean no-op, got %+v err=%v", cleanedAgain, err)
	}

	stateMu.Lock()
	returnMode = "perm_denied"
	stateMu.Unlock()

	permRun, err := st.CreateRun(model.Run{
		Sandbox:       model.RunSandbox{Provider: model.SandboxNone},
		ID:            "20261214-070002-github504-r4",
		Project:       "dispatch",
		Source:        "github",
		IssueID:       "504",
		Task:          model.TaskImplement,
		Harness:       "claude",
		Subagents:     model.SubagentsNone,
		RequestedHost: "local",
		AssignedHost:  "local",
		Priority:      model.PriorityNormal,
		Status:        model.RunFinished,
		WorktreePath:  "/tmp/wt-perm-504",
		CreatedAt:     now.Add(2 * time.Second),
	})
	if err != nil {
		t.Fatalf("create perm run: %v", err)
	}
	if _, err := d.CleanupRun(ctx, permRun.ID); err == nil {
		t.Fatalf("expected real treehouse return error to propagate")
	}
	gotPerm, _ := st.GetRun(permRun.ID)
	if gotPerm.WorktreePath != "/tmp/wt-perm-504" {
		t.Fatalf("expected WorktreePath preserved on real cleanup error, got %q", gotPerm.WorktreePath)
	}
}
