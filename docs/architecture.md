# Master and Servers

Dispatch runs on one **master** (the machine you work on) and any number of **servers** (machines that run agents). The master decides what runs where. A server runs, tracks, finishes and cleans up what it was given, whether or not the master is awake.

## Why

Before this, the master's daemon drove every remote step itself: worktrees over SSH, Rex polling over the network, PR checks, cleanup. Remote hosts kept no dispatch state. While the master slept, nothing tracked remote runs, wrapped up merged PRs, returned worktrees or started the next queued run. On wake, the first network calls failed and cleanups were dropped. The slot limit was only a count in the master's own state, so a second dispatcher could never share a host.

## Goals

1. A server finishes, cleans up and reports its runs with the master asleep, offline or restarted.
2. Every run has exactly one owner that may change it.
3. The server enforces its own slot limit.
4. One master now. Adding masters later must not change the protocol or the stored data.
5. No new open ports. No credentials are copied to servers.

Not now: several masters, moving a run between machines, a highly available queue, sharing projects or `D-` issues between masters.

## Roles

Same binary and daemon, one config key: `role: master` (default) or `role: server`.

| | Master | Server |
| --- | --- | --- |
| Projects, issues, connectors and their credentials | yes | no |
| Global queue, priorities, duplicate check, host choice, load readings | yes | no |
| Runs agents | on itself | yes |
| Worktree, Rex, status, PR tracking and cleanup | of runs it owns | of runs it owns |
| Slot limit, harnesses and their accounts | its own | its own |
| UI | all runs | its own runs; `run start` is refused |

