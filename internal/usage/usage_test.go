package usage

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/model"
)

const session = "11111111-2222-4333-8444-555555555555"

func newTestReader(t *testing.T) (*Reader, string) {
	t.Helper()
	for _, name := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "PI_CODING_AGENT_DIR", "XDG_DATA_HOME"} {
		t.Setenv(name, "")
	}
	home := t.TempDir()
	runner := execx.NewOSRunner()
	harnesses := harness.NewRegistry(config.DefaultConfig(t.TempDir()), runner)
	harnesses.SetHomeDir(home)
	return NewReader(harnesses, runner), home
}

func localRun(harnessName, sessionID string) model.Run {
	return model.Run{Harness: harnessName, HarnessSessionID: sessionID, Sandbox: model.RunSandbox{Provider: model.SandboxNone}}
}

func writeLines(t *testing.T, path string, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func expectUsage(t *testing.T, r *Reader, run model.Run, want Usage) {
	t.Helper()
	got, ok := r.Read(context.Background(), run)
	if !ok || got != want {
		t.Fatalf("usage = %+v (found %v), want %+v", got, ok, want)
	}
}

func expectNoUsage(t *testing.T, r *Reader, run model.Run) {
	t.Helper()
	if got, ok := r.Read(context.Background(), run); ok {
		t.Fatalf("expected no usage, got %+v", got)
	}
}

func claudeMessage(id string, input, output, cacheRead, cacheWrite int) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"id":%q,"content":"\"usage\"","usage":{"input_tokens":%d,"output_tokens":%d,"cache_read_input_tokens":%d,"cache_creation_input_tokens":%d}}}`, id, input, output, cacheRead, cacheWrite)
}

func claudeTotal(sessionID string, unknown bool) string {
	return fmt.Sprintf(`{"type":"cost-state","sessionId":%q,"totalCostUSD":1.25,"hasUnknownModelCost":%v,"modelUsage":{"model-a":{"inputTokens":100,"outputTokens":20,"cacheReadInputTokens":3000,"cacheCreationInputTokens":400},"model-b":{"inputTokens":1,"outputTokens":2,"cacheReadInputTokens":3,"cacheCreationInputTokens":4}}}`, sessionID, unknown)
}

func TestClaudeUsage(t *testing.T) {
	run := localRun("claude", session)
	total := Usage{Input: 505, Output: 22, CacheRead: 3003, CostUSD: 1.25}
	withoutCost := total
	withoutCost.CostUSD = 0
	messages := []string{
		`{"type":"user","message":{"content":"make the usage page faster"}}`,
		claudeMessage("m1", 10, 1, 100, 5),
		claudeMessage("m1", 10, 7, 100, 5),
		claudeMessage("m2", 20, 3, 200, 0),
	}
	counted := Usage{Input: 35, Output: 10, CacheRead: 300}
	cases := []struct {
		name  string
		lines []string
		want  Usage
	}{
		{"finished session reports its own total and cost", append(messages[:4:4], claudeTotal(session, false), `{"type":"last-prompt"}`), total},
		{"cost of an unknown model is left out", append(messages[:4:4], claudeTotal(session, true)), withoutCost},
		{"running session counts each message once", messages, counted},
		{"total from before a resume is not used", append([]string{claudeTotal(session, false)}, messages...), counted},
		{"total of another session is not used", append(messages[:4:4], claudeTotal("other", false)), counted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, home := newTestReader(t)
			writeLines(t, filepath.Join(home, ".claude", "projects", "-work-shop", session+".jsonl"), tc.lines...)
			expectUsage(t, r, run, tc.want)
		})
	}
}

func TestClaudeUsageAddsSubagentsOfARunningSession(t *testing.T) {
	r, _ := newTestReader(t)
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	project := filepath.Join(dir, "projects", "-work-shop")
	writeLines(t, filepath.Join(project, session+".jsonl"), claudeMessage("m1", 10, 1, 100, 0))
	writeLines(t, filepath.Join(project, session, "subagents", "agent-a.jsonl"), claudeMessage("a1", 5, 2, 50, 0), claudeMessage("a1", 5, 2, 50, 0))
	writeLines(t, filepath.Join(project, session, "subagents", "nested", "agent-b.jsonl"), claudeMessage("b1", 1, 1, 0, 1))
	writeLines(t, filepath.Join(project, "another-session.jsonl"), claudeMessage("x1", 999, 999, 999, 0))
	expectUsage(t, r, localRun("claude", session), Usage{Input: 17, Output: 4, CacheRead: 150})
}

func codexMeta(id, sessionID string) string {
	return fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"session_id":%q,"cwd":"/work/shop"}}`, id, sessionID)
}

