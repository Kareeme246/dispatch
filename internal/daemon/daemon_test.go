package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

type runnerCall struct {
	Dir  string
	Name string
	Args []string
}

type fakeRunner struct {
	mu    sync.Mutex
	calls []runnerCall
	fn    func(dir string, name string, args []string) ([]byte, []byte, error)
}

func (f *fakeRunner) Run(_ context.Context, dir string, name string, args ...string) ([]byte, []byte, error) {
	cp := make([]string, len(args))
	copy(cp, args)
	f.mu.Lock()
	f.calls = append(f.calls, runnerCall{Dir: dir, Name: name, Args: cp})
	fn := f.fn
	f.mu.Unlock()
	if fn != nil {
		return fn(dir, name, cp)
	}
	return nil, nil, nil
}

func (f *fakeRunner) LookPath(file string) (string, error) {
	return "/usr/local/bin/" + file, nil
}

func (f *fakeRunner) hasCall(match func(runnerCall) bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if match(c) {
			return true
		}
	}
	return false
}

func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "disp-d-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(dir)
	})
	return dir
}

func setupTestEnv(t *testing.T, fn func(dir, name string, args []string) ([]byte, []byte, error)) (*config.Config, *store.Store, *fakeRunner, *Daemon) {
	t.Helper()
	dir := shortTempDir(t)
	cfg := config.DefaultConfig(dir)
	cfg.Scheduler.PollInterval = "1h"
	cfg.Scheduler.StatusPollInterval = "1h"
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatalf("ensure dirs: %v", err)
	}
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		_ = st.Close()
	})
	_, err = st.UpsertProject(model.Project{
		Name:      "dispatch",
		LocalPath: filepath.Join(dir, "repo"),
		Owner:     "acme",
		Repo:      "dispatch",
		GitHost:   "github.com",
	})
	if err != nil {
		t.Fatalf("upsert project: %v", err)
	}
	runner := &fakeRunner{fn: fn}
	d := New(cfg, st, runner)
	return cfg, st, runner, d
}

