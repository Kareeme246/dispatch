package harness

import (
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
)

func TestBuildResumeCommandWithRecoveryAdapters(t *testing.T) {
	cfg := config.DefaultConfig(t.TempDir())
	reg := NewRegistry(cfg, nil)

	opts := ResumeOptions{
		RecoveryPromptFile: "/tmp/run/resume_prompt.md",
		SystemPromptFile:   "/tmp/run/system_prompt.md",
		TaskPromptFile:     "/tmp/run/task_prompt.md",
	}

	cases := []struct {
		harness string
		model   string
		effort  string
		want    []string
	}{
		{
			harness: "claude",
			model:   "opus",
			effort:  "high",
			want:    []string{"'claude' --continue --model 'opus' --effort 'high' \"$RESUME_PROMPT\"", "--append-system-prompt-file '/tmp/run/system_prompt.md'", "DISPATCH_RESUME_EC"},
		},
		{
			harness: "agy",
			model:   "gemini",
			effort:  "xhigh",
			want:    []string{"'agy' --continue --model 'gemini' --effort 'xhigh' -i \"$RESUME_PROMPT\"", "FALLBACK_PROMPT"},
		},
		{
			harness: "codex",
			model:   "gpt-5",
			effort:  "high",
			want:    []string{"'codex' resume --last -m 'gpt-5' -c 'model_reasoning_effort=high' \"$RESUME_PROMPT\"", "'codex' -m 'gpt-5' -c 'model_reasoning_effort=high' \"$FALLBACK_PROMPT\""},
		},
		{
			harness: "pi",
			model:   "sonnet",
			effort:  "medium",
			want:    []string{"'pi' --continue --model 'sonnet' --thinking 'medium' \"$RESUME_PROMPT\"", "--append-system-prompt \"$SYS_PROMPT\""},
		},
		{
			harness: "opencode",
			model:   "claude-sonnet",
			want:    []string{"'opencode' --continue --model 'claude-sonnet' \"$RESUME_PROMPT\"", "'opencode' --model 'claude-sonnet' \"$FALLBACK_PROMPT\""},
		},
	}

	for _, tc := range cases {
		cmd, err := reg.BuildResumeCommandWithRecovery(tc.harness, tc.model, tc.effort, map[string]string{"DISPATCH_RUN_ID": "run-1"}, opts)
		if err != nil {
			t.Fatalf("BuildResumeCommandWithRecovery(%s) error: %v", tc.harness, err)
		}
		if len(cmd) != 3 || cmd[0] != "sh" || cmd[1] != "-lc" {
			t.Fatalf("expected sh -lc wrapper for %s, got %v", tc.harness, cmd)
		}
		script := cmd[2]
		for _, sub := range tc.want {
			if !strings.Contains(script, sub) {
				t.Fatalf("%s script missing %q:\n%s", tc.harness, sub, script)
			}
		}
		if !strings.Contains(script, `export DISPATCH_RUN_ID='run-1'`) {
			t.Fatalf("%s script missing DISPATCH_RUN_ID export:\n%s", tc.harness, script)
		}
	}
}

func TestBuildResumeCommandFixesCodexEffortAndOpencode(t *testing.T) {
	cfg := config.DefaultConfig(t.TempDir())
	reg := NewRegistry(cfg, nil)

	codexCmd, err := reg.BuildResumeCommand("codex", "gpt-5", "xhigh", nil)
	if err != nil {
		t.Fatalf("codex resume error: %v", err)
	}
	if !strings.Contains(codexCmd[2], "-c 'model_reasoning_effort=xhigh'") {
		t.Fatalf("expected codex effort preserved on resume, got: %s", codexCmd[2])
	}

	openCmd, err := reg.BuildResumeCommand("opencode", "sonnet", "", nil)
	if err != nil {
		t.Fatalf("opencode resume error: %v", err)
	}
	if !strings.Contains(openCmd[2], "'opencode' --continue --model 'sonnet'") {
		t.Fatalf("expected opencode --continue on resume, got: %s", openCmd[2])
	}
}

