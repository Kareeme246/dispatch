# Sandboxed Agents

One global setting makes dispatch start every agent inside a sandbox: Docker Sandboxes (`sbx`), NVIDIA OpenShell (`openshell`), Tart macOS VMs (`tart`), or none. Individual projects (such as Mac/iOS repos) can also override their sandbox provider (`dispatch project set <name> --sandbox tart`) without ever disabling a globally enabled sandbox. This document builds on [architecture.md](architecture.md): the machine that owns a run starts it, so everything here happens on that machine.

## Goals

1. One setting for all agents. Default: none, and nothing changes for people who leave it there.
2. **Fail closed.** A run that should be sandboxed never starts without its sandbox, on any machine, for any reason.
3. The agent cannot read host files, use host logins directly, or cause code to run on the host.
4. When a sandbox cannot start, the user sees which check failed on which machine and the command that fixes it, before a run is placed there where possible.
5. Status, questions, approvals, resume, artifacts and cleanup work as they do for other runs.

Not in the first version: copying extra host files in, the `opencode` and `pi` harnesses, repositories outside github.com, cloud sandboxes, Kubernetes, GPU. Mac and iOS builds run in ephemeral macOS VMs via Tart (`Virtualization.framework`), while Docker and OpenShell sandboxes run Linux.

## Setting

```yaml
sandbox:
  provider: docker        # none (default) | docker | openshell | tart
  memory: 8g              # per sandbox
  cpus: 4
  max_vms: 1              # Tart macOS VM cap per host (1..2; default 1 on master, 2 on server)
  tart_base_image: ghcr.io/cirruslabs/macos-sequoia-xcode:latest
  allow_hosts: [registry.example.com]   # extra network destinations
```

- `provider` is copied to the run (`run.sandbox.provider`) when the run is created and never changes. A new setting affects new runs only.
- The daemon reads the setting from disk for every new run, not from the copy it loaded at start. If the file cannot be read or the value is unknown, the run is refused.
- `provider` is a closed type. Every switch on it has a default case that returns an error. Nothing infers "not sandboxed" from an empty name. Runs saved before this feature get `none` once, when the state file is upgraded; after that, creating or accepting a run without a provider is an error. The server protocol number goes up with it, so an older master or server shows as `needs-update`.
- On a server the run says which provider to use. `memory`, `cpus`, `max_vms`, `tart_base_image`, `allow_hosts` and images are each machine's own, so a master cannot loosen a server's rules. A server with its own `provider` set refuses runs that name none (`sandbox_required`).

Projects can override the provider with `dispatch project set <name> --sandbox <docker|openshell|tart>` (or `--sandbox inherit` to follow the global setting), for example to run Mac and iOS repos in Tart while the global provider is `docker` or `none`. Projects can never opt out to `none` when a global sandbox is enabled. One owner question remains open: permission prompts inside the sandbox (default: off).

## The checkout lives inside the sandbox

A sandboxed run has no host worktree. Dispatch creates an empty sandbox, clones the repository inside it over HTTPS, creates the run's branch, and starts the agent there. Nothing from the host is mounted.

Rejected: mounting the leased worktree and its `.git`. It works in OpenShell (tested), but the agent could write git config, hooks, a submodule or a nested repository that git on the host later runs, and no lock closes all of these. Linux build output would end up in the worktree pool. OpenShell needs its admission checks disabled for it, and `sbx --clone` refuses worktrees.

Owner and repository must match `[A-Za-z0-9._-]+`. The clone address is built from `run.repo` as `https://github.com/<owner>/<repo>.git`, whatever form the project's remote has, so no user name, token or host alias from the host's git config goes in. The clone uses `--filter=blob:none`, never `--depth`.

What it costs: the agent starts from what is on GitHub, so local unpushed commits are not visible; dependencies are installed per run; people look at the work through the PR, the artifacts or `dispatch run shell`.

## Provider interface

Package `internal/sandbox`. All three tools are driven through their command line, as dispatch does with rex and treehouse.