func TestDaemonPriorityQueueAndResourceBlocking(t *testing.T) {
	var stateMu sync.Mutex
	hostVerdict := "saturated"
	hostCPU := 95.0
	hostMem := 92.0
	blockStatus := map[string]string{}
	blockSeq := 0

	cfg, st, _, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		switch name {
		case "resource-monitor-axi":
			stateMu.Lock()
			v, c, m := hostVerdict, hostCPU, hostMem
			stateMu.Unlock()
			snap := model.ResourceSnapshot{
				Local: &model.HostMetrics{
					Host:    "workstation.local",
					Alias:   "local",
					IsLocal: true,
					Verdict: v,
					CPUPct:  c,
					MemPct:  m,
				},
			}
			b, _ := json.Marshal(snap)
			return b, nil, nil
		case "treehouse":
			if len(args) > 0 && args[0] == "get" {
				stateMu.Lock()
				blockSeq++
				idx := blockSeq
				stateMu.Unlock()
				return []byte(fmt.Sprintf(`{"path":"/tmp/wt-%d","branch":"dispatch/issue-%d"}`, idx, idx)), nil, nil
			}
			return nil, nil, nil
		case "rex":
			if len(args) > 0 && args[0] == "hosts" {
				return []byte(`{"hosts":[]}`), nil, nil
			}
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[]}`), nil, nil
			}
			if len(args) > 0 && args[0] == "new" {
				return []byte(`{"session_id":"sess-1"}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				stateMu.Lock()
				id := fmt.Sprintf("blk-%d", blockSeq)
				blockStatus[id] = "working"
				stateMu.Unlock()
				return []byte(fmt.Sprintf(`{"window_id":"win-%d","block_id":"%s"}`, blockSeq, id)), nil, nil
			}
			if len(args) >= 5 && args[0] == "block" && args[1] == "call" && args[4] == "program_status" {
				bid := args[3]
				stateMu.Lock()
				stVal := blockStatus[bid]
				stateMu.Unlock()
				return []byte(fmt.Sprintf(`{"records":[{"state":"%s","app":"claude","msg":"state=%s","updated_at":"2026-12-11T17:10:00Z"}]}`, stVal, stVal)), nil, nil
			}
		}
		return nil, nil, nil
	})
	cfg.Scheduler.MaxConcurrentPerHost = 1

	ctx := context.Background()
	lowRun, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project:  "dispatch",
		IssueID:  "10",
		Harness:  "claude",
		Priority: model.PriorityLow,
	})
	if err != nil {
		t.Fatalf("dispatch low run: %v", err)
	}
	critRun, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project:  "dispatch",
		IssueID:  "11",
		Harness:  "claude",
		Priority: model.PriorityCritical,
	})
	if err != nil {
		t.Fatalf("dispatch critical run: %v", err)
	}

	if err := d.TickScheduler(ctx); err != nil {
		t.Fatalf("tick while saturated: %v", err)
	}

	gotLow, _ := st.GetRun(lowRun.ID)
	gotCrit, _ := st.GetRun(critRun.ID)
	if gotLow.Status != model.RunQueued || !strings.HasPrefix(gotLow.StatusMsg, "queued: ") {
		t.Fatalf("expected low run queued with reason, got status=%s msg=%q", gotLow.Status, gotLow.StatusMsg)
	}
	if gotCrit.Status != model.RunQueued || !strings.HasPrefix(gotCrit.StatusMsg, "queued: ") {
		t.Fatalf("expected critical run queued with reason, got status=%s msg=%q", gotCrit.Status, gotCrit.StatusMsg)
	}

	stateMu.Lock()
	hostVerdict = "free"
	hostCPU = 18.0
	hostMem = 40.0
	stateMu.Unlock()

	if err := d.TickScheduler(ctx); err != nil {
		t.Fatalf("tick when free: %v", err)
	}

	gotCrit, _ = st.GetRun(critRun.ID)
	gotLow, _ = st.GetRun(lowRun.ID)
	if gotCrit.Status != model.RunWorking || gotCrit.AssignedHost != "local" {
		t.Fatalf("expected critical run dispatched first, got status=%s host=%s", gotCrit.Status, gotCrit.AssignedHost)
	}
	if gotLow.Status != model.RunQueued || !strings.Contains(gotLow.StatusMsg, "max concurrency") {
		t.Fatalf("expected low run blocked by concurrency, got status=%s msg=%q", gotLow.Status, gotLow.StatusMsg)
	}

	stateMu.Lock()
	blockStatus[gotCrit.RexBlockID] = "finished"
	stateMu.Unlock()

	if err := d.PollStatuses(ctx); err != nil {
		t.Fatalf("poll statuses: %v", err)
	}
	gotCrit, _ = st.GetRun(critRun.ID)
	if gotCrit.Status != model.RunFinished || gotCrit.FinishedAt == nil {
		t.Fatalf("expected critical run finished, got %+v", gotCrit)
	}

	if err := d.TickScheduler(ctx); err != nil {
		t.Fatalf("tick after critical finished: %v", err)
	}
	gotLow, _ = st.GetRun(lowRun.ID)
	if gotLow.Status != model.RunWorking {
		t.Fatalf("expected low run promoted after slot freed, got status=%s msg=%q", gotLow.Status, gotLow.StatusMsg)
	}
}

