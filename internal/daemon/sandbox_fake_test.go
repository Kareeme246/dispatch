package daemon

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/sandbox"
)

const (
	fakeHome     = "/home/agent"
	fakeTerminal = "fake-terminal"
)

type fakeBox struct {
	running  bool
	cloned   bool
	agents   []string
	starts   int
	files    map[string]string
	dirty    int
	unpushed int
	created  time.Time
}

type boxState struct {
	boxes map[string]*fakeBox
}

type fakeSandboxes struct {
	mu        sync.Mutex
	state     boxState
	ops       []string
	fail      map[string]error
	failOnce  map[string]error
	at        func(point string) error
	problem   string
	pushed    bool
	artifacts map[string]string
	blocked   []string
	conv      string
	answer    string
	hold      chan struct{}
	onExec    func(script string)
	onStream  func(ctx context.Context, name string, argv ...string) (sandbox.Stream, error)
}

func newFakeSandboxes() *fakeSandboxes {
	return &fakeSandboxes{state: boxState{boxes: map[string]*fakeBox{}}, fail: map[string]error{}, failOnce: map[string]error{}, artifacts: map[string]string{}}
}

func (s boxState) clone() boxState {
	out := boxState{boxes: map[string]*fakeBox{}}
	for name, b := range s.boxes {
		cp := *b
		cp.agents, cp.files = slices.Clone(b.agents), maps.Clone(b.files)
		out.boxes[name] = &cp
	}
	return out
}

func (f *fakeSandboxes) with(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *fakeSandboxes) step(op, name string) error {
	f.ops = append(f.ops, op+" "+name)
	if err := f.failOnce[op]; err != nil {
		delete(f.failOnce, op)
		return err
	}
	if err := f.fail[op]; err != nil {
		return err
	}
	return f.reach(op)
}

func (f *fakeSandboxes) reach(point string) error {
	if f.at != nil {
		return f.at(point)
	}
	return nil
}

func (f *fakeSandboxes) count(op string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, done := range f.ops {
		if strings.HasPrefix(done, op+" ") {
			n++
		}
	}
	return n
}

func (f *fakeSandboxes) one(t *testing.T) fakeBox {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.state.boxes) != 1 {
		t.Fatalf("there are %d sandboxes: %v", len(f.state.boxes), f.ops)
	}
	for _, b := range f.state.boxes {
		return *b
	}
	return fakeBox{}
}

func (f *fakeSandboxes) Check(context.Context, string) []sandbox.CheckResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.problem != "" {
		return []sandbox.CheckResult{{ID: "tool", Message: f.problem, Fix: "run 'fix it'"}}
	}
	return []sandbox.CheckResult{{ID: "tool", OK: true, Message: "ok"}}
}

func (f *fakeSandboxes) Restart(_ context.Context, spec sandbox.Spec) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.step("restart", spec.Name); err != nil {
		return err
	}
	b := f.state.boxes[spec.Name]
	if b == nil {
		if spec.MustExist {
			return sandbox.ErrGone
		}
		b = &fakeBox{files: map[string]string{}, created: time.Now()}
		f.state.boxes[spec.Name] = b
	}
	b.agents, b.running = nil, true
	return f.reach("restarted")
}