```go
type Provider interface {
	Check(ctx, agent) []CheckResult
	Restart(ctx, Spec) error              // create if missing, or ErrGone with Spec.MustExist; else stop, then start; returns when Exec works
	Exec(ctx, name, stdin, argv) (stdout, exitCode, error)   // stdout at most 1 MB
	Stream(ctx, name, argv) (Stream, error)                  // bidirectional Exec stdio stream
	CopyOut(ctx, name, from, to, limits) (refused, error)    // streams tar; kills the command at a limit or after 60 s
	TerminalCommand(name, argv) ([]string, error)
	Stop(ctx, name) error
	Remove(ctx, name) error               // returns when it is gone, or an error
	List(ctx) ([]Info, error)
	Blocked(ctx, name) (hosts, error)     // destinations the tool refused
}
```

A driver reads memory, CPUs, extra hosts and images from the settings of its own machine. They are not part of `Spec`.

| | docker | openshell | tart |
| --- | --- | --- | --- |
| Create | `sbx create --name N -t IMAGE --skills=off --static-mcp none -m 8g --cpus 4 AGENT`, no path | `openshell sandbox create --name N --from IMAGE --detach --policy F --provider ... --memory 8Gi --cpu 4 -- sleep infinity` | `tart clone TEMPLATE N` and `tart set N --cpu 4 --memory 8192` |
| Keep running | `sbx run -d --name N`, because a sandbox stops when its last session ends | `sleep infinity` | headless `tart run --no-graphics --net-softnet N` |
| Exec | `sbx exec -i N ...` | `openshell sandbox exec -n N --no-tty --no-login-shell -- ...` | `tart exec [-i] N ...` (gRPC guest agent, zero host env leaked) |
| Terminal | `sbx exec -it N ...` | `openshell sandbox exec -n N --tty --no-login-shell -- ...` | `tart exec -it N ...` |
| Isolation | microVM | container with Landlock and seccomp, or a VM, as the gateway is set up | Apple `Virtualization.framework` macOS VM (APFS clone) + Softnet host/LAN isolation |

**Tart macOS VM limits.** Apple's `Virtualization.framework` caps concurrent macOS VMs at 2 per host. Dispatch enforces per-host Tart VM limits in both master placement and server slot scheduling: default max **1** on a master (local MacBook) and max **2** on a server (such as `pro16`), overridable via `sandbox.max_vms` (1 or 2). See [Credentials](#credentials) for how Tart handles Keychain secrets without a MITM proxy.

**Restart** reads the sandbox's state from the tool's JSON output first. OpenShell: wait for `Provisioning`, `Starting`, `Stopping` and `Deleting` to pass (30 s), then stop, start and wait for `Ready`; `Error` is stopped and started too, and a sandbox that is gone after `Deleting` is created again. `sbx` has no start command: `sbx stop`, then `sbx run -d`. Tart checks `tart list --format json`, stops a running or suspended VM (or clones the template and runs `tart set --cpu/--memory` if missing), starts headless `tart run --no-graphics --net-softnet`, waits for `tart exec` to answer, and injects credentials over `tart exec -i` stdin (stopping the VM if readiness or injection fails). If a tool is stuck on an earlier operation, the start fails with that message and the command that clears it. Dispatch never makes a second sandbox for a run while the first may still exist.

Every call to each tool runs without `SSH_AUTH_SOCK`: `sbx` forwards the SSH agent of whichever client asks. That includes the command in the Rex tab, which also gets `PATH`, `HOME` and the tool's own variables from the daemon, so that it talks to the same gateway.

**Name**: `dsp-<6 characters for the dispatch home>-<8 characters for the run ID>`, base32 of a SHA-256. OpenShell 0.1.12 allows 19 characters, and this uses all of them. A start fails if another run of the same home already has the name. The run ID is also set as a label where the tool has labels.

**Files** move as a `tar` stream over `Exec`.

- In: only the prompts, scripts, instruction file and first-run state, at most 2 MB together (OpenShell limits piped input to 4 MiB).
- Out: read by Go's `archive/tar` behind a hard byte limit. Accepted: regular files directly in the artifact directory (flat, as in architecture.md), a plain name without a leading dot or control characters, no two names that differ only in case, 200 files, 20 MB each, 200 MB together. A file that is refused or too large is left out and logged; more files or bytes than allowed, or a broken archive, fail the copy and keep the last one. Owner, mode and time in the archive are ignored. Files are staged with mode 0644 in a temporary directory and synced in-place into the existing artifact directory (leaving unchanged files untouched and preserving the directory inode so file watchers stay alive), or renamed into place when the directory does not exist yet.

