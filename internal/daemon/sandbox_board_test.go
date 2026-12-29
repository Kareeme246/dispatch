package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/sandbox"
	"github.com/Kareeme246/dispatch/internal/sandboxboard"
)

type pipeTestStream struct {
	r    *io.PipeReader
	w    *io.PipeWriter
	done chan struct{}
	once sync.Once
}

func (s *pipeTestStream) Read(p []byte) (int, error)  { return s.r.Read(p) }
func (s *pipeTestStream) Write(p []byte) (int, error) { return s.w.Write(p) }
func (s *pipeTestStream) Close() error {
	s.once.Do(func() {
		_ = s.w.Close()
		_ = s.r.Close()
		close(s.done)
	})
	return nil
}
func (s *pipeTestStream) Wait() error {
	<-s.done
	return nil
}

type fakeBoardRunner struct {
	mu    sync.Mutex
	calls [][]string
}

func (f *fakeBoardRunner) LookPath() (string, error) { return "/usr/local/bin/lavish-axi", nil }

func (f *fakeBoardRunner) Run(_ context.Context, env []string, _ io.Reader, args ...string) (string, string, int, error) {
	f.mu.Lock()
	f.calls = append(f.calls, append([]string(nil), args...))
	f.mu.Unlock()
	var port string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "LAVISH_AXI_PORT="); ok {
			port = v
		}
	}
	if len(args) > 0 && args[0] == "stop" {
		return "", "", 0, nil
	}
	return "url: http://127.0.0.1:" + port + "/session/live1\nfile: " + args[0] + "\n", "", 0, nil
}

func TestSandboxedRunOpensLiveBoardViaBridgeAndRejectsSpoofedURLs(t *testing.T) {
	m := newSandboxedMachine(t, nil)

	hostToBoxR, hostToBoxW := io.Pipe()
	boxToHostR, boxToHostW := io.Pipe()
	streamReady := make(chan struct{}, 1)

	m.boxes.with(func() {
		m.boxes.artifacts["design.html"] = "<!doctype html><h1>Plan</h1>"
		m.boxes.onStream = func(_ context.Context, _ string, _ ...string) (sandbox.Stream, error) {
			select {
			case streamReady <- struct{}{}:
			default:
			}
			return &pipeTestStream{r: boxToHostR, w: hostToBoxW, done: make(chan struct{})}, nil
		}
	})

	fakeLavish := &fakeBoardRunner{}
	origReady := m.ready
	m.ready = func(d *Daemon) {
		origReady(d)
		d.boards.manager = sandboxboard.NewManager(sandboxboard.Options{
			StateDir: filepath.Join(d.cfg.BaseDir, "sandbox-lavish"),
			Runner:   fakeLavish,
			DetectTailscale: func(context.Context) (sandboxboard.TailscaleNet, bool) {
				return sandboxboard.TailscaleNet{}, false
			},
		})
	}
	m.start()

	m.queue("run-board", func(run *model.Run) {
		run.Task = model.TaskDesign
		run.DesignHook = lavishHook
	})
	m.waitFor("run-board", model.RunWorking)

	select {
	case <-streamReady:
	case <-time.After(5 * time.Second):
		t.Fatal("sandbox board bridge stream never started")
	}

	req := `{"type":"req","id":1,"args":["/home/agent/dispatch/run/artifacts/design.html"],"cwd":"/home/agent/dispatch/repo"}` + "\n"
	if _, err := io.WriteString(boxToHostW, req); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(hostToBoxR).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		ExitCode int    `json:"exit_code"`
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
	}
	if err := json.Unmarshal([]byte(line), &resp); err != nil {
		t.Fatalf("unmarshal bridge response: %v (%q)", err, line)
	}
	if resp.ExitCode != 0 {
		t.Fatalf("bridge open failed: code=%d stderr=%q stdout=%q", resp.ExitCode, resp.Stderr, resp.Stdout)
	}
	wantURL := m.d.boards.manager.PublicOrigin() + "/session/live1"
	if !strings.Contains(resp.Stdout, wantURL) {
		t.Fatalf("expected strict-CSP proxy URL %q in %q", wantURL, resp.Stdout)
	}

	eventually(t, "board URL recorded on run", func() bool {
		return m.run("run-board").Sandbox.BoardURL == wantURL
	}, func() string { return m.run("run-board").Sandbox.BoardURL })

	ctx := context.Background()
	run := m.run("run-board")
	if got := m.d.runBoardURL(ctx, run); got != wantURL {
		t.Fatalf("runBoardURL = %q, want %q", got, wantURL)
	}
	fwd, err := m.d.ForwardRun(ctx, ipc.ForwardRunParams{ID: "run-board"})
	if err != nil || fwd.URL != wantURL {
		t.Fatalf("ForwardRun for host-managed board: %+v err=%v", fwd, err)
	}
	if _, err := m.d.ForwardRun(ctx, ipc.ForwardRunParams{ID: "run-board", Target: "http://127.0.0.1:9999"}); err == nil {
		t.Fatal("arbitrary port forward on sandboxed run should remain refused")
	}

	opened, err := m.d.openSandboxBoard(ctx, ipc.SandboxBoardParams{ID: "run-board", File: "design.html"})
	if err != nil || opened.URL != wantURL {
		t.Fatalf("openSandboxBoard = %+v, err=%v", opened, err)
	}

	if _, err := m.d.SuspendRun(ctx, "run-board"); err != nil {
		t.Fatal(err)
	}
	if stopped := m.run("run-board"); stopped.Sandbox.BoardURL != "" {
		t.Fatalf("expected BoardURL cleared on stop, got %q", stopped.Sandbox.BoardURL)
	}
	if err := m.d.copyFilesIntoSandbox(ctx, "run-board", map[string]sandbox.File{
		"dispatch/run/lavish-inbox/a.txt": {Data: []byte("hi"), Mode: 0o644},
	}); err == nil {
		t.Fatal("copyFilesIntoSandbox should fail when sandbox is not running")
	}
	if _, err := os.Stat(filepath.Join(run.ArtifactDir, "board-url.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recordSandboxBoardURL should not write host board-url.txt: err=%v", err)
	}
}

