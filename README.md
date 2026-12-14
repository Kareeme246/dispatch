# dispatch

`dispatch` is an [AXI](https://axi.md/)-compliant CLI and Bubble Tea TUI for dispatching, queueing, and monitoring interactive AI coding agents across local and remote **Rex Server** machines.

## Features

- **TUI by default in a terminal, AXI CLI everywhere**:
  - Run `dispatch` in an interactive terminal to open the TUI directly (just like `claude`).
  - Run `dispatch` in a non-TTY / agent shell, or pass `dispatch --headless`, `dispatch status`, or `--json` for the content-first AXI TOON dashboard.
  - Every TUI action maps 1:1 to a flag-automatable CLI command with TOON default output, `--json`, `--fields`, and actionable `error:` + `help[N]:` recovery hints.
- **First-Run Onboarding & 2-Tab Settings (`s`)**:
  - First launch with 0 projects opens a 3-step onboarding flow: **1. Companion Tools** (one-keystroke install/update for `treehouse`, `gh-axi`, `resource-monitor-axi`, `lavish-axi`, `no-mistakes`), **2. Harnesses & `$HOME` Accounts** (auto-detects `~/.claude-*` / `~/.codex-*` profiles like `claude-work` with green `✓` toggles), and **3. Add First Project** (opens the built-in Directory Explorer).
  - Press `s` anytime for the **2-Tab Settings** modal (`[1 Harnesses]` | `[2 Tools & Updates]`) to toggle/add harness profiles, install/update companion tools, self-update `dispatch`, or re-run onboarding (`o`).
- **3-Column TUI**:
  - Left sidebar: **`[+ Add Project]` pinned at the top** opening a built-in **TUI Directory Explorer** (with `[git]` badges, Vim/arrow/mouse browsing, and manual path fallback) above your registered projects.
  - Middle pane: running/queued agents with live **OSC 7501** + event-driven `rex events --all --json` status indicators (cyan spinner working, **yellow** dot blocked/waiting on plan, permission, or Lavish review, blue dot finished, red dot failed, amber clock queued), `R` to resume interrupted runs, `p` to proxy remote Lavish boards/servers, plus live Host Headroom strip.
  - Right pane: tabbed issue sources (`GitHub` via `gh-axi`; `Linear` Phase-2 provider stub; extensible `Provider` interface) with vertical unnumbered issue list + detail preview.
- **4-Layer Hybrid Dispatch Contract**:
  - **Layer 1**: Exports `$DISPATCH_RUN_ID`, `$DISPATCH_PROJECT`, `$DISPATCH_TASK`, `$DISPATCH_ARTIFACT_DIR`, `$DISPATCH_DESIGN_HOOK`, `$DISPATCH_DELIVERY_HOOK`, `$DISPATCH_BRANCH`, plus profile env vars (e.g. `CLAUDE_CONFIG_DIR`).
  - **Layer 2**: Thin system workflow contract (`--append-system-prompt-file` on `claude`, `--append-system-prompt` on `pi`, structured fallback elsewhere) activating live skills/CLIs (`lavish-axi`, `native-plan`, `no-mistakes`, `gh-axi`) and sub-agent budgets (`0`, `2-5`, `5-10`, `10+`).
  - **Layer 3**: Clean issue-only `prompt.md`.
  - **Layer 4**: Live telemetry via `rex events` + OSC 7501, auto-opened remote Lavish boards via `rex -S <host> forward open`, and indexed `$DISPATCH_ARTIFACT_DIR/` outputs.
- **Rex-Only Remote Workers & Restart Recovery**:
  - Single local `dispatch daemon` communicating over `~/.dispatch/daemon.sock`, polling `resource-monitor-axi --json` (orchestrator-only), leasing isolated `treehouse` worktrees, and opening interactive tabs inside **Rex Server** (`rex` locally and `rex -S <host>` remotely — zero `tailscale` dependency, zero custom remote `dispatch` daemon).
  - On Rex server restarts, worktrees stay preserved on disk and can be resumed with `dispatch run resume <run-id>` (or `R` in the TUI).
- **Human-Readable JSON Store (`~/.dispatch/`)**: Atomic, flock-guarded `~/.dispatch/state.json` + immutable per-run folders (`~/.dispatch/runs/<project>/<run-id>/`) storing `manifest.json`, `system_prompt.md`, `task_prompt.md`, `prompt.md`, `events.jsonl`, and `artifacts/`.

## Installation

### Release Binary (`curl | sh`) — Public Releases
```sh
curl -fsSL https://raw.githubusercontent.com/Kareeme246/dispatch/main/install.sh | sh
```
*(Displays step-by-step progress, download progress bar, and checksum verification.)*

### From Go
```sh
go install -v github.com/Kareeme246/dispatch/cmd/dispatch@latest
```
*(Pass `-v` for live download & package build progress.)*

### Maintaining & Updating
```sh
dispatch update --check        # Check for a newer dispatch release
dispatch update                # Upgrade dispatch in place
dispatch tools update --all    # Update treehouse, gh-axi, resource-monitor-axi, lavish-axi, no-mistakes
dispatch daemon stop && dispatch daemon start
```
You can also run all tool installs/updates and `dispatch` self-updates inside the TUI via **`s` → `[2 Tools & Updates]`** (`i` install, `u` update, `U` update all).

## Quick Start

```sh
dispatch                       # Opens first-run onboarding & TUI in an interactive terminal
dispatch doctor --all          # Verify orchestrator & remote worker readiness
dispatch tools ls              # Inspect companion tool status
dispatch harness ls            # Inspect auto-detected harnesses & $HOME profiles
dispatch host register worker1 ssh://worker1.local --setup-rex --add-monitor
```

### Full CLI Automation Example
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
  --subagents-note "Use parallel sub-agents for tests and docs" \
  --host auto \
  --priority high \
  --delivery adversarial
```

## Daemon & Recovery Lifecycle

- **Auto-start**: `dispatch` (TUI) and `dispatch run start` auto-start `dispatch daemon` detached (`~/.dispatch/daemon.log`).
- **Inspect**: `dispatch daemon status`, `dispatch status`, or `dispatch --headless`
- **Graceful stop**: `dispatch daemon stop`
- **Force kill**: `kill $(cat ~/.dispatch/daemon.pid)`
- **Resume after Rex restart**: `dispatch run resume <run-id>`
- **Proxy remote board/server**: `dispatch run proxy <run-id>`
- **Worktree cleanup**: `dispatch run cleanup <run-id>` (returns the leased `treehouse` worktree)