func TestNewSessionIDFormatsAndDiscoveryFlags(t *testing.T) {
	cfg := config.DefaultConfig(t.TempDir())
	reg := NewRegistry(cfg, nil)

	claudeID1 := reg.NewSessionID("claude")
	claudeID2 := reg.NewSessionID("claude")
	if len(claudeID1) != 36 || claudeID1[8] != '-' || claudeID1[14] != '4' || claudeID1 == claudeID2 {
		t.Fatalf("expected unique UUIDv4 for claude, got %q and %q", claudeID1, claudeID2)
	}
	piID := reg.NewSessionID("pi")
	if len(piID) != 36 || piID[14] != '4' {
		t.Fatalf("expected UUIDv4 for pi, got %q", piID)
	}
	ocID := reg.NewSessionID("opencode")
	if !strings.HasPrefix(ocID, "ses_") || len(ocID) != 28 {
		t.Fatalf("expected ses_<24-hex> for opencode, got %q", ocID)
	}
	if reg.NewSessionID("agy") != "" || !reg.NeedsSessionDiscovery("agy") {
		t.Fatalf("expected agy to use session discovery rather than pre-assigned ID")
	}
	if reg.NewSessionID("codex") != "" || !reg.NeedsSessionDiscovery("codex") {
		t.Fatalf("expected codex to use session discovery rather than pre-assigned ID")
	}
	if reg.NeedsSessionDiscovery("claude") || reg.NeedsSessionDiscovery("pi") || reg.NeedsSessionDiscovery("opencode") {
		t.Fatalf("pre-assigned adapters should not require session discovery")
	}
}

func TestBuildInteractiveCommandWithSessionIDAndLogFile(t *testing.T) {
	cfg := config.DefaultConfig(t.TempDir())
	reg := NewRegistry(cfg, nil)

	claudeCmd, err := reg.BuildInteractiveCommandWithOptions("claude", "opus", "high", InteractiveOptions{
		SystemPromptFile: "/tmp/sys.md",
		TaskPromptFile:   "/tmp/task.md",
		SessionID:        "11111111-2222-4333-8444-555555555555",
	})
	if err != nil {
		t.Fatalf("claude interactive cmd: %v", err)
	}
	if !strings.Contains(claudeCmd[2], `'claude' --session-id '11111111-2222-4333-8444-555555555555' --model 'opus'`) {
		t.Fatalf("expected --session-id in claude command:\n%s", claudeCmd[2])
	}

	piCmd, err := reg.BuildInteractiveCommandWithOptions("pi", "sonnet", "high", InteractiveOptions{
		TaskPromptFile: "/tmp/task.md",
		SessionID:      "22222222-3333-4444-8555-666666666666",
	})
	if err != nil {
		t.Fatalf("pi interactive cmd: %v", err)
	}
	if !strings.Contains(piCmd[2], `'pi' --session-id '22222222-3333-4444-8555-666666666666' --model 'sonnet'`) {
		t.Fatalf("expected --session-id in pi command:\n%s", piCmd[2])
	}

	ocCmd, err := reg.BuildInteractiveCommandWithOptions("opencode", "sonnet", "", InteractiveOptions{
		TaskPromptFile: "/tmp/task.md",
		SessionID:      "ses_0123456789abcdef01234567",
	})
	if err != nil {
		t.Fatalf("opencode interactive cmd: %v", err)
	}
	if !strings.Contains(ocCmd[2], `'opencode' --session 'ses_0123456789abcdef01234567' --model 'sonnet'`) {
		t.Fatalf("expected --session in opencode command:\n%s", ocCmd[2])
	}

	agyCmd, err := reg.BuildInteractiveCommandWithOptions("agy", "gemini", "xhigh", InteractiveOptions{
		TaskPromptFile: "/tmp/task.md",
		LogFile:        "~/.dispatch/runs/app/run-1/agy.log",
	})
	if err != nil {
		t.Fatalf("agy interactive cmd: %v", err)
	}
	if !strings.Contains(agyCmd[2], `'agy' --log-file "$HOME/"'.dispatch/runs/app/run-1/agy.log' --model 'gemini'`) {
		t.Fatalf("expected --log-file in agy command:\n%s", agyCmd[2])
	}
}