func (f *fakeSandboxes) Exec(ctx context.Context, name string, stdin io.Reader, argv ...string) ([]byte, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b := f.state.boxes[name]
	if b == nil || !b.running {
		return nil, 1, errors.New("the sandbox does not run")
	}
	if argv[0] == "rm" {
		delete(b.files, "dispatch/run/launch.sh")
		return nil, 0, nil
	}
	if strings.HasSuffix(argv[1], "/launch.sh") {
		return []byte(f.answer), 0, nil
	}
	script := argv[2]
	if f.onExec != nil {
		f.onExec(script)
	}
	switch {
	case strings.Contains(script, "git clone"):
		if err := f.step("clone", name); err != nil {
			return nil, 1, err
		}
		if !b.cloned && argv[len(argv)-1] == "pushed" && !f.pushed {
			return nil, 3, errors.New("the branch was never pushed to GitHub")
		}
		b.cloned = true
		return []byte(fakeHome + "\n"), 0, f.reach("cloned")
	case stdin != nil:
		if err := f.step("unpack", name); err != nil {
			return nil, 1, err
		}
		files := tar.NewReader(stdin)
		for {
			header, err := files.Next()
			if errors.Is(err, io.EOF) {
				return nil, 0, f.reach("unpacked")
			}
			if err != nil {
				return nil, 1, err
			}
			data, _ := io.ReadAll(files)
			b.files[header.Name] = string(data)
		}
	case strings.Contains(script, "rev-list"):
		if err := f.step("inspect", name); err != nil {
			return nil, 1, err
		}
		return fmt.Appendf(nil, "head=abcdef1\ndirty=%d\nunpushed=%d\ndelivered=0\n", b.dirty, b.unpushed), 0, nil
	case strings.Contains(script, "conversation") || strings.Contains(script, "rollout"):
		return []byte(f.conv + "\n"), 0, nil
	case script == `printf '%s\n' "$HOME"`:
		return []byte(fakeHome + "\n"), 0, nil
	}
	return nil, 0, ctx.Err()
}

func (f *fakeSandboxes) Stream(ctx context.Context, name string, argv ...string) (sandbox.Stream, error) {
	f.mu.Lock()
	h := f.onStream
	b := f.state.boxes[name]
	running := b != nil && b.running
	f.mu.Unlock()
	if !running {
		return nil, errors.New("the sandbox does not run")
	}
	if h != nil {
		return h(ctx, name, argv...)
	}
	return newIdleFakeStream(ctx), nil
}

type idleFakeStream struct {
	ctx    context.Context
	cancel context.CancelFunc
}

func newIdleFakeStream(ctx context.Context) *idleFakeStream {
	c, cancel := context.WithCancel(ctx)
	return &idleFakeStream{ctx: c, cancel: cancel}
}

func (s *idleFakeStream) Read([]byte) (int, error) {
	<-s.ctx.Done()
	return 0, io.EOF
}

func (s *idleFakeStream) Write(p []byte) (int, error) { return len(p), nil }

func (s *idleFakeStream) Close() error {
	s.cancel()
	return nil
}

func (s *idleFakeStream) Wait() error {
	<-s.ctx.Done()
	return nil
}

