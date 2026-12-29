package sandbox

import (
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func scriptsWith(t *testing.T, dir, tool, answer string) func(input, name string, args ...string) string {
	t.Helper()
	log := filepath.Join(dir, "log")
	must(t, os.WriteFile(filepath.Join(dir, tool), []byte("#!/bin/sh\necho \"$*\" >>"+ShellQuote(log)+"\n"+answer+"\n"), 0o755))
	return func(input, name string, args ...string) string {
		t.Helper()
		_ = os.Remove(log)
		cmd := exec.Command("sh", append([]string{filepath.Join(dir, name)}, args...)...)
		cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin"}
		cmd.Stdin = strings.NewReader(input)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
		data, _ := os.ReadFile(log)
		return string(data)
	}
}

func TestANewClaudeCredentialReplacesTheOtherKind(t *testing.T) {
	dir := t.TempDir()
	must(t, writeAssets(dir, "credential.sh"))
	run := scriptsWith(t, dir, "openshell", "case \"$1 $2\" in 'provider list') echo dispatch-claude; echo dispatch-codex;; esac")
	for _, c := range []struct{ provider, value, want string }{
		{"dispatch-claude", "sk-ant-api-1", "provider update dispatch-claude --credential ANTHROPIC_API_KEY --credential CLAUDE_CODE_OAUTH_TOKEN=\n"},
		{"dispatch-claude", "sk-ant-oat-1", "provider update dispatch-claude --credential CLAUDE_CODE_OAUTH_TOKEN --credential ANTHROPIC_API_KEY=\n"},
		{"dispatch-codex", "sk-1", "provider update dispatch-codex --credential OPENAI_API_KEY\n"},
	} {
		if got := run(c.value+"\n", "credential.sh", c.provider); !strings.HasSuffix(got, "\n"+c.want) || strings.Contains(got, c.value) {
			t.Fatalf("%s with %s:\n%s", c.provider, c.value, got)
		}
	}
}

func TestTartCredentialStoresSecretOverStdinNotArgv(t *testing.T) {
	dir := t.TempDir()
	must(t, writeAssets(dir, "tart-credential.sh"))
	argvLog := filepath.Join(dir, "argv.log")
	stdinLog := filepath.Join(dir, "stdin.log")
	secScript := "#!/bin/sh\nprintf '%s\\n' \"$*\" >" + ShellQuote(argvLog) + "\ncat >" + ShellQuote(stdinLog) + "\n"
	must(t, os.WriteFile(filepath.Join(dir, "security"), []byte(secScript), 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\nprintf '%s\\n' 'ghp_from_cli_42'\n"), 0o755))

	for _, tc := range []struct {
		secret, input, wantVal string
	}{
		{"claude", "sk-ant-secret+1/2=\n", "sk-ant-secret+1/2="},
		{"codex", "sk-openai-99\n", "sk-openai-99"},
		{"agy", "AIza-secret-7\n", "AIza-secret-7"},
		{"github", "1\ngithub_pat_scoped_123\n", "github_pat_scoped_123"},
		{"github", "2\n", "ghp_from_cli_42"},
	} {
		cmd := exec.Command("sh", filepath.Join(dir, "tart-credential.sh"), tc.secret)
		cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin"}
		cmd.Stdin = strings.NewReader(tc.input)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("tart-credential.sh %s: %v\n%s", tc.secret, err, out)
		}
		argvBytes, err := os.ReadFile(argvLog)
		must(t, err)
		argv := strings.TrimSpace(string(argvBytes))
		if argv != "-i" || strings.Contains(argv, tc.wantVal) {
			t.Fatalf("%s: security argv = %q, want -i without secret", tc.secret, argv)
		}
		stdinBytes, err := os.ReadFile(stdinLog)
		must(t, err)
		wantLine := "add-generic-password -U -a dispatch -s dispatch-tart-" + tc.secret + " -X " + hex.EncodeToString([]byte(tc.wantVal)) + "\n"
		if string(stdinBytes) != wantLine {
			t.Fatalf("%s: security stdin = %q, want %q", tc.secret, string(stdinBytes), wantLine)
		}
	}
}

func TestTartImageForwardsStdinToTartExec(t *testing.T) {
	dir := t.TempDir()
	must(t, writeAssets(dir, "tart-image.sh"))
	execLog := filepath.Join(dir, "exec.log")
	stdinLog := filepath.Join(dir, "exec-stdin.log")
	renameLog := filepath.Join(dir, "rename.log")
	tartScript := `#!/bin/sh
case "$1" in
  exec)
    shift
    if [ "$1" = "-i" ]; then
      printf 'interactive %s\n' "$*" >>` + ShellQuote(execLog) + `
      cat >` + ShellQuote(stdinLog) + `
    elif [ "$2" = "true" ]; then
      exit 0
    else
      printf 'non-interactive %s\n' "$*" >>` + ShellQuote(execLog) + `
      exit 1
    fi
    ;;
  rename)
    printf '%s %s\n' "$2" "$3" >` + ShellQuote(renameLog) + `
    ;;
esac
exit 0
`
	must(t, os.WriteFile(filepath.Join(dir, "tart"), []byte(tartScript), 0o755))
	cmd := exec.Command("sh", filepath.Join(dir, "tart-image.sh"), "claude", "base-img", "tpl-claude")
	cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tart-image.sh failed: %v\n%s", err, out)
	}
	execOut, err := os.ReadFile(execLog)
	must(t, err)
	if !strings.Contains(string(execOut), "interactive ") {
		t.Fatalf("expected tart exec -i, got %q", string(execOut))
	}
	stdinOut, err := os.ReadFile(stdinLog)
	must(t, err)
	if len(stdinOut) == 0 {
		t.Fatal("expected non-empty guest install script on tart exec -i stdin")
	}
	renameOut, err := os.ReadFile(renameLog)
	must(t, err)
	if !strings.HasSuffix(strings.TrimSpace(string(renameOut)), " tpl-claude") {
		t.Fatalf("unexpected rename: %q", string(renameOut))
	}
}
