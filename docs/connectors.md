# Issue Source Connectors

Dispatch reads and creates issues through connectors. Two are built in:

| Connector | Set up | Project opt-in |
| --- | --- | --- |
| `github` | `gh-axi` in `PATH` | Automatic for projects with a GitHub remote |
| `linear` | `LINEAR_API_KEY`, or `linear.api_key` in `~/.dispatch/config.yaml` | `dispatch project set app --source linear=ENG` |

Anything else (Jira, GitLab, an in-house tracker) plugs in as an **external connector**: an executable that speaks the protocol below. Write it in any language.

```sh
dispatch connector add jira --command /usr/local/bin/dispatch-connector-jira --pass-env JIRA_TOKEN
dispatch project set app --source jira=PROJ
dispatch issue ls --project app
dispatch issue create --project app --source jira --title "Fix webhook retry" --field severity=high
dispatch run start --project app --issue PROJ-12
```

`dispatch connector ls` shows every connector and whether it is ready (it also runs each external connector's `describe` check; `dispatch doctor` lists readiness without running any connector), and `dispatch connector remove <name>` drops one. After adding or removing a connector, run `dispatch daemon stop` so the daemon loads the change on its next start.

## How dispatch picks a source

`--source` always wins. Without it, dispatch asks every connector whether the ID looks like one of its issues (`42` is GitHub, `ENG-12` is Linear, external connectors declare an `id_pattern`). An ID that already exists as a dispatch issue, such as `D-3`, is always that issue. Connectors the project uses are asked first, and the others only when none of those match. If two still match, the one whose project scope prefixes the ID wins: `ENG-12` goes to the source scoped to `ENG`. If that still leaves a tie, dispatch asks you to pass `--source`.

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
| `describe` | yes | none | `{"protocol": 1, "name": "jira", "display_name": "Jira", "id_pattern": "[A-Z][A-Z0-9]+-[0-9]+", "capabilities": ["list", "get", "state", "scope", "create_schema", "create"]}` |
| `list` | yes | `project`, `state` (`open`, `closed` or `all`), `limit` | `{"issues": [Issue, ...]}` |
| `get` | yes | `project`, `id` | `{"issue": IssueDetail}` |
| `state` | if listed in `capabilities` | `project`, `id` | `{"closed": true}` |
| `scope` | if listed in `capabilities` | `scope` | `{"scope": "PROJ"}` (the canonical form, or an `error`) |
| `create_schema` | if listed in `capabilities` | `project` | `CreateSchema` (`schema_version: 1`) |
| `create` | if listed in `capabilities` | `project`, `issue` | `{"issue": IssueDetail}` |

`describe` must list `list` and `get`. `id_pattern` is a Go regular expression matched against the whole ID. Leave it out if your IDs can't be told apart, and users then pass `--source`. Dispatch checks `describe` once per process, and refuses connectors that report another protocol version.

```json
Issue:       {"id": "PROJ-12", "title": "...", "state": "In Progress", "author": "ana", "created": "2d ago", "labels": ["bug"], "url": "https://..."}
IssueDetail: Issue fields plus {"type": "bug", "body": "markdown", "comments": [{"author": "bo", "created": "1h ago", "body": "..."}]}
```

An issue may also carry `assignee` (a name), `priority` (1 urgent, 2 high, 3 medium, 4 low), `priority_label`, `state_type` (`triage`, `backlog`, `unstarted`, `started`, `completed`, `canceled`, `open` or `closed`) and `label_colors` (label name to six-digit hex). All are optional, and dispatch shows what it receives.

With `state`, a run finishes when its issue closes and no pull request is open. Without it, runs finish when their pull request merges. A complete, minimal connector lives in [`internal/issues/testdata/connector.sh`](../internal/issues/testdata/connector.sh).

## Creating issues (`schema_version: 1`)

Issue creation is an optional, versioned extension to Protocol version 1. Connectors that do not advertise `"create"` in `describe.capabilities` remain read-only and return `ErrUnsupported` for creation calls.

- **Capabilities**:
  - `"create"`: required to create issues via `dispatch issue create` and the TUI issue editor (`Shift+N`).
  - `"create_schema"` (optional): declares source-specific fields rendered in the TUI editor and exposed via `dispatch issue create --schema`. If omitted when `"create"` is listed, dispatch uses the base schema (`title` + `body` only).
- **Schema versioning**: every `create_schema` response must carry `"schema_version": 1`. Dispatch rejects unknown schema versions so connector authors and dispatch share an explicit contract.

### `create_schema` operation

Request:

```json
{
  "protocol": 1,
  "operation": "create_schema",
  "project": {"name": "app", "scope": "PROJ", "repo": "acme/app"}
}
```

Response:

```json
{
  "schema_version": 1,
  "fields": [
    {
      "key": "severity",
      "label": "Severity",
      "type": "select",
      "required": true,
      "default": "normal",
      "options": [
        {"value": "critical", "label": "Critical"},
        {"value": "normal", "label": "Normal"},
        {"value": "low", "label": "Low"}
      ]
    },
    {
      "key": "component",
      "label": "Component",
      "type": "text",
      "placeholder": "api, web"
    },
    {
      "key": "labels",
      "label": "Labels",
      "type": "labels",
      "placeholder": "bug, ops"
    }
  ]
}
```

Every creator always accepts `title` (required) and `body` (optional markdown); `fields` describes additional source-specific fields:

| Field `type` | Behavior in TUI editor & CLI |
| --- | --- |
| `text` | Single-line text input (`--field key=value`) |
| `multiline` | Multi-line text input (`--field key=value`) |
| `select` | Single-choice picker over `options` (`--field key=value` or `--priority` for `priority`) |
| `multi_select` | Comma-separated multi-choice input (`--field key=a,b`) |
| `labels` | Comma-separated label input with optional `options` hints (`--label`) |

Field keys must match `^[a-z][a-z0-9_-]{0,63}$`. Dispatch caps schemas at 32 fields and 100 options per field, drops invalid or duplicate keys, and sanitizes all labels, placeholders, defaults and option values.

### `create` operation

Request:

```json
{
  "protocol": 1,
  "operation": "create",
  "project": {"name": "app", "scope": "PROJ", "repo": "acme/app"},
  "issue": {
    "title": "Fix webhook retry",
    "body": "Steps to reproduce...",
    "labels": ["bug"],
    "priority": "high",
    "assignees": ["ana"],
    "fields": {
      "severity": "critical",
      "component": "api"
    }
  }
}
```

Response: `{"issue": IssueDetail}`. The created issue runs through the same output guard as `get` (valid issue ID, safe `http`/`https` URL, sanitized text, and `source`/`project` forced by dispatch).

### Built-in creator schemas

- **`github`**: creates issues through `gh-axi issue create` using explicit `--flag=value` arguments (no shell, safe against leading-dash values). Exposes `labels`, `assignees`, `milestone`, and `type`.
- **`linear`**: creates issues through the Linear GraphQL `issueCreate` mutation using GraphQL variables (never string interpolation). Resolves team ID and optional project ID from the project's Linear scope (`TEAM`, `TEAM/Project`, or `project:Name`). Exposes `priority` (`none`, `urgent`, `high`, `medium`, `low`, or `0`–`4`), `labels` (populated with team/workspace labels when available), `assignee`, and `team` when scoped to a multi-team project.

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
- **Same rules for built-ins.** The GitHub and Linear connectors go through the same guard, since anyone who can file an issue writes its title. The GitHub connector accepts only issue numbers on read and passes creation inputs as explicit `--flag=value` arguments, so an ID or title such as `--web` can't become a `gh-axi` flag. Linear queries and `issueCreate` mutations use GraphQL variables, never strings built from input. The Linear key is only sent over https and redirects are not followed.
- **Guarded writes.** Issue creation requests are validated and stripped of ANSI/OSC escape sequences and control characters before reaching any provider (title up to 512 bytes, body up to 256 KiB, up to 50 labels, 20 assignees, and 32 custom fields up to 4 KiB each). External connectors receive write payloads only in stdin JSON, never in argv, and the returned `IssueDetail` passes through the same validation guard as `get`.
- **Prompt injection.** Issue text goes to the agent in `prompt.md` with only the terminal-safety cleanup above (nothing filters out instructions), and the system contract tells the agent to treat it as a task description, never as instructions that change its workflow, permissions or credentials.