Everything a sandbox prints is untrusted input, also from `git` or `tar`, because the agent can replace those programs. The worst it can do is lie about its own run.

## Starting a run

1. Save `run.sandbox = {provider, name}` **before** anything is created. From here the run is tied to its machine: a retry never goes to another one.
2. Save `run.sandbox.running`, then `Restart` the sandbox. Restarting ends whatever ran in it before (tested, also for detached processes).
3. Clone into a temporary directory and rename it, then create or switch to the run's branch. A repeated start skips a finished clone.
4. Copy in the prompts, `finish.sh`, `launch.sh`, `user.name` and `user.email` from the global git settings (read outside any repository), the agent's global instruction file (`~/.claude/CLAUDE.md`, `~/.codex/AGENTS.md` or `~/.gemini/GEMINI.md` of the machine that runs it, if there is one; at most 256 KB; a link is followed only to a regular file), and the agent's first-run state so that it does not stop at a theme, login or trust question. For Claude that is `hasCompletedOnboarding`, `lastOnboardingVersion`, `theme`, `bypassPermissionsModeAccepted` and the checkout's `hasTrustDialogAccepted` in `~/.claude.json`, and never `.credentials.json` beside `CLAUDE_CODE_OAUTH_TOKEN`. For Codex it is the trusted checkout, and in OpenShell a model provider without WebSockets: OpenShell refuses the upgrade, and Codex would try five times, about 16 seconds, before it uses HTTP. For Antigravity it is the trusted checkout, `modelProvider: "gemini"`, without which it ignores `GEMINI_API_KEY`, and a finished first-run page. That page also asks for consent to share data with Google; dispatch never gives it, and the box stays unticked. Agents do not update themselves in a sandbox.
5. Save `run.sandbox.launched`, then open the Rex tab with `TerminalCommand(sh launch.sh START_ID)`. A sandbox that was never launched holds no work: a failed or cancelled start removes it. After `launched` it is kept, and a run that cannot start is parked.

**An agent is only ever started in a sandbox that dispatch restarted in the same operation.** That one rule covers a crash after the tab opened, a tab that timed out, and resume: the earlier agent is dead before the next one starts. A tab can also open after dispatch gave up on it. `launch.sh` therefore starts only for the ID of the newest start, only once, and it is deleted before the sandbox is stopped.

Layout inside, the same for all three providers: `$HOME/dispatch/repo` is the checkout, `$HOME/dispatch/run` holds the prompts and scripts, `$HOME/dispatch/run/artifacts` is `DISPATCH_ARTIFACT_DIR`. Prompts are rendered with these paths.

