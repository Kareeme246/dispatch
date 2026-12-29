package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	maxToolErrors = 64 << 10
	killWait      = 2 * time.Second
)

var (
	errTooMuchOutput = errors.New("the sandbox printed more than dispatch accepts")
	terminalCodes    = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]|[\x00-\x08\x0b-\x1f\x7f]")

	terminalEnv = []string{
		"HOME", "PATH", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_RUNTIME_DIR",
		"OPENSHELL_GATEWAY", "OPENSHELL_GATEWAY_ENDPOINT", "OPENSHELL_WORKSPACE", "OPENSHELL_TELEMETRY_ENABLED",
	}
)

type Call struct {
	Name   string
	Args   []string
	Stdin  io.Reader
	Stdout io.Writer
}

type Runner interface {
	Run(ctx context.Context, call Call) error
	LookPath(file string) (string, error)
}

type ExitError struct {
	Code   int
	Stderr string
}

func (e *ExitError) Error() string {
	if e.Stderr == "" {
		return fmt.Sprintf("exit code %d", e.Code)
	}
	return e.Stderr
}

type OSRunner struct{}

func (OSRunner) LookPath(file string) (string, error) {
	path, err := exec.LookPath(file)
	if err != nil {
		return "", err
	}
	return filepath.Abs(path)
}

func (OSRunner) Run(ctx context.Context, call Call) error {
	cmd := exec.CommandContext(ctx, call.Name, call.Args...)
	cmd.WaitDelay = killWait
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "SSH_AUTH_SOCK=")
	})
	cmd.Stdin = call.Stdin
	cmd.Stdout = call.Stdout
	stderr := &tailBuffer{limit: maxToolErrors}
	cmd.Stderr = stderr
	err := cmd.Run()
	if err == nil || (errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success()) {
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("%s did not answer in time: %w", filepath.Base(call.Name), ctx.Err())
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return &ExitError{Code: exit.ExitCode(), Stderr: plainError(stderr.String())}
	}
	return err
}

type tailBuffer struct {
	limit int
	data  []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.data = append(b.data, p...)
	if extra := len(b.data) - b.limit; extra > 0 {
		b.data = append([]byte(nil), b.data[extra:]...)
	}
	return len(p), nil
}

func (b *tailBuffer) String() string { return string(b.data) }

type cappedBuffer struct {
	bytes.Buffer
	limit  int
	cancel context.CancelFunc
	over   bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > b.limit {
		b.over = true
		b.cancel()
		return 0, errTooMuchOutput
	}
	return b.Buffer.Write(p)
}

type tool struct {
	name   string
	runner Runner
}

func (t tool) output(ctx context.Context, limit time.Duration, stdin io.Reader, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	out := &cappedBuffer{limit: MaxExecOutput, cancel: cancel}
	err := t.runner.Run(ctx, Call{Name: t.name, Args: args, Stdin: stdin, Stdout: out})
	if out.over {
		return nil, errTooMuchOutput
	}
	return out.Bytes(), err
}

func (t tool) exec(ctx context.Context, stdin io.Reader, args ...string) ([]byte, int, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	out := &cappedBuffer{limit: MaxExecOutput, cancel: cancel}
	err := t.runner.Run(ctx, Call{Name: t.name, Args: args, Stdin: stdin, Stdout: out})
	if out.over {
		return nil, 0, errTooMuchOutput
	}
	var exit *ExitError
	if errors.As(err, &exit) {
		return out.Bytes(), exit.Code, exit
	}
	return out.Bytes(), 0, err
}

type pipeStream struct {
	reader *io.PipeReader
	writer *io.PipeWriter
	cancel context.CancelFunc
	done   chan struct{}
	err    error
	once   sync.Once
}

func (s *pipeStream) Read(p []byte) (int, error)  { return s.reader.Read(p) }
func (s *pipeStream) Write(p []byte) (int, error) { return s.writer.Write(p) }

func (s *pipeStream) Close() error {
	var err error
	s.once.Do(func() {
		err = errors.Join(s.writer.Close(), s.reader.Close())
		s.cancel()
	})
	<-s.done
	return err
}

func (s *pipeStream) Wait() error {
	<-s.done
	return s.err
}

func (t tool) stream(ctx context.Context, args ...string) (Stream, error) {
	runCtx, cancel := context.WithCancel(ctx)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	s := &pipeStream{reader: outR, writer: inW, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(s.done)
		err := t.runner.Run(runCtx, Call{Name: t.name, Args: args, Stdin: inR, Stdout: outW})
		s.err = err
		_ = inR.Close()
		_ = outW.CloseWithError(err)
	}()
	return s, nil
}

func (t tool) copyOut(ctx context.Context, to string, limits Limits, args ...string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, copyLimit)
	defer cancel()
	reader, writer := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = writer.CloseWithError(t.runner.Run(ctx, Call{Name: t.name, Args: args, Stdout: writer}))
	}()
	refused, err := unpack(reader, to, limits)
	cancel()
	_ = reader.CloseWithError(context.Canceled)
	<-done
	return refused, err
}

func (t tool) terminal(args, argv []string) ([]string, error) {
	path, err := t.runner.LookPath(t.name)
	if err != nil {
		return nil, fmt.Errorf("%s is not installed: %w", t.name, err)
	}
	cmd := []string{"/usr/bin/env", "-u", "SSH_AUTH_SOCK"}
	for _, key := range terminalEnv {
		if value, ok := os.LookupEnv(key); ok {
			cmd = append(cmd, key+"="+value)
		}
	}
	words := []string{"exec", ShellQuote(path)}
	for _, arg := range args {
		words = append(words, ShellQuote(arg))
	}
	words = append(words, "env", "LANG=C.UTF-8", `TERM="${TERM:-xterm-256color}"`, `COLORTERM="${COLORTERM:-}"`, `TERM_PROGRAM="${TERM_PROGRAM:-}"`)
	for _, arg := range argv {
		words = append(words, ShellQuote(arg))
	}
	return append(cmd, "/bin/sh", "-c", strings.Join(words, " ")), nil
}

func ShellQuote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}

func plainError(raw string) string {
	raw = strings.ReplaceAll(raw, "\r", "\n")
	words := []string{}
	for _, line := range strings.Split(raw, "\n") {
		line = terminalCodes.ReplaceAllString(line, "")
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "Error:"))
		line = strings.TrimSpace(strings.TrimLeft(line, "×│╰─ "))
		if line != "" {
			words = append(words, line)
		}
	}
	const kept = 6
	if len(words) > kept {
		words = words[len(words)-kept:]
	}
	return strings.Join(words, " ")
}
