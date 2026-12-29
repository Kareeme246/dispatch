package link

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/ipc"
)

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "dsp-link-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestRexTunnelCreatesDispatchSessionAndForwardsSocket(t *testing.T) {
	bin, base := t.TempDir(), shortDir(t)
	logFile := filepath.Join(base, "rex.log")
	stateFile := filepath.Join(base, "has_session")
	script := `#!/bin/sh
echo "$@" >> ` + logFile + `
if [ "$1" = "-S" ]; then shift 2; fi
case "$1 $2" in
  "session ls")
    if [ -f ` + stateFile + ` ]; then
      echo '{"sessions":[{"session_id":"session:1","label":"dispatch"}]}'
    else
      echo '{"sessions":[]}'
    fi
    exit 0
    ;;
  "session new")
    touch ` + stateFile + `
    echo "session:1"
    exit 0
    ;;
  "forward new")
    shift 2
    while [ $# -gt 0 ]; do
      case "$1" in
        -L) spec="$2"; shift 2 ;;
        *) shift ;;
      esac
    done
    sock="${spec%%:*}"
    exec python3 -c '
import os, signal, socket, sys, time
p = sys.argv[1]
if os.path.exists(p): os.unlink(p)
s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
s.bind(p)
s.listen(5)
stop = False
def h(*_):
    global stop
    stop = True
signal.signal(signal.SIGINT, h)
signal.signal(signal.SIGTERM, h)
while not stop:
    time.sleep(0.05)
s.close()
' "$sock"
    exit 0
    ;;
esac
echo "unexpected: $*" >&2
exit 1
`
	if err := os.WriteFile(filepath.Join(bin, "rex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("REX_BLOCK", "block:ambient")

	tunnel, err := Rex{Runner: execx.NewOSRunner(), BaseDir: base}.Open(context.Background(), Target{
		Alias:   "server1",
		RexHost: "pro16",
		Socket:  "/home/me/.dispatch/daemon.sock",
	})
	if err != nil {
		t.Fatalf("Rex.Open failed: %v", err)
	}
	defer tunnel.Close()

	if tunnel.Socket() != SocketPath(base, "server1") {
		t.Fatalf("unexpected socket path %q", tunnel.Socket())
	}
	raw, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 rex invocations, got %d:\n%s", len(lines), raw)
	}
	if lines[0] != "-S pro16 session ls --json" {
		t.Fatalf("first call = %q", lines[0])
	}
	if lines[1] != "-S pro16 session new dispatch" {
		t.Fatalf("second call = %q", lines[1])
	}
	wantFwd := "-S pro16 forward new -s dispatch -L " + SocketPath(base, "server1") + ":/home/me/.dispatch/daemon.sock"
	if lines[2] != wantFwd {
		t.Fatalf("third call = %q, want %q", lines[2], wantFwd)
	}
	if len(SocketPath("/Users/someone-with-a-long-name/.dispatch", "server1")) > 100 {
		t.Fatal("socket path too long for macOS")
	}
}