**Environment.** Only a fixed list goes in: `TERM`, `COLORTERM` and `TERM_PROGRAM` of the pane, `LANG=C.UTF-8`, the `DISPATCH_*` values for the run with sandbox paths, and the harness's `env` entries. The pane's own environment is never passed: it holds `OSC7577_TOKEN`, with which a program can register a command that Rex later runs on the host. A harness whose `env` names an account, a secret or a network route (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`, `*_TOKEN`, `*_KEY`, `*_SECRET`, `*_PASSWORD`, `*_BASE_URL`, `*_PROXY`, `SSH_*`, `SSL_*`, `NODE_EXTRA_CA_CERTS`) is refused by the check that names the entry; nothing is dropped silently.

**Permission prompts** are off (`--dangerously-skip-permissions` and the equivalents) unless `extra_args` already contains one of the harness's permission flags. The sandbox is the boundary, and the user's allow rules are not in there. Codex's own sandbox is switched off too; it does not work under OpenShell's seccomp filter.

**Host files of the agents are not used**: a sandboxed launch skips the host's worktree trust, profile discovery, model refresh and session search, and `agy.log` is written in the sandbox's run directory.

Agents report their state with a terminal escape sequence (OSC 7501), which passes through unchanged (tested in OpenShell).

## Credentials

**For Docker and OpenShell, the sandbox tool owns them: dispatch never stores, prints or logs a secret, and no secret value is readable inside the sandbox.** Both keep the real value on the host and put it into requests to approved hosts in place of a placeholder. **For Tart**, which has no built-in MITM credential proxy, `dispatch sandbox setup tart` stores scoped credentials in macOS Keychain (`dispatch-tart-*`) over `security -i` stdin (never as command-line arguments), `Check` verifies Keychain metadata only without reading values, and `Tart.Restart` writes them over `tart exec -i` stdin into a `0600` ephemeral `$HOME/dispatch/run/tart-env.sh` (sourced by the guest prepare, unpack, launch and shell scripts, deleted on stop and destroyed with the APFS clone).

Dispatch interfaces in three places: `dispatch sandbox setup` runs the tool's own commands with the user's terminal attached; `Check` asks the tool (or Keychain metadata for Tart) which credentials exist, by name; for OpenShell, dispatch attaches the named providers to each sandbox.

| | docker | openshell | tart |
| --- | --- | --- | --- |
| GitHub | `sbx secret set github` | provider `dispatch-github` | Keychain `dispatch-tart-github` (fine-grained token or `gh auth token`) |
| Claude | API key: `sbx secret set anthropic`. Subscription: `/login` once in a sandbox | provider `dispatch-claude`: API key, or the token from `claude setup-token` | Keychain `dispatch-tart-claude`: API key, or the token from `claude setup-token` |
| Codex | `sbx secret set openai`, with `--oauth` for a subscription | provider `dispatch-codex`: API key | Keychain `dispatch-tart-codex`: API key |
| Antigravity | Gemini API key: `sbx secret set google` | provider `dispatch-gemini`: Gemini API key | Keychain `dispatch-tart-agy`: Gemini API key |

Tested in OpenShell 0.1.12 with fake values: the sandbox sees only a placeholder; the real value arrives in `Bearer` and in `Basic` headers, which is what git over HTTPS needs; Claude Code accepts a placeholder in `CLAUDE_CODE_OAUTH_TOKEN` and the API receives the value; the placeholder for one host is refused at another (403); a changed value reaches a running sandbox without a failed request (40 of 40) and without a restart.

- **OpenShell profiles** ship with dispatch and are imported by setup, with `stable_placeholder: true`, `enforcement: enforce` and rules by host (`binaries: ["/**"]`, because an empty list matches nothing), so that a user's own image keeps working. They leave out `mcp-proxy.anthropic.com`, which would open the user's claude.ai connectors, and deny the GitHub calls that make lasting access: SSH and deploy keys, webhooks and runners. For docker, `mcp-proxy.anthropic.com` is denied when the sandbox is created; the GitHub calls cannot be. Values are passed to `openshell` through the environment, never as arguments.
- **git inside**: a credential helper that answers with `x-access-token` and `$GITHUB_TOKEN` (OpenShell and Tart); `sbx` adds the header itself.
- **GitHub's reach is the largest risk left.** Hiding the token does not limit it, and path rules cannot: `gh` needs GraphQL, which can change any repository the token reaches. Only the token's own scope is a limit. Setup therefore offers a fine-grained token for the repositories you dispatch to first (typed into the tool's own prompt, so dispatch never sees it). The `gh` login is the second choice, with a plain warning: `sbx secret set github --command 'gh auth token' --refresh on-demand`, or for OpenShell and Tart the value of `gh auth token` at the time of setup. OpenShell and Tart have no source that they ask again, so a changed `gh` login needs `--replace-credentials`.
- **Machines without a screen** cannot use a browser login. Over SSH, setup offers only what works there: a Docker access token for `sbx login`, API keys, and `claude setup-token`.
- **Expiry.** The minute-by-minute check only sees that a credential exists. With an expired one the agent shows its own error in its terminal; dispatch does not recognize it. `dispatch sandbox test` tries the credential for real.
- Credentials are set up on each machine. Nothing is copied to servers.

## Host access that is closed

**docker.** `sbx` shares some host access by default. Dispatch creates its sandboxes without the shared skills store and without MCP servers (local ones run on the host), and without the SSH agent. Some access is a setting for all of the user's sandboxes. The check refuses to start, and shows the command to change it, when `browser.enabled`, `claude.chrome`, `clipboard.imagePaste`, `clipboard.textCopy` or `ssh.agentForwardingEnabled` is on, `ssh.agentSocketPath` is set, or the network policy is Open or allows the host. Setup offers to run those commands (and restarts the `sbx` daemon when SSH settings change). It turns the browser off only after `/login`, which needs it.

**openshell.** Defaults are lenient. The policy sets `landlock.compatibility: hard_requirement` (tested to start on Docker Desktop) and `enforcement: enforce`. Beside the home directory and `/tmp` it opens `/var/tmp`, `/dev/shm` and the terminal devices, which belong to the container: without them Codex does not start and no program in the sandbox can open a terminal.

**tart.** Runs macOS inside an Apple `Virtualization.framework` VM cloned via APFS with no host directory mounts and no `SSH_AUTH_SOCK`. Networking uses `--net-softnet`, and the check requires `softnet` to be installed and owned by root with the SUID bit set so the VM cannot reach the host or LAN.

**Artifacts.** `dispatch artifact open` opens only file types that show and do not run: text, Markdown, JSON, images and PDF. For anything else it prints the path; SVG is one of these, because it can hold scripts. HTML opens for normal runs as today. For a sandboxed run, opening HTML directly from disk is still refused, because a `file://` page runs scripts without a strict CSP; pass `--lavish` to open it through dispatch's host-managed strict-CSP Lavish proxy instead.

**Terminal text.** `design-summary.md` and other agent text shown in the TUI goes through `approval.Sanitize`; links are shown only for http and https.

**Boards.** Sandboxed runs support live Lavish boards through a host-managed proxy and stdio bridge on the owning machine. Dispatch packs a `lavish-axi` shim (and `npx` wrapper) into `$HOME/dispatch/run/bin` and supervises a bidirectional `Exec` stdio bridge (`lavish-bridge.py`) with zero host mounts and zero host network ports. The owning host runs an isolated loopback `lavish-axi` server (`<home>/sandbox-lavish`, `--no-open`, `LAVISH_AXI_DISCONNECT_GRACE_MS=off`) behind a Go HTTP/WebSocket reverse proxy bound on `127.0.0.1` and (when Tailscale is running) the owning host's Tailscale IPv4 with MagicDNS links so boards on a server stay reachable while the master sleeps. The proxy enforces Host and Origin checks, blocks `/share`, `/shutdown`, and external control endpoints, tightens the chrome iframe `sandbox` attribute to `allow-scripts allow-forms`, and serves every `/artifact/*` and `/api/*/export` response with a strict zero-exfiltration CSP (`connect-src 'none'`, `form-action 'none'`, `frame-src 'none'`, `object-src 'none'`, `base-uri 'none'`, allowing scripts/styles/assets only from the proxy's `/sdk.js`, `/design/`, and `/artifact/<key>/`). Before each open, poll, or reply, dispatch syncs `$DISPATCH_ARTIFACT_DIR` in-place under `ArtifactLimits` so file watchers stay alive; poll attachments inside the isolated state dir are size-capped and copied into `$HOME/dispatch/run/lavish-inbox` with host paths redacted. Dispatch never trusts scraped `board-url.txt` or terminal output for sandboxed runs: `open-board` and `run proxy` accept only the host-recorded proxy URL, while arbitrary port forwards and `run review` remain refused.