func TestDaemonOSC7501StatusTransitionsEventsArtifactsAndCleanup(t *testing.T) {
	var stateMu sync.Mutex
	oscState := "working"
	oscMsg := "editing files"

	_, st, runner, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		switch name {
		case "gh-axi":
			return []byte("# Issue #42: Build scheduler\n- State: open\n- Author: acme\n\n## Description\n\nImplement queue scheduler.\n"), nil, nil
		case "resource-monitor-axi":
			return []byte(`{"local":{"host":"workstation.local","alias":"local","verdict":"free","cpuPct":12,"memPct":35}}`), nil, nil
		case "treehouse":
			if len(args) > 0 && args[0] == "get" {
				return []byte(`{"path":"/tmp/wt-42","branch":"dispatch/42-abcd"}`), nil, nil
			}
			if len(args) > 0 && args[0] == "return" {
				return nil, nil, nil
			}
		case "rex":
			if len(args) > 0 && args[0] == "hosts" {
				return []byte(`{"hosts":[]}`), nil, nil
			}
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[{"session_id":"sess-disp","label":"dispatch-dispatch"}]}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				return []byte(`{"window_id":"win-42","block_id":"blk-42"}`), nil, nil
			}
			if len(args) >= 5 && args[0] == "block" && args[1] == "call" && args[4] == "program_status" {
				stateMu.Lock()
				s, m := oscState, oscMsg
				stateMu.Unlock()
				return []byte(fmt.Sprintf(`{"records":[{"state":"%s","app":"claude","msg":"%s","updated_at":"2026-12-11T17:12:00Z"}]}`, s, m)), nil, nil
			}
		}
		return nil, nil, nil
	})

	ctx := context.Background()
	run, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project: "dispatch",
		IssueID: "42",
		Task:    model.TaskDesignImplement,
		Harness: "claude",
	})
	if err != nil {
		t.Fatalf("dispatch run: %v", err)
	}
	if run.DesignHook != "lavish-axi" || run.DeliveryMethod != "adversarial" {
		t.Fatalf("unexpected defaults: design=%q delivery=%q", run.DesignHook, run.DeliveryMethod)
	}
	promptData, err := os.ReadFile(filepath.Join(run.RunDir, "prompt.md"))
	if err != nil || !strings.Contains(string(promptData), "lavish-axi") {
		t.Fatalf("expected prompt.md written with design hook, err=%v", err)
	}

	if err := d.TickScheduler(ctx); err != nil {
		t.Fatalf("tick scheduler: %v", err)
	}

	got, err := st.GetRun(run.ID)
	if err != nil {
		t.Fatalf("get run: %v", err)
	}
	if got.Status != model.RunWorking || got.WorktreePath != "/tmp/wt-42" || got.RexSessionID != "sess-disp" || got.RexWindowID != "win-42" || got.RexBlockID != "blk-42" {
		t.Fatalf("unexpected provisioned run: %+v", got)
	}

	artifactPath := filepath.Join(got.ArtifactDir, "design-board.html")
	if err := os.WriteFile(artifactPath, []byte("<html>board</html>"), 0o644); err != nil {
		t.Fatalf("write artifact: %v", err)
	}

	stateMu.Lock()
	oscState = "blocked"
	oscMsg = "waiting for design approval"
	stateMu.Unlock()

	if err := d.PollStatuses(ctx); err != nil {
		t.Fatalf("poll blocked: %v", err)
	}
	got, _ = st.GetRun(run.ID)
	if got.Status != model.RunBlocked || got.StatusMsg != "waiting for design approval" {
		t.Fatalf("expected blocked status, got %s (%q)", got.Status, got.StatusMsg)
	}

	arts, err := st.ListArtifacts("dispatch", run.ID)
	if err != nil || len(arts) != 1 || arts[0].Kind != "lavish-html" {
		t.Fatalf("expected discovered lavish-html artifact, got %+v err=%v", arts, err)
	}

	stateMu.Lock()
	oscState = "finished"
	oscMsg = "all gates passed"
	stateMu.Unlock()

	if err := d.PollStatuses(ctx); err != nil {
		t.Fatalf("poll finished: %v", err)
	}
	got, _ = st.GetRun(run.ID)
	if got.Status != model.RunFinished || got.FinishedAt == nil {
		t.Fatalf("expected finished run with timestamp, got %+v", got)
	}

	events, err := st.ReadEvents(got.RunDir)
	if err != nil {
		t.Fatalf("read events: %v", err)
	}
	var oscBlocked, oscFinished bool
	for _, ev := range events {
		if ev.Source == "osc7501" && ev.Status == model.RunBlocked {
			oscBlocked = true
		}
		if ev.Source == "osc7501" && ev.Status == model.RunFinished {
			oscFinished = true
		}
	}
	if !oscBlocked || !oscFinished {
		t.Fatalf("expected osc7501 blocked and finished events in events.jsonl, got %+v", events)
	}

	cleaned, err := d.CleanupRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("cleanup run: %v", err)
	}
	if cleaned.WorktreePath != "" {
		t.Fatalf("expected empty worktree path after cleanup, got %q", cleaned.WorktreePath)
	}
	if !runner.hasCall(func(c runnerCall) bool {
		return c.Name == "treehouse" && len(c.Args) >= 2 && c.Args[0] == "return" && c.Args[1] == "/tmp/wt-42"
	}) {
		t.Fatalf("expected treehouse return /tmp/wt-42 call")
	}
}

