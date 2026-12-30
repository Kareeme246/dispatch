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

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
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

func TestDaemonPriorityQueueAndResourceBlocking(t *testing.T) {
	var stateMu sync.Mutex
	hostVerdict := "saturated"
	hostCPU := 95.0
	hostMem := 92.0
	blockStatus := map[string]string{}
	blockSeq := 0

	cfg, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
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
		Source:   "github",
		IssueID:  "10",
		Harness:  "claude",
		Priority: model.PriorityLow,
	})
	if err != nil {
		t.Fatalf("dispatch low run: %v", err)
	}
	critRun, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project:  "dispatch",
		Source:   "github",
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

	_, st, runner, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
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
		Source:  "github",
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

	_, st, runner, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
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
		Source:  "github",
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
		Source:  "github",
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
		return c.Name == "rex" && len(c.Args) >= 3 && c.Args[0] == "block" && c.Args[1] == "close" && c.Args[2] == "blk-99"
	}) {
		t.Fatalf("expected rex block close on active cancel")
	}

	stateMu.Lock()
	failWindowOpen = true
	stateMu.Unlock()

	failRun, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project: "dispatch",
		Source:  "github",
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
	cfg, _, runner, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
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
		Source:  "github",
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

func TestReprioritizeOnlyWhileQueued(t *testing.T) {
	_, st, _, d := setupTestEnv(t, nil)
	run, err := st.CreateRun(model.Run{Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: "run-1", Project: "dispatch", Status: model.RunQueued, Priority: model.PriorityLow})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if got, err := d.ReprioritizeRun(ctx, run.ID, model.PriorityHigh); err != nil || got.Priority != model.PriorityHigh {
		t.Fatalf("expected high priority, got %+v err=%v", got, err)
	}
	run.Status = model.RunWorking
	if _, err := st.UpdateRun(run); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ReprioritizeRun(ctx, run.ID, model.PriorityCritical); err == nil {
		t.Fatal("expected an error for a run that already started")
	}
}

func TestLavishBoardBlocksTheRunOnce(t *testing.T) {
	const boardURL = "http://127.0.0.1:4387/session/design-xyz"
	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		switch call := joinedCall(name, args); {
		case strings.HasPrefix(call, "rex block call") && strings.HasSuffix(call, "program_status"):
			return []byte(`{"records":[{"state":"working","app":"claude","msg":"polling lavish","updated_at":"2026-12-11T17:12:00Z"}]}`), nil, nil
		case strings.HasPrefix(call, "rex capture"):
			return []byte("Lavish session started: " + boardURL + "\nWaiting for review...\n"), nil, nil
		}
		return nil, nil, nil
	})
	run := newLifecycleRun(t, st, "run-lavish", model.RunWorking)
	run.Task, run.DesignHook = model.TaskDesign, "lavish-axi"
	if _, err := st.UpdateRun(run); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := d.PollStatuses(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := st.GetRun(run.ID)
	boards := 0
	for _, typ := range eventTypes(t, st, got) {
		if typ == "lavish.board" {
			boards++
		}
	}
	if boards != 1 || len(got.Actions) == 0 {
		t.Fatalf("expected one board event and an open board action, got %d %+v", boards, got.Actions)
	}
}

func TestDaemonStructuredDebugTelemetry(t *testing.T) {
	var stateMu sync.Mutex
	failOpenWindow := false

	cfg, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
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
		Source:  "github",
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
		"prompt.render",
		"harness.build_cmd",
		"rex.ensure_session",
		"rex.open_window",
		"provision.started",
		"lifecycle.delivered",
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
		Source:  "github",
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
