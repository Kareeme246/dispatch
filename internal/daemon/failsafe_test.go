package daemon

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestProvisionRetryReattachesAfterUncertainOpenWindow(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	var (
		mu             sync.Mutex
		openCalls      int
		windowCreated  bool
		existingWinTag string
	)
	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		mu.Lock()
		defer mu.Unlock()
		switch name {
		case "resource-monitor-axi":
			return []byte(`{"local":{"host":"workstation.local","alias":"local","verdict":"free","cpuPct":10,"memPct":20}}`), nil, nil
		case "treehouse":
			if len(args) > 0 && args[0] == "get" {
				return []byte(`{"path":"/tmp/wt-uncertain","branch":"dispatch/55-unc"}`), nil, nil
			}
		case "rex":
			if len(args) > 0 && args[0] == "hosts" {
				return []byte(`{"hosts":[]}`), nil, nil
			}
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[{"session_id":"sess-unc","label":"dispatch-dispatch"}]}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				openCalls++
				windowCreated = true
				existingWinTag = args[2]
				return nil, []byte("connection reset by peer"), errors.New("exit 1")
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "ls" {
				if windowCreated {
					return []byte(`{"windows":[{"window_id":"win-created","label":"` + existingWinTag + `","focused_block_id":"blk-created"}]}`), nil, nil
				}
				return []byte(`{"windows":[]}`), nil, nil
			}
			if len(args) >= 3 && args[0] == "block" && args[1] == "inspect" && args[2] == "blk-created" {
				return []byte(`{"block":{"block_id":"blk-created"}}`), nil, nil
			}
			if len(args) >= 5 && args[0] == "block" && args[1] == "call" && args[4] == "process" {
				return []byte(`{"running":true,"pid":999}`), nil, nil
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
	if got.Status != model.RunQueued || got.ProvisionAttempts != 1 {
		t.Fatalf("expected transient retry queued after uncertain OpenAgentWindow, got %+v", got)
	}

	now = now.Add(15 * time.Second)
	if err := d.TickScheduler(context.Background()); err != nil {
		t.Fatalf("Tick 2: %v", err)
	}
	got, _ = st.GetRun(run.ID)
	mu.Lock()
	oc := openCalls
	mu.Unlock()
	if got.Status != model.RunWorking || got.RexBlockID != "blk-created" || got.RexWindowID != "win-created" || oc != 1 {
		t.Fatalf("expected retry to reattach existing live window without second OpenAgentWindow, openCalls=%d run=%+v", oc, got)
	}
}

func TestReconcileStartupReattachesSessionWindowAndEscalatesExpiredDisconnects(t *testing.T) {
	now := time.Date(2026, 12, 23, 13, 0, 0, 0, time.UTC)
	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		if name == "rex" {
			host := ""
			if len(args) >= 2 && args[0] == "-S" {
				host = args[1]
				args = args[2:]
			}
			if host == "offline-box" {
				return nil, []byte("dial tcp 100.64.0.9:443: i/o timeout"), errors.New("exit 1")
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "ls" {
				return []byte(`{"windows":[{"window_id":"win-rec","label":"off-24-claude-live","focused_block_id":"blk-rec"}]}`), nil, nil
			}
			if len(args) >= 3 && args[0] == "block" && args[1] == "inspect" && args[2] == "blk-rec" {
				return []byte(`{"block":{"block_id":"blk-rec"}}`), nil, nil
			}
			if len(args) >= 5 && args[0] == "block" && args[1] == "call" && args[4] == "process" {
				return []byte(`{"running":true,"pid":321}`), nil, nil
			}
		}
		return nil, nil, nil
	})
	d.recovery.nowFn = func() time.Time { return now }

	provLive := newLifecycleRun(t, st, "run-prov-live", model.RunProvisioning)
	provLive.IssueID = "OFF-24"
	provLive.Harness = "claude"
	provLive.RexSessionID = "sess-live"
	provLive.RexBlockID = ""
	provLive.RexWindowID = ""
	_, _ = st.UpdateRun(provLive)

	provOffline := newLifecycleRun(t, st, "run-prov-offline", model.RunProvisioning)
	provOffline.AssignedHost = "offline-box"
	provOffline.RexHost = "offline-box"
	provOffline.RexSessionID = "sess-off"
	provOffline.RexBlockID = ""
	_, _ = st.UpdateRun(provOffline)

	discOldTime := now.Add(-10 * time.Minute)
	discOld := newLifecycleRun(t, st, "run-disc-expired", model.RunDisconnected)
	discOld.AssignedHost = "offline-box"
	discOld.RexHost = "offline-box"
	discOld.DisconnectedAt = &discOldTime
	discOld.DisconnectEscalated = false
	_, _ = st.UpdateRun(discOld)

	if err := d.ReconcileInterruptedRuns(context.Background()); err != nil {
		t.Fatalf("ReconcileInterruptedRuns: %v", err)
	}

	gotLive, _ := st.GetRun(provLive.ID)
	if gotLive.Status != model.RunWorking || gotLive.RexBlockID != "blk-rec" || gotLive.RexWindowID != "win-rec" {
		t.Fatalf("expected startup reconcile to attach to existing live window, got %+v", gotLive)
	}

	gotOff, _ := st.GetRun(provOffline.ID)
	if gotOff.Status != model.RunDisconnected {
		t.Fatalf("expected unreachable provisioning run with session ID held as disconnected, got %+v", gotOff)
	}

	gotDisc, _ := st.GetRun(discOld.ID)
	if !gotDisc.DisconnectEscalated || gotDisc.HoldsHostSlot() {
		t.Fatalf("expected expired disconnected run escalated on startup, got %+v", gotDisc)
	}
}

