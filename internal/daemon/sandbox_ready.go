package daemon

import (
	"context"
	"fmt"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/sandbox"
)

const (
	readyFor        = time.Minute
	checkingSandbox = "the sandbox is being checked"
)

type readyResult struct {
	at      time.Time
	results []sandbox.CheckResult
}

func (d *Daemon) checkSandbox(ctx context.Context, provider model.SandboxProvider, harness string) []sandbox.CheckResult {
	agent, err := d.harnesses.SandboxAgent(harness)
	if err != nil {
		return []sandbox.CheckResult{{ID: "agent", Message: err.Error()}}
	}
	if key := d.harnesses.SandboxEnvProblem(harness); key != "" {
		return []sandbox.CheckResult{{
			ID:      "env",
			Message: fmt.Sprintf("harness %s sets %s, which cannot be used in a sandbox", harness, key),
			Fix:     "remove that env entry or use " + agent,
		}}
	}
	tool, err := d.sandboxes.open(provider)
	if err != nil {
		return []sandbox.CheckResult{{ID: "tool", Message: err.Error()}}
	}
	return tool.Check(ctx, agent)
}

func (d *Daemon) refreshSandbox(ctx context.Context, provider model.SandboxProvider, harness string) []sandbox.CheckResult {
	results := d.checkSandbox(ctx, provider, harness)
	key := readyKey{provider: provider, harness: harness}
	d.sandboxes.mu.Lock()
	before := d.sandboxes.ready[key]
	d.sandboxes.ready[key] = &readyResult{at: d.now(), results: results}
	d.sandboxes.mu.Unlock()
	if before == nil || sandbox.Problem(before.results) != sandbox.Problem(results) {
		d.TriggerTick()
	}
	return results
}

func (d *Daemon) sandboxProblem(ctx context.Context, provider model.SandboxProvider, harness string) string {
	key := readyKey{provider: provider, harness: harness}
	d.sandboxes.mu.Lock()
	known := d.sandboxes.ready[key]
	d.sandboxes.mu.Unlock()
	if known == nil || d.now().Sub(known.at) >= readyFor {
		busy := fmt.Sprintf("check %s %s", provider, harness)
		if d.sandboxes.begin(busy) {
			d.sandboxes.work.Go(func() {
				defer d.sandboxes.end(busy)
				d.refreshSandbox(ctx, provider, harness)
			})
		}
	}
	if known == nil {
		return checkingSandbox
	}
	return sandbox.Problem(known.results)
}

func (d *Daemon) forgetReadiness(provider model.SandboxProvider) {
	d.sandboxes.mu.Lock()
	defer d.sandboxes.mu.Unlock()
	for key, result := range d.sandboxes.ready {
		if key.provider == provider {
			d.sandboxes.ready[key] = &readyResult{results: result.results}
		}
	}
}
