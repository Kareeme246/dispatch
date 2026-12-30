package execx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

const defaultWaitDelay = 2 * time.Second

type Runner interface {
	Run(ctx context.Context, dir string, name string, args ...string) ([]byte, []byte, error)
	LookPath(file string) (string, error)
}

type EnvRunner interface {
	RunWithoutEnv(ctx context.Context, dir string, unset []string, name string, args ...string) ([]byte, []byte, error)
}

type OSRunner struct {
	WaitDelay time.Duration
}

func NewOSRunner() *OSRunner {
	return &OSRunner{WaitDelay: defaultWaitDelay}
}

func (r *OSRunner) waitDelay() time.Duration {
	if r != nil && r.WaitDelay > 0 {
		return r.WaitDelay
	}
	return defaultWaitDelay
}

func (r *OSRunner) Run(ctx context.Context, dir string, name string, args ...string) ([]byte, []byte, error) {
	return r.RunWithoutEnv(ctx, dir, nil, name, args...)
}

func (r *OSRunner) RunWithoutEnv(ctx context.Context, dir string, unset []string, name string, args ...string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = r.waitDelay()
	applyProcessGroup(ctx, cmd)
	if dir != "" {
		cmd.Dir = dir
	}
	if len(unset) > 0 {
		cmd.Env = environWithout(os.Environ(), unset)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return stdout.Bytes(), stderr.Bytes(), fmt.Errorf("%s interrupted: %w: %w", name, ctxErr, err)
		}
		if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
			return stdout.Bytes(), stderr.Bytes(), nil
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return stdout.Bytes(), stderr.Bytes(), fmt.Errorf("%s exited %d: %w", name, exitErr.ExitCode(), err)
		}
		return stdout.Bytes(), stderr.Bytes(), err
	}
	return stdout.Bytes(), stderr.Bytes(), nil
}

func environWithout(env []string, unset []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(unset, name) {
			out = append(out, kv)
		}
	}
	return out
}

func (r *OSRunner) LookPath(file string) (string, error) {
	return exec.LookPath(file)
}
