package daemon

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestStaleFinishedRunDoesNotBlockNewerOwnerReturnOrResumeIntoNewerSlot(t *testing.T) {
	world := &rexWorld{}
	_, st, _, d := setupTestEnv(t, world.run)

	t1 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(10 * time.Minute)

	stale := newLifecycleRun(t, st, "run-stale-old", model.RunFinished)
	stale.RexBlockID = ""
	stale.WorktreePath = "/tmp/wt-shared"
	stale.WorktreeAcquiredAt = &t1
	_, _ = st.UpdateRun(stale)

	owner := newLifecycleRun(t, st, "run-active-new", model.RunWorking)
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
		if name == "sh" && strings.Contains(call, "git rev-parse HEAD") {
			return []byte("head=deadbeef\ndirty=0\nunpushed=0\ndelivered=0\n"), nil, nil
		}
		if name == "rex" {
			return nil, []byte("internal error"), errors.New("exit 1")
		}
		return nil, nil, nil
	})

	run := newLifecycleRun(t, st, "run-queued-offline", model.RunQueued)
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