func codexRecord(thread string, input, cached, output int) string {
	return fmt.Sprintf(`{"type":"token_usage_record","payload":{"thread_id":%q,"usage":{"input_tokens":1},"thread_token_usage":{"input_tokens":%d,"cached_input_tokens":%d,"output_tokens":%d}}}`, thread, input, cached, output)
}

func codexCount(input, cached, output int) string {
	return fmt.Sprintf(`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":%d,"cached_input_tokens":%d,"output_tokens":%d}}}}`, input, cached, output)
}

func TestCodexUsage(t *testing.T) {
	run := localRun("codex", session)
	rollout := func(home, day, id string) string {
		return filepath.Join(home, ".codex", "sessions", "2026", "03", day, "rollout-2026-03-"+day+"T10-00-00-"+id+".jsonl")
	}
	t.Run("last thread total plus the sub-agent threads", func(t *testing.T) {
		r, home := newTestReader(t)
		writeLines(t, rollout(home, "01", "older"), codexMeta("older", "older"), codexRecord("older", 9999, 0, 9999))
		writeLines(t, rollout(home, "02", session), codexMeta(session, session), codexCount(100, 80, 10), codexRecord(session, 100, 80, 10), codexCount(300, 200, 30), codexRecord(session, 300, 200, 30))
		writeLines(t, rollout(home, "03", "child"), codexMeta("child", session), codexRecord("child", 50, 10, 5), codexCount(350, 210, 35), codexRecord(session, 300, 200, 30))
		writeLines(t, rollout(home, "04", "stranger"), codexMeta("stranger", "stranger"), codexRecord("stranger", 7777, 0, 7777))
		expectUsage(t, r, run, Usage{Input: 140, Output: 35, CacheRead: 210})
	})
	t.Run("running total of versions without thread records", func(t *testing.T) {
		r, home := newTestReader(t)
		writeLines(t, rollout(home, "02", session), codexMeta(session, ""), codexCount(100, 80, 10), codexCount(300, 200, 30), `{"type":"event_msg","payload":{"type":"token_count","info":null}}`)
		expectUsage(t, r, run, Usage{Input: 100, Output: 30, CacheRead: 200})
	})
	t.Run("no turn yet", func(t *testing.T) {
		r, home := newTestReader(t)
		writeLines(t, rollout(home, "02", session), codexMeta(session, session))
		expectNoUsage(t, r, run)
	})
}

func TestPiUsage(t *testing.T) {
	r, home := newTestReader(t)
	entry := func(kind, id, usage string) string {
		return fmt.Sprintf(`{"type":%q,"id":%q,%s}`, kind, id, usage)
	}
	usage := func(input, output, read, write int, cost float64) string {
		return fmt.Sprintf(`"usage":{"input":%d,"output":%d,"cacheRead":%d,"cacheWrite":%d,"cost":{"input":9,"total":%g}}`, input, output, read, write, cost)
	}
	answer := entry("message", "a", `"message":{"role":"assistant",`+usage(10, 2, 100, 1, 0.5)+"}")
	writeLines(t, filepath.Join(home, ".pi", "agent", "sessions", "--work-shop--", "2026-03-01T10-00-00_"+session+".jsonl"),
		`{"type":"session","id":"`+session+`"}`,
		`{"type":"message","id":"u","message":{"role":"user","content":"\"usage\""}}`,
		answer, answer,
		entry("message", "b", `"message":{"role":"toolResult",`+usage(1, 1, 0, 0, 0.25)+"}"),
		entry("compaction", "c", usage(20, 3, 200, 0, 0.25)),
	)
	expectUsage(t, r, localRun("pi", session), Usage{Input: 32, Output: 6, CacheRead: 300, CostUSD: 1})
}