func TestDaemonCancelAndProvisionRollback(t *testing.T) {
	var stateMu sync.Mutex
	failWindowOpen := false

	_, st, runner, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		switch name {
		case "resource-monitor-axi":
			return []byte(`{"local":{"host":"workstation.local","alias":"local","verdict":"free","cpuPct":10,"memPct":20}}`), nil, nil
		case "treehouse":
			if len(args) > 0 && args[0] == "get" {
				return []byte(`{"path":"/tmp/wt-cancel","branch":"dispatch/99-beef"}`), nil, nil
			}
			return nil, nil, nil
		case "rex":
			if len(args) > 0 && args[0] == "hosts" {
				return []byte(`{"hosts":[]}`), nil, nil
			}
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[{"session_id":"sess-1","label":"dispatch-dispatch"}]}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				stateMu.Lock()
				shouldFail := failWindowOpen
				stateMu.Unlock()
				if shouldFail {
					return nil, []byte("rex daemon error"), errors.New("exit 1")
				}
				return []byte(`{"window_id":"win-99","block_id":"blk-99"}`), nil, nil
			}
			if len(args) > 0 && args[0] == "send-key" {
				return nil, nil, nil
			}
		}
		return nil, nil, nil
	})

	ctx := context.Background()

	queuedRun, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project: "dispatch",
		IssueID: "98",
		Harness: "claude",
	})
	if err != nil {
		t.Fatalf("dispatch queued run: %v", err)
	}
	cancelledQueued, err := d.CancelRun(ctx, queuedRun.ID)
	if err != nil || cancelledQueued.Status != model.RunCancelled || cancelledQueued.FinishedAt == nil {
		t.Fatalf("expected queued run cancelled immediately, got %+v err=%v", cancelledQueued, err)
	}

	activeRun, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project: "dispatch",
		IssueID: "99",
		Harness: "claude",
	})
	if err != nil {
		t.Fatalf("dispatch active run: %v", err)
	}
	if err := d.TickScheduler(ctx); err != nil {
		t.Fatalf("tick scheduler: %v", err)
	}
	cancelledActive, err := d.CancelRun(ctx, activeRun.ID)
	if err != nil || cancelledActive.Status != model.RunCancelled || cancelledActive.FinishedAt == nil {
		t.Fatalf("expected active run cancelled, got %+v err=%v", cancelledActive, err)
	}
	if !runner.hasCall(func(c runnerCall) bool {
		return c.Name == "rex" && len(c.Args) >= 4 && c.Args[0] == "send-key" && c.Args[2] == "blk-99" && c.Args[3] == "ctrl+c"
	}) {
		t.Fatalf("expected rex send-key ctrl+c on active cancel")
	}

	stateMu.Lock()
	failWindowOpen = true
	stateMu.Unlock()

	failRun, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project: "dispatch",
		IssueID: "100",
		Harness: "claude",
	})
	if err != nil {
		t.Fatalf("dispatch fail run: %v", err)
	}
	if err := d.TickScheduler(ctx); err != nil {
		t.Fatalf("tick fail run: %v", err)
	}
	gotFail, _ := st.GetRun(failRun.ID)
	if gotFail.Status != model.RunFailed || gotFail.StatusMsg != "provision failed" || gotFail.ErrorMsg == "" || gotFail.FinishedAt == nil {
		t.Fatalf("expected failed run on provision error, got %+v", gotFail)
	}
	if !runner.hasCall(func(c runnerCall) bool {
		return c.Name == "treehouse" && len(c.Args) >= 2 && c.Args[0] == "return" && c.Args[1] == "/tmp/wt-cancel"
	}) {
		t.Fatalf("expected leased worktree returned on provision failure")
	}
}

