package daemon

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestRefusedCloseUsesPerRunBackoffWithoutBackingOffHost(t *testing.T) {
	var closeCalls atomic.Int32
	failClose := true
	world := &remoteWorld{}
	_, st, _, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		if strings.Contains(joinedCall(name, args), "block close blk-231") {
			closeCalls.Add(1)
			if failClose {
				return nil, []byte("internal error"), errors.New("exit 1")
			}
		}
		return world.run(dir, name, args)
	})

	now := time.Date(2026, 12, 23, 14, 0, 0, 0, time.UTC)
	d.recovery.nowFn = func() time.Time { return now }

	stuck := remoteRun(t, st, "run-backoff", model.RunCancelled)
	stuck.PendingCleanup = true
	stuck.StatusMsg = offlineCancelledPendingMsg
	_, _ = st.UpdateRun(stuck)

	live := remoteRun(t, st, "run-live", model.RunWorking)
	live.RexBlockID, live.WorktreePath = "blk-live", "/tmp/wt-live"
	_, _ = st.UpdateRun(live)

	if err := d.pollStatuses(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if closeCalls.Load() != 1 {
		t.Fatalf("expected 1 close attempt, got %d", closeCalls.Load())
	}
	if d.shouldSkipHostProbe("pro16", now, false) {
		t.Fatal("host backoff should not be triggered on an already-reachable host")
	}
	got, _ := st.GetRun(stuck.ID)
	if !got.PendingCleanup || !strings.Contains(got.StatusMsg, "last cleanup error:") {
		t.Fatalf("expected pending cleanup with error surfaced in StatusMsg, got %+v", got)
	}

	now = now.Add(3 * time.Second)
	if err := d.pollStatuses(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if closeCalls.Load() != 1 {
		t.Fatalf("expected per-run cleanup backoff to skip retry at +3s, got %d calls", closeCalls.Load())
	}

	failClose = false
	now = now.Add(3 * time.Second)
	if err := d.pollStatuses(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if closeCalls.Load() != 2 {
		t.Fatalf("expected retry once backoff elapsed, got %d calls", closeCalls.Load())
	}
	got, _ = st.GetRun(stuck.ID)
	if got.PendingCleanup || strings.Contains(got.StatusMsg, "last cleanup error:") {
		t.Fatalf("expected deferred cleanup completed and error suffix cleared, got %+v", got)
	}
}

func TestStaleFinishedRunDoesNotBlockNewerOwnerReturnOrResumeIntoNewerSlot(t *testing.T) {
	world := &remoteWorld{}
	_, st, _, d := setupTestEnv(t, world.run)

	t1 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(10 * time.Minute)

	stale := remoteRun(t, st, "run-stale-old", model.RunFinished)
	stale.RexBlockID = ""
	stale.PendingWorktreeCleanup = false
	stale.WorktreePath = "/tmp/wt-shared"
	stale.WorktreeAcquiredAt = &t1
	_, _ = st.UpdateRun(stale)

	owner := remoteRun(t, st, "run-active-new", model.RunWorking)
	owner.RexBlockID = "blk-owner"
	owner.WorktreePath = "/tmp/wt-shared"
	owner.WorktreeAcquiredAt = &t2
	_, _ = st.UpdateRun(owner)

	if _, err := d.ResumeRun(context.Background(), stale.ID); err == nil || !strings.Contains(err.Error(), owner.ID) {
		t.Fatalf("expected stale run resume refused because newer run owns slot, got err=%v", err)
	}

	if _, err := d.CloseRun(context.Background(), owner.ID, true); err != nil {
		t.Fatalf("CloseRun newer owner: %v", err)
	}
	if world.returnCount() != 1 {
		t.Fatalf("expected newer owner close to return worktree despite stale record, got returnCount=%d", world.returnCount())
	}
}

func TestOfflineCloseWithoutForceRestoresClaimedQueuedRun(t *testing.T) {
	_, st, _, d := setupTestEnv(t, func(_ string, name string, args []string) ([]byte, []byte, error) {
		call := joinedCall(name, args)
		if name == "ssh" && strings.Contains(call, "git rev-parse HEAD") {
			return []byte("head=deadbeef\ndirty=0\nunpushed=0\ndelivered=0\n"), nil, nil
		}
		if name == "rex" {
			return nil, []byte("connection refused"), errors.New("exit 1")
		}
		return nil, nil, nil
	})

	run := remoteRun(t, st, "run-queued-offline", model.RunQueued)
	run.RexBlockID = ""
	run.RexWindowID = ""
	run.ProvisionAttempts = 1
	retryAt := time.Now().UTC().Add(15 * time.Second)
	run.NextRetryAt = &retryAt
	_, _ = st.UpdateRun(run)

	if _, err := d.CloseRun(context.Background(), run.ID, false); err == nil {
		t.Fatal("expected non-force close to fail when rex is unreachable")
	}
	got, err := st.GetRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != model.RunQueued || got.WorktreePath == "" || got.NextRetryAt == nil {
		t.Fatalf("expected failed non-force close to restore pre-claim Queued run, got %+v", got)
	}
}
