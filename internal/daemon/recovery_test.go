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

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestStaleOSC7501CrashCapturesTailClearsBlockAndResumesCleanly(t *testing.T) {
	var (
		mu         sync.Mutex
		blockAlive = true
		crashed    = true
		resumedCmd string
	)
	_, st, runner, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		mu.Lock()
		defer mu.Unlock()
		switch name {
		case "gh":
			if len(args) > 0 && args[0] == "pr" {
				return []byte("[]"), nil, nil
			}
			return []byte(`{"state":"OPEN"}`), nil, nil
		case "rex":
			if len(args) >= 5 && args[0] == "block" && args[1] == "call" && args[4] == "program_status" {
				return []byte(`{"records":[{"state":"working","app":"claude","msg":"editing","updated_at":"2026-12-23T12:00:00Z"}]}`), nil, nil
			}
			if len(args) >= 5 && args[0] == "block" && args[1] == "call" && args[4] == "process" {
				if crashed {
					return []byte(`{"last_exit":{"exit_code":-1,"error":"signal: killed"},"child":null}`), nil, nil
				}
				return []byte(`{"last_exit":null,"child":{"pid":55,"name":"claude"}}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "capture" {
				return []byte("running tests...\nfatal error: out of memory\nsignal: killed\n"), nil, nil
			}
			if len(args) >= 2 && args[0] == "block" && args[1] == "close" {
				blockAlive = false
				return nil, nil, nil
			}
			if len(args) >= 2 && args[0] == "block" && args[1] == "inspect" {
				if blockAlive {
					return []byte(`{"session_id":"sess-231","block":{"block_id":"blk-231"}}`), nil, nil
				}
				return nil, []byte("Error: block not found"), errors.New("exit 1")
			}
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[{"session_id":"sess-231","label":"dispatch-dispatch"}]}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				resumedCmd = strings.Join(args, " ")
				blockAlive = true
				crashed = false
				return []byte(`{"window_id":"win-resumed","block_id":"blk-resumed"}`), nil, nil
			}
		}
		return nil, nil, nil
	})

	run := newLifecycleRun(t, st, "run-stale-crash", model.RunWorking)
	if err := os.WriteFile(filepath.Join(run.RunDir, "task_prompt.md"), []byte("# Task"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatalf("PollStatuses: %v", err)
	}

	got, _ := st.GetRun(run.ID)
	if got.Status != model.RunParked || got.StopReason != model.StopReasonProcessCrashed {
		t.Fatalf("expected parked with process_crashed, got status=%s stop_reason=%q", got.Status, got.StopReason)
	}
	if got.ExitCode == nil || *got.ExitCode != -1 {
		t.Fatalf("expected exit_code=-1, got %v", got.ExitCode)
	}
	if got.RexBlockID != "" || !blockClosed(runner) {
		t.Fatalf("expected dead Rex block closed and cleared, blockID=%q", got.RexBlockID)
	}
	if !strings.Contains(got.LastOutputTail, "out of memory") {
		t.Fatalf("expected crash output tail saved, got %q", got.LastOutputTail)
	}
	if raw, err := os.ReadFile(filepath.Join(got.RunDir, lastOutputFileName)); err != nil || !strings.Contains(string(raw), "signal: killed") {
		t.Fatalf("expected last_output.txt persisted, err=%v raw=%q", err, string(raw))
	}

	resumed, err := d.ResumeRun(context.Background(), run.ID)
	if err != nil {
		t.Fatalf("ResumeRun: %v", err)
	}
	if resumed.Status != model.RunWorking || resumed.RexBlockID != "blk-resumed" || resumed.StopReason != "" || resumed.ExitCode != nil || resumed.LastOutputTail != "" {
		t.Fatalf("expected clean resumed run, got %+v", resumed)
	}
	mu.Lock()
	cmd := resumedCmd
	mu.Unlock()
	if !strings.Contains(cmd, "resume_prompt.md") || !strings.Contains(cmd, "DISPATCH_RESUME_EC") {
		t.Fatalf("expected recovery prompt and fallback wrapper in resume command, got: %s", cmd)
	}
	rawPrompt, err := os.ReadFile(filepath.Join(resumed.RunDir, resumePromptFileName))
	if err != nil || !strings.Contains(string(rawPrompt), "out of memory") {
		t.Fatalf("expected resume_prompt.md to include crash context, err=%v content=%q", err, string(rawPrompt))
	}
}

func TestResumeRunClosesDeadExistingBlockInsteadOfLooping(t *testing.T) {
	closedDead := false
	openedFresh := false
	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		if name == "rex" {
			if len(args) >= 2 && args[0] == "block" && args[1] == "inspect" {
				return []byte(`{"session_id":"sess-231","block":{"block_id":"blk-231"}}`), nil, nil
			}
			if len(args) >= 5 && args[0] == "block" && args[1] == "call" && args[4] == "process" {
				return []byte(`{"last_exit":{"exit_code":1,"error":"exit status 1"},"child":null}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "block" && args[1] == "close" {
				closedDead = true
				return nil, nil, nil
			}
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[{"session_id":"sess-231","label":"dispatch-dispatch"}]}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				openedFresh = true
				return []byte(`{"window_id":"win-new","block_id":"blk-new"}`), nil, nil
			}
		}
		return nil, nil, nil
	})

	run := newLifecycleRun(t, st, "run-zombie-block", model.RunParked)
	resumed, err := d.ResumeRun(context.Background(), run.ID)
	if err != nil {
		t.Fatalf("ResumeRun: %v", err)
	}
	if !closedDead || !openedFresh || resumed.RexBlockID != "blk-new" {
		t.Fatalf("expected dead block closed and fresh block opened, closed=%v opened=%v block=%q", closedDead, openedFresh, resumed.RexBlockID)
	}
}

