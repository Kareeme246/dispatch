package harness

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
)

const (
	trustMarker     = "dispatch-trust:"
	trustScriptBase = `unset CDPATH GIT_DIR GIT_WORK_TREE GIT_COMMON_DIR GIT_INDEX_FILE
say() { printf '\n` + trustMarker + ` %s %s\n' "$1" "$2"; }
refuse() { say refuse "$1"; exit 0; }
`
	trustInspectHelpers = `git_path() { (cd "$1" 2>/dev/null && p=$(git rev-parse "$2" 2>/dev/null) && cd "$p" 2>/dev/null && pwd -P); }
emit_file() {
  f=$(readlink -f "$2" 2>/dev/null) || f=$2
  [ -n "$f" ] || f=$2
  say "file:$1" "$f"
  if [ ! -d "$(dirname "$f")" ]; then return 0; fi
  if [ ! -e "$f" ]; then say "absent:$1" yes; return 0; fi
  t=$(mktemp) || refuse "could not create a temporary file"
  if ! cat "$f" >"$t"; then rm -f "$t"; refuse "could not read $f"; fi
  say "sum:$1" "$(cksum <"$t")"
  say "body:$1" "$(base64 <"$t" | tr -d '\n')"
  rm -f "$t"
}
`
	trustWorktreeCheck = `wt=$(cd "$wt" 2>/dev/null && pwd -P) || refuse "the worktree directory is missing"
home=$(cd "$HOME" 2>/dev/null && pwd -P) || refuse "the home directory could not be resolved"
case "${home%/}/" in "${wt%/}/"*) refuse "the worktree path is the home directory or a parent of it";; esac
case "$wt" in *"
"*) refuse "the worktree path contains a line break";; esac
[ "$(git_path "$wt" --show-toplevel)" = "$wt" ] || refuse "the path is not the root of a git worktree"
common=$(git_path "$wt" --git-common-dir)
if [ -z "$common" ] || [ "$common" != "$(git_path "$repo" --git-common-dir)" ]; then refuse "the path is not a worktree of the registered project's repository"; fi
[ "$(git_path "$wt" --git-dir)" != "$common" ] || refuse "the path is the project's own checkout, not a leased worktree"
say worktree "$wt"
[ "$(basename "$common")" != .git ] || say main "$(dirname "$common")"
`
	trustRecordBody = `lock="$f.lock"
tries=0
until mkdir "$lock" 2>/dev/null; do
  tries=$((tries + 1))
  [ "$tries" -le 50 ] || refuse "the file is locked by another process"
  if [ -n "$(find "$lock" -maxdepth 0 -mmin +1 2>/dev/null)" ]; then rmdir "$lock" 2>/dev/null; fi
  sleep 0.1
done
tmp=
trap 'rm -f "$tmp"; rmdir "$lock" 2>/dev/null' EXIT
trap 'exit 1' HUP INT TERM
if [ -z "$sum" ]; then
  if [ -e "$f" ]; then say changed yes; exit 0; fi
elif [ "$(cksum <"$f")" != "$sum" ]; then say changed yes; exit 0; fi
tmp=$(mktemp "$f.dispatch.XXXXXX") || refuse "could not create a temporary file"
if [ -z "$sum" ]; then
  printf '%s' "$insert" >"$tmp" || refuse "could not write the new record"
else
  cp -p "$f" "$tmp" || refuse "could not copy the current record"
  { { [ "$keep" -eq 0 ] || head -c "$keep" "$f"; } && printf '%s' "$insert" && tail -c "+$resume" "$f"; } >"$tmp" || refuse "could not write the new record"
fi
[ "$(($(wc -c <"$tmp")))" -eq "$size" ] || refuse "the new record was not written completely"
mv -f "$tmp" "$f" || refuse "could not replace the record"
say recorded yes
`
)

type trustReport struct {
	refusal       string
	recorded      bool
	flagSupported bool
	subject       trustSubject
	files         trustFiles
}

func inspectScript(target TrustTarget, adapter trustAdapter, binary string) string {
	var b strings.Builder
	b.WriteString(trustScriptBase + trustInspectHelpers)
	fmt.Fprintf(&b, "wt=%s\nrepo=%s\n", shellQuotePath(target.WorktreePath), shellQuotePath(target.RepoPath))
	b.WriteString(trustWorktreeCheck)
	b.WriteString(adapter.locate + "\n")
	if adapter.requiredFlag != "" {
		fmt.Fprintf(&b, "if %s --help 2>&1 </dev/null | grep -q -e %s; then say flag yes; fi\n", shellQuote(binary), shellQuote(adapter.requiredFlag))
	}
	b.WriteString("say done yes\n")
	return b.String()
}

func recordScript(file trustFile, edit textEdit) string {
	size := len(file.content) - (edit.end - edit.start) + len(edit.text)
	return fmt.Sprintf(
		"%sf=%s\nsum=%s\ninsert=%s\nkeep=%d\nresume=%d\nsize=%d\n%s",
		trustScriptBase, shellQuote(file.path), shellQuote(file.checksum), shellQuote(edit.text),
		edit.start, edit.end+1, size, trustRecordBody,
	)
}

func (r *Registry) runTrustScript(ctx context.Context, sshTarget string, hc config.HarnessConfig, body string) (trustReport, error) {
	steps := append([]string{remotePathExport}, buildEnvExports(hc.Env, nil)...)
	script := strings.Join(steps, "\n") + "\n" + body
	name, args := "sh", []string{"-lc", script}
	if target := strings.TrimSpace(sshTarget); target != "" {
		name = "ssh"
		args = []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "-o", "ServerAliveInterval=5", "-o", "ServerAliveCountMax=2", target, "sh", "-lc", shellQuote(script)}
	}
	stdout, stderr, err := r.runner.Run(ctx, "", name, args...)
	if err != nil {
		if detail := strings.TrimSpace(string(stderr)); detail != "" {
			return trustReport{}, fmt.Errorf("trust check failed: %w: %s", err, detail)
		}
		return trustReport{}, fmt.Errorf("trust check failed: %w", err)
	}
	return parseTrustReport(string(stdout))
}

func parseTrustReport(out string) (trustReport, error) {
	report := trustReport{files: trustFiles{}}
	complete := false
	for line := range strings.SplitSeq(out, "\n") {
		rest, ok := strings.CutPrefix(line, trustMarker+" ")
		if !ok {
			continue
		}
		key, value, _ := strings.Cut(rest, " ")
		field, name, _ := strings.Cut(key, ":")
		file := report.files[name]
		switch field {
		case "refuse":
			report.refusal = value
			complete = true
		case "done", "changed":
			complete = true
		case "recorded":
			report.recorded = true
			complete = true
		case "flag":
			report.flagSupported = true
		case "worktree":
			report.subject.worktree = value
		case "main":
			report.subject.mainRepo = value
		case "file":
			report.files[name] = trustFile{path: value}
		case "absent":
			file.checksum = ""
			file.content = []byte{}
			report.files[name] = file
		case "sum":
			file.checksum = value
			file.exists = true
			report.files[name] = file
		case "body":
			content, err := base64.StdEncoding.DecodeString(value)
			if err != nil {
				return trustReport{}, fmt.Errorf("decode %s: %w", file.path, err)
			}
			file.content = content
			report.files[name] = file
		}
	}
	if !complete {
		return trustReport{}, fmt.Errorf("the trust check gave no answer")
	}
	return report, nil
}
