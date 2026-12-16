# dispatch

Dispatch is a TUI for orchestrating AI coding agents across local and remote Rex Server machines: dispatching, queueing, monitoring, and recovering them from one place.

## Installation

```sh
curl -fsSL https://raw.githubusercontent.com/Kareeme246/dispatch/main/install.sh | sh
```

Or with Go:

```sh
go install github.com/Kareeme246/dispatch/cmd/dispatch@latest
```

## Quick Start

```sh
dispatch                       # Open the TUI
dispatch doctor --all          # Check the orchestrator and remote workers are ready
dispatch host register worker1 ssh://worker1.local --setup-rex --add-monitor
```

## How Dispatch Gives Your Agents Context

Every run gets four layers of context:

1. **Environment**: `$DISPATCH_RUN_ID`, `$DISPATCH_PROJECT`, `$DISPATCH_TASK`, `$DISPATCH_ARTIFACT_DIR`, `$DISPATCH_DESIGN_HOOK`, `$DISPATCH_DELIVERY_HOOK`, `$DISPATCH_BRANCH`, plus harness profile variables such as `CLAUDE_CONFIG_DIR`.
2. **Workflow contract**: a thin system prompt that points the agent at the skills and CLIs it can use (`lavish-axi`, `no-mistakes`, `gh-axi`) and its sub-agent budget.
3. **Task**: a clean, issue-only `prompt.md`.
4. **Telemetry and artifacts**: live status through `rex events`, remote Lavish boards opened with `rex -S <host> forward open`, and outputs indexed from `$DISPATCH_ARTIFACT_DIR/`.

Each run's prompts, events and artifacts are kept in `~/.dispatch/runs/<project>/<run-id>/`.

## CLI Automation

Everything the TUI does is also a CLI command. Output is TOON by default, with `--json` and `--fields` for scripts and agents.

```sh
dispatch run start \
  --project my-repo \
  --issue 42 \
  --task design+implement \
  --design-hook lavish-axi \
  --harness claude-work \
  --model opus \
  --effort high \
  --subagents 2-5 \
  --host auto \
  --priority high \
  --delivery adversarial
```

Run `dispatch --headless` or `dispatch status` for a text dashboard instead of the TUI.

## Daemon and Recovery Lifecycle

- **Auto-start**: `dispatch` and `dispatch run start` start `dispatch daemon` in the background (logs in `~/.dispatch/daemon.log`).
- **Inspect**: `dispatch daemon status`
- **Stop**: `dispatch daemon stop`
- **Resume after a Rex restart**: `dispatch run resume <run-id>` (worktrees are kept on disk)
- **Proxy a remote board or server**: `dispatch run proxy <run-id>`
- **Clean up a worktree**: `dispatch run cleanup <run-id>`

## Build from Source

```sh
git clone https://github.com/Kareeme246/dispatch.git
cd dispatch
make build    # produces ./dispatch
make check    # the full gate (scripts/verify.sh): guardrails, format, vet, lint and race tests
make dev      # install your working tree to ~/.local/bin/dispatch and restart the daemon
```

`make dev` is the quickest way to try a change before pushing it. The version it reports (`dispatch version`) ends in `-dirty` when it includes uncommitted changes, and `dispatch update` puts the latest release back.
