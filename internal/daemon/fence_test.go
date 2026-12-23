package daemon

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

type remoteWorld struct {
	mu       sync.Mutex
	offline  bool
	windows  string
	closed   []string
	returned []string
	probes   int
}

func (w *remoteWorld) set(fn func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	fn()
}

func (w *remoteWorld) sawClose(id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, c := range w.closed {
		if c == id {
			return true
		}
	}
	return false
}

func (w *remoteWorld) returnCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.returned)
}

func (w *remoteWorld) run(_, name string, args []string) ([]byte, []byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch name {
	case "gh":
		if args[0] == "pr" {
			return []byte("[]"), nil, nil
		}
		return []byte(`{"state":"OPEN"}`), nil, nil
	case "ssh":
		if w.offline {
			return nil, []byte("ssh: connect to host pro16: Operation timed out"), errors.New("exit 255")
		}
		if joined := strings.Join(args, " "); strings.Contains(joined, "treehouse return") {
			w.returned = append(w.returned, joined)
		}
	case "rex":
		if len(args) >= 2 && args[0] == "-S" {
			args = args[2:]
		}
		w.probes++
		if w.offline {
			return nil, []byte("dial tcp 100.64.0.2:443: i/o timeout"), errors.New("exit 1")
		}
		switch strings.Join(args[:min(2, len(args))], " ") {
		case "block close":
			w.closed = append(w.closed, args[2])
		case "block inspect":
			return []byte(`{"block":{}}`), nil, nil
		case "window ls":
			return []byte(`{"windows":[` + w.windows + `]}`), nil, nil
		case "block call":
			if args[4] == "process" {
				return []byte(`{"running":true}`), nil, nil
			}
			return []byte(`{"records":[{"state":"working","app":"claude"}]}`), nil, nil
		}
	}
	return nil, nil, nil
}

func remoteRun(t *testing.T, st *store.Store, id string, status model.RunStatus) model.Run {
	t.Helper()
	run := newLifecycleRun(t, st, id, status)
	run.AssignedHost = "pro16"
	run.RexHost = "pro16"
	updated, err := st.UpdateRun(run)
	if err != nil {
		t.Fatal(err)
	}
	return updated
}

func TestStaleProbeDoesNotStopAgentResumedDuringPoll(t *testing.T) {
	for _, tc := range []struct{ name, process, stderr string }{
		{name: "exited", process: `{"running":false,"last_exit":1}`},
		{name: "missing", stderr: "Error: block not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var d *Daemon
			var once sync.Once
			interrupt := func() {
				once.Do(func() {
					if _, err := d.SuspendRun(context.Background(), "run-stale"); err != nil {
						t.Errorf("suspend: %v", err)
					}
					if _, err := d.ResumeRun(context.Background(), "run-stale"); err != nil {
						t.Errorf("resume: %v", err)
					}
				})
			}
			_, st, runner, daemon := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
				if name != "rex" {
					return nil, nil, nil
				}
				switch {
				case args[0] == "ls":
					return []byte(`{"sessions":[{"session_id":"sess-231","label":"dispatch-dispatch"}]}`), nil, nil
				case args[0] == "window" && args[1] == "new":
					return []byte(`{"window_id":"win-b2","block_id":"blk-b2"}`), nil, nil
				case args[0] == "block" && args[1] == "call" && args[3] == "blk-231":
					interrupt()
					if tc.stderr != "" {
						return nil, []byte(tc.stderr), errors.New("exit 1")
					}
					if args[4] == "process" {
						return []byte(tc.process), nil, nil
					}
					return []byte(`{"records":[]}`), nil, nil
				case args[0] == "block" && args[1] == "inspect":
					return nil, []byte("Error: block not found"), errors.New("exit 1")
				}
				return nil, nil, nil
			})
			d = daemon
			newLifecycleRun(t, st, "run-stale", model.RunWorking)

			if err := d.PollStatuses(context.Background()); err != nil {
				t.Fatal(err)
			}
			got, _ := st.GetRun("run-stale")
			if got.Status != model.RunWorking || got.RexBlockID != "blk-b2" {
				t.Fatalf("stale probe changed the resumed run: status=%s block=%q", got.Status, got.RexBlockID)
			}
			if runner.hasCall(func(c runnerCall) bool {
				return c.Name == "rex" && strings.Join(c.Args, " ") == "block close blk-b2"
			}) {
				t.Fatal("stale probe closed the resumed agent")
			}
		})
	}
}

