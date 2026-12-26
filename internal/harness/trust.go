package harness

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
)

const (
	trustTimeout    = 20 * time.Second
	trustRetryDelay = 50 * time.Millisecond
	trustRetryMax   = 500 * time.Millisecond
)

type TrustTarget struct {
	Harness      string
	SSHTarget    string
	RepoPath     string
	WorktreePath string
}

type TrustOutcome struct {
	LaunchArgs []string
	RecordPath string
	Recorded   bool
	Skipped    string
}

type trustFiles map[string]trustFile

type trustFile struct {
	path     string
	exists   bool
	checksum string
	content  []byte
}

type trustSubject struct {
	worktree string
	mainRepo string
}

type trustDecision struct {
	launchArgs []string
	file       trustFile
	edit       *textEdit
	skipped    string
}

type trustAdapter struct {
	locate       string
	requiredFlag string
	decide       func(trustSubject, trustFiles) (trustDecision, error)
}

var trustAdapters = map[string]trustAdapter{
	"claude": {
		locate: `d="${CLAUDE_CONFIG_DIR:-$HOME/.claude}"
if [ -f "$d/.config.json" ]; then emit_file state "$d/.config.json"
elif [ -n "${CLAUDE_CONFIG_DIR:-}" ]; then emit_file state "$d/.claude.json"
else emit_file state "$HOME/.claude.json"; fi`,
		decide: decideClaudeTrust,
	},
	"agy": {
		locate: `emit_file settings "$HOME/.gemini/antigravity-cli/settings.json"`,
		decide: decideAgyTrust,
	},
	"codex": {
		locate: `emit_file config "${CODEX_HOME:-$HOME/.codex}/config.toml"`,
		decide: decideCodexTrust,
	},
	"pi": {
		locate: `d="${PI_CODING_AGENT_DIR:-$HOME/.pi/agent}"
case "$d" in "~/"*) d="$HOME/${d#??}";; esac
emit_file trust "$d/trust.json"
emit_file settings "$d/settings.json"`,
		requiredFlag: piApproveFlag,
		decide:       decidePiTrust,
	},
}

func (r *Registry) TrustWorktree(ctx context.Context, target TrustTarget) (TrustOutcome, error) {
	hc, ok := r.Get(target.Harness)
	if !ok {
		return TrustOutcome{}, fmt.Errorf("unknown harness %q", target.Harness)
	}
	adapter, ok := trustAdapters[adapterName(target.Harness, hc)]
	if !ok {
		return TrustOutcome{}, nil
	}
	if strings.TrimSpace(target.WorktreePath) == "" || strings.TrimSpace(target.RepoPath) == "" {
		return TrustOutcome{Skipped: "the run has no leased worktree or registered repository path"}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, trustTimeout)
	defer cancel()

	inspect := inspectScript(target, adapter, binaryName(target.Harness, hc))
	for delay := trustRetryDelay; ; delay = min(2*delay, trustRetryMax) {
		report, err := r.runTrustScript(ctx, target.SSHTarget, hc, inspect)
		if err != nil {
			return TrustOutcome{}, err
		}
		if report.refusal != "" {
			return TrustOutcome{Skipped: report.refusal}, nil
		}
		if adapter.requiredFlag != "" && !report.flagSupported {
			return TrustOutcome{Skipped: fmt.Sprintf("the installed harness has no %s flag", adapter.requiredFlag)}, nil
		}
		decision, err := adapter.decide(report.subject, report.files)
		if err != nil {
			return TrustOutcome{}, err
		}
		outcome := TrustOutcome{LaunchArgs: decision.launchArgs, RecordPath: decision.file.path, Skipped: decision.skipped}
		if decision.skipped != "" || decision.edit == nil {
			return outcome, nil
		}
		written, err := r.runTrustScript(ctx, target.SSHTarget, hc, recordScript(decision.file, *decision.edit))
		if err != nil {
			return TrustOutcome{}, err
		}
		if written.recorded {
			outcome.Recorded = true
			return outcome, nil
		}
		if written.refusal != "" {
			return TrustOutcome{}, fmt.Errorf("update %s: %s", decision.file.path, written.refusal)
		}
		select {
		case <-ctx.Done():
			return TrustOutcome{}, fmt.Errorf("%s kept changing while it was being updated: %w", decision.file.path, ctx.Err())
		case <-time.After(delay/2 + rand.N(delay)):
		}
	}
}

func (r *Registry) WithLaunchArgs(harnessName string, args []string) *Registry {
	hc, ok := r.Get(harnessName)
	if !ok || len(args) == 0 {
		return r
	}
	hc.ExtraArgs = append(cloneStrings(args), hc.ExtraArgs...)
	cfg := *r.cfg
	cfg.Harnesses = make(map[string]config.HarnessConfig, len(r.cfg.Harnesses)+1)
	for name, existing := range r.cfg.Harnesses {
		cfg.Harnesses[name] = existing
	}
	cfg.Harnesses[strings.TrimSpace(harnessName)] = hc
	view := NewRegistry(&cfg, r.runner)
	view.homeDir = r.homeDir
	return view
}