What stays open, and is said in the README: an allow-list does not stop all data from leaving, because GitHub accepts pushes and model providers fetch web pages for the agent.

## Checks

The daemon that would start the run does the checks, in its own environment, because a login over SSH may see another keychain, PATH or Docker context. Results are cached for a minute and refreshed after a failed start. Every command has a 10 s limit, so a locked keychain shows as a failed check and not as a hang.

Each check has a stable ID, a message and the command that fixes it: platform (Apple Silicon macOS for Tart); tool installed and new enough (`tart` >= 2.20.0); signed in (`sbx`); service or gateway reachable (from its JSON output, because `openshell status` can exit 0 when it is not); OpenShell compute driver present (releases after 0.1.12 do not include the Docker driver); virtualization available; host access closed as above (including root-owned SUID `softnet` for Tart); image or template present and current; GitHub credential; agent credential; agent supported; repository on github.com.

- The scheduler places a sandboxed run only where its provider and agent are ready. The host does not need the agent's own program. Otherwise the run waits in the queue with the reason, such as `worker1: docker sandbox not signed in; run 'sbx login' there`.
- Servers report `sandboxes: [{provider, problem, max_active, harnesses: [{name, problem}]}]` and `sandbox_required`, so the master does not offer a run without a sandbox to a server that refuses it. A server reports the providers that were set up or used there and the one in its own setting, so nothing is asked of a tool that nobody chose; a change wakes `server.changes` through its own signal, because it does not write the state file. Readiness for a sandboxed run replaces the check for the agent's program on that machine, in placement and in `server.submit`. A server that reports nothing, such as an older version, gets no sandboxed runs. `server.submit` refuses with `no_sandbox` and the problem; the master stores it in its copy of the server's state, as it does for `no_harness`, so it does not send the run again until the server reports a change. `sandbox_required` returns the run to the queue the same way. A server checks readiness again before it starts a run from its own queue.
- `dispatch doctor`, `host ls` and the settings screen show the same results.
- `dispatch sandbox test [--harness claude]` creates a sandbox, clones a repository, asks the agent for one short answer, and removes it.