func TestDisconnectGraceEscalationAndReconnectReconciliation(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	world := &lifecycleWorld{blockAlive: true, program: "working", offline: true}
	_, st, _, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		if name == "rex" && len(args) >= 2 && args[0] == "-S" {
			args = args[2:]
		}
		return world.run(dir, name, args)
	})
	d.recovery.nowFn = func() time.Time { return now }

	run := newLifecycleRun(t, st, "run-disc-grace", model.RunWorking)
	run.AssignedHost = "pro16"
	run.RexHost = "pro16"
	if _, err := st.UpdateRun(run); err != nil {
		t.Fatal(err)
	}

	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatalf("poll 1: %v", err)
	}
	got, _ := st.GetRun(run.ID)
	if got.Status != model.RunDisconnected || got.DisconnectEscalated || !got.HoldsHostSlot() || got.NeedsAttention() {
		t.Fatalf("expected non-escalated disconnected holding slot during grace, got %+v", got)
	}

	now = now.Add(6 * time.Minute)
	if err := d.pollStatuses(context.Background(), false); err != nil {
		t.Fatalf("poll 2: %v", err)
	}
	got, _ = st.GetRun(run.ID)
	if got.Status != model.RunDisconnected || !got.DisconnectEscalated || got.HoldsHostSlot() || !got.NeedsAttention() {
		t.Fatalf("expected escalated disconnected freeing slot after 5m grace, got %+v", got)
	}

	world.set(func(w *lifecycleWorld) { w.offline = false })
	now = now.Add(1 * time.Minute)
	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatalf("poll 3: %v", err)
	}
	got, _ = st.GetRun(run.ID)
	if got.Status != model.RunWorking || got.DisconnectedAt != nil || got.DisconnectEscalated {
		t.Fatalf("expected clean reconnect restoration, got %+v", got)
	}
	if types := strings.Join(eventTypes(t, st, got), ","); !strings.Contains(types, "disconnected") || !strings.Contains(types, "disconnected_timeout") || !strings.Contains(types, "reconnected") {
		t.Fatalf("expected disconnected, timeout, and reconnected events, got %s", types)
	}
}

