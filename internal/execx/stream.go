package execx

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

const streamStopGrace = 3 * time.Second

type StreamRunner interface {
	StartStream(ctx context.Context, unset []string, name string, args ...string) (*Stream, error)
}

type Stream struct {
	firstLine chan string
	done      chan struct{}
	err       error
}

func (r *OSRunner) StartStream(ctx context.Context, unset []string, name string, args ...string) (*Stream, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = environWithout(os.Environ(), unset)
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = streamStopGrace
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	s := &Stream{firstLine: make(chan string, 1), done: make(chan struct{})}
	go func() {
		defer close(s.done)
		sent := false
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			if line := strings.TrimSpace(scanner.Text()); !sent && line != "" {
				s.firstLine <- line
				sent = true
			}
		}
		if werr := cmd.Wait(); werr != nil {
			s.err = werr
			if msg := strings.TrimSpace(stderr.String()); msg != "" {
				s.err = fmt.Errorf("%w: %s", werr, msg)
			}
		}
	}()
	return s, nil
}

func (s *Stream) Done() <-chan struct{} { return s.done }

func (s *Stream) Err() error {
	select {
	case <-s.done:
		return s.err
	default:
		return nil
	}
}

func (s *Stream) FirstLine(ctx context.Context) (string, error) {
	select {
	case line := <-s.firstLine:
		return line, nil
	case <-ctx.Done():
		return "", ctx.Err()
	case <-s.done:
	}
	select {
	case line := <-s.firstLine:
		return line, nil
	default:
	}
	if s.err != nil {
		return "", s.err
	}
	return "", errors.New("command ended without printing anything")
}
