package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/sandbox"
)

const saveProgressRefusal = "a saved branch would be removed with it; use `dispatch run shell` to push the work, or --force to discard it"

var errNoSandboxTools = errors.New("sandbox tools are not available")

type sandboxState struct {
	open func(model.SandboxProvider) (sandbox.Provider, error)

	mu      sync.Mutex
	locks   map[string]chan struct{}
	copied  map[string]copyMark
	busy    map[string]bool
	ready   map[readyKey]*readyResult
	shells  map[string]bool
	sweptAt time.Time
	news    sandboxNews
	work    sync.WaitGroup
}

type copyMark struct {
	seen    string
	retryAt time.Time
}

type readyKey struct {
	provider model.SandboxProvider
	harness  string
}

type noSandboxTools struct{}

func (noSandboxTools) Run(context.Context, sandbox.Call) error { return errNoSandboxTools }
func (noSandboxTools) LookPath(string) (string, error)         { return "", errNoSandboxTools }

func newSandboxState(runner execx.Runner, settings func() (config.SandboxConfig, error)) *sandboxState {
	var tools sandbox.Runner = noSandboxTools{}
	if _, isOS := runner.(*execx.OSRunner); isOS {
		tools = sandbox.OSRunner{}
	}
	return &sandboxState{
		open: func(provider model.SandboxProvider) (sandbox.Provider, error) {
			return sandbox.New(provider, tools, settings)
		},
		locks:  map[string]chan struct{}{},
		copied: map[string]copyMark{},
		busy:   map[string]bool{},
		ready:  map[readyKey]*readyResult{},
		shells: map[string]bool{},
	}
}

func (s *sandboxState) lock(ctx context.Context, runID string) (func(), error) {
	s.mu.Lock()
	lock := s.locks[runID]
	if lock == nil {
		lock = make(chan struct{}, 1)
		s.locks[runID] = lock
	}
	s.mu.Unlock()
	select {
	case lock <- struct{}{}:
		return sync.OnceFunc(func() { <-lock }), nil
	case <-ctx.Done():
		return nil, fmt.Errorf("the sandbox of run %s is busy: %w", runID, ctx.Err())
	}
}

func (s *sandboxState) begin(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy[key] {
		return false
	}
	s.busy[key] = true
	return true
}

func (s *sandboxState) end(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.busy, key)
}

func (s *sandboxState) forget(runID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.copied, runID)
	delete(s.locks, runID)
}

func (s *sandboxState) forgetCopy(runID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.copied, runID)
}

func (s *sandboxState) setShell(runID string, open bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if open {
		s.shells[runID] = true
	} else {
		delete(s.shells, runID)
	}
}

func (s *sandboxState) shellOpen(runID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shells[runID]
}

func (d *Daemon) runSandboxTool(run model.Run) (sandbox.Provider, error) {
	provider, err := run.SandboxProvider()
	if err != nil {
		return nil, err
	}
	switch provider {
	case model.SandboxDocker, model.SandboxOpenShell, model.SandboxTart:
		return d.sandboxes.open(provider)
	case model.SandboxNone:
		return nil, fmt.Errorf("run %s has no sandbox", run.ID)
	default:
		return nil, fmt.Errorf("run %s: unknown sandbox provider %q", run.ID, provider)
	}
}

func (d *Daemon) sandboxName(run model.Run) (string, error) {
	if run.Sandbox.Name != "" {
		return run.Sandbox.Name, sandbox.ValidName(run.Sandbox.Name)
	}
	name := sandbox.Name(d.cfg.BaseDir, run.ID)
	runs, err := d.runsHere(allRuns)
	if err != nil {
		return "", err
	}
	if slices.ContainsFunc(runs, func(other model.Run) bool { return other.ID != run.ID && other.Sandbox.Name == name }) {
		return "", fmt.Errorf("the sandbox name %s is already used by another run", name)
	}
	return name, nil
}

func refuseInSandbox(run model.Run, what string) error {
	if !run.Sandboxed() {
		return nil
	}
	return fmt.Errorf("run %s is in a sandbox, so %s", run.ID, strings.TrimSpace(what))
}