func TestPerHostCoalescingAndBackoffDoesNotStallLocalHost(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	var (
		mu          sync.Mutex
		pro16Probes int
		localProbes int
	)
	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		if name != "rex" {
			return nil, nil, nil
		}
		mu.Lock()
		defer mu.Unlock()
		if len(args) >= 2 && args[0] == "-S" && args[1] == "pro16" {
			pro16Probes++
			return nil, []byte("dial tcp 100.64.0.2:443: i/o timeout"), errors.New("exit 1")
		}
		localProbes++
		if len(args) >= 5 && args[4] == "program_status" {
			return []byte(`{"records":[{"state":"idle","app":"claude","msg":"done"}]}`), nil, nil
		}
		return []byte(`{"last_exit":null,"child":{"pid":1,"name":"claude"}}`), nil, nil
	})
	d.recovery.nowFn = func() time.Time { return now }

	r1 := newLifecycleRun(t, st, "run-p1", model.RunWorking)
	r1.AssignedHost = "pro16"
	r1.RexHost = "pro16"
	r1.RexBlockID = "blk-p1"
	_, _ = st.UpdateRun(r1)

	r2 := newLifecycleRun(t, st, "run-p2", model.RunWorking)
	r2.AssignedHost = "pro16"
	r2.RexHost = "pro16"
	r2.RexBlockID = "blk-p2"
	_, _ = st.UpdateRun(r2)

	rLocal := newLifecycleRun(t, st, "run-loc", model.RunWorking)
	rLocal.RexBlockID = "blk-loc"
	_, _ = st.UpdateRun(rLocal)

	if err := d.pollStatuses(context.Background(), false); err != nil {
		t.Fatalf("poll 1: %v", err)
	}
	mu.Lock()
	p1 := pro16Probes
	l1 := localProbes
	mu.Unlock()
	if p1 != 1 {
		t.Fatalf("expected 1 coalesced probe for 2 runs on offline pro16, got %d", p1)
	}
	if l1 == 0 {
		t.Fatalf("expected local host probed cleanly")
	}
	got1, _ := st.GetRun(r1.ID)
	got2, _ := st.GetRun(r2.ID)
	gotLoc, _ := st.GetRun(rLocal.ID)
	if got1.Status != model.RunDisconnected || got2.Status != model.RunDisconnected {
		t.Fatalf("expected both pro16 runs disconnected, got %s and %s", got1.Status, got2.Status)
	}
	if gotLoc.Status != model.RunIdle {
		t.Fatalf("expected local run updated to idle, got %s", gotLoc.Status)
	}

	now = now.Add(1 * time.Second)
	if err := d.pollStatuses(context.Background(), false); err != nil {
		t.Fatalf("poll 2: %v", err)
	}
	mu.Lock()
	p2 := pro16Probes
	mu.Unlock()
	if p2 != 1 {
		t.Fatalf("expected pro16 skipped during 3s backoff window, got %d probes", p2)
	}
}

func TestWakeGraceSuppressesPrematureDisconnect(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	world := &lifecycleWorld{blockAlive: true, program: "working", offline: true}
	_, st, _, d := setupTestEnv(t, world.run)
	d.recovery.nowFn = func() time.Time { return now }

	run := newLifecycleRun(t, st, "run-wake", model.RunWorking)
	run.AssignedHost = "pro16"
	run.RexHost = "pro16"
	_, _ = st.UpdateRun(run)

	d.handleWakeJump(2 * time.Minute)
	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatalf("poll during wake grace: %v", err)
	}
	if got, _ := st.GetRun(run.ID); got.Status != model.RunWorking {
		t.Fatalf("expected wake grace to suppress immediate disconnect, got %s", got.Status)
	}

	now = now.Add(20 * time.Second)
	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatalf("poll after wake grace: %v", err)
	}
	if got, _ := st.GetRun(run.ID); got.Status != model.RunDisconnected {
		t.Fatalf("expected disconnect after wake grace expired, got %s", got.Status)
	}
}