func TestConcurrentResumeFencedAgainstDoubleSpawn(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var (
		mu        sync.Mutex
		openCalls int
	)
	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		if name == "rex" {
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[{"session_id":"sess-fence","label":"dispatch-dispatch"}]}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				mu.Lock()
				openCalls++
				mu.Unlock()
				close(started)
				<-release
				return []byte(`{"window_id":"win-f1","block_id":"blk-f1"}`), nil, nil
			}
		}
		return nil, nil, nil
	})

	run := newLifecycleRun(t, st, "run-fence", model.RunParked)
	run.RexBlockID = ""
	_, _ = st.UpdateRun(run)

	errCh := make(chan error, 1)
	go func() {
		_, err := d.ResumeRun(context.Background(), run.ID)
		errCh <- err
	}()

	<-started
	_, secondErr := d.ResumeRun(context.Background(), run.ID)
	close(release)
	firstErr := <-errCh

	if firstErr != nil {
		t.Fatalf("first ResumeRun failed: %v", firstErr)
	}
	if secondErr == nil || !strings.Contains(secondErr.Error(), "already resuming") {
		t.Fatalf("expected concurrent ResumeRun fenced with 'already resuming', got %v", secondErr)
	}
	mu.Lock()
	oc := openCalls
	mu.Unlock()
	if oc != 1 {
		t.Fatalf("expected OpenAgentWindow called once, got %d", oc)
	}
}

