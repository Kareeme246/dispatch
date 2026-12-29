package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

const (
	testMaster = "7f1f2c9e-0000-4000-8000-000000000001"
	waitLimit  = 20 * time.Second
)

type testWindow struct {
	id      string
	name    string
	blockID string
}

type toolbox struct {
	mu        sync.Mutex
	name      string
	seq       int
	rexDown   bool
	verdict   string
	monitor   []model.HostMetrics
	blocks    map[string]string
	sessions  map[string]string
	windows   map[string]testWindow
	worktrees map[string]string
	prs       map[string]string
	missing   map[string]bool
	returned  []string
	calls     []runnerCall
	opened    func(args []string) error
}

func newToolbox(name string) *toolbox {
	return &toolbox{
		name:      name,
		verdict:   "free",
		blocks:    map[string]string{},
		sessions:  map[string]string{},
		windows:   map[string]testWindow{},
		worktrees: map[string]string{},
		prs:       map[string]string{},
		missing:   map[string]bool{},
	}
}

func (b *toolbox) set(fn func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	fn()
}

func (b *toolbox) count(match func(runnerCall) bool) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, c := range b.calls {
		if match(c) {
			n++
		}
	}
	return n
}

func (b *toolbox) returns() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.returned)
}

func (b *toolbox) LookPath(file string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.missing[file] {
		return "", errors.New("not found")
	}
	return "/usr/local/bin/" + file, nil
}

func (b *toolbox) Run(_ context.Context, dir, name string, args ...string) ([]byte, []byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, runnerCall{Dir: dir, Name: name, Args: slices.Clone(args)})
	switch name {
	case "resource-monitor-axi":
		out, _ := json.Marshal(model.ResourceSnapshot{
			Local: &model.HostMetrics{Host: b.name, Alias: "local", IsLocal: true, Verdict: b.verdict, CPUPct: 10, MemPct: 10},
			Hosts: b.monitor,
		})
		return out, nil, nil
	case "treehouse":
		switch args[0] {
		case "get":
			b.seq++
			branch := ""
			if i := slices.Index(args, "-b"); i >= 0 {
				branch = args[i+1]
			}
			wt := fmt.Sprintf("/wt/%s/%d", b.name, b.seq)
			if branch != "" {
				b.worktrees[branch] = wt
			}
			return fmt.Appendf(nil, `{"path":%q,"branch":%q}`, wt, branch), nil, nil
		case "return":
			wt := args[len(args)-1]
			b.returned = append(b.returned, wt)
			for br, p := range b.worktrees {
				if p == wt {
					delete(b.worktrees, br)
				}
			}
		}
	case "git":
		if slices.Contains(args, "worktree") && slices.Contains(args, "list") {
			repo := ""
			if i := slices.Index(args, "-C"); i >= 0 && i+1 < len(args) {
				repo = args[i+1]
			}
			var out strings.Builder
			if repo != "" {
				fmt.Fprintf(&out, "worktree %s\nHEAD abcdef1\nbranch refs/heads/main\n\n", repo)
			}
			for br, wt := range b.worktrees {
				fmt.Fprintf(&out, "worktree %s\nHEAD abcdef1\nbranch refs/heads/%s\n\n", wt, br)
			}
			return []byte(out.String()), nil, nil
		}
	case "gh":
		if args[0] == "pr" && args[1] == "list" {
			if state := b.prs[args[slices.Index(args, "--head")+1]]; state != "" {
				return fmt.Appendf(nil, `[{"number":7,"url":"https://github.com/acme/app/pull/7","state":%q,"headRefOid":"abcdef1"}]`, state), nil, nil
			}
			return []byte("[]"), nil, nil
		}
		return []byte(`{"state":"OPEN"}`), nil, nil
	case "sh":
		if len(args) == 2 && strings.Contains(args[1], "rev-list") {
			return []byte("head=abcdef1\ndirty=0\nunpushed=0\ndelivered=1\n"), nil, nil
		}
	case "rex":
		return b.rex(args)
	}
	return nil, nil, nil
}

func (b *toolbox) rex(args []string) ([]byte, []byte, error) {
	if b.rexDown {
		return nil, []byte("dial unix: connection refused"), errors.New("exit 1")
	}
	switch args[0] {
	case "hosts":
		return []byte(`{"hosts":[]}`), nil, nil
	case "ls":
		entries := make([]map[string]string, 0, len(b.sessions))
		for label, id := range b.sessions {
			entries = append(entries, map[string]string{"session_id": id, "label": label})
		}
		out, _ := json.Marshal(map[string]any{"sessions": entries})
		return out, nil, nil
	case "new":
		if len(args) > 1 {
			b.sessions[args[1]] = "sess-1"
		}
		return []byte(`{"session_id":"sess-1"}`), nil, nil
	case "window":
		if args[1] == "new" {
			b.seq++
			winID := fmt.Sprintf("win-%d", b.seq)
			block := fmt.Sprintf("blk-%s-%d", b.name, b.seq)
			name := ""
			if len(args) > 2 && !strings.HasPrefix(args[2], "-") {
				name = args[2]
			}
			if b.opened != nil {
				if err := b.opened(args); err != nil {
					return nil, []byte(err.Error()), err
				}
			}
			b.blocks[block] = "working"
			b.windows[winID] = testWindow{id: winID, name: name, blockID: block}
			return fmt.Appendf(nil, `{"window_id":%q,"block_id":%q}`, winID, block), nil, nil
		}
		wins := make([]map[string]any, 0, len(b.windows))
		for _, w := range b.windows {
			if _, alive := b.blocks[w.blockID]; !alive {
				continue
			}
			wins = append(wins, map[string]any{
				"window_id":        w.id,
				"label":            w.name,
				"focused_block_id": w.blockID,
				"layers":           []map[string]any{{"blocks": []map[string]string{{"block_id": w.blockID, "label": "agent"}}}},
			})
		}
		out, _ := json.Marshal(map[string]any{"windows": wins})
		return out, nil, nil
	case "block":
		if args[1] == "close" {
			delete(b.blocks, args[2])
			for wid, w := range b.windows {
				if w.blockID == args[2] {
					delete(b.windows, wid)
				}
			}
			return nil, nil, nil
		}
		if args[1] != "call" {
			return []byte(`{"block":{}}`), nil, nil
		}
		state, open := b.blocks[args[3]]
		if !open {
			return nil, []byte("Error: block not found"), errors.New("exit 1")
		}
		if args[4] == "process" {
			return []byte(`{"running":true}`), nil, nil
		}
		return fmt.Appendf(nil, `{"records":[{"state":%q,"app":"claude"}]}`, state), nil, nil
	}
	return nil, nil, nil
}