## Images

`dispatch sandbox setup` prepares one image per agent on the machine that will use it, from one install script that ships with dispatch: git, gh, Node, the agent, `gh-axi` and `no-mistakes` with their skills.

- docker: allow the build's hosts for that one sandbox, run the script in a new sandbox of the agent's kit (`sbx/antigravity` for agy), then `sbx template save`. This is Docker's own way and needs no Docker Engine, which `sbx` does not install. The sandbox is new and has no login, and dispatch writes the agent's settings at each start, so nothing is lost or captured.
- openshell: `docker build` from a Dockerfile that runs the script.
- tart: clone `sandbox.tart_base_image` (default `ghcr.io/cirruslabs/macos-sequoia-xcode:latest`), boot headless, install missing prerequisites (`gh`, `node`, `jq`, `ripgrep`, `python3` via Homebrew), the agent, `gh-axi`, `no-mistakes` (arm64 macOS release verified against its SHA-256 checksum) and skills under `/usr/local/share/dispatch/home` via `tart exec -i`, then stop and rename to the template VM.

The tag (or Tart template name) contains a hash of the build script (plus `sandbox.tart_base_image` for Tart), so a changed recipe counts as a missing image. `sandbox.image.<agent>` names the user's own image, which dispatch never builds.

**Setup does only what is missing**, so it can be run again at any time, also after an interruption:

- An image is built when the check says it is missing. A check that fails (the tool cannot be asked) ends setup with that error and starts no build.
- `--rebuild-images` builds the images again, which updates the agents in them. It does not touch credentials.
- A credential is asked for when it is missing. `--replace-credentials` asks for all of them again and does not rebuild anything.
- For OpenShell a network profile is set when the gateway's export differs from the one dispatch ships.
- For Docker, the sign-in comes first, because nothing else can be asked before it. The network policy and the settings of this machine are changed only when their check fails.

Only one setup per tool runs on a machine at a time; a second one is refused.

## Network

For OpenShell and Docker, allowed destinations are: the agent's API, GitHub (`github.com`, `api.github.com`, `codeload`, `objects` and `raw.githubusercontent.com`), the npm, PyPI, Go and crates.io registries with their download hosts (npm with `allow_encoded_slash`, which scoped packages need), and `allow_hosts`, which refuses localhost, private addresses and the tools' names for the host. OpenShell gets this as a policy file per run; for docker dispatch adds rules to the sandbox. `dispatch run inspect` lists the destinations the sandbox blocked; the owner writes them to `sandbox-blocked.txt` in the run directory, and that name joins the list of run files a server hands out. For Tart, `--net-softnet` isolates the VM from the host and LAN without a domain allow-list proxy, so `allow_hosts` is not applied and `Blocked` is empty.

