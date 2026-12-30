package daemon

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

type fleet struct {
	mu       sync.Mutex
	snapshot string
}

func newFleet(t *testing.T) (*fleet, *config.Config, *store.Store, *Daemon) {
	t.Helper()
	f := &fleet{
		snapshot: `{"local":{"host":"Mac","verdict":"free","cpuPct":60,"memPct":60},"hosts":[{"host":"alpha.local","verdict":"free","cpuPct":10,"memPct":10},{"host":"beta.local","verdict":"free","cpuPct":30,"memPct":30}]}`,
	}
	cfg, st, _, d := setupTestEnv(t, f.run)
	return f, cfg, st, d
}

func (f *fleet) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *fleet) run(_, name string, args []string) ([]byte, []byte, error) {
	f.mu.Lock()
	snapshot := f.snapshot
	f.mu.Unlock()

	switch name {
	case "resource-monitor-axi":
		if snapshot == "" {
			return nil, []byte("monitor crashed"), errors.New("exit 1")
		}
		return []byte(snapshot), nil, nil
	case "treehouse":
		if len(args) > 0 && args[0] == "get" {
			return []byte(`{"path":"/tmp/wt-local","branch":"b"}`), nil, nil
		}
	case "rex":
		switch {
		case args[0] == "hosts":
			return []byte(`{"hosts":[{"label":"alpha"},{"label":"beta"}]}`), nil, nil
		case args[0] == "ls":
			return []byte(`{"sessions":[{"session_id":"s","label":"dispatch-dispatch"}]}`), nil, nil
		case args[0] == "window" && args[1] == "new":
			return []byte(`{"window_id":"w","block_id":"b"}`), nil, nil
		}
	}
	return nil, nil, nil
}

func dispatchTo(t *testing.T, d *Daemon, issue, harnessName, host string) model.Run {
	t.Helper()
	run, err := d.DispatchRun(context.Background(), model.DispatchRequest{Project: "dispatch", Source: "github", IssueID: issue, Harness: harnessName, TargetHost: host})
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func tickAndGet(t *testing.T, d *Daemon, st *store.Store, id string) model.Run {
	t.Helper()
	if err := d.TickScheduler(context.Background()); err != nil {
		t.Fatal(err)
	}
	run, err := st.GetRun(id)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func TestHostsThatAreNotSetUpTakeNoRuns(t *testing.T) {
	_, _, st, d := newFleet(t)
	if run := tickAndGet(t, d, st, dispatchTo(t, d, "1", "claude", "alpha").ID); run.Status != model.RunQueued || !strings.Contains(run.StatusMsg, "dispatch server setup alpha") {
		t.Fatalf("expected the run to wait and name the next step, got %s %q", run.Status, run.StatusMsg)
	}
	if run := tickAndGet(t, d, st, dispatchTo(t, d, "2", "claude", "auto").ID); run.AssignedHost != "local" {
		t.Fatalf("expected auto to stay on this machine, got %q (%s)", run.AssignedHost, run.StatusMsg)
	}
}

func TestMonitorFailureUsesTheLastSnapshot(t *testing.T) {
	f, _, st, d := newFleet(t)
	now := time.Now().UTC()
	d.recovery.nowFn = func() time.Time { return now }
	f.set(func() { f.snapshot = strings.ReplaceAll(f.snapshot, `"free"`, `"saturated"`) })
	id := dispatchTo(t, d, "1", "claude", "auto").ID
	tickAndGet(t, d, st, id)
	f.set(func() { f.snapshot = "" })
	if run := tickAndGet(t, d, st, id); run.Status != model.RunQueued {
		t.Fatalf("a monitor failure must not make a saturated host look free, got %s on %q", run.Status, run.AssignedHost)
	}
	now = now.Add(snapshotMaxAge + time.Second)
	if run := tickAndGet(t, d, st, id); run.Status != model.RunWorking || run.AssignedHost != "local" {
		t.Fatalf("expected the local fallback once the snapshot is stale, got %s on %q", run.Status, run.AssignedHost)
	}
}

func TestSchedulerPicksUpNewLimitsWithoutARestart(t *testing.T) {
	_, cfg, st, d := newFleet(t)
	if err := cfg.Update(func(c *config.Config) { c.Scheduler.HostLimits = map[string]int{"local": 0} }); err != nil {
		t.Fatal(err)
	}
	d.cfg.Scheduler.HostLimits = nil
	id := dispatchTo(t, d, "1", "claude", "local").ID
	if run := tickAndGet(t, d, st, id); run.Status != model.RunQueued || !strings.Contains(run.StatusMsg, "take no runs") {
		t.Fatalf("expected the saved limit to apply, got %s %q", run.Status, run.StatusMsg)
	}
}
