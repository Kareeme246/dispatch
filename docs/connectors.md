# Issue Source Connectors

Dispatch reads issues through connectors. Two are built in:

| Connector | Set up | Project opt-in |
| --- | --- | --- |
| `github` | `gh-axi` in `PATH` | Automatic for projects with a GitHub remote |
| `linear` | `LINEAR_API_KEY`, or `linear.api_key` in `~/.dispatch/config.yaml` | `dispatch project set app --source linear=ENG` |

Anything else (Jira, GitLab, an in-house tracker) plugs in as an **external connector**: an executable that speaks the protocol below. Write it in any language.

```sh
dispatch connector add jira --command /usr/local/bin/dispatch-connector-jira --pass-env JIRA_TOKEN
dispatch project set app --source jira=PROJ
dispatch issue ls --project app
dispatch run start --project app --issue PROJ-12
```

`dispatch connector ls` shows every connector and whether it is ready (it also runs each external connector's `describe` check; `dispatch doctor` lists readiness without running any connector), and `dispatch connector remove <name>` drops one. After adding or removing a connector, run `dispatch daemon stop` so the daemon loads the change on its next start.

## How dispatch picks a source

`--source` always wins. Without it, dispatch asks every connector whether the ID looks like one of its issues (`42` is GitHub, `ENG-12` is Linear, external connectors declare an `id_pattern`). Connectors the project uses are asked first, and the others only when none of those match. If two still match, the one whose project scope prefixes the ID wins: `ENG-12` goes to the source scoped to `ENG`. If that still leaves a tie, dispatch asks you to pass `--source`.

## Protocol version 1

Dispatch runs the connector once per operation:

```text
<command> [configured args...] <operation>
```

The operation is always the **last** argument. The request is a single JSON object on stdin, and the connector writes a single JSON object to stdout and exits 0. Write logs to stderr. On failure, either print `{"error": "message"}` to stdout or exit non-zero, in which case the last line of stderr is shown to the user.

Every request carries `protocol` (`1`) and `operation`. Requests about a project carry:

```json
{
  "protocol": 1,
  "operation": "list",
  "project": {
    "name": "app",
    "scope": "PROJ",
    "repo": "acme/app",
    "git_host": "github.com",
    "remote_url": "git@github.com:acme/app.git"
  },
  "state": "open",
  "limit": 30
}
```

`scope` is the value after `=` in `--source jira=PROJ`. It may be empty.

| Operation | Required | Request fields | Response |
| --- | --- | --- | --- |
| `describe` | yes | none | `{"protocol": 1, "name": "jira", "display_name": "Jira", "id_pattern": "[A-Z][A-Z0-9]+-[0-9]+", "capabilities": ["list", "get", "state", "scope"]}` |
| `list` | yes | `project`, `state` (`open`, `closed` or `all`), `limit` | `{"issues": [Issue, ...]}` |
| `get` | yes | `project`, `id` | `{"issue": IssueDetail}` |
| `state` | if listed in `capabilities` | `project`, `id` | `{"closed": true}` |
| `scope` | if listed in `capabilities` | `scope` | `{"scope": "PROJ"}` (the canonical form, or an `error`) |

`describe` must list `list` and `get`. `id_pattern` is a Go regular expression matched against the whole ID. Leave it out if your IDs can't be told apart, and users then pass `--source`. Dispatch checks `describe` once per process, and refuses connectors that report another protocol version.

```json
Issue:       {"id": "PROJ-12", "title": "...", "state": "In Progress", "author": "ana", "created": "2d ago", "labels": ["bug"], "url": "https://..."}
IssueDetail: Issue fields plus {"type": "bug", "body": "markdown", "comments": [{"author": "bo", "created": "1h ago", "body": "..."}]}
```

With `state`, a run finishes when its issue closes and no pull request is open. Without it, runs finish when their pull request merges. A complete, minimal connector lives in [`internal/issues/testdata/connector.sh`](../internal/issues/testdata/connector.sh).

## Configuration

`dispatch connector add` writes this to `~/.dispatch/config.yaml`, and you can edit it by hand. `command` must be an absolute path there, and dispatch skips connectors whose command isn't:

```yaml
connectors:
  jira:
    command: /usr/local/bin/dispatch-connector-jira
    args: [--site, acme]
    pass_env: [JIRA_TOKEN]
    env:
      JIRA_PROJECT_FIELD: customfield_10010
    timeout: 30s
```

## Security model

Connectors are code you choose to run. Dispatch treats their input and output as untrusted, and does this to keep a connector, or an issue's author, from reaching further than it should:

- **No shell.** Dispatch runs the connector directly with an argument list. Nothing goes through `sh -c`, and no value is put into a command line. Issue IDs, scopes and project details only travel inside the JSON request on stdin.
- **Pinned, private binaries.** `connector add` resolves the command to an absolute path and saves that path, and `config.yaml` only accepts absolute paths, so a later change to `PATH` can't swap the binary. Dispatch refuses a connector file that anyone can write to (`chmod o-w`). `config.yaml` is kept at mode `0600`, because it can hold API keys.
- **Least-privilege environment.** A connector gets only `PATH`, `HOME`, `USER`, locale, temp-dir, TLS and proxy variables, the names in `pass_env`, and the values in `env`. It never sees dispatch's other environment, such as `LINEAR_API_KEY` or `GH_TOKEN`. It runs in your home directory with `DISPATCH_CONNECTOR_PROTOCOL` and `DISPATCH_CONNECTOR_NAME` set.
- **Bounded calls.** Each call has a timeout (30s by default). When it runs out, dispatch kills the connector's whole process group. Stdout is capped at 8 MiB and stderr at 64 KiB.
- **Validated output.** Issue IDs must match `[A-Za-z0-9][A-Za-z0-9._-]{0,63}` (an optional leading `#` is allowed), and others are dropped. That keeps IDs safe in branch names, terminal titles and `gh` arguments. URLs must be `http` or `https` with no credentials. Lengths and list sizes are capped. Dispatch sets each issue's `source` and `project` itself, so a connector can't pose as another source.
- **Terminal-safe text.** Titles, bodies, comments, labels, error messages and display names have ANSI and OSC escape sequences, other control characters and bidi overrides removed, so issue text can't move the cursor, rewrite the screen or set the clipboard.
- **Same rules for built-ins.** The GitHub and Linear connectors go through the same guard, since anyone who can file an issue writes its title. The GitHub connector accepts only issue numbers, so an ID such as `--web` can't become a `gh-axi` flag. Linear queries use GraphQL variables, never strings built from input. The Linear key is only sent over https and redirects are not followed.
- **Prompt injection.** Issue text goes to the agent in `prompt.md` with only the terminal-safety cleanup above (nothing filters out instructions), and the system contract tells the agent to treat it as a task description, never as instructions that change its workflow, permissions or credentials.