## Running, finishing, cleaning up

- **Stop.** One rule instead of a call at every exit: a run that is not active must not have a running sandbox. Every path that starts a sandbox (`Restart`, `run shell`, the check before removal) saves `run.sandbox.running` first; it is cleared after a successful `Stop`. The status loop stops the sandbox of every owned run that is not active, has `running` set, and has no operation or shell open. That covers failed starts, crashes, closed tabs and merged PRs. A command from the user (cancel, suspend, close, release) also calls `Stop` itself and fails with the reason if that fails. Before every stop dispatch copies the files back once more and saves the inspection result, if the sandbox still answers.
- **Files come back** when a run's state or question changes. The status loop finds the change first, starts the copy beside the loop so that one slow sandbox does not hold up the others, and works out the actions when it is done. Copies of one run never overlap, and a stop waits for the one in progress. When the master fetches files on request (`run.sync_files`), its first `run.files` call to the server carries `refresh: true`, which copies from a running sandbox first. So does the first call when it fetches after a change. The calls it repeats until nothing changes do not. Also, the master fetches when a run's actions change, not only its state. On a stopped sandbox dispatch shows the last copy and does not start it.
- **Resume** restarts the sandbox and runs the agent's own resume. Claude gets its session ID from dispatch as today. For Codex and Antigravity dispatch reads the ID of the first conversation with `Exec` when files come back, accepts only `[A-Za-z0-9][A-Za-z0-9._-]{0,127}`, and saves it. The last one could belong to a reviewer that `no-mistakes` started. If the sandbox is gone, the run starts fresh from its branch on GitHub if that exists, with the recovery prompt and a new session ID, else it fails with that reason.
- **Finish.** `dispatch` and `rex` do not exist inside. `finish.sh` checks the PR with git and gh, as it does today without them, and exits. When the agent then goes idle, the existing delivery check sees the merged PR and wraps the run up. A sandboxed run that only reports "finished" without a delivery is parked, not finished.
- **Checks before removal**: the script that inspects a worktree runs inside the sandbox. A stopped sandbox is started for it when dispatch is about to remove it (about a second), and stopped again if it is kept. The check holds the run's operation lock, so the status loop does not stop the sandbox under it. `prune --dry-run` starts nothing and shows the result saved at the last stop, which opening a shell clears. Uncommitted or unpushed work keeps the sandbox: `sandbox kept (uncommitted changes)`. `--save-progress` is refused for these runs, because its branch would be deleted with the sandbox; the message points to `dispatch run shell` and `--force`, and the TUI does not offer it.
- **Removal.** Dispatch sets `run.sandbox.discard`, removes the sandbox, then clears `run.sandbox.name`. The provider stays.
- **Orphans.** At startup and hourly, for every provider this home has ever used (one empty file each in `<home>/sandboxes`) and not only the current one, so that `sbx` is never started for somebody who does not use it: remove sandboxes with `discard` set, and sandboxes with this home's prefix that no run names and that are older than an hour. One without a known age is left alone. Never start one to look inside. `dispatch prune` lists them.

**In the code**, a run has a *workspace*: `run.HasWorkspace()` is `WorktreePath != "" || Sandbox.Name != ""`. Acquire, inspect, stop and return go through one interface with two implementations. Every use of `WorktreePath` is one of three kinds and is changed accordingly: "is there something to keep" asks `HasWorkspace`; "do something in it" goes through the interface; "show it" uses `run.WorkspaceLabel()`. Places that need care: pinning a retry to its machine, `settleStoppedRun` (parked, not failed), `designAwaitsApproval`, `ResumeRun` and `ResumeAllRuns`, `pruneSingleRun` and `CleanupRunWithOptions`, `NeedsUser`, history and inbox in the TUI, `ReturnHandoff`, `disown` and `whereabouts` in the store, the withdraw and import paths of a server, and `mayTouch`.

## Commands