func TestRecordSandboxBoardURLDoesNotResurrectInactiveRun(t *testing.T) {
	m := newSandboxedMachine(t, nil)
	m.start()

	m.queue("run-suspend", func(run *model.Run) {
		run.Task = model.TaskDesign
		run.DesignHook = lavishHook
	})
	m.waitFor("run-suspend", model.RunWorking)

	if _, err := m.d.SuspendRun(context.Background(), "run-suspend"); err != nil {
		t.Fatal(err)
	}
	m.d.recordSandboxBoardURL("run-suspend", "http://127.0.0.1:4387/session/late")
	after := m.run("run-suspend")
	if after.Status != model.RunParked {
		t.Fatalf("inactive run was resurrected to %s", after.Status)
	}
	if after.Sandbox.BoardURL != "" {
		t.Fatalf("inactive run recorded BoardURL %q", after.Sandbox.BoardURL)
	}
}

func TestResumeInSandboxStartsBoardBridgeImmediately(t *testing.T) {
	m := newSandboxedMachine(t, nil)

	streamCount := 0
	var streamMu sync.Mutex
	resumedStream := make(chan struct{}, 2)

	m.boxes.with(func() {
		m.boxes.onStream = func(ctx context.Context, _ string, _ ...string) (sandbox.Stream, error) {
			streamMu.Lock()
			streamCount++
			n := streamCount
			streamMu.Unlock()
			if n >= 2 {
				select {
				case resumedStream <- struct{}{}:
				default:
				}
			}
			return newIdleFakeStream(ctx), nil
		}
	})
	m.start()

	m.queue("run-resume-bridge", func(run *model.Run) {
		run.Task = model.TaskDesign
		run.DesignHook = lavishHook
	})
	m.waitFor("run-resume-bridge", model.RunWorking)

	eventually(t, "initial bridge stream", func() bool {
		streamMu.Lock()
		defer streamMu.Unlock()
		return streamCount >= 1
	}, func() string { return "stream not started" })

	if _, err := m.d.SuspendRun(context.Background(), "run-resume-bridge"); err != nil {
		t.Fatal(err)
	}
	m.waitFor("run-resume-bridge", model.RunParked)

	if _, err := m.d.ResumeRun(context.Background(), "run-resume-bridge"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-resumedStream:
	case <-time.After(3 * time.Second):
		t.Fatal("board bridge did not start immediately after resume")
	}
}

func TestOpenSandboxBoardMirrorRejectsFileWhenServerOffline(t *testing.T) {
	_, st, _, d := setupTestEnv(t, nil)
	cachedURL := "http://pro16.tailnet.ts.net:4391/session/cached1"
	run := model.Run{
		ID:           "run-mirror-offline",
		Project:      "app",
		Owner:        "pro16",
		AssignedHost: "pro16",
		RexHost:      "pro16",
		Status:       model.RunWorking,
		Sandbox:      model.RunSandbox{Provider: model.SandboxDocker, Running: true},
		Actions: []model.RunAction{
			{Kind: model.ActionOpenBoard, Label: "open board", URL: cachedURL},
		},
	}
	if _, err := st.CreateRun(run); err != nil {
		t.Fatal(err)
	}

	if _, err := d.openSandboxBoard(context.Background(), ipc.SandboxBoardParams{
		ID:   run.ID,
		File: "other.html",
	}); err == nil {
		t.Fatal("expected offline error when mirror openSandboxBoard specifies a file")
	}

	res, err := d.openSandboxBoard(context.Background(), ipc.SandboxBoardParams{ID: run.ID})
	if err != nil || res.URL != cachedURL {
		t.Fatalf("openSandboxBoard without file on offline mirror: res=%+v err=%v", res, err)
	}
}