**There is no other way to run agents remotely.** The old path, where the master drove a host over SSH and `rex -S`, is removed. All worktree, trust, session-id, Rex polling and cleanup code becomes local-only. The master reaches a server through Rex (a persistent `dispatch` session carrying the socket forward, `rex cp` and `rex run` for setup, updates and removal, and `rex -S` for things on the user's screen such as focus, jump, review block and port forwards). A missed code path therefore has no means of touching a server's worktrees or terminals.

## Data

On `Run`:

- `master_id`: the master that created it.
- `owner`: empty when this daemon owns the run, else the server's alias. Only a master stores a non-empty value; such a record is a **mirror**.
- `handoff`: empty, `sending` or `withdrawing`.
- `handoff_epoch`: the server epoch the hand-off was sent to, and after that the epoch its `rev` belongs to.
- `handoff_recover`: set when a server's epoch resets while `handoff=sending`, so the re-submit carries `recover_existing: true`.
- `rev`: the owner's store revision at the last change.
- `repo`: `{name, path, remote_url, git_host, owner, repo}`, fixed when the run is created. Every place that loads the project to run, check or clean up a run reads this instead. Old records fall back to the project.
- `hook_prompts`: the chosen design and review hook text, fixed when the run is created.
- `observed_closed`: issues the master reports as closed (server side).

In the state file: `servers` (alias -> the `(epoch, rev)` the master has read up to), `epoch` (random, made with the file), `rev` (raised by every run write and stamped on the run), `gone` (run ID -> `{master_id, rev, reason, at}` for pruned runs and for withdrawn runs that never arrived, kept 30 days). When the file is rebuilt from the run manifests, every run is stamped again with revisions of the new epoch. Pruning removes the manifest in the same step as the record, so a pruned run cannot come back.

`~/.dispatch/master_id` (UUID, 0600) is separate from the state file, so it survives losing the state file.

## Ownership rules

1. Only the owner changes a run or acts on its worktree and terminals.
2. Every daemon method that changes a run checks ownership **first**, before any external action. The store also refuses `UpdateRun` and `DeleteRuns` on mirrors; only `ApplyMirror` and the hand-off functions write them.
3. Owner loops (scheduler, status poll, delivery, startup reconcile, legacy migration, prune) ask the store for owned runs with an explicit filter. Views, duplicate check and port-forward upkeep see all runs.
4. CLI commands may fall back to an in-process daemon only for the master's own runs, and only when no daemon holds the lock. For a mirror, for `prune`, and always on a server, they use the daemon and start it if needed (`run finish --wait` keeps retrying the socket).
5. A state change that depends on the current status fails when the run cannot be read. It never carries on by default.
6. Ownership moves once, master to server, before the run starts.

## Hand-off

A run stays in the master's queue (`owner` empty, can be cancelled and reprioritized) until its server is connected and ready. Then:

- **Named server**: sent at once, even if the server is full. The server queues it and starts it on its own, also while the master sleeps.
- **`auto`**: sent when the scheduler picks that server, with `require_slot`: the server refuses if runs holding a slot plus queued runs reach its limit, and the master chooses again.

Steps:

1. Master saves `owner=pro16, handoff=sending, handoff_epoch=E`, then calls `server.submit` with the run, the issue text (`task_prompt`), its logs so far (`events.jsonl`, `debug.jsonl`), `require_slot` and `force`. While `owner` is set, the master does not write those logs; hand-off retries go to its daemon log.
2. Server, in one store transaction, checks the rules below in order. Only when it accepts a new run does it write the prompt and log files, before committing the state file. A repeated submit never touches the files of a run it already has.
   - different epoch -> refuse `epoch_mismatch`;
   - run ID known for this master -> return the existing record;
   - run ID known for another master -> refuse `conflict`;
   - run ID in `gone` -> refuse `withdrawn`;
   - `require_slot` and full -> refuse `no_slot`;
   - harness unknown or disabled here -> refuse `no_harness`;
   - else save it as `queued` and accept.
3. Accepted -> `handoff` cleared, only if it is still `sending`. `no_slot` or `no_harness` -> `owner` cleared, back in the queue. `conflict` or `withdrawn` -> the run fails; sending it again cannot help. No answer -> it stays `sending` and the same call is repeated until the server answers. It is never placed elsewhere meanwhile. A run naming a server that lacks its harness waits in the queue with that reason and is not sent.
4. **Epoch changed while sending**: the master first takes the full list from the server (`reset: true`). Run is in it -> accepted. Run is not in it -> the master refreshes `handoff_epoch` to the new epoch and re-submits with `recover_existing: true` and the run's deterministic branch name. Before creating anything new, the server checks Rex for a live agent window for that run and re-adopts it if present (so two agents never run on the same issue); otherwise it reuses any existing linked worktree on that branch (or existing deterministic sandbox) and starts the agent there with the recovery prompt so prior work carries on. When a live agent or existing workspace is found, `require_slot` and transient `no_harness` / `no_sandbox` refusals are bypassed so the run stays with its workspace instead of starting over elsewhere, and a recovered worktree is kept rather than discarded if provisioning fails or is cancelled. Only if no live agent and no existing workspace exist does it start fresh.
5. **Cancel or close while sending** -> `handoff=withdrawing`. The master stops repeating submit and repeats `server.withdraw` until answered. If the run never arrived, the server records the ID in `gone` and the master cancels it. If it did arrive, the server closes it with force, which returns its worktree, and answers with the record; the mirror then follows that cleanup to its end. It is not put in `gone`.
6. While `handoff` is set, every other command on the run is refused with a message to try again shortly.

The server clears `run_dir` and `artifact_dir` and sets `assigned_host: local` before saving. It renders the system prompt itself, on every start, after it has the worktree, from `hook_prompts` and its own paths. On the master, the task prompt is written before the run becomes visible as queued.

## Running on a server

The server uses the same code the master uses for its own runs, with these differences:

- **Scheduler**: slots only. No load readings, no `rex hosts`, no remote watchers. `requested_host` is kept for display and ignored for placement. The master already judged the load.
- **Repo**: `~/` in `repo.path` is expanded on the server. A missing repo is cloned from `remote_url` (this also becomes true for the master's own runs).
- **Slot limit**: `max_runs` in the server's config, default 3. `dispatch config set scheduler.host_limits.pro16 6` on the master forwards to it. Resuming a parked run by hand may exceed the limit; nothing new starts until it is below again. `max_runs: 0` takes no new runs.
- **Harnesses** are the server's own configuration. It reports the enabled and installed ones; the master only places runs it can run.

## Sync

State-based, so nothing can be lost:

- Master long-polls `server.changes {epoch, since, wait_ms: 25000}` with a 40 s client deadline. The answer has `epoch, rev, reset, runs, gone, max_runs, slots_in_use, queued_runs, harnesses`.
- It applies the mirrors, then saves `(epoch, rev)`, also when `runs` is empty. A crash in between repeats idempotent writes.
- `ApplyMirror` ignores a record whose `rev` is not newer within the same epoch. Replies to forwarded commands carry the epoch and go through it too; a reply from another epoch is dropped. They never move the cursor.
- Epoch differs -> `reset: true` and the full list. A live mirror missing from it becomes `failed: pro16 lost this run`, keeping branch and worktree path as text. (A server that lost its state file first rebuilds it from the run manifests, so this is rare.)
- A run in `gone` with reason `pruned` (finished or parked): the mirror becomes the master's own history entry (`owner` and worktree path cleared).
- The handler returns when the client disconnects or the daemon stops.

Mapping: `assigned_host` becomes the server alias, an empty Rex host becomes the server's Rex label, run and artifact dirs stay the master's own. If the mirror is finished with a merged PR, its `D-` issues are closed in the same transaction.

**Files.** Logs and artifacts live on the server. `run.files {id}` lists `events.jsonl`, `debug.jsonl`, `last_output.txt`, `usage.json` and the regular files directly in the artifact dir (no symlinks) with size, and a SHA-256 for everything but the two logs. `run.file {id, name, offset}` returns at most 256 KB. The master copies them into its own run dir: the two logs are continued from the size it already has (and fetched again from the start if the server's is smaller), other files that differ are written to a temporary file and renamed. Files over 20 MB are listed but not copied. One copy per run at a time.

This happens when a run becomes blocked, idle, parked or finished (the list is read again until nothing changes, because an agent may still be writing), followed by a `run.updated` event so open views refresh, and on request (`run.sync_files`) before `run logs`, `run inspect` and `artifact` commands. All existing readers then keep working, also offline. Screen actions on a mirror are logged in the master's daemon log. A loopback Lavish board of a server run opens on the master through a Rex forward, once per board; a non-loopback board URL (such as a Tailscale link from a sandboxed server run) is opened directly without a Rex forward.

## Token counts

The trace view and `dispatch run trace` show only what a harness recorded itself. `internal/usage` reads it from the harness's files on the machine that ran the agent, for the session in `harness_session_id`:

- **Claude Code**: the `cost-state` line that ends `projects/<dir>/<session>.jsonl`. It is the total of the whole session with its sub-agents and earlier resumes, and the only place with a cost. If answers follow it, or it is missing, the session is still open: then the usage of every message is added up, once per message ID because one message spans several lines, together with the files in `<session>/subagents`, and there is no cost.
- **Codex**: the last `thread_token_usage` of the session's rollout and of each rollout that names it as its session (sub-agents). Older versions only have `total_token_usage`, which is used for the main rollout. `input_tokens` includes cached input, so that is subtracted.
- **Pi**: the usage on every entry of the session file, compactions and branch summaries included.
- **OpenCode**: the totals on the session's row and on those of its child sessions, through the `sqlite3` command.
- **Antigravity**: left out. It stores a count per answer, but as a binary record without field names or documentation, so a reader would rest on a guess.

A cost of zero counts as not recorded. A review agent in its own Rex block is a separate session and is not counted.

These files are internal to each harness and can change. A reader that does not find what it knows returns nothing, and the number is left out. Claude Code deletes its session files after 30 days unless `cleanupPeriodDays` says otherwise.

A server writes the totals to `usage.json` in the run dir when the master asks for `run.files`, so they arrive with the other files. The transcript never leaves the server. An older master ignores the extra file, and an older server does not send it.

## Commands

The master's daemon forwards `close, cancel, suspend, resume, release, finish, review, cleanup, reprioritize`, `sandbox.open_board` (for `artifact open --lavish` on sandboxed runs), and the actions `approve, deny, approve-design`. It keeps `focus, jump, open-board, open-review, forward`; the board address comes from the synced action. `resume --all` and `prune` run on every connected server and on the master.

Server offline -> the command fails with `pro16 is offline; try again when it is back` and changes nothing. There are no deferred commands. For a machine that is gone for good, `dispatch server remove pro16 --force` cancels its runs on the master, including unfinished hand-offs, and drops its cursor.

## Delivery

- The server checks PRs, checks and GitHub issues with its own signed-in `gh`. `server setup` requires it.
- Linear, `D-` and external connector issues are checked by the master, which sends the full set of closed ones with `server.observe {id, closed}` when it changes. The server saves it on the run and answers its own issue checks from it, in the sweep, `finish` and `release` alike. An issue not reported closed counts as open, and an open PR still wins over a closed issue.
- While the master sleeps, runs finish on merged PRs. Runs that end by closing a Linear issue without a PR wait for the master.

## Link

One supervised `rex -S <server> forward new -s dispatch -L <local>:<remote socket>` per server, inside a persistent named Rex session `dispatch`, over the Rex connection dispatch already uses. The existing newline-JSON protocol runs over it unchanged. The local socket is `~/.dispatch/s/<8 hex>.sock` (macOS limits socket paths to 104 bytes). The remote path defaults to `~/.dispatch/daemon.sock`, which Rex expands on the server.

- States: `connecting`, `ready`, `offline`, `needs-update`. `ready` requires a good `server.hello` and a finished first `server.changes`. Only a `ready` server gets runs. A link that drops, or is new, is `connecting` until its first attempt fails; after that it stays `offline` during retries.
- **Pull-only and sleep-safe**: servers never dial or retry the master. While the master laptop sleeps, servers run their queues, agents, PR tracking and cleanup with zero server-to-master network traffic. On wake, the master reconnects once after its wake grace and catches up in a single `server.changes` round-trip using its `(epoch, rev)` cursor.
- **Session and crash recovery**: `rex forward new` reconnects automatically across transient network drops. If a user manually closes the `dispatch` Rex session, `rex forward new` exits with status 3; the supervisor recreates `dispatch` (`rex session new dispatch`), restarts the forward and re-syncs from the saved cursor. If the master crashes while its forward block is orphaned on the server, starting the same `rex forward new` takes over the existing block instead of leaving duplicates behind.
- When unreachable while the master is awake, the master backs off exponentially from 1 s to 60 s with jitter, and retries at once after wake. EOF with a live tunnel means the server's daemon is down, not the link.
- Every request to a server carries `master_id` in the envelope. The server only shows or changes that master's runs; slot numbers cover all runs. It refuses a `master_id` it is not paired with.
- Responses carry an optional `code` so the master can tell a refusal from a failure.
- `server.hello` returns `protocol, version, epoch`. Different protocol -> `needs-update`; work already on the server carries on.

Access control is the Rex server login plus the 0600 Unix socket. `master_id` is a label, not a secret.

Rejected: a TCP or HTTPS listener (new port and authentication), and a separate `ssh -N -L` tunnel (requires SSH auth in addition to Rex).

## Showing an unreachable server

The daemon overlays `disconnected` with the last known state on active mirrors when it answers a snapshot and the link is `offline` or `needs-update`. Queued, parked and awaiting-merge mirrors keep their status and get a note in their message. Nothing is written, so the next sync has nothing to undo.

## Server lifecycle

`dispatch server setup pro16`, run on the master:

1. refuses while that host has active runs from the old path (queued runs naming it stay in the master's queue), then ensures the `dispatch` Rex session and checks the platform over `rex run`;
2. copies the same dispatch version via `rex cp` (this binary when the platform is the same, else the release build for the server's platform, checked against the release checksums; a development build cannot be installed on another platform) beside the installed one;
3. runs `server join --check` via `rex run` (closing each temporary block when finished): git, treehouse, Rex, signed-in `gh`, at least one harness, no pairing with another master, no unfinished runs or kept worktrees of its own (records without this `master_id`). A problem removes the uploaded file and stops here with nothing changed;
4. renames it over the old one and runs `server join`, which writes `role: server` and the pairing, installs a user service (launchd agent on macOS, systemd user unit on Linux) with the login shell's PATH, and waits for its daemon to answer;
5. saves the host with `server: true`, its Rex label and its socket path;
6. waits for the Rex link to be `ready` with the new version;
7. hands over the host's old records that still have a worktree or are parked or awaiting merge (`server.import`), so they can be resumed and cleaned up there. Host names such as `worker1.local` count as `worker1`. The master first fills in `repo`, `hook_prompts` and the host alias, clears the old deferred-cleanup flags, and sends the task prompt and both logs along. Each record is imported on its own and becomes a mirror as it is accepted, so a second run of setup continues where the first stopped.

It can be run again safely, also while another run is under way: each run uploads to its own file (`.dispatch.new-<random>`, removed after a day if a run left it behind), and `server join` and `server leave` share a lock on the server. The first Ctrl+C or SIGTERM during setup or update cancels the work and cleans up; a second one ends the process. The rename and `server join` of step 4 are one command on the server that is not cancelled: setup and update finish it and then report that they were interrupted. With `--all`, no further server is started after that.

`dispatch server update [name|--all]` copies the binary via `rex cp` and restarts the service via `rex run`; agents live in Rex and carry on. `dispatch server ls` shows version, link, slots and queue. `dispatch server remove` refuses while runs are live or being handed off. It then takes the service and the pairing off the server via `rex run`; if the server cannot be reached or still has live runs, it says so and leaves the server as it is. Setting such a server up again brings its runs back. Hosts that are known but not set up are listed as `not set up` and take no runs.

Two checks before setup also use `ssh`: the harness probe of `host register` and `doctor`. They only read. Runs an older dispatch started on a host that is not set up can be viewed and cancelled on the master, which only ends the record; every other command points to `server setup`.

When Rex does not answer on the machine that owns a run, cancel, close and release change nothing, because the agent cannot be stopped.

## What happens when

| Event | Result |
| --- | --- |
| Master sleeps or is off | Servers continue with zero server-to-master retry traffic, including their queues, PR tracking and cleanup. `auto` runs not yet handed off wait. On wake, the master catches up in one `server.changes` round-trip. |
| User closes the `dispatch` Rex session | `rex forward new` exits with status 3; the master recreates the `dispatch` session, reopens the forward and re-syncs state from its saved cursor. |
| Server offline | Its live runs show as disconnected. They are never restarted elsewhere. New `auto` runs go to other hosts; runs naming it wait on the master. |
| Server reboots | The service starts and the existing startup recovery handles interrupted runs. |
| Reply to submit lost | Same submit repeated, one run. |
| Server loses its state file | Rebuilt from manifests under a new epoch. Any hand-off still sending re-submits with `recover_existing`: a live agent in Rex is re-adopted, or an existing worktree/sandbox is reused with the recovery prompt so prior work carries on. |
| Master loses its state file | Servers keep working; `server.changes` from 0 restores the mirrors. |

## Later: several masters

Runs, requests, `gone` entries and the change feed already carry `master_id`, repos travel with the run, and limits and harnesses belong to the server. What is left: allow more than one pairing, refuse duplicate issues on the server (code `duplicate` is reserved, `force` is already sent), and decide how masters share projects and `D-` issues.