func TestResumeBeforeDrainKeepsLiveAgentAndWorktree(t *testing.T) {
	world := &remoteWorld{offline: true}
	_, st, _, d := setupTestEnv(t, world.run)
	run := remoteRun(t, st, "run-undo", model.RunDisconnected)
	if _, err := d.CloseRun(context.Background(), run.ID, true); err != nil {
		t.Fatal(err)
	}
	world.set(func() { world.offline = false })
	if _, err := d.ResumeRun(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetRun(run.ID)
	if got.Status != model.RunWorking || got.PendingCleanup || got.PendingWorktreeCleanup || world.sawClose("blk-231") || world.returnCount() != 0 {
		t.Fatalf("drain touched a resumed run: %+v", got)
	}
}

func TestOfflineCancelStopsAgentButKeepsWorktree(t *testing.T) {
	world := &remoteWorld{offline: true}
	_, st, _, d := setupTestEnv(t, world.run)
	run := remoteRun(t, st, "run-cancel-keep", model.RunWorking)
	if _, err := d.CancelRun(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	world.set(func() { world.offline = false })
	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetRun(run.ID)
	if got.PendingCleanup || !world.sawClose("blk-231") || got.WorktreePath != "/tmp/wt-231" || world.returnCount() != 0 {
		t.Fatalf("expected the agent stopped and the worktree kept, got %+v", got)
	}
}

func TestOfflineForceCloseKeepsFinishedOutcome(t *testing.T) {
	world := &remoteWorld{offline: true}
	_, st, _, d := setupTestEnv(t, world.run)
	run := remoteRun(t, st, "run-finished-off", model.RunFinished)
	finishedAt := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	run.FinishedAt = &finishedAt
	_, _ = st.UpdateRun(run)

	res, err := d.CloseRun(context.Background(), run.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Run.Status != model.RunFinished || res.Run.FinishedAt == nil || !res.Run.FinishedAt.Equal(finishedAt) || !res.Run.PendingWorktreeCleanup {
		t.Fatalf("expected the finished outcome kept with cleanup pending, got %+v", res.Run)
	}
}

func TestBlocklessDisconnectedRunRecovers(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	setup := func(t *testing.T) (*remoteWorld, *store.Store, *Daemon, model.Run) {
		world := &remoteWorld{offline: true}
		_, st, _, d := setupTestEnv(t, world.run)
		clock := now
		d.recovery.nowFn = func() time.Time { return clock }
		run := remoteRun(t, st, "run-blockless", model.RunProvisioning)
		run.RexBlockID, run.RexWindowID = "", ""
		_, _ = st.UpdateRun(run)
		if err := d.ReconcileInterruptedRuns(context.Background()); err != nil {
			t.Fatal(err)
		}
		clock = clock.Add(6 * time.Minute)
		if err := d.PollStatuses(context.Background()); err != nil {
			t.Fatal(err)
		}
		got, _ := st.GetRun(run.ID)
		if !got.DisconnectEscalated || got.HoldsHostSlot() {
			t.Fatalf("expected escalation while offline, got %+v", got)
		}
		return world, st, d, run
	}
	const ownWindow = `{"window_id":"win-own","label":"231-claude-blockless","focused_block_id":"blk-own"}`

	t.Run("attaches to its live window", func(t *testing.T) {
		world, st, d, run := setup(t)
		world.set(func() { world.offline, world.windows = false, ownWindow })
		_ = d.PollStatuses(context.Background())
		got, _ := st.GetRun(run.ID)
		if got.Status != model.RunWorking || got.RexBlockID != "blk-own" || got.DisconnectedAt != nil {
			t.Fatalf("expected reattachment, got %+v", got)
		}
	})
	t.Run("requeues and ignores another run's window", func(t *testing.T) {
		world, st, d, run := setup(t)
		world.set(func() {
			world.offline = false
			world.windows = strings.ReplaceAll(ownWindow, "claude-blockless", "claude-ffff")
		})
		_ = d.PollStatuses(context.Background())
		got, _ := st.GetRun(run.ID)
		if got.Status != model.RunQueued || got.RexBlockID != "" || world.sawClose("blk-own") {
			t.Fatalf("expected a requeue that leaves the other run alone, got %+v", got)
		}
	})
	t.Run("force close stops its live window", func(t *testing.T) {
		world, st, d, run := setup(t)
		if _, err := d.CloseRun(context.Background(), run.ID, true); err != nil {
			t.Fatal(err)
		}
		world.set(func() { world.offline, world.windows = false, ownWindow })
		_ = d.PollStatuses(context.Background())
		got, _ := st.GetRun(run.ID)
		if got.PendingCleanup || !world.sawClose("blk-own") || world.returnCount() != 1 {
			t.Fatalf("expected the live window closed before the worktree returned, got %+v", got)
		}
	})
}

func TestCleanupFailureOnReachableHostDoesNotBackOff(t *testing.T) {
	sshCalls := 0
	_, st, _, d := setupTestEnv(t, func(_, name string, _ []string) ([]byte, []byte, error) {
		if name == "ssh" {
			sshCalls++
			return nil, []byte("treehouse: repo is corrupt"), errors.New("exit 1")
		}
		return nil, nil, nil
	})
	run := remoteRun(t, st, "run-drain-fail", model.RunCancelled)
	run.PendingCleanup, run.PendingWorktreeCleanup = true, true
	_, _ = st.UpdateRun(run)
	_ = d.PollStatuses(context.Background())
	got, _ := st.GetRun(run.ID)
	if got.PendingCleanup || got.PendingWorktreeCleanup || got.WorktreePath == "" || !strings.Contains(got.StatusMsg, "repo is corrupt") {
		t.Fatalf("expected retries stopped with the error shown and the worktree kept, got %+v", got)
	}
	attempts := sshCalls
	_ = d.PollStatuses(context.Background())
	if sshCalls != attempts {
		t.Fatalf("cleanup retried after a permanent failure")
	}
	if d.shouldSkipHostProbe("pro16", d.now(), false) {
		t.Fatal("a non-connectivity failure put the host into backoff")
	}
}

func TestEventPollRespectsHostBackoff(t *testing.T) {
	world := &remoteWorld{offline: true}
	_, st, _, d := setupTestEnv(t, world.run)
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	d.recovery.nowFn = func() time.Time { return now }
	remoteRun(t, st, "run-events", model.RunWorking)
	newLifecycleRun(t, st, "run-marker", model.RunWorking)
	d.recordHostUnreachable("pro16", now)
	d.recordHostUnreachable("", now)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); d.statusLoop(ctx) }()
	defer func() { cancel(); <-done }()

	probes := func() int {
		world.mu.Lock()
		defer world.mu.Unlock()
		return world.probes
	}
	d.triggerEventPoll()
	time.Sleep(150 * time.Millisecond)
	if n := probes(); n != 0 {
		t.Fatalf("event poll probed hosts in backoff %d times", n)
	}
	d.TriggerPoll()
	for deadline := time.Now().Add(3 * time.Second); probes() == 0; {
		if time.Now().After(deadline) {
			t.Fatal("forced poll never probed")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSlowBlockCloseDoesNotBlockOtherRuns(t *testing.T) {
	stalled, release := make(chan struct{}), make(chan struct{})
	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		if name == "rex" && strings.Join(args, " ") == "block close blk-slow" {
			close(stalled)
			<-release
		}
		return nil, nil, nil
	})
	slow := newLifecycleRun(t, st, "run-slow", model.RunWorking)
	slow.RexBlockID = "blk-slow"
	_, _ = st.UpdateRun(slow)
	other := newLifecycleRun(t, st, "run-other", model.RunWorking)

	finished := make(chan error, 1)
	go func() {
		_, err := d.FinishRun(context.Background(), ipc.FinishRunParams{ID: slow.ID, Force: true})
		finished <- err
	}()
	<-stalled
	suspended := make(chan error, 1)
	go func() {
		_, err := d.SuspendRun(context.Background(), other.ID)
		suspended <- err
	}()
	select {
	case err := <-suspended:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(3 * time.Second):
		t.Error("a stalled close on one run blocked another run")
	}
	close(release)
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
}

func TestUserOpWaitsForBackgroundOp(t *testing.T) {
	_, st, _, d := setupTestEnv(t, nil)
	run := newLifecycleRun(t, st, "run-wait", model.RunWorking)
	release, ok := d.tryBackgroundRunOp(run.ID)
	if !ok {
		t.Fatal("expected a free fence")
	}
	done := make(chan error, 1)
	go func() {
		_, err := d.SuspendRun(context.Background(), run.ID)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("suspend did not wait for the background update: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestRemoteSessionDiscoverySurvivesSSHReparsing(t *testing.T) {
	home := t.TempDir()
	const id = "01a2567c-ac5e-7142-be9e-e5c4755c2e08"
	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		if name != "ssh" {
			return nil, nil, nil
		}
		for i, a := range args {
			if a == "sh" {
				cmd := exec.Command("/bin/sh", "-c", strings.Join(args[i:], " "))
				cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
				out, err := cmd.Output()
				return out, nil, err
			}
		}
		return nil, nil, nil
	})
	for _, h := range []string{"agy", "codex"} {
		t.Run(h, func(t *testing.T) {
			run := remoteRun(t, st, "run-remote-"+h, model.RunWorking)
			run.Harness = h
			path := filepath.Join(home, ".dispatch", "runs", "dispatch", run.ID, agyLogFileName)
			content := "Created conversation " + id + "\n"
			if h == "codex" {
				path = filepath.Join(home, ".codex", "sessions", "2026", "12", "23", "rollout-1.jsonl")
				content = `{"type":"session_meta","timestamp":"` + time.Now().UTC().Format(time.RFC3339Nano) + `","payload":{"id":"` + id + `","cwd":"/tmp/wt-231"}}` + "\n"
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			if got := d.probeSessionID(context.Background(), run, "pro16", d.now(), true); got.id != id {
				t.Fatalf("expected %s discovered over ssh, got %+v", id, got)
			}
		})
	}
}

func TestFreshStartFallbackRebindsSession(t *testing.T) {
	const first, second = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		if name != "rex" {
			return nil, nil, nil
		}
		switch {
		case args[0] == "ls":
			return []byte(`{"sessions":[{"session_id":"sess-231","label":"dispatch-dispatch"}]}`), nil, nil
		case args[0] == "window" && args[1] == "new":
			return []byte(`{"window_id":"win-r","block_id":"blk-r"}`), nil, nil
		case args[0] == "block" && args[1] == "call" && args[4] == "process":
			return []byte(`{"running":true}`), nil, nil
		case args[0] == "block" && args[1] == "call":
			return []byte(`{"records":[{"state":"working","app":"agy"}]}`), nil, nil
		}
		return nil, nil, nil
	})
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	d.recovery.nowFn = func() time.Time { return now }
	run := newLifecycleRun(t, st, "run-rebind", model.RunParked)
	run.Harness, run.HarnessSessionID, run.RexBlockID = "agy", first, ""
	_, _ = st.UpdateRun(run)
	logPath := filepath.Join(run.RunDir, agyLogFileName)
	write := func(content string) {
		if err := os.WriteFile(logPath, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("Created conversation " + first + "\n")
	if _, err := d.ResumeRun(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	write("Created conversation " + first + "\nCreated conversation " + second + "\n")
	_ = d.PollStatuses(context.Background())
	if got, _ := st.GetRun(run.ID); got.HarnessSessionID != second {
		t.Fatalf("expected the fallback session bound, got %q", got.HarnessSessionID)
	}
	write("Created conversation " + first + "\n")
	now = now.Add(time.Hour)
	_ = d.PollStatuses(context.Background())
	if got, _ := st.GetRun(run.ID); got.HarnessSessionID != second {
		t.Fatalf("expected the session to stay fixed once settled, got %q", got.HarnessSessionID)
	}
}
