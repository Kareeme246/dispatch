package link

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	openTimeout  = 20 * time.Second
	openInterval = 25 * time.Millisecond
)

type Target struct {
	Alias   string
	SSH     string
	Socket  string
	RexHost string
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

type SSH struct {
	Runner  execx.Runner
	BaseDir string
}

type sshTunnel struct {
	socket string
	stream *execx.Stream
	cancel context.CancelFunc
}

func (t *sshTunnel) Socket() string        { return t.socket }
func (t *sshTunnel) Done() <-chan struct{} { return t.stream.Done() }
func (t *sshTunnel) Err() error            { return plainFailure(t.stream.Err()) }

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

func (t *sshTunnel) Close() {
	t.cancel()
	<-t.stream.Done()
	_ = os.Remove(t.socket)
}

func SocketPath(baseDir, alias string) string {
	sum := sha256.Sum256([]byte(alias))
	return filepath.Join(baseDir, "s", hex.EncodeToString(sum[:4])+".sock")
}

func (s SSH) Open(ctx context.Context, target Target) (Tunnel, error) {
	streamer, ok := s.Runner.(execx.StreamRunner)
	if !ok {
		return nil, errors.New("ssh is not available")
	}
	if target.SSH == "" || target.Socket == "" {
		return nil, fmt.Errorf("%s has no ssh address or socket path; run dispatch server setup %s", target.Alias, target.Alias)
	}
	socket := SocketPath(s.BaseDir, target.Alias)
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		return nil, err
	}
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	runCtx, cancel := context.WithCancel(ctx)
	stream, err := streamer.StartStream(runCtx, nil, "ssh", sshArgs(target, socket)...)
	if err != nil {
		cancel()
		return nil, err
	}
	tunnel := &sshTunnel{socket: socket, stream: stream, cancel: cancel}
	if err := tunnel.wait(ctx); err != nil {
		tunnel.Close()
		return nil, err
	}
	return tunnel, nil
}

func sshArgs(target Target, socket string) []string {
	args := []string{"-N", "-L", socket + ":" + target.Socket}
	for _, option := range []string{
		"BatchMode=yes",
		"ControlPath=none",
		"ConnectTimeout=10",
		"ExitOnForwardFailure=yes",
		"StreamLocalBindUnlink=yes",
		"ServerAliveInterval=15",
		"ServerAliveCountMax=2",
	} {
		args = append(args, "-o", option)
	}
	return append(args, "--", target.SSH)
}

func (t *sshTunnel) wait(ctx context.Context) error {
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
			return fmt.Errorf("ssh did not connect: %w", ctx.Err())
		case <-t.Done():
			if err := t.Err(); err != nil {
				return err
			}
			return errors.New("ssh ended before it was connected")
		case <-ticker.C:
		}
	}
}