func TestDaemonRPCLifecycleAndSubscribe(t *testing.T) {
	cfg, _, runner, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		switch name {
		case "resource-monitor-axi":
			return nil, []byte("not configured"), errors.New("exit 1")
		case "treehouse":
			if len(args) > 0 && args[0] == "get" {
				return []byte(`{"path":"/tmp/wt-live","branch":"dispatch/7-cafe"}`), nil, nil
			}
			return nil, nil, nil
		case "rex":
			if len(args) > 0 && args[0] == "hosts" {
				return []byte(`{"hosts":[]}`), nil, nil
			}
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[]}`), nil, nil
			}
			if len(args) > 0 && args[0] == "new" {
				return []byte(`{"session_id":"sess-live"}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				return []byte(`{"window_id":"win-live","block_id":"blk-live"}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "client" && args[1] == "ls" {
				return []byte(`{"clients":[{"client_id":"cli-1","connection_state":"connected","info":{"kind":"app"}}]}`), nil, nil
			}
			return []byte(`{}`), nil, nil
		}
		return nil, nil, nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- d.Start(ctx)
	}()

	client := ipc.NewClient(cfg.SocketPath())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if client.Ping(ctx) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !client.Ping(ctx) {
		t.Fatalf("daemon did not become ready on %s", cfg.SocketPath())
	}

	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	eventsCh, err := client.Subscribe(subCtx)
	if err != nil {
		t.Fatalf("subscribe failed: %v", err)
	}

	select {
	case ev := <-eventsCh:
		if ev.Type != "snapshot" || ev.Snapshot == nil || !ev.Snapshot.Daemon.Running {
			t.Fatalf("unexpected initial subscribe event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for initial snapshot event")
	}

	started, err := client.StartRun(ctx, model.DispatchRequest{
		Project: "dispatch",
		IssueID: "7",
		Harness: "claude",
	})
	if err != nil {
		t.Fatalf("rpc run.start failed: %v", err)
	}

	sawWorking := false
	waitDeadline := time.After(3 * time.Second)
	for !sawWorking {
		select {
		case ev, ok := <-eventsCh:
			if !ok {
				t.Fatalf("subscribe channel closed unexpectedly")
			}
			if ev.Run != nil && ev.Run.ID == started.ID && ev.Run.Status == model.RunWorking {
				sawWorking = true
			}
		case <-waitDeadline:
			t.Fatalf("timed out waiting for run.updated working event via subscribe")
		}
	}

	snap, err := client.Snapshot(ctx)
	if err != nil {
		t.Fatalf("snapshot rpc: %v", err)
	}
	if snap.ResourceErr == "" {
		t.Fatalf("expected ResourceErr populated from fallback resource-monitor-axi failure")
	}
	if len(snap.Runs) != 1 || snap.Runs[0].Status != model.RunWorking {
		t.Fatalf("unexpected snapshot runs: %+v", snap.Runs)
	}

	if _, err := client.FocusRun(ctx, started.ID, ""); err != nil {
		t.Fatalf("focus rpc: %v", err)
	}
	if !runner.hasCall(func(c runnerCall) bool {
		return c.Name == "rex" && len(c.Args) >= 4 && c.Args[2] == "do" && c.Args[3] == "session.select"
	}) {
		t.Fatalf("expected rex session.select on FocusRun")
	}

	if err := client.Stop(ctx); err != nil {
		t.Fatalf("stop rpc: %v", err)
	}

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("daemon exited with error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("daemon did not shut down after stop rpc")
	}

	if _, err := os.Stat(cfg.SocketPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected socket removed on shutdown, stat err=%v", err)
	}
	if _, err := os.Stat(cfg.PIDPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected pid file removed on shutdown, stat err=%v", err)
	}
}

func TestDaemonRemoteHostDispatchAndReprioritize(t *testing.T) {
	cfg, st, runner, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		switch name {
		case "resource-monitor-axi":
			return []byte(`{"local":{"host":"workstation.local","alias":"local","verdict":"saturated","cpuPct":95,"memPct":90},"hosts":[{"host":"worker1.local","verdict":"free","cpuPct":10,"memPct":25}]}`), nil, nil
		case "ssh":
			joined := strings.Join(args, " ")
			if strings.Contains(joined, "treehouse get") {
				return []byte(`{"path":"/tmp/dev/wt-worker1","branch":"dispatch/55-aaaa"}`), nil, nil
			}
			return nil, nil, nil
		case "rex":
			if len(args) > 0 && args[0] == "hosts" {
				return []byte(`{"hosts":[]}`), nil, nil
			}
			if len(args) >= 3 && args[0] == "-S" && args[1] == "worker1" && args[2] == "ls" {
				return []byte(`{"sessions":[{"session_id":"sess-remote","label":"dispatch-dispatch"}]}`), nil, nil
			}
			if len(args) >= 4 && args[0] == "-S" && args[1] == "worker1" && args[2] == "window" && args[3] == "new" {
				return []byte(`{"window_id":"win-remote","block_id":"blk-remote"}`), nil, nil
			}
		}
		return nil, nil, nil
	})
	cfg.Hosts = []config.HostConfig{
		{Alias: "worker1", Transport: "ssh", SSH: "dev@worker1.local", RexHost: "worker1", ResourceHost: "worker1.local", ProjectsRoot: "~/Projects"},
	}

	ctx := context.Background()
	r1, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project:    "dispatch",
		IssueID:    "55",
		Harness:    "claude",
		TargetHost: "worker1",
		Priority:   model.PriorityLow,
	})
	if err != nil {
		t.Fatalf("dispatch remote run: %v", err)
	}

	reprio, err := d.ReprioritizeRun(ctx, r1.ID, model.PriorityHigh)
	if err != nil || reprio.Priority != model.PriorityHigh {
		t.Fatalf("expected reprioritized to high, got %+v err=%v", reprio, err)
	}

	if err := d.TickScheduler(ctx); err != nil {
		t.Fatalf("tick scheduler remote: %v", err)
	}

	got, _ := st.GetRun(r1.ID)
	if got.Status != model.RunWorking || got.AssignedHost != "worker1" || got.RexHost != "worker1" || got.RexBlockID != "blk-remote" {
		t.Fatalf("unexpected remote run state: %+v", got)
	}

	if !runner.hasCall(func(c runnerCall) bool {
		return c.Name == "ssh" && strings.Contains(strings.Join(c.Args, " "), "base64")
	}) {
		t.Fatalf("expected ssh prompt sync call for remote host")
	}

	if _, err := d.ReprioritizeRun(ctx, r1.ID, model.PriorityCritical); err == nil {
		t.Fatalf("expected error reprioritizing non-queued run")
	}
}

func TestDaemonRemoteLavishAutoOpenAndStatus(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	boardURL := "http://127.0.0.1:4387/session/design-xyz"
	var forwardCalls [][]string
	var forwardMu sync.Mutex

	cfg, st, _, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		switch name {
		case "resource-monitor-axi":
			return []byte(`{"local":{"host":"workstation.local","alias":"local","verdict":"saturated","cpuPct":95,"memPct":90},"hosts":[{"host":"worker1.local","verdict":"free","cpuPct":10,"memPct":25}]}`), nil, nil
		case "ssh":
			joined := strings.Join(args, " ")
			if strings.Contains(joined, "treehouse get") {
				return []byte(`{"path":"/tmp/dev/wt-lavish","branch":"dispatch/88-lav"}`), nil, nil
			}
			return nil, nil, nil
		case "rex":
			if len(args) > 0 && args[0] == "hosts" {
				return []byte(`{"hosts":[]}`), nil, nil
			}
			if len(args) >= 3 && args[0] == "-S" && args[1] == "worker1" && args[2] == "ls" {
				return []byte(`{"sessions":[{"session_id":"sess-rem","label":"dispatch-dispatch"}]}`), nil, nil
			}
			if len(args) >= 4 && args[0] == "-S" && args[1] == "worker1" && args[2] == "window" && args[3] == "new" {
				return []byte(`{"window_id":"win-lav","block_id":"blk-lav"}`), nil, nil
			}
			if len(args) >= 7 && args[0] == "-S" && args[1] == "worker1" && args[2] == "block" && args[3] == "call" && args[6] == "program_status" {
				return []byte(`{"records":[{"state":"working","app":"claude","msg":"polling lavish","updated_at":"2026-12-11T17:12:00Z"}]}`), nil, nil
			}
			if len(args) >= 4 && args[0] == "-S" && args[1] == "worker1" && args[2] == "capture" {
				return []byte("Lavish session started: " + boardURL + "\nWaiting for review...\n"), nil, nil
			}
			if len(args) >= 4 && args[0] == "-S" && args[1] == "worker1" && args[2] == "forward" && args[3] == "open" {
				forwardMu.Lock()
				forwardCalls = append(forwardCalls, append([]string(nil), args...))
				forwardMu.Unlock()
				return []byte("http://127.0.0.1:54387\n"), nil, nil
			}
		}
		return nil, nil, nil
	})
	cfg.Hosts = []config.HostConfig{
		{Alias: "worker1", Transport: "rex", SSH: "dev@worker1.local", RexHost: "worker1", ResourceHost: "worker1.local", ProjectsRoot: "~/Projects"},
	}

	ctx := context.Background()
	run, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project:    "dispatch",
		IssueID:    "88",
		Task:       model.TaskDesign,
		DesignHook: "lavish-axi",
		Harness:    "claude",
		TargetHost: "worker1",
	})
	if err != nil {
		t.Fatalf("dispatch design run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(run.RunDir, "system_prompt.md")); err != nil {
		t.Fatalf("expected system_prompt.md created: %v", err)
	}
	if _, err := os.Stat(filepath.Join(run.RunDir, "task_prompt.md")); err != nil {
		t.Fatalf("expected task_prompt.md created: %v", err)
	}

	if err := d.TickScheduler(ctx); err != nil {
		t.Fatalf("tick scheduler: %v", err)
	}

	if err := d.PollStatuses(ctx); err != nil {
		t.Fatalf("poll statuses 1: %v", err)
	}
	got, _ := st.GetRun(run.ID)
	if got.Status != model.RunBlocked || got.StatusMsg != "awaiting Lavish review: "+boardURL {
		t.Fatalf("expected blocked awaiting Lavish review, got status=%s msg=%q", got.Status, got.StatusMsg)
	}

	if err := d.PollStatuses(ctx); err != nil {
		t.Fatalf("poll statuses 2: %v", err)
	}

	forwardMu.Lock()
	calls := len(forwardCalls)
	var firstCall []string
	if calls > 0 {
		firstCall = forwardCalls[0]
	}
	forwardMu.Unlock()

	if calls != 1 {
		t.Fatalf("expected exactly 1 deduplicated rex forward open call, got %d", calls)
	}
	if len(firstCall) != 5 || firstCall[4] != boardURL {
		t.Fatalf("unexpected forward open args: %v", firstCall)
	}
}

func TestDaemonRexRestartRecoveryAndResumeRun(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var stateMu sync.Mutex
	pollMode := "working"
	var resumedCmd string

	cfg, st, runner, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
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
				if strings.Contains(joined, "--continue") {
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
	if got.Status != model.RunWorking || got.StatusMsg != "reconnecting to rex host..." {
		t.Fatalf("expected run kept alive while unreachable, got status=%s msg=%q", got.Status, got.StatusMsg)
	}

	stateMu.Lock()
	pollMode = "restarted"
	stateMu.Unlock()
	if err := d.PollStatuses(ctx); err != nil {
		t.Fatalf("poll restarted: %v", err)
	}
	got, _ = st.GetRun(run.ID)
	if got.Status != model.RunFailed || got.StatusMsg != "rex server restarted - worktree preserved" || got.WorktreePath != "/tmp/wt-recover" {
		t.Fatalf("expected failed run with preserved worktree after rex restart, got %+v", got)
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
	if !strings.Contains(gotCmd, "--continue") || !strings.Contains(gotCmd, "DISPATCH_RUN_ID=") {
		t.Fatalf("expected resume command with --continue and DISPATCH env, got: %s", gotCmd)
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

func TestDaemonStructuredDebugTelemetry(t *testing.T) {
	var stateMu sync.Mutex
	failOpenWindow := false

	cfg, st, _, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		switch name {
		case "resource-monitor-axi":
			return []byte(`{"local":{"host":"workstation.local","alias":"local","verdict":"free","cpuPct":10,"memPct":20}}`), nil, nil
		case "treehouse":
			if len(args) > 0 && args[0] == "get" {
				return []byte(`{"path":"/tmp/wt-tel","branch":"dispatch/201-tel"}`), nil, nil
			}
			return nil, nil, nil
		case "rex":
			if len(args) > 0 && args[0] == "hosts" {
				return []byte(`{"hosts":[]}`), nil, nil
			}
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[{"session_id":"sess-tel","label":"dispatch-dispatch"}]}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				stateMu.Lock()
				shouldFail := failOpenWindow
				stateMu.Unlock()
				if shouldFail {
					return nil, []byte("rex error"), errors.New("rex window failure")
				}
				return []byte(`{"window_id":"win-tel","block_id":"blk-tel"}`), nil, nil
			}
			if len(args) >= 5 && args[0] == "block" && args[1] == "call" && args[4] == "program_status" {
				return []byte(`{"records":[{"state":"finished","app":"claude","msg":"done","updated_at":"2026-12-14T05:00:00Z"}]}`), nil, nil
			}
		}
		return nil, nil, nil
	})

	ctx := context.Background()
	okRun, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project: "dispatch",
		IssueID: "201",
		Harness: "claude",
	})
	if err != nil {
		t.Fatalf("dispatch ok run: %v", err)
	}
	if err := d.TickScheduler(ctx); err != nil {
		t.Fatalf("tick ok run: %v", err)
	}
	if err := d.PollStatuses(ctx); err != nil {
		t.Fatalf("poll ok run: %v", err)
	}
	if _, err := d.CleanupRun(ctx, okRun.ID); err != nil {
		t.Fatalf("cleanup ok run: %v", err)
	}

	okEntries, err := debuglog.ReadFile(debuglog.RunLogPath(okRun.RunDir), 0)
	if err != nil {
		t.Fatalf("read ok run debug log: %v", err)
	}
	wantOKActions := []string{
		"run.queued",
		"scheduler.select_host",
		"worktree.acquire",
		"prompt.sync",
		"harness.build_cmd",
		"rex.ensure_session",
		"rex.open_window",
		"provision.started",
		"osc7501.transition",
		"worktree.return",
	}
	seenOK := make(map[string]bool)
	for _, e := range okEntries {
		seenOK[e.Action] = true
	}
	for _, action := range wantOKActions {
		if !seenOK[action] {
			t.Errorf("ok run debug.jsonl missing action %q (got %+v)", action, okEntries)
		}
	}

	stateMu.Lock()
	failOpenWindow = true
	stateMu.Unlock()

	failRun, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project: "dispatch",
		IssueID: "202",
		Harness: "claude",
	})
	if err != nil {
		t.Fatalf("dispatch fail run: %v", err)
	}
	if err := d.TickScheduler(ctx); err != nil {
		t.Fatalf("tick fail run: %v", err)
	}
	gotFail, _ := st.GetRun(failRun.ID)
	if gotFail.Status != model.RunFailed {
		t.Fatalf("expected failed run, got %s", gotFail.Status)
	}

	failEntries, err := debuglog.ReadFile(debuglog.RunLogPath(failRun.RunDir), 0)
	if err != nil {
		t.Fatalf("read fail run debug log: %v", err)
	}
	seenFail := make(map[string]bool)
	for _, e := range failEntries {
		seenFail[e.Action] = true
	}
	for _, action := range []string{"worktree.acquire", "rex.open_window", "worktree.rollback", "provision.failed"} {
		if !seenFail[action] {
			t.Errorf("fail run debug.jsonl missing action %q", action)
		}
	}

	daemonEntries, err := debuglog.ReadFile(debuglog.DaemonLogPath(cfg.BaseDir), 0)
	if err != nil {
		t.Fatalf("read daemon.log: %v", err)
	}
	if len(daemonEntries) < len(okEntries)+len(failEntries) {
		t.Fatalf("expected daemon.log to contain all run entries: daemon=%d ok=%d fail=%d", len(daemonEntries), len(okEntries), len(failEntries))
	}
}

func TestDaemonDispatchIdempotencyAndDeduplication(t *testing.T) {
	var stateMu sync.Mutex
	wtGetCount := 0
	windowNewCount := 0

	_, st, _, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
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

	cfg, openedStore, _, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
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

func TestDaemonIdempotentLifecycleOperations(t *testing.T) {
	var stateMu sync.Mutex
	windowNewCalls := 0
	closeCalls := 0
	returnMode := "not_found"

	_, st, _, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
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

func TestFocusRunRecordsTheTabsNewSessionWhenBroughtToTheViewer(t *testing.T) {
	_, st, runner, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		if name != "rex" {
			return nil, nil, nil
		}
		switch {
		case len(args) >= 2 && args[0] == "client" && args[1] == "ls":
			return []byte(`{"clients":[{"client_id":"client:app","connection_state":"connected","info":{"kind":"app"}}]}`), nil, nil
		case len(args) >= 3 && args[2] == "do":
			return nil, []byte("Error: Rex.app is not accepting actions. Turn on Remote Control in its Settings under General."), errors.New("exit 1")
		case len(args) >= 3 && args[0] == "block" && args[1] == "inspect" && args[2] == "block:viewer":
			return []byte(`{"session_id":"session:viewer","block":{"window_id":"window:tui"}}`), nil, nil
		case len(args) >= 3 && args[0] == "block" && args[1] == "inspect":
			return []byte(`{"session_id":"session:agent","block":{"window_id":"window:agent"}}`), nil, nil
		}
		return nil, nil, nil
	})
	run, err := st.CreateRun(model.Run{
		ID:           "run-focus",
		Project:      "dispatch",
		Source:       "github",
		IssueID:      "7",
		Status:       model.RunWorking,
		RexSessionID: "session:agent",
		RexWindowID:  "window:agent",
		RexBlockID:   "block:agent",
		CreatedAt:    time.Now(),
		UpdatedAt:    time.Now(),
	})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}

	res, err := d.FocusRun(context.Background(), run.ID, "block:viewer")
	if err != nil || !res.BroughtToViewer {
		t.Fatalf("expected the tab brought to the viewer, got %+v %v", res, err)
	}
	if !runner.hasCall(func(c runnerCall) bool {
		return c.Name == "rex" && len(c.Args) >= 2 && c.Args[0] == "window" && c.Args[1] == "move"
	}) {
		t.Fatalf("expected rex window move")
	}
	got, err := st.GetRun(run.ID)
	if err != nil {
		t.Fatalf("get run: %v", err)
	}
	if got.RexSessionID != "session:viewer" || got.RexWindowID != "window:agent" {
		t.Fatalf("expected the run to record its new session, got session=%q window=%q", got.RexSessionID, got.RexWindowID)
	}

	if _, err := d.FocusRun(context.Background(), run.ID, ""); err == nil || !strings.Contains(err.Error(), "remote control is off") {
		t.Fatalf("expected the Remote Control error without a viewer block, got %v", err)
	}
}
