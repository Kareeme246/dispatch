# Dispatch

Dispatch runs coding agents (Claude Code, Codex, Antigravity and others) on
GitHub and Linear issues (and other trackers with a connector), on this machine
or on remote Rex hosts such as a build server.
Each run gets its own git worktree, a Rex terminal, a priority queue slot, and
a lifecycle that ends when its work is delivered. Use the `dispatch` CLI for
all of it. Never edit `~/.dispatch` files directly.

## When to use it

- The user asks to hand an issue to an agent, or to run work "on pro16", "on
  the server" or "in parallel": dispatch a run.
- The user asks what their agents are doing, or whether something finished:
  read the dashboard or a run.
- You want to offload a well-scoped issue while you keep working: dispatch it
  and check back with `dispatch run wait`.

## Read the output

Every command prints TOON, a compact table format, and ends with `help[]`
lines naming the next commands to run. Follow them. Add `--json` for
machine-readable output and `--fields a,b,c` to choose table columns.

## Orient yourself

```sh
dispatch status              # projects, live runs, hosts with headroom
dispatch project ls          # registered repositories (the --project names)
dispatch host ls             # hosts: alias, verdict (free/busy/saturated), active runs
dispatch issue ls --project app
dispatch issue view 42 --project app
dispatch issue view ENG-12 --project app   # a Linear issue
dispatch issue create --project app --source linear --title "Fix login" --priority high
dispatch issue create --project app --source linear --schema   # inspect source-specific fields
dispatch connector ls        # issue sources (github, linear, external) and whether they are ready
```

Issue IDs pick their source: `42` is a GitHub issue, `ENG-12` is a Linear
issue and `D-3` is a dispatch issue (one kept by dispatch itself, see below).
Pass `--source NAME` when an ID could belong to more than one source. A project
uses Linear once it has a team: `dispatch project set app --source linear=ENG`
(ask the user first).

Dispatch works on registered projects. If the repository is missing, register
it with `dispatch project add /path/to/repo` (ask the user first). Remote hosts
are set up once with `dispatch host register NAME ssh://HOST --setup-rex
--add-monitor` and checked with `dispatch doctor --all`.

## Dispatch a run

```sh
dispatch run start --project app --issue 42 --host pro16
dispatch run start --project app --issue ENG-12 --issue ENG-13 --host pro16
dispatch run start --project app --issue linear:ENG-12,github:42 --host auto
```

- `--issue`: repeat `--issue`, pass a comma-separated list, or prefix entries with `source:id` (for example `linear:ENG-12,github:42`) to dispatch multiple related issues together to one agent run.
- `--host`: a host alias from `dispatch host ls`, or `auto` (the default) to
  pick the host with the most headroom. Use the host the user named.
- `--task`: `implement` (default), `design`, or `design+implement`.
- `--context`: anything the user said that the issue does not. It is added to
  the agent's prompt as guidance from the user.
- `--harness`: the agent to run, such as `claude`, `codex` or `agy`; see
  `dispatch harness ls`. `--model` and `--effort` override its defaults.
- `--review`: `adversarial` (reviewed by the `no-mistakes` pipeline), `self`
  (the agent reviews its own diff), or a custom `hooks.review` name.
- `--merge`: `yolo` (the agent merges once review and CI pass) or `human` (the
  PR stays open for the user). Omit both to use the user's defaults
  (`hooks.default_review` and `hooks.default_merge`); pass `--merge human` when
  the user wants to look at the PR first.
- `--split-review` / `--no-split-review`: override `hooks.split_review_block`
  to run `no-mistakes` in a right split-screen Rex block instead of inline.
- `--priority`: `critical`, `high`, `normal` (default) or `low`.
- `--idempotency-key KEY`: makes retries safe; the same key returns the same run.

When there is no issue for the work, describe it instead and dispatch creates
one for the project (source `dispatch`, IDs `D-1`, `D-2`, ...):

```sh
dispatch run start --project app --title "Bump lipgloss" --body "Fix sidebar widths" --host pro16
```