func TestReachableURLReturnsTailnetBoardDirectly(t *testing.T) {
	_, _, _, d := setupTestEnv(t, nil)
	remoteRun := model.Run{
		ID:           "run-remote",
		AssignedHost: "pro16",
		RexHost:      "pro16",
		Sandbox:      model.RunSandbox{Provider: model.SandboxDocker},
	}
	tailnetURL := "http://pro16.tailnet.ts.net:4391/session/s1"
	got, err := d.reachableURL(context.Background(), remoteRun, tailnetURL)
	if err != nil {
		t.Fatalf("reachableURL tailnet: %v", err)
	}
	if got != tailnetURL {
		t.Fatalf("got %q, want %q", got, tailnetURL)
	}
}

type blockingCloseStream struct {
	ctx          context.Context
	cancel       context.CancelFunc
	releaseClose <-chan struct{}
	closeStarted chan struct{}
	once         sync.Once
}

func (s *blockingCloseStream) Read([]byte) (int, error) {
	<-s.ctx.Done()
	return 0, io.EOF
}

func (s *blockingCloseStream) Write(p []byte) (int, error) { return len(p), nil }

func (s *blockingCloseStream) Close() error {
	s.once.Do(func() {
		close(s.closeStarted)
		s.cancel()
	})
	<-s.releaseClose
	return nil
}

func (s *blockingCloseStream) Wait() error {
	<-s.ctx.Done()
	return nil
}

func TestStopSandboxBoardBridgeAllowsImmediateRestartWhileOldStreamCloses(t *testing.T) {
	m := newSandboxedMachine(t, nil)

	releaseOldClose := make(chan struct{})
	oldCloseStarted := make(chan struct{})
	firstStarted := make(chan struct{}, 1)
	secondStarted := make(chan struct{}, 1)
	var mu sync.Mutex
	calls := 0

	m.boxes.with(func() {
		m.boxes.onStream = func(ctx context.Context, _ string, _ ...string) (sandbox.Stream, error) {
			mu.Lock()
			calls++
			n := calls
			mu.Unlock()
			if n == 1 {
				c, cancel := context.WithCancel(ctx)
				select {
				case firstStarted <- struct{}{}:
				default:
				}
				return &blockingCloseStream{
					ctx:          c,
					cancel:       cancel,
					releaseClose: releaseOldClose,
					closeStarted: oldCloseStarted,
				}, nil
			}
			select {
			case secondStarted <- struct{}{}:
			default:
			}
			return newIdleFakeStream(ctx), nil
		}
	})
	m.start()
	var releaseOnce sync.Once
	releaseOld := func() { releaseOnce.Do(func() { close(releaseOldClose) }) }
	t.Cleanup(releaseOld)

	m.queue("run-rapid-resume", func(run *model.Run) {
		run.Task = model.TaskDesign
		run.DesignHook = lavishHook
	})
	m.waitFor("run-rapid-resume", model.RunWorking)

	select {
	case <-firstStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("first bridge stream never started")
	}

	m.d.stopSandboxBoardBridge("run-rapid-resume")
	select {
	case <-oldCloseStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("old bridge stream Close was not triggered")
	}

	m.d.ensureSandboxBoardBridge(m.run("run-rapid-resume"))
	select {
	case <-secondStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("new bridge did not start while old stream was still closing")
	}

	releaseOld()
	time.Sleep(50 * time.Millisecond)

	m.d.boards.mu.Lock()
	_, active := m.d.boards.bridges["run-rapid-resume"]
	m.d.boards.mu.Unlock()
	if !active {
		t.Fatal("exiting old bridge removed the new bridge entry from the map")
	}

	m.d.closeSandboxBoards()
	m.d.ensureSandboxBoardBridge(m.run("run-rapid-resume"))
	m.d.boards.mu.Lock()
	countAfterClose := len(m.d.boards.bridges)
	m.d.boards.mu.Unlock()
	if countAfterClose != 0 {
		t.Fatalf("expected no bridges started after closeSandboxBoards, got %d", countAfterClose)
	}
}

type perFileBoardRunner struct{}

func (perFileBoardRunner) LookPath() (string, error) { return "/usr/local/bin/lavish-axi", nil }

func (perFileBoardRunner) Run(_ context.Context, env []string, _ io.Reader, args ...string) (string, string, int, error) {
	var port string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "LAVISH_AXI_PORT="); ok {
			port = v
		}
	}
	if len(args) > 0 && args[0] == "stop" {
		return "", "", 0, nil
	}
	key := strings.TrimSuffix(filepath.Base(args[0]), ".html")
	return "url: http://127.0.0.1:" + port + "/session/" + key + "\n", "", 0, nil
}

