package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/link"
	"github.com/Kareeme246/dispatch/internal/model"
)

type wireRule struct {
	blockRequest bool
	refusal      *ipc.Response
	dropReply    bool
	hold         chan struct{}
	held         chan struct{}
	rewrite      func(*ipc.Response)
	times        int
}

type wire struct {
	mu     sync.Mutex
	server *machine
	down   bool
	rules  map[string]*wireRule
	open   map[*wireTunnel]bool
	seen   map[string]int
}

type wireTunnel struct {
	wire  *wire
	ln    net.Listener
	path  string
	once  sync.Once
	done  chan struct{}
	mu    sync.Mutex
	conns map[net.Conn]bool
}

func newWire(server *machine) *wire {
	return &wire{server: server, rules: map[string]*wireRule{}, open: map[*wireTunnel]bool{}, seen: map[string]int{}}
}

func (w *wire) rule(method string, r wireRule) *wireRule {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.rules[method] = &r
	return &r
}

func (w *wire) clear(method string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.rules, method)
}

func (w *wire) requests(method string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.seen[method]
}

func (w *wire) arrives(method string) wireRule {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.seen[method]++
	if r := w.rules[method]; r != nil {
		return *r
	}
	return wireRule{}
}

func (w *wire) take(method string) wireRule {
	w.mu.Lock()
	defer w.mu.Unlock()
	r := w.rules[method]
	if r == nil {
		return wireRule{}
	}
	taken := *r
	if r.times > 0 {
		if r.times--; r.times == 0 {
			delete(w.rules, method)
		}
	}
	return taken
}

func (w *wire) cut(down bool) {
	w.mu.Lock()
	w.down = down
	var tunnels []*wireTunnel
	for t := range w.open {
		tunnels = append(tunnels, t)
	}
	w.mu.Unlock()
	for _, t := range tunnels {
		t.Close()
	}
}