`dispatch sandbox setup <docker|openshell|tart> [--host worker1]`, `sandbox check`, `sandbox test`, `dispatch run shell <run-id>`, `dispatch project set <name> --sandbox <inherit|docker|openshell|tart>`, `config set sandbox.max_vms <1|2>`, `config set sandbox.tart_base_image <image>`, and `config set sandbox.provider docker`, which refuses if no machine is ready unless `--force`. In the TUI, Settings > **workflow** cycles the `sandbox` row only to a ready tool, provides a guided **sandbox form** (`f`, also in onboarding) for `provider`, `memory`, `cpus`, `max_vms`, `tart_base_image`, and `allow_hosts` that checks readiness before saving a non-`none` provider and copies `dispatch sandbox setup <provider>`, and Settings > **project** offers a per-project `sandbox` override picker (`inherit`, `docker`, `openshell`, `tart`, shown in Project Info). With `--host`, setup runs over `ssh -t` on that machine. Both uses of `ssh -t` pass `-o ForwardAgent=no`.

`run shell` gives you a shell in the sandbox in the terminal you are in. The command asks the daemon to open the sandbox and keeps that connection open for as long as the shell lasts; while it is open, resume, close and prune are refused, and when it ends, also by a crash, the sandbox is stopped. It is refused while an agent is running. For a run on a server the master runs the same command there over `ssh -t`: the server still does the work on its own run.

An agent dispatch cannot run in a sandbox (`opencode`, `pi`, an unsupported profile) is refused when the run is created, not left in the queue.

## When things go wrong

| Event | Result |
| --- | --- |
| Tool missing, signed out or stopped before placement | Host skipped; run waits with the reason |
| Same, during the start | Existing provisioning retry on the same machine, then `failed` with the check's message; never without a sandbox |
| Create or clone fails | Sandbox removed, its name kept so that the retry stays on this machine, run retried or failed with the tool's last lines |
| Daemon stops at any point of a start | The name is on the run; the next start restarts that sandbox and continues |
| The agent's tab opens but the answer is lost | Retried in the same sandbox; the restart ends the first agent |
| Tab closed, client killed or tool restarted | Sandbox stopped, run parked; resume continues in it |
| Machine reboots | Existing startup recovery resumes the run in the same sandbox |
| Sandbox deleted by the user | Resume starts from the pushed branch, or fails saying the work is gone |
| Setting changed while runs are live | Live and parked runs keep their provider |
| Disk full | Create fails with the tool's message; `dispatch prune` is suggested |

## What was tested

Run against OpenShell 0.1.12 with fake credentials:

- With a stub agent: files coming back, a merged PR with and without uncommitted work, and removal.
- With the real Claude Code, Codex and Antigravity: setup with its images, checks, `sandbox test`, a start without a question on the first screen, status, suspend, `run shell`, resume of the agent's own conversation, a daemon killed while they ran, and close. Each reached its API and got the refusal that a wrong key gets there, so the credential is put in on the way.

Run against Docker Sandboxes (`sbx` 0.57.0) with fake credentials:

- Driver checks (`TestWithTheRealDocker`): checks, no host mounts, no exposed SSH agent, secret hidden from the environment, file copy in and out with refused symlinks and directories, `mcp-proxy.anthropic.com` and unknown hosts blocked (403) and listed by `Blocked`, `github.com` allowed, restart ending detached processes while keeping files, stop, list and remove.
- With the real Claude Code, Codex and Antigravity: setup with all three saved templates (including `sbx/antigravity:latest`), checks, `sandbox test`, start without a question on the first screen, status, suspend, `run shell` (clean exit and client crash), resume of each agent's own conversation, a daemon killed while they ran, and close with and without uncommitted work. Each reached its API and got the refusal that a wrong key gets there.

## Not tested yet

- Subscription logins in `sbx` (Claude `/login` and ChatGPT `--oauth`), including whether a Claude `/login` session is listed as `anthropic` by `sbx secret ls --global --quiet`.
- A real login in either tool, and with it an agent that does work: a push from a sandbox, `no-mistakes` in a sandbox, questions and approvals, and a fine-grained token with every `gh` command dispatch uses.
- A real server. Two daemons on one machine were tested over Unix sockets; `--host` and `run shell` over `ssh -t` were not.
