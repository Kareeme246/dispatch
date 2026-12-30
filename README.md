# dispatch

Dispatch is a TUI for running AI coding agents on this machine and on your own servers: dispatching, queueing, monitoring, and recovering them from one place. Servers keep working while your laptop sleeps.

Read the full documentation at [offlinestudios.net/dispatch/docs](https://offlinestudios.net/dispatch/docs).

## Installation

```sh
curl -fsSL https://raw.githubusercontent.com/Kareeme246/dispatch/main/install.sh | sh
```

Or with Go:

```sh
go install github.com/Kareeme246/dispatch/cmd/dispatch@latest
```

### Updating

```sh
dispatch update --check        # Check for a newer release and show the command for your install method
dispatch update                # Update in place, or print the command to run when dispatch must not do it itself
```

Dispatch displays the current version in the top-right of the TUI (switching to `vX.Y.Z ↑` when an update is available, with full build metadata in Settings → **about**), checks for newer releases in the background (cached for 24 hours in `~/.dispatch/update-check.json`), and surfaces a notice in the TUI footer, Settings → **tools**, Settings → **about**, and `dispatch status` / `dispatch version` / `dispatch doctor`. Press `⇧U` on the main screen (`update_dispatch` in `[keys.main]`) to check for updates, self-update directly when supported (also shown in the footer update pill at 72 columns and wider), or open Settings → **tools** otherwise; in Settings → **about**, press `c` to check and `u`/`Enter` to update or copy the update command when an update is available. It detects how `dispatch` was installed so updates never shadow an existing binary:

- **Shell script (`install.sh`)**: updates the running binary's directory (`DISPATCH_INSTALL_DIR`) with the verified release archive (or prints the exact command if the directory is not writable).
- **Go install (`go install`)**: runs `go install` for the latest release into the running binary's directory when `go` is on `PATH`, instead of dropping a second binary in `~/.local/bin`.
- **Homebrew**: never overwrites Homebrew-managed Cellar files; reports the available version and prints `brew upgrade dispatch`.
- **Anything else** (a source checkout, `go run`, a renamed binary): prints the command to run and changes nothing.

Development builds never show update notices on their own; `dispatch update --check` still reports the latest release.

To disable automatic background update checks, set `DISPATCH_NO_UPDATE_CHECK=1` or run `dispatch config set updates.check false`.

## Quick Start

The TUI needs a terminal of at least 32x8, so it also works in Rex [on a phone](https://offlinestudios.net/dispatch/docs/guide/tui#on-a-phone). Smaller terminals show a centered `terminal too small` message instead of the dashboard.

```sh
dispatch                       # Open the TUI
dispatch doctor --all          # Check that this machine, its hosts and issue sources are ready
```

On first launch (before onboarding is completed and with no projects configured), `dispatch` opens a 5-step guided setup walkthrough covering companion tools & live boards (`lavish-axi`), harnesses & named profiles, sandboxes, remote Rex servers, and projects. Re-run it at any time with existing settings preserved via **replay onboarding** in Settings (`,`) > **workflow** or **tools** (or press `o` on the project, harnesses, tools, or workflow tabs).

To run agents on another machine too, see [Master and Servers](#master-and-servers).

## Master and Servers

The machine you work on is the **master**. It holds your projects, issues and queue, and decides what runs where. A **server** is another machine that runs agents for it. A server has its own dispatch daemon: once it has a run, it starts it, follows it, checks its PR, and cleans up by itself, also while the master sleeps or is offline. The master shows its runs next to your own. There is one master for now, with as many servers as you like. [Architecture & Sync](https://offlinestudios.net/dispatch/docs/servers/architecture) explains how it works.

A server clones a project from its `origin` remote, so a project without one runs only on the master. If you add a remote later, the next dispatch picks it up.

### Set up a server

The server needs `git`, [Rex](https://www.superlogical.com/rex), `treehouse`, `gh` (signed in) and at least one coding agent, and Rex must be able to reach it from the master (`rex -S <host> whoami`). macOS and Linux work, on Intel and ARM.

```sh
dispatch host register worker1 ssh://worker1.local --setup-rex --add-monitor   # only if `dispatch host ls` does not show it yet
dispatch server setup worker1
dispatch server ls                    # link, version, slots in use and queue
```

In the TUI, onboarding and Settings > **workflow** > **remote servers** show each remote server's live version, slots and link state, and let you add hosts, set up a `not set up` host (`s`), update one (`u`) or all (`U`), or copy the CLI command (`y`).

Setup checks the machine first and changes nothing if something is missing. It then installs the same dispatch version in `~/.local/bin`, starts it as a background service, and hands over runs an older dispatch left on that host. Run it again at any time; it continues where it stopped. No port is opened and no credentials are copied: the master reaches the server through Rex. Ctrl+C is safe during setup and update: they clean up first, and once the new version is being put in place they finish the restart before they stop. A second Ctrl+C quits at once.

- Runs still working on that host under an older dispatch block setup until they end.
- On macOS the service starts when that user logs in, so turn on automatic login for a server without a screen. On Linux, setup asks systemd to keep it running without a login and says so if that was refused.
- A host that is known but not set up shows as `not set up` and takes no runs.

### Update, limit, remove

```sh
dispatch server update --all          # after updating dispatch here; agents keep running
dispatch config set scheduler.host_limits.worker1 6   # how many runs worker1 takes (default 3, 0 takes no new runs)
dispatch server remove worker1        # stop using it; refused while it has unfinished runs
```

A server with another protocol version shows `needs-update`. It finishes what it has and takes nothing new until you update it. Servers are never updated automatically: when remote servers are configured, Settings > **tools** lists each machine's version inline under a selectable **machines** row (`Enter` opens **remote servers** to update one or all), and both Settings > **tools** and Settings > **workflow** show a behind summary when a server is behind this machine's release version (development builds are not flagged as behind). The TUI refuses to downgrade a server running a newer release. Press `Esc` during a TUI setup or update to stop it gracefully.

### When a server is offline

- Its runs show as `disconnected` with the state they were last seen in. They carry on there, and are never started a second time elsewhere.
- Commands on those runs fail with `worker1 is offline; try again when it is back` and change nothing.
- Logs and artifacts already copied to the master stay readable.
- New `auto` runs go to other hosts. Runs that name the server wait on the master.

If the machine is gone for good, `dispatch server remove worker1 --force` cancels its runs on the master.

While the master is away, servers finish runs whose PR merged. A run that ends by closing a Linear issue without a PR waits until the master is back, because only the master can read Linear.

## Issue Sources

Dispatch reads and creates issues across GitHub, Linear, and any tracker you connect through an external connector.

```sh
export LINEAR_API_KEY=lin_api_...                 # or linear.api_key in ~/.dispatch/config.yaml
dispatch project set my-repo --source linear=ENG  # use Linear team ENG for this project
dispatch issue ls --project my-repo               # GitHub, Linear and dispatch issues together
dispatch issue create --project my-repo --source linear --title "Add search" --priority high
dispatch issue create --project my-repo --source linear --schema
dispatch run start --project my-repo --issue linear:ENG-42
dispatch run start --project my-repo --issue linear:ENG-42 --issue linear:ENG-43
dispatch run start --project my-repo --issue linear:ENG-42,github:12
```

In the TUI, press `Space` on the **Issues** tab to select several issues (`Esc` clears the selection), then press `d` or `Enter` to dispatch them together to one agent run. Press `Shift+N` on the **Issues** tab to open the internal issue editor with source tabs, markdown description editing, dynamic source-specific fields (GitHub labels/assignees/milestone/type, Linear priority/labels/assignee, or custom connector schema fields), `Ctrl+S` to create, and `Ctrl+D` to create and dispatch immediately. The editor auto-saves the last draft per project and source: pressing `Esc` closes it without losing typed content, and reopening restores the draft with a visible `draft restored` state. Press `Ctrl+R` to retry the source fields if they failed to load.

Issue rows show the state, source, ID, title, first label and assignee, and `Shift+I` opens the full issue. State, priority and labels render as filled badges by default. Switch to colored text under Settings > workflow, or set `ui.issue_meta_style: label` in `config.yaml`. GitHub assignees and label colors are read with `gh`.

No issue yet? Describe the work and dispatch creates one for you:

```sh
dispatch run start --project my-repo --title "Bump lipgloss" --body "Fix sidebar widths"
```

In the TUI, press `c` in a project and the dispatch wizard asks for a title and description first. The wizard always ends on a confirm step, and only `Enter` or `y` there starts the agent (an `Enter` held down or repeated from an earlier step is ignored); its draft is also auto-saved per project and restored with a visible `draft restored` state when you reopen it after cancelling. On any option step, saved defaults are marked `(default)` and start highlighted; press `s` to save the highlighted option as your default in `config.yaml` (under `defaults.*`, reusing `hooks.default_design`, `hooks.default_review`, and `hooks.default_merge`), or press `f` to fill the current and remaining steps with defaults (leaving `context` as-is) and jump to confirm. Both keys are shown in the hint bar and can be changed under `[keys.wizard]` in `keys.toml`. To file one without starting an agent, pick the **Dispatch** tab in the issue editor (`Shift+N`) or run `dispatch issue create --source dispatch`. These issues belong to dispatch itself: they show as `(dispatch) D-1` alongside GitHub and Linear issues, can be selected together with them (`--issue dispatch:D-1,github:12`), go through the same run lifecycle, and close when their PR merges (or with `x` on the Issues tab, or `dispatch issue close dispatch:D-1 --project my-repo`).

GitHub issues come from the project's remote through `gh-axi`. Linear issues come from the team you set, and a Linear run finishes when its PR merges or its issue is completed with no PR open. When the PR merges, dispatch moves the run's Linear issues to the team's first completed state (usually Done). If Linear cannot be reached it keeps trying for a week, and an issue that is already completed or canceled stays as it is. In Settings > **connectors**, select Linear to save an API key or OAuth client ID: `o` generates a PKCE authorize URL that is shown in the modal with `y` to copy and `O` to open (the browser callback listener is not wired yet), and pressing `x` twice confirms clearing stored credentials (the modal says when nothing is stored or when `LINEAR_API_KEY` still comes from the environment). Every issue is written as `source:id` (`github:42`, `linear:ENG-42` or `dispatch:D-1`), because the same ID can exist in more than one source. `dispatch connector ls` shows which sources are ready.

To add another tracker, write a small executable that speaks the [connector protocol](https://offlinestudios.net/dispatch/docs/automate/connectors) and register it with `dispatch connector add`. Connectors run without a shell, with a minimal environment, a timeout and capped output, and everything they return is validated and stripped of terminal escape sequences. The [security model](https://offlinestudios.net/dispatch/docs/automate/connectors#security-model) has the details.

## How Dispatch Gives Your Agents Context

Every run gets four layers of context:

1. **Environment**: `$DISPATCH_RUN_ID`, `$DISPATCH_PROJECT`, `$DISPATCH_TASK`, `$DISPATCH_ISSUES`, `$DISPATCH_ARTIFACT_DIR`, `$DISPATCH_DESIGN_HOOK`, `$DISPATCH_REVIEW_HOOK`, `$DISPATCH_MERGE_POLICY`, `$DISPATCH_BRANCH`, `$DISPATCH_REPO`, `$DISPATCH_FINISH_SCRIPT`, `$DISPATCH_HARNESS_SESSION_ID` (when set), and `$DISPATCH_SPLIT_REVIEW_BLOCK` (when enabled), plus harness profile variables such as `CLAUDE_CONFIG_DIR`.
2. **Workflow contract**: a thin system prompt that points the agent at the skills and CLIs it can use (`lavish-axi`, `no-mistakes`, `gh-axi`) and its sub-agent budget, plus any extra context you typed in the wizard or passed with `--context`.
3. **Task**: a clean, issue-only `prompt.md`.
4. **Telemetry and artifacts**: live status through `rex events`, Lavish boards on any host opened with `dispatch run act <run-id> open-board`, and outputs indexed from `$DISPATCH_ARTIFACT_DIR/`.

Each run's prompts, events and artifacts are kept in `~/.dispatch/runs/<project>/<run-id>/`.

## Run Lifecycle

| Status | Meaning |
| --- | --- |
| `queued`, `provisioning` | Waiting for a host slot, then leasing a worktree and opening a Rex terminal (transient connection errors retry up to 2 times). |
| `working`, `blocked`, `idle` | The agent is live: working, waiting on you, or done with its turn. |
| `disconnected` | Dispatch cannot see the agent: its server is offline, or Rex stopped answering. The run carries on and is picked up again when the connection returns. If Rex stays away longer than `recovery.disconnect_timeout` (default `5m`), the run asks for attention and frees its slot. |
| `parked` | The agent stopped before delivering (you suspended it, its harness crashed/exited, or its terminal closed). Crash output and exit code are captured, the dead terminal is cleared, and the worktree is kept for manual resume or close. |
| `awaiting-merge` | You closed the agent of a run whose PR is open. Its host slot is free and its worktree is kept while dispatch tracks the PR: it finishes and cleans up when the PR merges, and becomes `cancelled` when the PR is closed unmerged. |
| `finished` | Delivered: its PR merged, its issue closed, or the agent reported it finished. |
| `failed`, `cancelled` | It could not run, or someone cancelled it, closed it before delivery or discarded its work. |

Dispatch watches each run's pull request. Once it merges (or the issue closes with no PR open) and the agent isn't working, dispatch closes the agent's Rex terminal, returns the worktree when nothing would be lost, and moves the run to the **History** tab (`dispatch run ls --history`). Worktrees with uncommitted or unpushed work are kept, and the run says why. Agents that merge their own PR can close out sooner with `dispatch run finish --wait`, which waits for CI and the merge and checks that the worktree is clean first.

### How queued runs get a host

The daemon rechecks the queue every `scheduler.poll_interval` (default `15s`) with a fresh load reading, and at once when a run is added, reprioritized, finishes starting or frees its slot. Higher priority goes first, then the oldest.

- **Named host**: the run waits for that host and never moves. A server gets it at once and queues it there, so it starts even if the master is asleep by then.
- **`auto`**: the run goes to the host with the most headroom, from CPU, memory and the share of its run slots in use. It skips hosts that are busy, are not set up as a server, are offline, or do not have the agent installed. If the connection fails before the run has a worktree, the retry prefers another host.
- **Starting**: each host starts one run at a time, so the next placement sees the new load, and a slow host does not hold up the others.
- **Load readings**: if `resource-monitor-axi` fails, the last reading is used for up to 2 minutes. After that, only this machine is used.
- **Limits**: a host takes up to 3 runs by default. Agents waiting for you still hold their slot; suspend one to free it. Changes apply without a daemon restart.

```sh
dispatch config set scheduler.max_concurrent_per_host 4   # this machine
dispatch config set scheduler.host_limits.worker1 6       # a server (0 takes no new runs, default resets it to 3)
```

A server enforces its own limit and keeps it when the master is away. Setting it needs the server to be online.

## Folder Trust

Agents ask whether you trust a folder the first time they open it, which would leave a dispatched run waiting. Before each start and resume, dispatch checks the leased worktree and trusts it for that agent, on the machine that runs it. Permission prompts and sandboxing are unchanged.

| Agent | How the worktree is trusted |
| --- | --- |
| Claude Code | An entry for the worktree in the profile's `.claude.json`. If the repository commits its own allow rules or extra directories, Claude still asks about those until you trust the main checkout. |
| Antigravity | An entry in `trustedWorkspaces` in `~/.gemini/antigravity-cli/settings.json`. |
| Codex | A `-c projects={...}` override for that session only. |
| Pi | `--approve` for that session only. |
| OpenCode | Nothing to do: it has no folder trust prompt. |

The path must resolve to a linked worktree of the registered project's repository, and can't be your home directory or a parent of it. If a check fails, or you marked the project as untrusted, the agent launches normally and `dispatch run inspect <run-id>` says why.

## Sandboxed Agents

By default an agent runs on the machine itself, with your files and logins. One setting starts every new agent in a sandbox instead, with [NVIDIA OpenShell](https://docs.nvidia.com/openshell), [Docker Sandboxes](https://docs.docker.com/ai/sandboxes/) (`sbx`), or [Tart](https://tart.run) macOS VMs (`tart`):

```sh
dispatch sandbox setup openshell                 # builds missing images, sets the network rules, asks for missing credentials
dispatch sandbox test                            # starts one, clones a project, asks the agent for one answer
dispatch config set sandbox.provider openshell   # or docker, tart, or none; also in Settings > workflow
dispatch project set my-ios-app --sandbox tart   # optional per-project override (also in Settings > project; cannot disable a global sandbox)
```

**What it does.** The repository is cloned from GitHub inside the sandbox and nothing from the machine is mounted, so the agent cannot read your files, use your logins or leave something behind that git runs later. Its permission prompts are off, because the sandbox is the boundary. A run that should have a sandbox never starts without one: it waits, or fails with the check that did not pass. Status, questions, approvals, resume and the files an agent writes work as for other runs.

**What stays open.** OpenShell and Docker restrict egress to named hosts, and Tart uses Softnet to isolate VMs from the host and LAN. Neither stops all data from leaving: GitHub accepts pushes, and model providers fetch web pages for the agent. An agent can also do everything your GitHub token allows. Use a fine-grained token for only the repositories you dispatch to.

**What is different.** The agent starts from what is on GitHub, so commits you did not push are not there. Dependencies are installed for each run. It works for repositories on github.com with Claude Code, Codex and Antigravity. OpenShell and Docker run Linux, while Tart runs ephemeral macOS VMs on Apple Silicon Macs (up to 2 concurrent VMs per host under Apple's `Virtualization.framework` limit: default 1 on the master, 2 on a server) for macOS and iOS builds. Arbitrary port forwards, split reviews and `--save-progress` are not available, and HTML from a sandbox is not opened directly from disk (live Lavish boards and `dispatch artifact open --lavish` run through dispatch's host-managed strict-CSP proxy instead).

### Credentials

OpenShell and Docker keep the real values on the host and put them into requests to approved hosts, leaving only placeholders inside the sandbox. Tart stores scoped credentials in macOS Keychain (`dispatch-tart-*`) and injects them over stdin into an ephemeral file inside the VM that is deleted on stop. Dispatch does not store or print secret values.

| | OpenShell | Docker | Tart |
| --- | --- | --- | --- |
| GitHub | fine-grained token, or your `gh` login | the same | fine-grained token, or your `gh` login |
| Claude Code | API key, or the token from `claude setup-token` | API key, or `/login` during setup | API key, or the token from `claude setup-token` |
| Codex | OpenAI API key | API key or ChatGPT login | OpenAI API key |
| Antigravity | Gemini API key | Gemini API key | Gemini API key |

Setup does only what is missing, so it is safe to run again after an interruption. Set the credentials again with `dispatch sandbox setup <provider> --replace-credentials`. The images keep the agents they were built with; update them from time to time with `dispatch sandbox setup <provider> --rebuild-images`.

### Look inside, and see what is wrong

```sh
dispatch sandbox check              # every check on this machine and on your servers, with the command that fixes it
dispatch run shell RUN_ID           # a shell in the sandbox of a run whose agent is not running
dispatch run inspect RUN_ID         # also lists the hosts the sandbox blocked
```

A sandbox with uncommitted or unpushed work is kept, like a worktree. `dispatch run close RUN_ID --force` discards it.

### On a server

Each machine has its own sandbox tool, credentials and limits. Set a server up with `dispatch sandbox setup openshell --host worker1`. The master sends a sandboxed run only to a server that is ready for it. A server whose own `sandbox.provider` is set refuses runs without a sandbox.

### More settings

In `~/.dispatch/config.yaml` on the machine that runs the agents (or via Settings > **workflow** > **sandbox form** / `f` in the TUI):

```yaml
sandbox:
  provider: openshell
  memory: 8g
  cpus: 4
  max_vms: 1                                                    # Tart macOS VM cap per host (1..2; default 1 on master, 2 on server)
  tart_base_image: ghcr.io/cirruslabs/macos-sequoia-xcode:latest
  allow_hosts: [registry.example.com]
  image:
    claude: my-image:1        # your own image instead of the one setup builds
```

A changed `provider` applies to new runs only. [Sandbox Internals](https://offlinestudios.net/dispatch/docs/sandboxes/internals) describes how it works.

## Use Dispatch from Coding Agents

```sh
dispatch skill setup     # install the dispatch skill and a session-start hook into every agent found
dispatch skill status    # see which agents have it
```

Setup teaches Claude Code, Codex, Antigravity, OpenCode and Pi to use dispatch, so you can ask any of them to "run issue 42 on worker1" and check on it later. The installer runs it for you (set `DISPATCH_SKIP_AGENT_SETUP=1` to skip).

- **Skill**: a small `SKILL.md` in `~/.claude/skills/dispatch` and the shared `~/.agents/skills/dispatch` (read by Codex, Antigravity, OpenCode and Pi). It tells the agent to run `dispatch skill show`, which prints the full guide from the installed binary, so updating dispatch updates what agents learn.
- **Hook**: a session-start hook for Claude Code, Codex and Antigravity that runs `dispatch skill context` and tells the agent which hosts, projects and live runs exist.
- **Without the CLI**: `npx skills add Kareeme246/dispatch` installs the same skill from [`skills/dispatch`](skills/dispatch/SKILL.md).

`dispatch run wait <run-id>` lets an agent block until a run needs attention or ends. `dispatch skill remove` undoes setup.

## CLI Automation

Everything the TUI does is also a CLI command. Output is TOON by default, with `--json` and `--fields` for scripts and agents.

```sh
dispatch run start \
  --project my-repo \
  --issue github:42 \
  --task design+implement \
  --design-hook lavish-axi \
  --context "Reuse the existing settings modal" \
  --harness claude-work \
  --model opus \
  --effort high \
  --subagents 2-5 \
  --host auto \
  --priority high \
  --review adversarial \
  --merge human \
  --split-review
```

Delivery has two independent choices for runs that implement something. New runs start from `hooks.default_review` and `hooks.default_merge`, which you can also change in Settings (`,` -> `workflow`):

| Flag | Values |
| --- | --- |
| `--review` | `adversarial` (default, the `no-mistakes` pipeline), `self` (the agent reviews its own diff), or the name of a hook you add under `hooks.review`. |
| `--merge` | `yolo` (default, the agent merges once review and CI pass) or `human` (the PR stays open for you). |

```sh
dispatch config set hooks.default_merge human
```

Configs written before this split keep their meaning: `hooks.default_delivery` and custom `hooks.delivery` entries are read as review hooks, and `--delivery adversarial|human-review|direct-pr` still works.

To launch adversarial (`no-mistakes`) review pipelines in a split-screen Rex block on the right of the agent's terminal by default, enable `hooks.split_review_block`:

```sh
dispatch config set hooks.split_review_block true
```

You can also toggle it in the TUI Settings modal (`,` -> `workflow`), override per run with `--split-review` / `--no-split-review`, or open the split review block for any active run at any time with `dispatch run review [run-id]` (or `R` in the TUI).

Run `dispatch --headless` or `dispatch status` for a text dashboard instead of the TUI.

## Keys and Commands

Each key is shown as a small box right after the thing it does, such as **answer** `tab` or **+ add project** `⇧A`. The bottom line lists the main keys for the selected row, then settings, all keys and commands. A key is shown only when it works at that moment.

Press `Ctrl+P` or `:` to open the command list. It starts with the actions for what you have selected, then the agents that need you, then everything else. Type to find a command, an agent (by issue, title, agent, model or host), an issue or a project, and press `Enter` to run it. An action you cannot use now stays in the list with the reason, and the last line shows the same command for the CLI.

Press `?` for all keys. Keys in dialogs are fixed. You can change the others in `keys.toml` under your dispatch home (`~/.dispatch` or `DISPATCH_HOME`), and every hint follows your change (`[keys.main]`, `[keys.detail]`, `[keys.inbox]`, and `[keys.wizard]`, where `s` is `wizard_set_default` and `f` is `wizard_finish_defaults`). For example, this opens the command list with `Ctrl+K` too and turns off `Shift+A`:

```toml
[keys.main]
"ctrl+k" = "palette"
A = "no_op"
```

## Answering Agents

The **Agents** tab groups runs by what needs you. Runs whose agent is closed while their PR waits for you sit in their own **Awaiting merge** group, and move to **Needs you** only when the PR has failing checks or conflicts. Everything that waits for you in the selected project (a permission prompt, a design to approve, a Lavish board, a review gate, a crashed or unreachable agent) also shows as a card in the **Needs you** pane with its full prompt, plus the design summary or board link when one is available. The pane shows the selected project; other projects with waiting runs have a `●` in the sidebar. Press `Enter` on a waiting run to go to its card, or `!` from any tab to go to the pane. There, `j` and `k` move between the cards, `a` approves, `n` denies, `Enter` opens the board, review or run detail, `b` jumps to the agent, `w` sends it a message, and `Esc` goes back. `Enter` never approves anything. Design approval asks for a second `a` after the summary is shown. On terminals under 140 columns the pane is a count in the header and opens over the full width. Press `m` for the message log of this session, and `y` there or on a failed run to copy the text.

```sh
dispatch run actions                              # agents waiting for you and what each accepts
dispatch run actions <run-id>                     # read a permission prompt in full, with its hash
dispatch run act <run-id> approve --prompt <hash> # or deny
dispatch run act <run-id> open-board              # also: approve-design, open-review, jump
dispatch run send <run-id> "also update the docs" # type a message and press Enter; - reads it from stdin
```

Approve and deny send a key only when the agent reports that it is blocked on a permission. Dispatch reads the terminal again just before it sends, and sends nothing if the prompt changed, is cut off or cannot be read. They work for Claude Code, Codex and Antigravity (`agy`) command prompts, and Pi (`pi`) `ctx.ui.confirm` dialogs; for other harnesses, jump to the terminal. Change the keys with `harnesses.<name>.approval.approve` and `.deny` in `~/.dispatch/config.yaml`, or turn them off with `harnesses.<name>.approval.disabled: true`.

To send a quick message without jumping, press `w` on an agent in the list, in its info view or in the **Needs you** pane, or use `dispatch run send`. `Enter` sends and `Ctrl+J` starts a new line. The box turns a pasted tab into four spaces, and the terminal library drops escape sequences and broken characters from a paste. `dispatch run send` refuses escape sequences and keeps real tabs. A message can be up to 16 KB. It works as if you typed the text into the agent's prompt, so `/commands` work too, and text already typed there is sent together with your message. A busy agent reads it after its current step or turn. Nothing is sent when the agent has exited, waits for a permission or an answer, reports no status, or is busy but cannot report an open prompt (Pi and OpenCode): approve, deny, wait or jump instead. Dispatch cannot see a menu that you opened yourself, such as `/model`, so close it first.

## Trace: Where and How Long Runs Worked

Press `t` on the **History** tab to switch between the list of runs and the trace, which shows when your agents worked, for how long and on which machine. Each run is a row on one time axis, grouped by machine.

- A solid bar is time the agent worked. It has the colour of the mark before the run, so a failed run is red. A thin line is time it waited for you (a prompt, a design or a finished turn), dashes are time its machine did not answer, dots are time in the queue. Suspended time is empty. All of this comes from the status changes in the run's log. A run without a log here gets a shaded bar from start to end, and its worked time is shown as `≤`.
- Long stretches in which no agent worked, such as nights, are skipped. A `╱` marks the place and `+15h` above it says how much is left out.
- `h` and `l` go to earlier and later runs, `+` and `-` change the time shown (1, 3, 7 or 30 days, or all), `Tab` groups by machine, issue or agent, and `Enter` opens the run.
- `dispatch run trace` prints the same for scripts. Add `--json` for every period of every run.

On wider terminals the trace also shows tokens and cost, but only when the agent's own files have them. Dispatch has no price table and never estimates. A total with `≥` leaves out runs without a number.

| Agent | Tokens | Cost | Read from |
| --- | --- | --- | --- |
| Claude Code | yes | yes, once the session has ended | session files in `~/.claude/projects` |
| Codex | yes | no | session files in `~/.codex/sessions` |
| Pi | yes | yes | session files in `~/.pi/agent/sessions` |
| OpenCode | yes | yes | `~/.local/share/opencode/opencode.db` (needs `sqlite3`) |
| Antigravity | no | no | |

Tokens are input that did not come from the cache, plus output. Tokens read from the cache are shown on their own in the line below the chart. The cost is the agent's own figure at API prices, so with a subscription it is not what you pay. Runs in a sandbox have no numbers. For a run on a server, the server sends the totals with the run's log files, so it needs this version of dispatch too. Only numbers are read and sent, never the conversation.

## Daemon and Recovery Lifecycle

- **Auto-start**: `dispatch` and `dispatch run start` start `dispatch daemon` in the background (logs in `~/.dispatch/daemon.log`).
- **Inspect**: `dispatch daemon status`
- **Stop**: `dispatch daemon stop`
- **Suspend a run**: `dispatch run suspend <run-id>`, or `s` in the TUI (stops the agent, frees its host slot and keeps the worktree)
- **Close a run**: `dispatch run close <run-id>`, or `x` in the TUI (stops the agent, returns the worktree and moves the run to History; asks for `--force` or confirmation if work would be lost or provisioning is active; nothing is changed while the run's server is offline or Rex does not answer)
- **Release an agent while its PR waits for you**: `dispatch run release <run-id>`, or `x` then `Enter` in the TUI on a run with human merge and an open PR (closes the agent, keeps the worktree and tracks the PR; `dispatch run resume <run-id>` brings the agent back to answer review comments, and `dispatch run close <run-id>` stops tracking)
- **Resume parked runs**: `dispatch run resume <run-id>` (or `--interrupted` / `--all` to bulk-resume after a crash or sleep/reboot; stores a per-run `harness_session_id` so resume targets the exact run session deterministically with recovery context, falling back to `--continue` / original prompt when no saved session exists)
- **Configure disconnect / wake grace**: `dispatch config set recovery.disconnect_timeout 5m` and `dispatch config set recovery.wake_grace 15s`
- **Proxy a remote board or server**: `dispatch run proxy <run-id>`, or `p` in the TUI (the daemon keeps the forward open; without a daemon the command holds it until `Ctrl+C`)
- **Clean up a worktree**: `dispatch run cleanup <run-id>` (discards a parked run's work, or pass `--save-progress` to snapshot uncommitted/unpushed changes onto a `dispatch/saved/...` git branch before returning the worktree; also supported by `dispatch run close <run-id> --save-progress` and `b` in the TUI close modal)
- **Prune old storage & worktrees**: `dispatch prune` (dry-run by default; pass `--yes` to remove old terminal runs and their files, return safe retained worktrees, prune unused `treehouse` pools here and on every connected server, and trim `~/.dispatch/daemon.log`; pass `--save-progress` to snapshot dirty/unpushed worktrees to `dispatch/saved/...` branches instead of skipping or discarding them; also available in the TUI via `Shift+P`)

## Build from Source

```sh
git clone https://github.com/Kareeme246/dispatch.git
cd dispatch
make build    # produces ./dispatch
make check    # the full gate (scripts/verify.sh): guardrails, format, vet, lint and race tests
make dev      # install your working tree to ~/.local/bin/dispatch and restart the daemon
```

`make dev` is the quickest way to try a change before pushing it. The version it reports (`dispatch version`) ends in `-dirty` when it includes uncommitted changes, and `dispatch update` puts the latest release back.