func TestOfflineForceCloseDefersCleanupAndDrainsOnReconnect(t *testing.T) {
	var (
		mu             sync.Mutex
		offline        = true
		remoteClosed   bool
		remoteReturned bool
	)
	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		mu.Lock()
		defer mu.Unlock()
		switch name {
		case "gh":
			if len(args) > 0 && args[0] == "pr" {
				return []byte("[]"), nil, nil
			}
			return []byte(`{"state":"OPEN"}`), nil, nil
		case "rex":
			if offline {
				return nil, []byte("dial tcp 100.64.0.2:443: i/o timeout"), errors.New("exit 1")
			}
			if len(args) >= 4 && args[2] == "block" && args[3] == "close" {
				remoteClosed = true
				return nil, nil, nil
			}
		case "ssh":
			if offline {
				return nil, []byte("ssh: connect to host pro16: Operation timed out"), errors.New("exit 255")
			}
			if strings.Contains(strings.Join(args, " "), "treehouse return --force") {
				remoteReturned = true
				return nil, nil, nil
			}
		}
		return nil, nil, nil
	})

	run := newLifecycleRun(t, st, "run-offline-close", model.RunDisconnected)
	run.AssignedHost = "pro16"
	run.RexHost = "pro16"
	_, _ = st.UpdateRun(run)

	res, err := d.CloseRun(context.Background(), run.ID, false)
	if err != nil || !res.NeedsForce || res.KeepReason != offlineKeepReason {
		t.Fatalf("expected non-force close to require force when offline, got res=%+v err=%v", res, err)
	}

	res, err = d.CloseRun(context.Background(), run.ID, true)
	if err != nil || res.NeedsForce {
		t.Fatalf("expected offline force close to succeed, got res=%+v err=%v", res, err)
	}
	if res.Run.Status != model.RunCancelled || !res.Run.PendingCleanup || res.Run.WorktreePath == "" || res.Run.RexBlockID == "" {
		t.Fatalf("expected cancelled run with pending_cleanup retaining metadata, got %+v", res.Run)
	}

	mu.Lock()
	offline = false
	mu.Unlock()

	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatalf("PollStatuses drain: %v", err)
	}
	got, _ := st.GetRun(run.ID)
	mu.Lock()
	rc, rr := remoteClosed, remoteReturned
	mu.Unlock()
	if !rc || !rr || got.PendingCleanup || got.WorktreePath != "" || got.RexBlockID != "" || got.StatusMsg != offlineClosedCleanedMsg {
		t.Fatalf("expected deferred cleanup completed on reconnect, closed=%v returned=%v run=%+v", rc, rr, got)
	}
}