func TestOpenCodeUsage(t *testing.T) {
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("sqlite3 is not installed")
	}
	for _, table := range []string{"session_v2", "session"} {
		t.Run(table, func(t *testing.T) {
			r, home := newTestReader(t)
			db := filepath.Join(home, ".local", "share", "opencode", "opencode.db")
			if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
				t.Fatal(err)
			}
			sql := fmt.Sprintf(`CREATE TABLE %[1]s (id TEXT, parent_id TEXT, cost REAL, tokens_input INTEGER, tokens_output INTEGER, tokens_reasoning INTEGER, tokens_cache_read INTEGER, tokens_cache_write INTEGER);
INSERT INTO %[1]s VALUES ('ses_a', NULL, 0.5, 10, 2, 3, 100, 1), ('ses_b', 'ses_a', 0.25, 1, 1, 1, 1, 1), ('ses_c', 'ses_b', 0.25, 1, 1, 1, 1, 1), ('ses_d', NULL, 9, 9, 9, 9, 9, 9);`, table)
			if out, err := exec.CommandContext(t.Context(), sqlite, db, sql).CombinedOutput(); err != nil {
				t.Fatalf("seed: %v %s", err, out)
			}
			expectUsage(t, r, localRun("opencode", "ses_a"), Usage{Input: 15, Output: 9, CacheRead: 102, CostUSD: 1})
			expectNoUsage(t, r, localRun("opencode", "ses_missing"))
		})
	}
}

func TestUsageIsLeftOutWhenNothingRecordsIt(t *testing.T) {
	r, home := newTestReader(t)
	writeLines(t, filepath.Join(home, ".claude", "projects", "-work-shop", session+".jsonl"), claudeMessage("m1", 10, 1, 0, 0))
	sandboxed := localRun("claude", session)
	sandboxed.Sandbox.Provider = model.SandboxDocker
	elsewhere := localRun("claude", session)
	elsewhere.AssignedHost, elsewhere.RunDir = "studio", t.TempDir()
	for name, run := range map[string]model.Run{
		"no session id":          localRun("claude", ""),
		"unsafe session id":      localRun("claude", "*"),
		"transcript was removed": localRun("claude", "gone"),
		"sandboxed run":          sandboxed,
		"harness without totals": localRun("agy", session),
		"run on another machine": elsewhere,
	} {
		t.Run(name, func(t *testing.T) { expectNoUsage(t, r, run) })
	}
}

func TestUsageFollowsAGrowingTranscript(t *testing.T) {
	r, home := newTestReader(t)
	path := filepath.Join(home, ".claude", "projects", "-work-shop", session+".jsonl")
	run := localRun("claude", session)
	writeLines(t, path, claudeMessage("m1", 10, 1, 0, 0))
	expectUsage(t, r, run, Usage{Input: 10, Output: 1})
	writeLines(t, path, claudeMessage("m1", 10, 1, 0, 0), claudeMessage("m2", 10, 1, 0, 0))
	expectUsage(t, r, run, Usage{Input: 20, Output: 2})
}

func TestSavedUsageIsReadForARunOnAnotherMachine(t *testing.T) {
	r, home := newTestReader(t)
	path := filepath.Join(home, ".claude", "projects", "-work-shop", session+".jsonl")
	writeLines(t, path, claudeMessage("m1", 10, 1, 0, 0), claudeTotal(session, false))
	run := localRun("claude", session)
	run.RunDir = t.TempDir()
	if err := r.Save(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	saved := filepath.Join(run.RunDir, FileName)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(saved, old, old); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(saved); err != nil || info.ModTime().After(old.Add(time.Minute)) {
		t.Fatalf("unchanged usage was written again: %v %v", info, err)
	}
	if left, err := filepath.Glob(filepath.Join(run.RunDir, "*")); err != nil || len(left) != 1 {
		t.Fatalf("run dir holds %v (%v), want only %s", left, err, FileName)
	}
	elsewhere := run
	elsewhere.AssignedHost = "studio"
	expectUsage(t, r, elsewhere, Usage{Input: 505, Output: 22, CacheRead: 3003, CostUSD: 1.25})
}

func TestFromEndReadsLongLinesBackwards(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.jsonl")
	long := strings.Repeat("x", 3*firstLook)
	writeLines(t, path, "first", long, "last")
	var got []string
	err := fromEnd(path, func(line []byte) bool {
		got = append(got, strings.TrimRight(string(line), "\n"))
		return false
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"last", long, "first"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("read %d lines backwards, want %d in reverse order", len(got), len(want))
	}
}