type machine struct {
	t     *testing.T
	home  string
	cfg   *config.Config
	st    *store.Store
	d     *Daemon
	tools *toolbox
	halt  func()
	ready func(*Daemon)
}

func newMachine(t *testing.T, name string, mutate func(*config.Config)) *machine {
	t.Helper()
	m := &machine{t: t, home: shortTempDir(t), tools: newToolbox(name)}
	cfg := config.DefaultConfig(m.home)
	cfg.Scheduler.PollInterval, cfg.Scheduler.StatusPollInterval = "1h", "1h"
	if mutate != nil {
		mutate(cfg)
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.stop() })
	return m
}

func newServer(t *testing.T, name string, slots int) *machine {
	return newMachine(t, name, func(c *config.Config) {
		c.Role, c.PairedMaster, c.MaxRuns = config.RoleServer, testMaster, &slots
	})
}

func (m *machine) open() *machine {
	m.t.Helper()
	cfg, err := config.Load(m.home)
	if err != nil {
		m.t.Fatal(err)
	}
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		m.t.Fatal(err)
	}
	m.cfg, m.st, m.d = cfg, st, New(cfg, st, m.tools)
	return m
}

func (m *machine) start() *machine {
	m.t.Helper()
	m.open()
	if m.ready != nil {
		m.ready(m.d)
	}
	d, st := m.d, m.st
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Start(ctx) }()
	m.halt = func() {
		cancel()
		if err := <-done; err != nil {
			m.t.Errorf("%s stopped with %v", m.tools.name, err)
		}
		_ = st.Close()
	}
	client := ipc.NewClient(m.cfg.SocketPath())
	eventually(m.t, m.tools.name+" to start", func() bool { return client.Ping(ctx) })
	return m
}

func (m *machine) stop() {
	if m.halt != nil {
		m.halt()
		m.halt = nil
	}
}

func (m *machine) run(id string) model.Run {
	m.t.Helper()
	run, err := m.st.GetRun(id)
	if err != nil {
		m.t.Fatalf("%s: %v", m.tools.name, err)
	}
	return run
}

func (m *machine) waitFor(id string, want model.RunStatus) model.Run {
	m.t.Helper()
	var last model.Run
	eventually(m.t, fmt.Sprintf("run %s to be %s on %s", id, want, m.tools.name), func() bool {
		last, _ = m.st.GetRun(id)
		return last.Status == want
	}, func() string { return fmt.Sprintf("it is %s (%s) %s", last.Status, last.StatusMsg, last.ErrorMsg) })
	return last
}

func (m *machine) setBlock(run model.Run, state string) {
	m.tools.set(func() { m.tools.blocks[run.RexBlockID] = state })
	m.d.TriggerPoll()
}

func eventually(t *testing.T, what string, done func() bool, detail ...func() string) {
	t.Helper()
	deadline := time.Now().Add(waitLimit)
	for !done() {
		if time.Now().After(deadline) {
			for _, more := range detail {
				what += ": " + more()
			}
			t.Fatalf("gave up waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

type masterCalls struct {
	t      *testing.T
	client *ipc.Client
}

func (m *machine) asMaster(id string) masterCalls {
	return masterCalls{t: m.t, client: ipc.NewMasterClient(m.cfg.SocketPath(), id)}
}

func ask[R any](c masterCalls, method string, params any) (R, error) {
	var out R
	_, err := c.client.Call(context.Background(), method, params, &out)
	return out, err
}

func mustAsk[R any](c masterCalls, method string, params any) R {
	c.t.Helper()
	out, err := ask[R](c, method, params)
	if err != nil {
		c.t.Fatalf("%s: %v", method, err)
	}
	return out
}

func testSubmission(epoch, id string) ipc.ServerSubmitParams {
	return ipc.ServerSubmitParams{
		Epoch: epoch,
		Run: model.Run{
			Sandbox: model.RunSandbox{Provider: model.SandboxNone},
			ID:      id, Project: "app", Source: "linear", IssueID: "OFF-1", Task: model.TaskImplement, Harness: "claude",
			RequestedHost: "server1", CreatedAt: time.Now().UTC(), Priority: model.PriorityNormal,
			Repo: model.RunRepo{Name: "app", Path: "/repo/app", Owner: "acme", Repo: "app", GitHost: "github.com"},
		},
		Papers: ipc.RunPapers{TaskPrompt: "Do the work", Events: []byte("{\"type\":\"queued\"}\n")},
	}
}