func TestRexTunnelRecreatesSessionWhenForwardExits3(t *testing.T) {
	bin, base := t.TempDir(), shortDir(t)
	attemptsFile := filepath.Join(base, "attempts")
	logFile := filepath.Join(base, "rex.log")
	script := `#!/bin/sh
echo "$@" >> ` + logFile + `
if [ "$1" = "-S" ]; then shift 2; fi
case "$1 $2" in
  "session ls")
    if [ ! -f ` + attemptsFile + ` ]; then
      echo '{"sessions":[{"session_id":"session:1","label":"dispatch"}]}'
    else
      echo '{"sessions":[]}'
    fi
    exit 0
    ;;
  "session new")
    echo "session:2"
    exit 0
    ;;
  "forward new")
    if [ ! -f ` + attemptsFile + ` ]; then
      touch ` + attemptsFile + `
      echo "Error: session dispatch is gone, so its forwards stopped" >&2
      exit 3
    fi
    shift 2
    while [ $# -gt 0 ]; do
      case "$1" in
        -L) spec="$2"; shift 2 ;;
        *) shift ;;
      esac
    done
    sock="${spec%%:*}"
    exec python3 -c '
import os, signal, socket, sys, time
p = sys.argv[1]
if os.path.exists(p): os.unlink(p)
s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
s.bind(p)
s.listen(5)
stop = False
def h(*_):
    global stop
    stop = True
signal.signal(signal.SIGINT, h)
while not stop:
    time.sleep(0.05)
s.close()
' "$sock"
    exit 0
    ;;
esac
exit 1
`
	if err := os.WriteFile(filepath.Join(bin, "rex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	tunnel, err := Rex{Runner: execx.NewOSRunner(), BaseDir: base}.Open(context.Background(), Target{Alias: "server1", RexHost: "pro16"})
	if err != nil {
		t.Fatalf("expected retry after exit 3 to succeed, got %v", err)
	}
	defer tunnel.Close()

	raw, _ := os.ReadFile(logFile)
	if !strings.Contains(string(raw), "-S pro16 session new dispatch") {
		t.Fatalf("expected dispatch session recreation after exit 3:\n%s", raw)
	}
	if !strings.Contains(string(raw), ":~/.dispatch/daemon.sock") {
		t.Fatalf("expected default remote socket path:\n%s", raw)
	}
}

func TestRexTunnelReportsWhyForwardFailed(t *testing.T) {
	bin, base := t.TempDir(), t.TempDir()
	script := `#!/bin/sh
if [ "$1" = "-S" ]; then shift 2; fi
case "$1 $2" in
  "session ls") echo '{"sessions":[{"session_id":"session:1","label":"dispatch"}]}'; exit 0 ;;
  "forward new") echo "Error: host pro16 is unreachable" >&2; exit 1 ;;
esac
exit 1
`
	if err := os.WriteFile(filepath.Join(bin, "rex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	_, err := Rex{Runner: execx.NewOSRunner(), BaseDir: base}.Open(context.Background(), Target{Alias: "server1", RexHost: "pro16"})
	if err == nil || !strings.Contains(err.Error(), "host pro16 is unreachable") {
		t.Fatalf("expected rex's error message, got %v", err)
	}
}

type stubTunnel struct {
	socket string
	done   chan struct{}
	once   sync.Once
	err    error
}

func (s *stubTunnel) Socket() string        { return s.socket }
func (s *stubTunnel) Done() <-chan struct{} { return s.done }
func (s *stubTunnel) Err() error            { return s.err }
func (s *stubTunnel) Close()                { s.once.Do(func() { close(s.done) }) }

type stubTransport struct {
	mu      sync.Mutex
	socket  string
	tunnels []*stubTunnel
}

func (s *stubTransport) Open(_ context.Context, _ Target) (Tunnel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tun := &stubTunnel{socket: s.socket, done: make(chan struct{})}
	s.tunnels = append(s.tunnels, tun)
	return tun, nil
}

type stubPeer struct {
	mu      sync.Mutex
	epoch   string
	rev     int64
	applies int
	ready   chan struct{}
	states  []State
}

func (p *stubPeer) Cursor(string) (string, int64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.epoch, p.rev, nil
}

func (p *stubPeer) Apply(_ Target, set ipc.ServerChanges) error {
	p.mu.Lock()
	p.epoch, p.rev = set.Epoch, set.Rev
	p.applies++
	p.mu.Unlock()
	return nil
}

func (p *stubPeer) LinkChanged(status Status) {
	p.mu.Lock()
	p.states = append(p.states, status.State)
	p.mu.Unlock()
	if status.State == Ready {
		select {
		case p.ready <- struct{}{}:
		default:
		}
	}
}

func TestLinkReopensAndResyncsAfterSessionDrop(t *testing.T) {
	sock := filepath.Join(shortDir(t), "srv.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	var changeCalls atomic.Int32
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				var req ipc.Request
				if err := json.NewDecoder(c).Decode(&req); err != nil {
					return
				}
				var resp ipc.Response
				switch req.Method {
				case "server.hello":
					raw, _ := json.Marshal(ipc.ServerHello{Protocol: ipc.Protocol, Version: "v0.6.0", Epoch: "e1"})
					resp = ipc.Response{OK: true, Data: raw, Epoch: "e1"}
				case "server.changes":
					var p ipc.ServerChangesParams
					_ = json.Unmarshal(req.Params, &p)
					if p.WaitMS > 0 {
						var b [1]byte
						_, _ = c.Read(b[:])
						return
					}
					n := changeCalls.Add(1)
					var out ipc.ServerChanges
					out.Epoch, out.Rev = "e1", int64(n)
					raw, _ := json.Marshal(out)
					resp = ipc.Response{OK: true, Data: raw, Epoch: "e1"}
				}
				_ = json.NewEncoder(c).Encode(resp)
			}(conn)
		}
	}()

	tr := &stubTransport{socket: sock}
	peer := &stubPeer{ready: make(chan struct{}, 4)}
	l := Start(context.Background(), Target{Alias: "server1", RexHost: "pro16"}, Options{
		Transport: tr,
		MasterID:  "m1",
		Peer:      peer,
		Pause:     func(context.Context, time.Duration) error { return nil },
	})
	defer l.Stop()

	select {
	case <-peer.ready:
	case <-time.After(3 * time.Second):
		t.Fatal("link did not become ready")
	}

	tr.mu.Lock()
	first := tr.tunnels[0]
	tr.mu.Unlock()
	first.err = errors.New("session dispatch is gone, so its forwards stopped")
	first.Close()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tr.mu.Lock()
		n := len(tr.tunnels)
		tr.mu.Unlock()
		if n >= 2 && l.Status().State == Ready {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	tr.mu.Lock()
	opens := len(tr.tunnels)
	tr.mu.Unlock()
	if opens < 2 || l.Status().State != Ready {
		t.Fatalf("expected link to reopen and return Ready, opens=%d state=%s", opens, l.Status().State)
	}
	peer.mu.Lock()
	states := slices.Clone(peer.states)
	peer.mu.Unlock()
	if !slices.Contains(states, Connecting) {
		t.Fatalf("expected Connecting transition on drop, got %v", states)
	}
}

func TestBackoffGrowsToAMinute(t *testing.T) {
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second, time.Minute, time.Minute}
	for failures, d := range want {
		if got := backoff(failures); got != d {
			t.Fatalf("backoff(%d) = %s, want %s", failures, got, d)
		}
	}
}

type failingTransport struct{}

func (failingTransport) Open(context.Context, Target) (Tunnel, error) {
	return nil, errors.New("unreachable")
}

func TestLinkAppliesJitterWithCustomPause(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		mu     sync.Mutex
		delays []time.Duration
	)
	peer := &stubPeer{ready: make(chan struct{}, 1)}
	l := Start(ctx, Target{Alias: "server1", RexHost: "pro16"}, Options{
		Transport: failingTransport{},
		MasterID:  "m1",
		Peer:      peer,
		Pause: func(_ context.Context, d time.Duration) error {
			mu.Lock()
			delays = append(delays, d)
			n := len(delays)
			mu.Unlock()
			if n >= 8 {
				cancel()
			}
			return nil
		},
	})
	<-l.done

	if len(delays) < 8 {
		t.Fatalf("expected at least 8 delays, got %d", len(delays))
	}
	if delays[0] != backoff(0) {
		t.Fatalf("first delay = %s, want %s", delays[0], backoff(0))
	}
	jittered := false
	for i := 1; i < len(delays); i++ {
		base := backoff(i)
		limit := base + base/4
		if delays[i] < base || delays[i] >= limit {
			t.Fatalf("delay[%d] = %s, want in [%s, %s)", i, delays[i], base, limit)
		}
		if delays[i] > base {
			jittered = true
		}
	}
	if !jittered {
		t.Fatalf("expected jittered backoff with custom Pause, got exact bases: %v", delays)
	}
}