func (w *wire) dial() (*wireTunnel, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.down {
		return nil, errors.New("ssh: connect to host server1 port 22: Operation timed out")
	}
	path := filepath.Join(w.server.home, "w"+randomHex4()+randomHex4()+".sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	t := &wireTunnel{wire: w, ln: ln, path: path, done: make(chan struct{}), conns: map[net.Conn]bool{}}
	w.open[t] = true
	go t.serve()
	return t, nil
}

func (t *wireTunnel) Socket() string        { return t.path }
func (t *wireTunnel) Done() <-chan struct{} { return t.done }
func (t *wireTunnel) Err() error            { return nil }

func (t *wireTunnel) Close() {
	t.once.Do(func() {
		_ = t.ln.Close()
		t.wire.mu.Lock()
		delete(t.wire.open, t)
		t.wire.mu.Unlock()
		close(t.done)
		t.mu.Lock()
		defer t.mu.Unlock()
		for conn := range t.conns {
			_ = conn.Close()
		}
	})
}

func (t *wireTunnel) track(conn net.Conn) func() {
	t.mu.Lock()
	t.conns[conn] = true
	t.mu.Unlock()
	return func() {
		_ = conn.Close()
		t.mu.Lock()
		delete(t.conns, conn)
		t.mu.Unlock()
	}
}

func (t *wireTunnel) serve() {
	for {
		conn, err := t.ln.Accept()
		if err != nil {
			return
		}
		go t.relay(conn)
	}
}

func (t *wireTunnel) relay(client net.Conn) {
	defer t.track(client)()
	line, err := bufio.NewReader(client).ReadBytes('\n')
	if err != nil {
		return
	}
	var req ipc.Request
	_ = json.Unmarshal(line, &req)
	switch rule := t.wire.arrives(req.Method); {
	case rule.blockRequest:
		return
	case rule.refusal != nil:
		reply, _ := json.Marshal(rule.refusal)
		_, _ = client.Write(append(reply, '\n'))
		return
	}
	server, err := net.Dial("unix", filepath.Join(t.wire.server.home, "daemon.sock"))
	if err != nil {
		return
	}
	defer t.track(server)()
	go func() {
		var one [1]byte
		_, _ = client.Read(one[:])
		_ = server.Close()
	}()
	if _, err := server.Write(line); err != nil {
		return
	}
	reply, err := bufio.NewReader(server).ReadBytes('\n')
	if err != nil {
		return
	}
	rule := t.wire.take(req.Method)
	if rule.dropReply {
		return
	}
	if rule.hold != nil {
		if rule.held != nil {
			close(rule.held)
		}
		select {
		case <-rule.hold:
		case <-t.done:
			return
		}
	}
	if rule.rewrite != nil {
		var resp ipc.Response
		_ = json.Unmarshal(reply, &resp)
		rule.rewrite(&resp)
		reply, _ = json.Marshal(resp)
		reply = append(reply, '\n')
	}
	_, _ = client.Write(reply)
}

type wires map[string]*wire

func (w wires) Open(_ context.Context, target link.Target) (link.Tunnel, error) {
	return w[target.Alias].dial()
}

type realm struct {
	t       *testing.T
	master  *machine
	servers map[string]*machine
	wires   wires
	client  *ipc.Client
}

func newRealm(t *testing.T, slots ...int) *realm {
	t.Helper()
	return newRealmWith(t, func(*machine) {}, slots...)
}

func newRealmWith(t *testing.T, prepare func(*machine), slots ...int) *realm {
	t.Helper()
	f := &realm{t: t, servers: map[string]*machine{}, wires: wires{}}
	var hosts []config.HostConfig
	for i, n := range slots {
		alias := "server" + string(rune('1'+i))
		f.servers[alias] = newServer(t, alias, n)
		prepare(f.servers[alias])
		f.servers[alias].start()
		f.wires[alias] = newWire(f.servers[alias])
		hosts = append(hosts, config.HostConfig{Alias: alias, SSH: alias + ".local", RexHost: alias, ResourceHost: alias + ".local", Server: true, Socket: "/home/me/.dispatch/daemon.sock"})
	}
	f.master = newMachine(t, "master", func(c *config.Config) { c.Hosts = hosts })
	if err := os.WriteFile(filepath.Join(f.master.home, "master_id"), []byte(testMaster+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	prepare(f.master)
	prepared := f.master.ready
	f.master.ready = func(d *Daemon) {
		if prepared != nil {
			prepared(d)
		}
		d.links.transport = f.wires
		d.links.pause = func(ctx context.Context, _ time.Duration) error { return pauseFor(ctx, 5*time.Millisecond) }
	}
	f.startMaster()
	if _, err := f.master.st.UpsertProject(model.Project{
		Name: "app", LocalPath: "/repo/app", RemoteURL: "git@github.com:acme/app.git", Owner: "acme", Repo: "app", GitHost: "github.com",
		HostPaths: map[string]string{"server1": "/srv/app"},
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.checkMasterCommands() })
	return f
}

func (f *realm) startMaster() {
	f.t.Helper()
	f.master.start()
	f.client = ipc.NewClient(f.master.cfg.SocketPath())
	for alias, w := range f.wires {
		if w.server.cfg.PairedMaster == testMaster {
			f.waitLink(alias, link.Ready)
		}
	}
}

func (f *realm) checkMasterCommands() {
	if n := f.master.tools.count(func(c runnerCall) bool {
		return c.Name == "ssh" || c.Name == "rex" && len(c.Args) > 0 && c.Args[0] == "-S" && !slices.Contains(c.Args, "forward")
	}); n != 0 {
		f.t.Errorf("the master ran %d command(s) on a server directly", n)
	}
}

func (f *realm) waitLink(alias string, want link.State) link.Status {
	f.t.Helper()
	var status link.Status
	eventually(f.t, alias+" to be "+string(want), func() bool {
		if sl := f.master.d.serverLink(alias); sl != nil {
			status = sl.Status()
		}
		return status.State == want
	}, func() string { return "it is " + string(status.State) + " " + status.Detail })
	return status
}

func (f *realm) dispatch(host string, change ...func(*model.DispatchRequest)) model.Run {
	f.t.Helper()
	req := model.DispatchRequest{Project: "app", Source: "github", IssueID: "1", Task: model.TaskImplement, Harness: "claude", TargetHost: host, Force: true}
	for _, fn := range change {
		fn(&req)
	}
	run, err := f.client.StartRun(context.Background(), req)
	if err != nil {
		f.t.Fatal(err)
	}
	return run
}

func (f *realm) waitRun(id, what string, done func(model.Run) bool) model.Run {
	f.t.Helper()
	var last model.Run
	eventually(f.t, "run "+id+" to be "+what, func() bool {
		last, _ = f.master.st.GetRun(id)
		return done(last)
	}, func() string {
		return strings.Join([]string{string(last.Status), last.Owner, string(last.Handoff), last.StatusMsg, last.ErrorMsg}, " | ")
	})
	return last
}

func (f *realm) waitStatus(id string, want model.RunStatus) model.Run {
	f.t.Helper()
	return f.waitRun(id, string(want), func(r model.Run) bool { return r.Status == want && r.Handoff == "" })
}

func (f *realm) startOnServer(alias string) (mirror, record model.Run) {
	f.t.Helper()
	run := f.dispatch(alias)
	mirror = f.waitStatus(run.ID, model.RunWorking)
	return mirror, f.servers[alias].run(run.ID)
}

func (f *realm) loseState(alias string, manifestsToo bool) {
	f.t.Helper()
	srv := f.servers[alias]
	srv.stop()
	if err := os.Remove(srv.cfg.DBPath()); err != nil {
		f.t.Fatal(err)
	}
	if manifestsToo {
		if err := os.RemoveAll(srv.cfg.RunsDir()); err != nil {
			f.t.Fatal(err)
		}
	}
	srv.start()
}