func TestProvisionTransientErrorRetriesAndPreservesWorktree(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	var (
		mu          sync.Mutex
		failOpen    = true
		wtAcquires  int
		windowOpens int
	)
	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		mu.Lock()
		defer mu.Unlock()
		switch name {
		case "resource-monitor-axi":
			return []byte(`{"local":{"host":"workstation.local","alias":"local","verdict":"free","cpuPct":10,"memPct":20}}`), nil, nil
		case "treehouse":
			if len(args) > 0 && args[0] == "get" {
				wtAcquires++
				return []byte(`{"path":"/tmp/wt-retry","branch":"dispatch/55-r1"}`), nil, nil
			}
			return nil, nil, nil
		case "rex":
			if len(args) > 0 && args[0] == "hosts" {
				return []byte(`{"hosts":[]}`), nil, nil
			}
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[{"session_id":"sess-r","label":"dispatch-dispatch"}]}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				windowOpens++
				if failOpen {
					return nil, []byte("dial tcp: i/o timeout"), errors.New("exit 1")
				}
				return []byte(`{"window_id":"win-ok","block_id":"blk-ok"}`), nil, nil
			}
		}
		return nil, nil, nil
	})
	d.recovery.nowFn = func() time.Time { return now }

	run, err := d.DispatchRun(context.Background(), model.DispatchRequest{
		Project: "dispatch",
		IssueID: "55",
		Harness: "claude",
	})
	if err != nil {
		t.Fatalf("DispatchRun: %v", err)
	}

	if err := d.TickScheduler(context.Background()); err != nil {
		t.Fatalf("Tick 1: %v", err)
	}
	got, _ := st.GetRun(run.ID)
	if got.Status != model.RunQueued || got.ProvisionAttempts != 1 || got.NextRetryAt == nil || got.WorktreePath != "/tmp/wt-retry" {
		t.Fatalf("expected transient error re-queued with preserved worktree, got %+v", got)
	}

	mu.Lock()
	failOpen = false
	mu.Unlock()

	if err := d.TickScheduler(context.Background()); err != nil {
		t.Fatalf("Tick during backoff: %v", err)
	}
	if got, _ := st.GetRun(run.ID); got.Status != model.RunQueued {
		t.Fatalf("expected run still waiting during retry backoff, got %s", got.Status)
	}

	now = now.Add(15 * time.Second)
	if err := d.TickScheduler(context.Background()); err != nil {
		t.Fatalf("Tick after backoff: %v", err)
	}
	got, _ = st.GetRun(run.ID)
	mu.Lock()
	wa, wo := wtAcquires, windowOpens
	mu.Unlock()
	if got.Status != model.RunWorking || got.RexBlockID != "blk-ok" || wa != 1 || wo != 2 {
		t.Fatalf("expected retry to reuse worktree and succeed, status=%s wa=%d wo=%d", got.Status, wa, wo)
	}
}

func TestReconcileProvisioningUnreachableMarksDisconnected(t *testing.T) {
	world := &lifecycleWorld{offline: true}
	_, st, _, d := setupTestEnv(t, world.run)

	run := newLifecycleRun(t, st, "run-prov-off", model.RunProvisioning)
	run.AssignedHost = "pro16"
	run.RexHost = "pro16"
	_, _ = st.UpdateRun(run)

	if err := d.ReconcileInterruptedRuns(context.Background()); err != nil {
		t.Fatalf("ReconcileInterruptedRuns: %v", err)
	}
	got, _ := st.GetRun(run.ID)
	if got.Status != model.RunDisconnected || got.RexBlockID != "blk-231" {
		t.Fatalf("expected unreachable provisioning run with block marked disconnected (not requeued), got %+v", got)
	}
}

func TestResumeAllInterruptedSkipsManualSuspends(t *testing.T) {
	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		if name == "rex" {
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[{"session_id":"sess-1","label":"dispatch-dispatch"}]}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				return []byte(`{"window_id":"win-r","block_id":"blk-r"}`), nil, nil
			}
		}
		return nil, nil, nil
	})

	crashed := newLifecycleRun(t, st, "run-crashed", model.RunParked)
	crashed.RexBlockID = ""
	crashed.WorktreePath = "/tmp/wt-crashed"
	crashed.StopReason = model.StopReasonProcessCrashed
	_, _ = st.UpdateRun(crashed)

	suspended := newLifecycleRun(t, st, "run-suspended", model.RunParked)
	suspended.RexBlockID = ""
	suspended.WorktreePath = "/tmp/wt-suspended"
	suspended.StopReason = model.StopReasonUserSuspend
	_, _ = st.UpdateRun(suspended)

	res, err := d.ResumeAllRuns(context.Background(), true)
	if err != nil {
		t.Fatalf("ResumeAllRuns(interruptedOnly=true): %v", err)
	}
	if len(res.Resumed) != 1 || res.Resumed[0].ID != crashed.ID {
		t.Fatalf("expected only crashed run resumed, got %+v", res)
	}

	resAll, err := d.ResumeAllRuns(context.Background(), false)
	if err != nil {
		t.Fatalf("ResumeAllRuns(interruptedOnly=false): %v", err)
	}
	if len(resAll.Resumed) != 1 || resAll.Resumed[0].ID != suspended.ID {
		t.Fatalf("expected suspended run resumed under --all, got %+v", resAll)
	}
}
