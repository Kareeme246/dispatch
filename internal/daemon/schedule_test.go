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
	mu        sync.Mutex
	snapshot  string
	rexHosts  string
	harnesses map[string]string
	sshDown   map[string]bool
	hold      map[string]chan struct{}
}

func newFleet(t *testing.T) (*fleet, *config.Config, *store.Store, *Daemon) {
	t.Helper()
	f := &fleet{
		snapshot: `{"local":{"host":"Mac","verdict":"free","cpuPct":60,"memPct":60},"hosts":[{"host":"alpha.local","verdict":"free","cpuPct":10,"memPct":10},{"host":"beta.local","verdict":"free","cpuPct":30,"memPct":30}]}`,
		rexHosts: `{"hosts":[{"label":"alpha"},{"label":"beta"}]}`,
		harnesses: map[string]string{
			"alpha.local": "claude=1\ncodex=0\n",
			"beta.local":  "claude=1\ncodex=1\n",
		},
		sshDown: make(map[string]bool),
		hold:    make(map[string]chan struct{}),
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
	joined := strings.Join(args, " ")
	f.mu.Lock()
	snapshot, rexHosts := f.snapshot, f.rexHosts
	target := ""
	for host := range f.harnesses {
		if strings.Contains(joined, host) {
			target = host
		}
	}
	down, probe, hold := f.sshDown[target], f.harnesses[target], f.hold[target]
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
	case "ssh":
		if strings.Contains(joined, "command -v") && strings.Contains(joined, "=1") {
			return []byte(probe), nil, nil
		}
		if down {
			return nil, []byte("ssh: connect to host " + target + ": Operation timed out"), errors.New("exit 255")
		}
		if strings.Contains(joined, "treehouse get") {
			if hold != nil {
				<-hold
			}
			return []byte(`{"path":"/tmp/wt-remote","branch":"b"}`), nil, nil
		}
	case "rex":
		if len(args) > 1 && args[0] == "-S" {
			args = args[2:]
		}
		switch {
		case args[0] == "hosts":
			return []byte(rexHosts), nil, nil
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
	run, err := d.DispatchRun(context.Background(), model.DispatchRequest{Project: "dispatch", IssueID: issue, Harness: harnessName, TargetHost: host})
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

func TestAutoPlacementNeedsTheHarnessAndRex(t *testing.T) {
	f, _, st, d := newFleet(t)
	if run := tickAndGet(t, d, st, dispatchTo(t, d, "1", "claude", "auto").ID); run.AssignedHost != "alpha.local" {
		t.Fatalf("claude should go to the least loaded host, got %q (%s)", run.AssignedHost, run.StatusMsg)
	}
	if run := tickAndGet(t, d, st, dispatchTo(t, d, "2", "codex", "auto").ID); run.AssignedHost != "beta.local" {
		t.Fatalf("codex should skip the host without it, got %q (%s)", run.AssignedHost, run.StatusMsg)
	}
	f.set(func() { f.rexHosts = `{"hosts":[{"label":"beta"}]}` })
	if run := tickAndGet(t, d, st, dispatchTo(t, d, "3", "claude", "auto").ID); run.AssignedHost != "beta.local" {
		t.Fatalf("a host without Rex should be skipped, got %q (%s)", run.AssignedHost, run.StatusMsg)
	}
}

func TestAutoRunFailsOverToAnotherHost(t *testing.T) {
	f, _, st, d := newFleet(t)
	now := time.Now().UTC()
	d.recovery.nowFn = func() time.Time { return now }
	f.set(func() { f.sshDown["alpha.local"] = true })
	id := dispatchTo(t, d, "1", "claude", "auto").ID
	if run := tickAndGet(t, d, st, id); run.Status != model.RunQueued || len(run.AvoidHosts) != 1 || run.AvoidHosts[0] != "alpha.local" {
		t.Fatalf("expected a retry that avoids alpha, got %s avoid=%v msg=%q", run.Status, run.AvoidHosts, run.StatusMsg)
	}
	now = now.Add(time.Minute)
	if run := tickAndGet(t, d, st, id); run.Status != model.RunWorking || run.AssignedHost != "beta.local" {
		t.Fatalf("expected failover to beta, got %s on %q", run.Status, run.AssignedHost)
	}
}

func TestPinnedRunStaysOnItsHost(t *testing.T) {
	_, _, st, d := newFleet(t)
	now := time.Now().UTC()
	d.recovery.nowFn = func() time.Time { return now }
	d.recordHostUnreachable("alpha", now)
	id := dispatchTo(t, d, "1", "claude", "alpha").ID
	if run := tickAndGet(t, d, st, id); run.Status != model.RunQueued || !strings.Contains(run.StatusMsg, "not answering Rex") {
		t.Fatalf("expected the pinned run to wait, got %s %q", run.Status, run.StatusMsg)
	}
	now = now.Add(hostBackoffMax)
	if run := tickAndGet(t, d, st, id); run.AssignedHost != "alpha.local" || run.Status != model.RunWorking {
		t.Fatalf("expected the run on its own host once the backoff ends, got %s on %q", run.Status, run.AssignedHost)
	}
}

func TestSlowHostDoesNotDelayOtherHosts(t *testing.T) {
	f, _, st, d := newFleet(t)
	release := make(chan struct{})
	f.set(func() { f.hold["alpha.local"] = release })
	slow := dispatchTo(t, d, "1", "claude", "alpha")
	_, waitSlow, err := d.scheduleQueued(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if run := tickAndGet(t, d, st, dispatchTo(t, d, "2", "claude", "beta").ID); run.Status != model.RunWorking {
		t.Errorf("beta should start while alpha provisions, got %s", run.Status)
	}
	if run, _ := st.GetRun(slow.ID); run.Status != model.RunProvisioning {
		t.Errorf("alpha should still be provisioning, got %s", run.Status)
	}
	close(release)
	waitSlow()
	if run, _ := st.GetRun(slow.ID); run.Status != model.RunWorking {
		t.Errorf("alpha should finish provisioning, got %s", run.Status)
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
	if err := cfg.Update(func(c *config.Config) { c.Scheduler.HostLimits = map[string]int{"alpha": 0} }); err != nil {
		t.Fatal(err)
	}
	d.cfg.Scheduler.HostLimits = nil
	id := dispatchTo(t, d, "1", "claude", "alpha").ID
	if run := tickAndGet(t, d, st, id); run.Status != model.RunQueued || !strings.Contains(run.StatusMsg, "take no runs") {
		t.Fatalf("expected the saved limit to apply, got %s %q", run.Status, run.StatusMsg)
	}
}