`--body-file PATH` (or `-` for stdin) reads a longer description. A dispatch
issue then behaves like any other: it shows in `dispatch issue ls`, can be
dispatched again with `--issue D-1` or in a list (`--issue D-1,github:42`), and
closes when its run's PR merges. `dispatch issue create --project app --source
dispatch --title "..."` files one without starting a run, and
`dispatch issue close D-1 --project app` or `dispatch issue reopen` changes its
state by hand.

Dispatch refuses a second live run for the same issue and task and returns the
existing one. Pass `--force` only when the user wants a parallel attempt.

The command returns at once with the run ID while the run is queued. It starts
when its host has room: the daemon rechecks every 15 seconds and whenever a slot
frees up. A run with a named host waits for that host, so prefer `--host auto`
unless the user named one. `dispatch queue ls` says what each run waits for.

## Follow a run

```sh
dispatch run wait RUN_ID                 # block until it needs attention or ends
dispatch run wait RUN_ID --until done --timeout 2h
dispatch run inspect RUN_ID              # status, PR, worktree, events, artifacts
dispatch run logs RUN_ID                 # structured telemetry
dispatch run ls                          # live runs
dispatch run ls --history                # finished, failed and cancelled runs
```

`run wait` returns when the run is waiting for someone (`blocked`, `idle`),
`parked`, `awaiting-merge`, `disconnected` past `recovery.disconnect_timeout`, or
ended. With `--until done` it waits for the merge. Tell the user what it needs; don't answer an agent's
questions for the user.

## Lifecycle

| Status | Meaning |
| --- | --- |
| `queued` | Waiting for a host slot. |
| `provisioning` | Leasing a worktree and opening its Rex terminal. |
| `working` | The agent is working. |
| `blocked` | The agent waits for an answer, a permission or a review. |
| `idle` | The agent finished a turn and waits for the user. |
| `disconnected` | The remote Rex host is unreachable. Dispatch probes with host-coalesced backoff and auto-reconciles on reconnect; after `recovery.disconnect_timeout` (default `5m`), `run wait` unblocks for attention. |
| `parked` | The agent stopped before delivering (user suspended it, its harness crashed/exited, or its terminal closed). Its worktree is kept and it can be resumed manually. |
| `awaiting-merge` | The agent is closed while its open PR waits for a human to merge it. No host slot is used and the worktree is kept. |
| `finished` | Delivered: its PR merged, its issue closed, or the agent reported it finished. |
| `failed` | It could not run, and nothing is left to resume. |
| `cancelled` | Someone cancelled it, closed it before delivery or discarded its work. |

Dispatch checks delivery on its own. When a run's PR merges (or its issue
closes with no PR open) and the agent isn't working, dispatch closes the
agent's terminal, returns the worktree if nothing would be lost, and moves the
run to history. A worktree with uncommitted or unpushed work is kept, and the
run's message says why.

Dispatch checks delivery right after an agent goes from working or blocked to
idle, and again every 45 seconds, so a session closes on its own soon after its
PR merges.

How a run finishes depends on its merge policy:

- `yolo`: once the agent has opened and merged its PR, it runs
  `dispatch run finish --wait`, or `sh "$DISPATCH_FINISH_SCRIPT" --wait` when
  `dispatch` is not on `PATH`. The command checks that the worktree is clean,
  that CI checks pass and that the PR merged, then closes the session. A
  non-zero exit means something still blocks the merge: fix it and run the
  command again.
- `human`: the agent leaves the PR open and does not call `run finish` or
  `$DISPATCH_FINISH_SCRIPT`. Dispatch closes the session once a human merges
  the PR. `dispatch run release RUN_ID` closes the agent earlier and keeps
  tracking the PR as `awaiting-merge`: the run finishes and its worktree is
  returned on merge, and it becomes `cancelled` if the PR is closed unmerged.

## Act on runs

```sh
dispatch run suspend RUN_ID             # stop the agent terminal, keep its worktree (parked)
dispatch run release RUN_ID             # close the agent of a run with an open PR, keep its worktree, track the PR until it merges (resume brings the agent back)
dispatch run close RUN_ID [--force|--save-progress] # stop the agent, return its worktree, move to history (--save-progress snapshots dirty/unpushed work to a dispatch/saved/... git branch first; offline --force defers remote cleanup)
dispatch run review [RUN_ID] [--intent TEXT] [--yes]  # start no-mistakes in a right split Rex block
dispatch run finish [RUN_ID] [--wait]   # verify clean worktree + merged PR/CI, then close out
dispatch run resume RUN_ID              # restart a parked run's exact harness session (by stored harness_session_id) with recovery context
dispatch run resume --interrupted       # resume all crashed/interrupted parked runs (or --all for every parked run)
dispatch run cleanup RUN_ID [--save-progress]  # return a kept worktree (--save-progress snapshots dirty/unpushed changes to a dispatch/saved/... git branch first)
dispatch prune [--yes] [--older-than 7d|--all] [--include-parked] [--save-progress|--force] [--prune-orphans]  # dry-run by default; prune old terminal runs, local/remote run dirs, stale worktrees, treehouse pools, and daemon.log
dispatch run cancel RUN_ID              # stop a queued or live run (leaves worktree leased; an offline remote agent is stopped on reconnect)
dispatch run focus RUN_ID               # show the agent's terminal to the user in Rex
dispatch run proxy RUN_ID               # open a remote run's Lavish board or dev server locally
dispatch run actions [RUN_ID]           # what runs are waiting for, with the full permission prompt and its hash
dispatch run act RUN_ID open-board      # open the run's Lavish board (also: open-review, jump, approve-design)
dispatch run act RUN_ID approve --prompt HASH  # or deny; sends nothing if the prompt changed
dispatch config show                    # inspect hooks.split_review_block, updates.check and defaults
dispatch config set hooks.split_review_block true
dispatch config set updates.check false # disable automatic 24h update checks (or set DISPATCH_NO_UPDATE_CHECK=1)
dispatch update --check                 # check latest release and install-method update command
dispatch update                         # self-update (install.sh / go install) or show Homebrew upgrade command
dispatch queue ls                       # queued runs; dispatch queue reprioritize RUN_ID --priority high
```

Ask before suspending, releasing, closing, finishing, cancelling, cleaning up or resuming
a run you didn't start: these act on someone else's work. `--force` on
`run close` or `run finish` discards uncommitted and unpushed work, so use it
only when the user agrees to lose that work. Never use `run act` to `approve`,
`deny` or `approve-design` unless the user told you to for that prompt or
design: show them the prompt from `run actions` and let them decide. Use `run focus` only when the user
wants to see the agent.

## Where things live

Each run keeps its prompts, `events.jsonl`, `debug.jsonl` and artifacts in
`~/.dispatch/runs/PROJECT/RUN_ID/`; `dispatch run inspect` prints the paths.
Agents inside a run see `$DISPATCH_RUN_ID`, `$DISPATCH_HARNESS_SESSION_ID`, `$DISPATCH_ISSUES`, `$DISPATCH_ARTIFACT_DIR` and
`$DISPATCH_BRANCH`, and should save files the user should see in the
artifact directory.

When a command fails, its `help[]` lines say how to recover. `dispatch doctor`
checks the tools on this machine and `dispatch daemon status` the scheduler.
