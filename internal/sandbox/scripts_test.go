package sandbox

import (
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
