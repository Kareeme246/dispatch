package link

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/execx"
)

const (
	DispatchSession     = "dispatch"
	defaultRemoteSocket = "~/.dispatch/daemon.sock"
	rexSessionGoneCode  = 3

	openTimeout  = 20 * time.Second
	openInterval = 25 * time.Millisecond
)

var RexAmbientEnv = []string{"REX_SESSION", "REX_WINDOW", "REX_BLOCK", "REX_CLIENT"}

type Target struct {
	Alias   string
	SSH     string
	Socket  string
	RexHost string
}

func (t Target) rexServer() string {
	if host := strings.TrimSpace(t.RexHost); host != "" {
		return host
	}
	return strings.TrimSpace(t.Alias)
}

func (t Target) remoteSocket() string {
	if sock := strings.TrimSpace(t.Socket); sock != "" {
		return sock
	}
	return defaultRemoteSocket
}

type Tunnel interface {
	Socket() string
	Done() <-chan struct{}
	Err() error
	Close()
}

type Transport interface {
	Open(ctx context.Context, target Target) (Tunnel, error)
}

type Rex struct {
	Runner  execx.Runner
	BaseDir string
	Binary  string
}

type rexTunnel struct {
	socket string
	stream *execx.Stream
	cancel context.CancelFunc
}

func (t *rexTunnel) Socket() string        { return t.socket }
func (t *rexTunnel) Done() <-chan struct{} { return t.stream.Done() }
func (t *rexTunnel) Err() error            { return plainFailure(t.stream.Err()) }

func plainFailure(err error) error {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return err
	}
	said := strings.TrimSpace(strings.TrimPrefix(err.Error(), exit.Error()+":"))
	if said == "" {
		return err
	}
	return errors.New(strings.TrimSpace(said[strings.LastIndex(said, "\n")+1:]))
}

func isExitCode(err error, code int) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == code
}

func (t *rexTunnel) Close() {
	t.cancel()
	<-t.stream.Done()
	_ = os.Remove(t.socket)
}

func SocketPath(baseDir, alias string) string {
	sum := sha256.Sum256([]byte(alias))
	return filepath.Join(baseDir, "s", hex.EncodeToString(sum[:4])+".sock")
}

func (r Rex) binary() string {
	if bin := strings.TrimSpace(r.Binary); bin != "" {
		return bin
	}
	return "rex"
}

func (r Rex) Open(ctx context.Context, target Target) (Tunnel, error) {
	streamer, ok := r.Runner.(execx.StreamRunner)
	if !ok {
		return nil, errors.New("rex is not available")
	}
	server := target.rexServer()
	if server == "" {
		return nil, fmt.Errorf("%s has no rex host; run dispatch server setup %s", target.Alias, target.Alias)
	}
	socket := SocketPath(r.BaseDir, target.Alias)
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		return nil, err
	}
	spec := socket + ":" + target.remoteSocket()
	for attempt := range 2 {
		if err := r.EnsureSession(ctx, server); err != nil {
			return nil, err
		}
		if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		runCtx, cancel := context.WithCancel(ctx)
		stream, err := streamer.StartStream(runCtx, RexAmbientEnv, r.binary(), rexForwardArgs(server, spec)...)
		if err != nil {
			cancel()
			return nil, err
		}
		tunnel := &rexTunnel{socket: socket, stream: stream, cancel: cancel}
		if err := tunnel.wait(ctx); err != nil {
			rawErr := tunnel.stream.Err()
			tunnel.Close()
			if attempt == 0 && isExitCode(rawErr, rexSessionGoneCode) {
				continue
			}
			return nil, err
		}
		return tunnel, nil
	}
	return nil, errors.New("rex forward did not connect")
}

func rexForwardArgs(server, spec string) []string {
	return []string{"-S", server, "forward", "new", "-s", DispatchSession, "-L", spec}
}

func (r Rex) run(ctx context.Context, args ...string) ([]byte, error) {
	runCtx, cancel := context.WithTimeout(ctx, openTimeout)
	defer cancel()
	var stdout, stderr []byte
	var err error
	if er, ok := r.Runner.(execx.EnvRunner); ok {
		stdout, stderr, err = er.RunWithoutEnv(runCtx, "", RexAmbientEnv, r.binary(), args...)
	} else {
		stdout, stderr, err = r.Runner.Run(runCtx, "", r.binary(), args...)
	}
	if err != nil {
		if msg := strings.TrimSpace(string(stderr)); msg != "" {
			return stdout, errors.New(strings.TrimSpace(msg[strings.LastIndex(msg, "\n")+1:]))
		}
		return stdout, plainFailure(err)
	}
	return stdout, nil
}

func (r Rex) EnsureSession(ctx context.Context, server string) error {
	exists, err := r.hasDispatchSession(ctx, server)
	if err != nil {
		return fmt.Errorf("rex session check on %s: %w", server, err)
	}
	if exists {
		return nil
	}
	if _, err := r.run(ctx, "-S", server, "session", "new", DispatchSession); err != nil {
		if nowExists, lerr := r.hasDispatchSession(ctx, server); lerr == nil && nowExists {
			return nil
		}
		return fmt.Errorf("create rex session %s on %s: %w", DispatchSession, server, err)
	}
	return nil
}

func (r Rex) hasDispatchSession(ctx context.Context, server string) (bool, error) {
	out, err := r.run(ctx, "-S", server, "session", "ls", "--json")
	if err != nil {
		return false, err
	}
	type entry struct {
		Label string `json:"label"`
		Name  string `json:"name"`
	}
	var sessions []entry
	var wrapped struct {
		Sessions []entry `json:"sessions"`
	}
	if err := json.Unmarshal(out, &wrapped); err == nil && wrapped.Sessions != nil {
		sessions = wrapped.Sessions
	} else if err := json.Unmarshal(out, &sessions); err != nil {
		return false, fmt.Errorf("parse rex session list: %w", err)
	}
	for _, s := range sessions {
		if s.Label == DispatchSession || s.Name == DispatchSession {
			return true, nil
		}
	}
	return false, nil
}

func (t *rexTunnel) wait(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, openTimeout)
	defer cancel()
	ticker := time.NewTicker(openInterval)
	defer ticker.Stop()
	for {
		if conn, err := net.Dial("unix", t.socket); err == nil {
			return conn.Close()
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("rex forward did not connect: %w", ctx.Err())
		case <-t.Done():
			if err := t.Err(); err != nil {
				return err
			}
			return errors.New("rex forward ended before it was connected")
		case <-ticker.C:
		}
	}
}
