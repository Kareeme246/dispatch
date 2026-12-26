package worktree

import (
	"context"
	"fmt"
	"strings"
)

const SavedBranchPrefix = "dispatch/saved/"

type SnapshotResult struct {
	Existed bool   `json:"existed"`
	Branch  string `json:"branch,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Dirty   bool   `json:"dirty,omitempty"`
}

func SavedBranchName(branch, runID string) string {
	base := strings.TrimSpace(branch)
	base = strings.TrimPrefix(base, SavedBranchPrefix)
	base = strings.TrimPrefix(base, "dispatch/")
	base = strings.Trim(base, "/")
	if base == "" {
		base = strings.TrimSpace(runID)
	}
	if base == "" {
		base = "worktree"
	}
	sanitized := sanitizeSavedBranchSlug(base)
	if sanitized == "" {
		sanitized = "worktree"
	}
	return SavedBranchPrefix + sanitized
}

func sanitizeSavedBranchSlug(raw string) string {
	var b strings.Builder
	prevSlash := false
	for _, r := range raw {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
			prevSlash = false
		case r == '/':
			if b.Len() > 0 && !prevSlash {
				b.WriteByte('/')
				prevSlash = true
			}
		case r == '.':
			if b.Len() > 0 && !prevSlash {
				b.WriteByte('.')
			}
		default:
			b.WriteByte('-')
			prevSlash = false
		}
	}
	out := b.String()
	for strings.Contains(out, "..") {
		out = strings.ReplaceAll(out, "..", "-")
	}
	for strings.Contains(out, "//") {
		out = strings.ReplaceAll(out, "//", "/")
	}
	out = strings.Trim(out, "/.-")
	out = strings.TrimSuffix(out, ".lock")
	out = strings.Trim(out, "/.-")
	return out
}

func (m *Manager) SnapshotBranch(ctx context.Context, host string, sshTarget string, worktreePath string, branchName string, message string) (SnapshotResult, error) {
	wt := strings.TrimSpace(worktreePath)
	if wt == "" {
		return SnapshotResult{}, fmt.Errorf("worktree path is required")
	}
	baseBranch := strings.TrimSpace(branchName)
	if !strings.HasPrefix(baseBranch, SavedBranchPrefix) {
		baseBranch = SavedBranchName(baseBranch, "")
	}
	commitMsg := strings.TrimSpace(message)
	if commitMsg == "" {
		commitMsg = "dispatch: saved worktree snapshot (" + baseBranch + ")"
	}

	script := fmt.Sprintf(`set -eu
if [ ! -d %[1]s ]; then echo missing; exit 0; fi
cd %[1]s
HEAD_OID="$(git rev-parse --verify HEAD)"
BASE=%[2]s
FINAL="$BASE"
REF="refs/heads/$FINAL"
if git show-ref --verify --quiet "$REF"; then
  FINAL="${BASE}-$(date -u +%%Y%%m%%d%%H%%M%%S)"
  REF="refs/heads/$FINAL"
  if git show-ref --verify --quiet "$REF"; then
    FINAL="${FINAL}-$$"
    REF="refs/heads/$FINAL"
  fi
fi
if [ -n "$(git status --porcelain)" ]; then
  TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/dispatch-snap.XXXXXX")"
  trap 'rm -rf "$TMP_DIR"' EXIT
  TMP_IDX="$TMP_DIR/index"
  GIT_INDEX_FILE="$TMP_IDX" git read-tree "$HEAD_OID"
  GIT_INDEX_FILE="$TMP_IDX" git add -A
  TREE_OID="$(GIT_INDEX_FILE="$TMP_IDX" git write-tree)"
  AUTHOR_NAME="$(git config user.name 2>/dev/null || true)"
  [ -n "$AUTHOR_NAME" ] || AUTHOR_NAME="dispatch"
  AUTHOR_EMAIL="$(git config user.email 2>/dev/null || true)"
  [ -n "$AUTHOR_EMAIL" ] || AUTHOR_EMAIL="dispatch@local"
  SNAP_OID="$(GIT_AUTHOR_NAME="$AUTHOR_NAME" GIT_AUTHOR_EMAIL="$AUTHOR_EMAIL" GIT_COMMITTER_NAME="$AUTHOR_NAME" GIT_COMMITTER_EMAIL="$AUTHOR_EMAIL" git commit-tree "$TREE_OID" -p "$HEAD_OID" -m %[3]s)"
  DIRTY=1
else
  SNAP_OID="$HEAD_OID"
  DIRTY=0
fi
git update-ref "$REF" "$SNAP_OID"
git rev-parse --verify "$REF" >/dev/null
echo "branch=$FINAL"
echo "commit=$SNAP_OID"
echo "dirty=$DIRTY"
`, shellQuotePath(wt), shellQuote(baseBranch), shellQuote(commitMsg))

	var (
		stdout []byte
		stderr []byte
		err    error
	)
	if isLocalHost(host) {
		stdout, stderr, err = m.runner.Run(ctx, "", "sh", "-c", script)
	} else {
		target := resolveSSHTarget(host, sshTarget)
		if target == "" {
			return SnapshotResult{}, fmt.Errorf("missing ssh target for remote host %q", host)
		}
		stdout, stderr, err = m.runRemote(ctx, target, script)
	}
	if err != nil {
		return SnapshotResult{}, wrapCmdError("snapshot worktree branch", err, stderr)
	}
	return parseSnapshotOutput(string(stdout))
}

func parseSnapshotOutput(out string) (SnapshotResult, error) {
	trimmed := strings.TrimSpace(out)
	if trimmed == "missing" {
		return SnapshotResult{Existed: false}, nil
	}
	res := SnapshotResult{Existed: true}
	for _, line := range strings.Split(trimmed, "\n") {
		key, val, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch key {
		case "branch":
			res.Branch = strings.TrimSpace(val)
		case "commit":
			res.Commit = strings.TrimSpace(val)
		case "dirty":
			res.Dirty = strings.TrimSpace(val) == "1"
		}
	}
	if res.Branch == "" || res.Commit == "" {
		return SnapshotResult{}, fmt.Errorf("unexpected snapshot output: %q", trimmed)
	}
	return res, nil
}