func TestOpenSandboxBoardDoesNotMutateBoardURLOrBlockWorkingRun(t *testing.T) {
	m := newSandboxedMachine(t, nil)
	m.boxes.with(func() {
		m.boxes.artifacts["design.html"] = "<!doctype html><h1>Design</h1>"
		m.boxes.artifacts["other.html"] = "<!doctype html><h1>Other</h1>"
	})
	origReady := m.ready
	m.ready = func(d *Daemon) {
		origReady(d)
		d.boards.manager = sandboxboard.NewManager(sandboxboard.Options{
			StateDir: filepath.Join(d.cfg.BaseDir, "sandbox-lavish"),
			Runner:   perFileBoardRunner{},
			DetectTailscale: func(context.Context) (sandboxboard.TailscaleNet, bool) {
				return sandboxboard.TailscaleNet{}, false
			},
		})
	}
	m.start()

	m.queue("run-open-only", func(run *model.Run) {
		run.Task = model.TaskImplement
	})
	m.waitFor("run-open-only", model.RunWorking)

	ctx := context.Background()
	res, err := m.d.openSandboxBoard(ctx, ipc.SandboxBoardParams{ID: "run-open-only", File: "other.html"})
	if err != nil {
		t.Fatalf("openSandboxBoard: %v", err)
	}
	wantOther := m.d.boards.manager.PublicOrigin() + "/session/other"
	if res.URL != wantOther {
		t.Fatalf("got %q, want %q", res.URL, wantOther)
	}
	if got := m.run("run-open-only").Sandbox.BoardURL; got != "" {
		t.Fatalf("openSandboxBoard mutated empty BoardURL to %q", got)
	}
	if err := m.d.pollStatuses(ctx, true); err != nil {
		t.Fatal(err)
	}
	if status := m.run("run-open-only").Status; status != model.RunWorking {
		t.Fatalf("working run flipped to %s after openSandboxBoard", status)
	}

	liveURL := m.d.boards.manager.PublicOrigin() + "/session/design"
	m.d.recordSandboxBoardURL("run-open-only", liveURL)
	res2, err := m.d.openSandboxBoard(ctx, ipc.SandboxBoardParams{ID: "run-open-only", File: "other.html"})
	if err != nil {
		t.Fatalf("openSandboxBoard with live board: %v", err)
	}
	if res2.URL != wantOther {
		t.Fatalf("got %q, want %q", res2.URL, wantOther)
	}
	if got := m.run("run-open-only").Sandbox.BoardURL; got != liveURL {
		t.Fatalf("openSandboxBoard clobbered live BoardURL: got %q, want %q", got, liveURL)
	}
}

func TestResumeActiveSandboxedRunClearsStaleBridgeOnRestart(t *testing.T) {
	m := newSandboxedMachine(t, nil)

	releaseOldClose := make(chan struct{})
	oldCloseStarted := make(chan struct{})
	firstStarted := make(chan struct{}, 1)
	secondStarted := make(chan struct{}, 1)
	var mu sync.Mutex
	calls := 0

	m.boxes.with(func() {
		m.boxes.onStream = func(ctx context.Context, _ string, _ ...string) (sandbox.Stream, error) {
			mu.Lock()
			calls++
			n := calls
			mu.Unlock()
			if n == 1 {
				c, cancel := context.WithCancel(ctx)
				select {
				case firstStarted <- struct{}{}:
				default:
				}
				return &blockingCloseStream{
					ctx:          c,
					cancel:       cancel,
					releaseClose: releaseOldClose,
					closeStarted: oldCloseStarted,
				}, nil
			}
			select {
			case secondStarted <- struct{}{}:
			default:
			}
			return newIdleFakeStream(ctx), nil
		}
	})
	m.start()
	var releaseOnce sync.Once
	releaseOld := func() { releaseOnce.Do(func() { close(releaseOldClose) }) }
	t.Cleanup(releaseOld)

	m.queue("run-active-resume", func(run *model.Run) {
		run.Task = model.TaskDesign
		run.DesignHook = lavishHook
	})
	activeRun := m.waitFor("run-active-resume", model.RunWorking)

	select {
	case <-firstStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("initial bridge stream never started")
	}

	m.tools.set(func() { delete(m.tools.blocks, activeRun.RexBlockID) })
	if _, err := m.d.ResumeRun(context.Background(), "run-active-resume"); err != nil {
		t.Fatalf("ResumeRun on active run: %v", err)
	}

	select {
	case <-oldCloseStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("box.restart did not stop the previous bridge")
	}
	select {
	case <-secondStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("new bridge did not start immediately when resuming an active run")
	}
	releaseOld()
}