func (f *fakeSandboxes) CopyOut(_ context.Context, name, from, to string, _ sandbox.Limits) ([]string, error) {
	f.mu.Lock()
	hold := f.hold
	f.mu.Unlock()
	if hold != nil {
		<-hold
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.step("copy", name); err != nil {
		return nil, err
	}
	if b := f.state.boxes[name]; b == nil || !b.running {
		return nil, errors.New("the sandbox does not run")
	}
	if from != fakeHome+"/dispatch/run/artifacts" {
		return nil, fmt.Errorf("unexpected directory %s", from)
	}
	for file, text := range f.artifacts {
		if err := os.WriteFile(filepath.Join(to, file), []byte(text), 0o644); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (f *fakeSandboxes) TerminalCommand(name string, argv ...string) ([]string, error) {
	return append([]string{fakeTerminal, name}, argv...), nil
}

func (f *fakeSandboxes) opened(args []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	at := slices.Index(args, fakeTerminal)
	if at < 0 {
		return errors.New("an agent was started outside its sandbox")
	}
	if err := f.step("open", args[at+1]); err != nil {
		return err
	}
	f.launch(args[at+1], args[len(args)-1])
	return f.reach("opened")
}

func (f *fakeSandboxes) launch(name, startID string) {
	b := f.state.boxes[name]
	if b == nil || !b.running || !strings.Contains(b.files["dispatch/run/launch.sh"], "!= "+startID+" ]") || slices.Contains(b.agents, startID) {
		return
	}
	b.agents = append(b.agents, startID)
	b.starts++
}

func (f *fakeSandboxes) Stop(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.step("stop", name); err != nil {
		return err
	}
	if b := f.state.boxes[name]; b != nil {
		b.agents, b.running = nil, false
	}
	return nil
}

func (f *fakeSandboxes) Remove(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.step("remove", name); err != nil {
		return err
	}
	delete(f.state.boxes, name)
	return f.reach("removed")
}

func (f *fakeSandboxes) List(context.Context) ([]sandbox.Info, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.step("list", "all"); err != nil {
		return nil, err
	}
	all := []sandbox.Info{}
	for name, b := range f.state.boxes {
		all = append(all, sandbox.Info{Name: name, Created: b.created, Running: b.running})
	}
	return all, nil
}

func (f *fakeSandboxes) Blocked(context.Context, string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.blocked, nil
}

type sandboxedMachine struct {
	*machine
	boxes *fakeSandboxes
}

func newSandboxedMachine(t *testing.T, mutate func(*config.Config)) *sandboxedMachine {
	t.Helper()
	m := newMachine(t, "worker1", mutate)
	return &sandboxedMachine{machine: m, boxes: giveSandboxes(m)}
}

func giveSandboxes(m *machine) *fakeSandboxes {
	boxes, home := newFakeSandboxes(), m.t.TempDir()
	m.tools.opened = boxes.opened
	m.ready = func(d *Daemon) {
		d.sandboxes.open = func(provider model.SandboxProvider) (sandbox.Provider, error) {
			if provider != model.SandboxOpenShell {
				return nil, fmt.Errorf("unexpected provider %q", provider)
			}
			return boxes, nil
		}
		d.userHome = func() (string, error) { return home, nil }
	}
	return boxes
}

func (m *sandboxedMachine) queue(id string, change func(*model.Run)) model.Run {
	m.t.Helper()
	run := testSubmission("", id).Run
	run.Sandbox.Provider = model.SandboxOpenShell
	run.RequestedHost, run.Status = "local", model.RunQueued
	run.RunDir = filepath.Join(m.cfg.RunsDir(), "app", id)
	run.ArtifactDir = filepath.Join(run.RunDir, "artifacts")
	if change != nil {
		change(&run)
	}
	if err := os.MkdirAll(run.ArtifactDir, 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(run.RunDir, "task_prompt.md"), []byte("Do the work"), 0o644); err != nil {
		m.t.Fatal(err)
	}
	created, err := m.st.CreateRun(run)
	if err != nil {
		m.t.Fatal(err)
	}
	m.d.TriggerTick()
	return created
}

func (m *sandboxedMachine) withClock() (skipAhead func()) {
	var ahead atomic.Int64
	ready := m.ready
	m.ready = func(d *Daemon) {
		ready(d)
		d.recovery.nowFn = func() time.Time { return time.Now().Add(time.Duration(ahead.Load())) }
	}
	return func() {
		ahead.Add(int64(5 * time.Second))
		m.d.TriggerTick()
	}
}

func (m *sandboxedMachine) hostLaunches() int {
	return m.tools.count(func(c runnerCall) bool {
		opened := c.Name == "rex" && len(c.Args) > 1 && c.Args[0] == "window" && c.Args[1] == "new"
		return c.Name == "treehouse" && c.Args[0] == "get" || opened && !slices.Contains(c.Args, fakeTerminal)
	})
}

func (m *sandboxedMachine) delivered(id string) model.Run {
	m.t.Helper()
	var run model.Run
	eventually(m.t, "run "+id+" to be delivered", func() bool {
		m.d.TriggerDeliveryCheck(id)
		run = m.run(id)
		return run.Status == model.RunFinished
	}, func() string { return string(run.Status) + " " + run.StatusMsg })
	return run
}

func (m *sandboxedMachine) idleSandbox(id string) model.Run {
	m.t.Helper()
	var run model.Run
	eventually(m.t, "the sandbox of "+id+" to stop", func() bool {
		run = m.run(id)
		m.d.TriggerPoll()
		return !run.Sandbox.Running
	}, func() string { return fmt.Sprintf("%+v", run.Sandbox) })
	return run
}