func TestBuildResumeCommandDeterministicSessionIDs(t *testing.T) {
	cfg := config.DefaultConfig(t.TempDir())
	reg := NewRegistry(cfg, nil)

	cases := []struct {
		name      string
		harness   string
		model     string
		effort    string
		sessionID string
		logFile   string
		want      []string
		forbid    []string
	}{
		{
			name:      "claude deterministic resume and fallback",
			harness:   "claude",
			model:     "opus",
			effort:    "high",
			sessionID: "11111111-2222-4333-8444-555555555555",
			want: []string{
				`'claude' --resume '11111111-2222-4333-8444-555555555555' --model 'opus' --effort 'high' "$RESUME_PROMPT"`,
				`'claude' --session-id '11111111-2222-4333-8444-555555555555' --model 'opus' --effort 'high' --append-system-prompt-file '/tmp/run/system_prompt.md' "$FALLBACK_PROMPT"`,
			},
			forbid: []string{"--continue"},
		},
		{
			name:      "agy deterministic conversation resume",
			harness:   "agy",
			model:     "gemini",
			effort:    "xhigh",
			sessionID: "bb0e4a9e-4f83-4440-8ced-63e6c2f98e41",
			logFile:   "/tmp/run/agy.log",
			want: []string{
				`'agy' --log-file '/tmp/run/agy.log' --conversation 'bb0e4a9e-4f83-4440-8ced-63e6c2f98e41' --model 'gemini' --effort 'xhigh' -i "$RESUME_PROMPT"`,
				`'agy' --log-file '/tmp/run/agy.log' --model 'gemini' --effort 'xhigh' -i "$FALLBACK_PROMPT"`,
			},
			forbid: []string{"--continue"},
		},
		{
			name:      "codex deterministic resume by uuid",
			harness:   "codex",
			model:     "gpt-5",
			effort:    "high",
			sessionID: "01a2567c-ac5e-7142-be9e-e5c4755c2e08",
			want: []string{
				`'codex' resume -m 'gpt-5' -c 'model_reasoning_effort=high' '01a2567c-ac5e-7142-be9e-e5c4755c2e08' "$RESUME_PROMPT"`,
				`'codex' -m 'gpt-5' -c 'model_reasoning_effort=high' "$FALLBACK_PROMPT"`,
			},
			forbid: []string{"--last"},
		},
		{
			name:      "pi deterministic session-id resume",
			harness:   "pi",
			model:     "sonnet",
			effort:    "medium",
			sessionID: "22222222-3333-4444-8555-666666666666",
			want: []string{
				`'pi' --session-id '22222222-3333-4444-8555-666666666666' --model 'sonnet' --thinking 'medium' "$RESUME_PROMPT"`,
				`'pi' --session-id '22222222-3333-4444-8555-666666666666' --model 'sonnet' --thinking 'medium' --append-system-prompt "$SYS_PROMPT" "$FALLBACK_PROMPT"`,
			},
			forbid: []string{"--continue"},
		},
		{
			name:      "opencode deterministic session resume",
			harness:   "opencode",
			model:     "claude-sonnet",
			sessionID: "ses_abcdef0123456789abcdef01",
			want: []string{
				`'opencode' --session 'ses_abcdef0123456789abcdef01' --model 'claude-sonnet' "$RESUME_PROMPT"`,
				`'opencode' --session 'ses_abcdef0123456789abcdef01' --model 'claude-sonnet' "$FALLBACK_PROMPT"`,
			},
			forbid: []string{"--continue"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := ResumeOptions{
				RecoveryPromptFile: "/tmp/run/resume_prompt.md",
				SystemPromptFile:   "/tmp/run/system_prompt.md",
				TaskPromptFile:     "/tmp/run/task_prompt.md",
				SessionID:          tc.sessionID,
				LogFile:            tc.logFile,
			}
			cmd, err := reg.BuildResumeCommandWithRecovery(tc.harness, tc.model, tc.effort, map[string]string{
				"DISPATCH_HARNESS_SESSION_ID": tc.sessionID,
			}, opts)
			if err != nil {
				t.Fatalf("BuildResumeCommandWithRecovery error: %v", err)
			}
			script := cmd[2]
			for _, sub := range tc.want {
				if !strings.Contains(script, sub) {
					t.Errorf("script missing %q:\n%s", sub, script)
				}
			}
			for _, bad := range tc.forbid {
				if strings.Contains(script, bad) {
					t.Errorf("script should not contain %q:\n%s", bad, script)
				}
			}
		})
	}
}
