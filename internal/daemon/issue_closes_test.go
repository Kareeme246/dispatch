package daemon

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
)

type closingTracker struct {
	stubIssueProvider
	mu     sync.Mutex
	err    error
	asked  int
	closed []string
}

func (c *closingTracker) CloseIssue(_ context.Context, id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked++
	if c.err != nil {
		return c.err
	}
	c.closed = append(c.closed, id)
	return nil
}

func (c *closingTracker) fail(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.err = err
}

func (c *closingTracker) got() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.closed)
}

func newClosingTracker() *closingTracker {
	return &closingTracker{stubIssueProvider: stubIssueProvider{name: model.SourceLinear, available: true}}
}

func TestMergedRunClosesItsLinearIssues(t *testing.T) {
	world := newReleaseWorld()
	_, st, _, d := setupTestEnv(t, world.run)
	linear := newClosingTracker()
	d.issues = issues.NewRegistry(linear)
	run := newHumanRun(t, st, "run-linear", "local")
	run.Source, run.IssueID = model.SourceLinear, "OFF-28"
	run.Issues = []model.RunIssue{{Source: "linear", ID: "OFF-28"}, {Source: "linear", ID: "OFF-29"}, {Source: "github", ID: "7"}}
	if _, err := st.UpdateRun(run); err != nil {
		t.Fatal(err)
	}
	mustRelease(t, d, run.ID, false)
	sweep(t, d)
	d.closeTrackerIssues(context.Background())
	if linear.asked != 0 {
		t.Fatal("an issue was closed before its PR merged")
	}

	linear.fail(errors.New("no route to host"))
	world.set(func(w *lifecycleWorld) { w.prs = mergedPR })
	sweep(t, d)
	d.closeTrackerIssues(context.Background())
	if got := mustRun(t, st, run.ID); got.Status != model.RunFinished {
		t.Fatalf("an unreachable tracker held up the run: %s", got.Status)
	}
	pending, err := st.PendingIssueCloses()
	if err != nil || len(pending) != 2 || !strings.Contains(pending[0].LastError, "no route") {
		t.Fatalf("pending %+v, %v", pending, err)
	}

	linear.fail(nil)
	d.closeTrackerIssues(context.Background())
	d.closeTrackerIssues(context.Background())
	if got := linear.got(); !slices.Equal(got, []string{"OFF-28", "OFF-29"}) {
		t.Fatalf("closed %v", got)
	}
}

func TestOldIssueClosesAreGivenUp(t *testing.T) {
	_, st, _, d := setupTestEnv(t, nil)
	linear := newClosingTracker()
	linear.fail(errors.New("forbidden"))
	d.issues = issues.NewRegistry(linear)
	if err := st.QueueIssueCloses(model.Run{ID: "r", Project: "dispatch", Source: "linear", IssueID: "OFF-1"}); err != nil {
		t.Fatal(err)
	}
	pending, err := st.PendingIssueCloses()
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending %+v, %v", pending, err)
	}
	old := pending[0]
	old.QueuedAt = old.QueuedAt.Add(-issueCloseRetryFor - 1)
	d.closeTrackerIssue(context.Background(), old)
	if pending, _ := st.PendingIssueCloses(); len(pending) != 0 {
		t.Fatalf("still pending %+v", pending)
	}
}

func TestServerRunClosesItsLinearIssueOnceTheMasterIsBack(t *testing.T) {
	linear := newClosingTracker()
	f := newRealmWith(t, func(m *machine) {
		if m.cfg.IsServer() {
			return
		}
		m.ready = func(d *Daemon) { d.issues = issues.NewRegistry(linear) }
	}, 1)
	linear.fail(errors.New("offline"))
	srv := f.servers["server1"]
	run := f.dispatch("server1", func(r *model.DispatchRequest) { r.Source, r.IssueID = "linear", "OFF-28" })
	f.waitStatus(run.ID, model.RunWorking)
	record := srv.run(run.ID)
	f.master.stop()
	srv.setBlock(record, "idle")
	srv.waitFor(run.ID, model.RunIdle)
	srv.tools.set(func() { srv.tools.prs[record.Branch] = "MERGED" })
	srv.d.TriggerDeliveryCheck(run.ID)
	srv.waitFor(run.ID, model.RunFinished)
	if pending, _ := srv.st.PendingIssueCloses(); len(pending) != 0 {
		t.Fatalf("the server queued %+v", pending)
	}

	linear.fail(nil)
	f.startMaster()
	f.waitStatus(run.ID, model.RunFinished)
	f.master.d.closeTrackerIssues(context.Background())
	if got := linear.got(); !slices.Contains(got, "OFF-28") {
		t.Fatalf("closed %v", got)
	}

	before := len(linear.got())
	f.master.stop()
	if err := os.Remove(f.master.cfg.DBPath()); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(f.master.cfg.RunsDir()); err != nil {
		t.Fatal(err)
	}
	f.startMaster()
	f.waitStatus(run.ID, model.RunFinished)
	f.master.d.closeTrackerIssues(context.Background())
	if got := linear.got(); len(got) != before {
		t.Fatalf("restoring the state closed old issues again: %v", got)
	}
}
