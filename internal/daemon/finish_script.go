package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (d *Daemon) prepareFinishScript(ctx context.Context, run model.Run, sshTarget, remoteRunDir string) string {
	if strings.TrimSpace(run.RunDir) == "" {
		return ""
	}
	scriptBytes := []byte(finishScriptContent())
	localPath := filepath.Join(run.RunDir, "finish.sh")
	if err := os.WriteFile(localPath, scriptBytes, 0o755); err != nil {
		return ""
	}
	if sshTarget == "" || remoteRunDir == "" {
		return localPath
	}
	synced, err := d.worktree.SyncFileToRemote(ctx, sshTarget, remoteRunDir, "finish.sh", scriptBytes)
	if err != nil {
		d.logger.LogRun(run.RunDir, debuglog.Entry{
			Level:     "warn",
			Component: "provision",
			RunID:     run.ID,
			Host:      run.AssignedHost,
			Action:    "finish_script.sync",
			Error:     err.Error(),
			Details:   map[string]any{"ssh_target": sshTarget, "remote_run_dir": remoteRunDir},
		})
		return ""
	}
	return synced
}

func finishScriptContent() string {
	return `#!/bin/sh
set -eu

if command -v dispatch >/dev/null 2>&1; then
  exec dispatch run finish "$@"
fi

to_seconds() {
  case "$1" in
    *h) n="${1%h}"; mult=3600 ;;
    *m) n="${1%m}"; mult=60 ;;
    *s) n="${1%s}"; mult=1 ;;
    *) n="$1"; mult=1 ;;
  esac
  case "$n" in
    ''|*[!0-9]*) echo "finish: invalid duration: $1" >&2; exit 2 ;;
  esac
  echo $((n * mult))
}

WAIT=0
FORCE=0
TIMEOUT=900
INTERVAL=15

while [ $# -gt 0 ]; do
  case "$1" in
    --wait) WAIT=1 ;;
    --force) FORCE=1 ;;
    --timeout=*) TIMEOUT="$(to_seconds "${1#*=}")" ;;
    --timeout) shift; TIMEOUT="$(to_seconds "${1:-}")" ;;
    --interval=*) INTERVAL="$(to_seconds "${1#*=}")" ;;
    --interval) shift; INTERVAL="$(to_seconds "${1:-}")" ;;
    --message=*|-m=*) ;;
    --message|-m) shift ;;
  esac
  [ $# -gt 0 ] && shift
done

close_block() {
  if [ -n "${REX_BLOCK:-}" ] && command -v rex >/dev/null 2>&1; then
    (sleep 0.2; rex block close "$REX_BLOCK") >/dev/null 2>&1 &
  fi
}

if [ "$FORCE" -eq 1 ]; then
  close_block
  echo "finish: forced close requested"
  exit 0
fi

if [ -n "$(git status --porcelain 2>/dev/null || true)" ]; then
  echo "finish: worktree has uncommitted changes; commit or push before finishing" >&2
  exit 1
fi

BRANCH="${DISPATCH_BRANCH:-$(git rev-parse --abbrev-ref HEAD 2>/dev/null || true)}"
if [ -z "$BRANCH" ] || [ "$BRANCH" = "HEAD" ]; then
  echo "finish: could not determine git branch" >&2
  exit 1
fi

if ! command -v gh >/dev/null 2>&1; then
  echo "finish: gh (GitHub CLI) is not installed or not on PATH; install and authenticate it, or pass --force" >&2
  exit 1
fi
GH_ERR="$(mktemp)"
trap 'rm -f "$GH_ERR"' EXIT
gh_error() {
  tr '\n' ' ' < "$GH_ERR" | sed 's/ *$//'
}

set --
if [ -n "${DISPATCH_REPO:-}" ]; then
  set -- -R "$DISPATCH_REPO"
fi

PR_QUERY='[.[] | {n: .number, s: .state, o: .headRefOid, r: ({"MERGED": 3, "OPEN": 2, "CLOSED": 1}[.state] // 0)}] | sort_by([.r, .n]) | last // empty | "\(.n) \(.s) \(.o)"'
CHECKS_QUERY='[.statusCheckRollup[]? | if (.status // "") != "" then (if .status != "COMPLETED" then "pending" elif (.conclusion == "SUCCESS" or .conclusion == "NEUTRAL" or .conclusion == "SKIPPED") then "passed" elif (.conclusion // "") == "" then "pending" else "failed" end) else (if .state == "SUCCESS" then "passed" elif (.state == "FAILURE" or .state == "ERROR") then "failed" else "pending" end) end] as $c | "\(.state) \(.mergeStateStatus // "UNKNOWN") \($c | length) \($c | map(select(. == "failed")) | length) \($c | map(select(. == "pending")) | length)"'

head_delivered() {
  if [ -n "$1" ] && git merge-base --is-ancestor HEAD "$1" 2>/dev/null; then
    return 0
  fi
  [ "$(git rev-list --count HEAD --not --remotes 2>/dev/null || echo 1)" = "0" ]
}

DEADLINE=$(( $(date +%s) + TIMEOUT ))
while :; do
  if PR="$(gh pr list "$@" --head "$BRANCH" --state all --limit 10 --json number,state,headRefOid --jq "$PR_QUERY" 2>"$GH_ERR")"; then
    LOOKUP=ok
  else
    LOOKUP=failed
    PR=""
  fi
  NUM="$(printf '%s' "$PR" | cut -d' ' -f1)"
  STATE="$(printf '%s' "$PR" | cut -d' ' -f2)"
  OID="$(printf '%s' "$PR" | cut -d' ' -f3)"
  REASON=""
  if [ "$LOOKUP" = failed ]; then
    STATE=LOOKUP_FAILED
    REASON="could not check delivery (gh pr list failed for branch $BRANCH: $(gh_error))"
  fi
  case "$STATE" in
    MERGED|LOOKUP_FAILED) ;;
    OPEN)
      CHECKS="$(gh pr view "$NUM" "$@" --json state,mergeStateStatus,statusCheckRollup --jq "$CHECKS_QUERY" 2>"$GH_ERR" || true)"
      if [ -z "$CHECKS" ]; then
        REASON="PR #$NUM is open (could not inspect CI checks: $(gh_error))"
      else
        VIEW_STATE="$(printf '%s' "$CHECKS" | cut -d' ' -f1)"
        MERGE_STATE="$(printf '%s' "$CHECKS" | cut -d' ' -f2)"
        TOTAL="$(printf '%s' "$CHECKS" | cut -d' ' -f3)"
        FAILED="$(printf '%s' "$CHECKS" | cut -d' ' -f4)"
        PENDING="$(printf '%s' "$CHECKS" | cut -d' ' -f5)"
        if [ "$VIEW_STATE" = "MERGED" ]; then
          STATE=MERGED
        elif [ "$VIEW_STATE" = "CLOSED" ]; then
          echo "finish: PR #$NUM was closed without merging" >&2
          exit 1
        elif [ "$FAILED" -gt 0 ]; then
          echo "finish: PR #$NUM has failing CI checks" >&2
          exit 1
        elif [ "$MERGE_STATE" = "DIRTY" ]; then
          echo "finish: PR #$NUM has merge conflicts" >&2
          exit 1
        elif [ "$PENDING" -gt 0 ]; then
          REASON="PR #$NUM is open; CI checks still running"
        elif [ "$TOTAL" -eq 0 ]; then
          REASON="PR #$NUM is open; no checks reported yet"
        else
          REASON="PR #$NUM checks passed; waiting for it to merge"
        fi
      fi
      ;;
    CLOSED)
      echo "finish: PR #$NUM was closed without merging" >&2
      exit 1
      ;;
    *)
      echo "finish: no merged PR found for branch $BRANCH" >&2
      exit 1
      ;;
  esac

  if [ "$STATE" = "MERGED" ]; then
    if ! head_delivered "$OID"; then
      echo "finish: worktree has unpushed commits not in merged PR #$NUM; push them before finishing" >&2
      exit 1
    fi
    close_block
    echo "finish: verified merged PR #$NUM for $BRANCH; closing session"
    exit 0
  fi

  if [ "$WAIT" -eq 1 ] && [ "$(date +%s)" -lt "$DEADLINE" ]; then
    sleep "$INTERVAL"
    continue
  fi
  if [ "$WAIT" -eq 1 ]; then
    echo "finish: timed out waiting: $REASON" >&2
  else
    echo "finish: $REASON" >&2
  fi
  exit 1
done
`
}