func TestResumeRejectsProvisioningAndQueuedAndReattachesLiveOrphan(t *testing.T) {
	var openCalls int
	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		if name == "rex" {
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[{"session_id":"sess-orph","label":"dispatch-dispatch"}]}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "ls" {
				return []byte(`{"windows":[{"window_id":"win-orph","label":"42-claude-orph","focused_block_id":"blk-orph"}]}`), nil, nil
			}
			if len(args) >= 3 && args[0] == "block" && args[1] == "inspect" && args[2] == "blk-orph" {
				return []byte(`{"block":{"block_id":"blk-orph"}}`), nil, nil
			}
			if len(args) >= 5 && args[0] == "block" && args[1] == "call" && args[4] == "process" {
				return []byte(`{"running":true,"pid":555}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				openCalls++
				return []byte(`{"window_id":"win-dup","block_id":"blk-dup"}`), nil, nil
			}
		}
		return nil, nil, nil
	})

	prov := newLifecycleRun(t, st, "run-no-resume-prov", model.RunProvisioning)
	if _, err := d.ResumeRun(context.Background(), prov.ID); err == nil {
		t.Fatalf("expected ResumeRun to reject provisioning run")
	}
	queued := newLifecycleRun(t, st, "run-no-resume-queued", model.RunQueued)
	if _, err := d.ResumeRun(context.Background(), queued.ID); err == nil {
		t.Fatalf("expected ResumeRun to reject queued run")
	}

	orphan := newLifecycleRun(t, st, "run-reattach-orph", model.RunParked)
	orphan.IssueID = "42"
	orphan.Harness = "claude"
	orphan.RexBlockID = ""
	_, _ = st.UpdateRun(orphan)

	resumed, err := d.ResumeRun(context.Background(), orphan.ID)
	if err != nil {
		t.Fatalf("ResumeRun orphan: %v", err)
	}
	if resumed.RexBlockID != "blk-orph" || resumed.Status != model.RunWorking || openCalls != 0 {
		t.Fatalf("expected reattach to live orphan without spawning duplicate, openCalls=%d run=%+v", openCalls, resumed)
	}
}

func TestDeferredCleanupHandlesRebootedVanishedBlockAndIncrementalProgress(t *testing.T) {
	var (
		mu             sync.Mutex
		closeCalls     int
		returnAttempts int
		failReturnOnce = true
	)
	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		mu.Lock()
		defer mu.Unlock()
		switch name {
		case "rex":
			if len(args) >= 4 && args[2] == "block" && args[3] == "close" {
				closeCalls++
				return nil, []byte("Error: block blk-gone not found"), errors.New("exit 1")
			}
		case "ssh":
			if strings.Contains(strings.Join(args, " "), "treehouse return --force") {
				returnAttempts++
				if failReturnOnce {
					failReturnOnce = false
					return nil, []byte("ssh: connect to host pro16: Operation timed out"), errors.New("exit 255")
				}
				return nil, nil, nil
			}
		}
		return nil, nil, nil
	})

	run := newLifecycleRun(t, st, "run-defer-inc", model.RunCancelled)
	run.AssignedHost = "pro16"
	run.RexHost = "pro16"
	run.RexBlockID = "blk-gone"
	run.PendingCleanup = true
	run.PendingWorktreeCleanup = true
	_, _ = st.UpdateRun(run)

	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatalf("Poll 1: %v", err)
	}
	mid, _ := st.GetRun(run.ID)
	if !mid.PendingCleanup || mid.RexBlockID != "" || mid.WorktreePath == "" {
		t.Fatalf("expected vanished block cleared immediately while keeping worktree for retry, got %+v", mid)
	}

	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatalf("Poll 2: %v", err)
	}
	final, _ := st.GetRun(run.ID)
	mu.Lock()
	cc, ra := closeCalls, returnAttempts
	mu.Unlock()
	if final.PendingCleanup || final.WorktreePath != "" || cc != 1 || ra != 2 {
		t.Fatalf("expected cleanup completed on retry without repeating CloseBlock, closeCalls=%d returnAttempts=%d run=%+v", cc, ra, final)
	}
}

func TestCloseProvisioningAndCancelOfflineDeferCleanup(t *testing.T) {
	_, st, _, d := setupTestEnv(t, func(_, name string, _ []string) ([]byte, []byte, error) {
		if name == "rex" {
			return nil, []byte("dial tcp 100.64.0.2:443: i/o timeout"), errors.New("exit 1")
		}
		return nil, nil, nil
	})

	prov := newLifecycleRun(t, st, "run-prov-close-off", model.RunProvisioning)
	prov.AssignedHost = "pro16"
	prov.RexHost = "pro16"
	_, _ = st.UpdateRun(prov)

	res, err := d.CloseRun(context.Background(), prov.ID, true)
	if err != nil {
		t.Fatalf("CloseRun provisioning offline force: %v", err)
	}
	if res.Run.Status != model.RunCancelled || !res.Run.PendingCleanup || res.Run.RexBlockID == "" {
		t.Fatalf("expected provisioning offline force close to defer cleanup, got %+v", res.Run)
	}

	live := newLifecycleRun(t, st, "run-cancel-off", model.RunWorking)
	live.AssignedHost = "pro16"
	live.RexHost = "pro16"
	_, _ = st.UpdateRun(live)

	cancelled, err := d.CancelRun(context.Background(), live.ID)
	if err != nil {
		t.Fatalf("CancelRun offline: %v", err)
	}
	if cancelled.Status != model.RunCancelled || !cancelled.PendingCleanup || cancelled.RexBlockID == "" {
		t.Fatalf("expected CancelRun on unreachable remote host to defer remote stop, got %+v", cancelled)
	}
}
