package harness

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
)

type runCall struct {
	dir  string
	name string
	args []string
	ctx  context.Context
}

type fakeRunner struct {
	lookPath map[string]string
	runFunc  func(ctx context.Context, dir string, name string, args ...string) ([]byte, []byte, error)
	calls    []runCall
}

func (f *fakeRunner) Run(ctx context.Context, dir string, name string, args ...string) ([]byte, []byte, error) {
	f.calls = append(f.calls, runCall{
		dir:  dir,
		name: name,
		args: append([]string(nil), args...),
		ctx:  ctx,
	})
	if f.runFunc != nil {
		return f.runFunc(ctx, dir, name, args...)
	}
	return nil, nil, errors.New("unexpected Run call")
}

func (f *fakeRunner) LookPath(file string) (string, error) {
	if p, ok := f.lookPath[file]; ok {
		return p, nil
	}
	return "", exec.ErrNotFound
}

func TestDetectLocalOrderingAndDisabled(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.DefaultConfig("")
	cfg.Harnesses["opencode"] = config.HarnessConfig{
		Binary:   "opencode",
		Disabled: true,
	}
	cfg.Harnesses["zeta"] = config.HarnessConfig{
		Binary:       "zeta-cli",
		DefaultModel: "z1",
		Models:       []string{"z1", "z2"},
		Efforts:      []string{"low", "high"},
	}
	cfg.Harnesses["alpha"] = config.HarnessConfig{
		DefaultModel: "a1",
		Models:       []string{"a1"},
	}

	runner := &fakeRunner{
		lookPath: map[string]string{
			"claude":   "/usr/local/bin/claude",
			"codex":    "/usr/local/bin/codex",
			"opencode": "/usr/local/bin/opencode",
			"zeta-cli": "/opt/bin/zeta-cli",
		},
	}

	reg := NewRegistry(cfg, runner)
	got := reg.DetectLocal(context.Background())

	wantOrder := []string{"claude", "agy", "codex", "pi", "opencode", "alpha", "zeta"}
	if len(got) != len(wantOrder) {
		t.Fatalf("got %d harnesses, want %d: %+v", len(got), len(wantOrder), got)
	}

	wantInstalled := map[string]bool{
		"claude":   true,
		"agy":      false,
		"codex":    true,
		"pi":       false,
		"opencode": true,
		"alpha":    false,
		"zeta":     true,
	}
	wantEnabled := map[string]bool{
		"claude":   true,
		"agy":      true,
		"codex":    true,
		"pi":       true,
		"opencode": false,
		"alpha":    true,
		"zeta":     true,
	}
	wantBinaries := map[string]string{
		"claude":   "claude",
		"agy":      "agy",
		"codex":    "codex",
		"pi":       "pi",
		"opencode": "opencode",
		"alpha":    "alpha",
		"zeta":     "zeta-cli",
	}

	for i, name := range wantOrder {
		info := got[i]
		if info.Name != name {
			t.Errorf("index %d: got name %q, want %q", i, info.Name, name)
		}
		if info.Binary != wantBinaries[name] {
			t.Errorf("%s: got binary %q, want %q", name, info.Binary, wantBinaries[name])
		}
		if info.Installed != wantInstalled[name] {
			t.Errorf("%s: got installed=%v, want %v", name, info.Installed, wantInstalled[name])
		}
		if info.Enabled != wantEnabled[name] {
			t.Errorf("%s: got enabled=%v, want %v", name, info.Enabled, wantEnabled[name])
		}
	}

	enabledInstalled := reg.DetectInstalledEnabled(context.Background())
	wantFiltered := []string{"claude", "codex", "zeta"}
	if len(enabledInstalled) != len(wantFiltered) {
		t.Fatalf("DetectInstalledEnabled got %d, want %d: %+v", len(enabledInstalled), len(wantFiltered), enabledInstalled)
	}
	for i, name := range wantFiltered {
		if enabledInstalled[i].Name != name {
			t.Errorf("filtered[%d] = %q, want %q", i, enabledInstalled[i].Name, name)
		}
	}

	if len(got[0].Models) != 0 || got[0].DefaultModel != "" {
		t.Fatalf("expected default claude to have no hardcoded models, got default=%q models=%#v", got[0].DefaultModel, got[0].Models)
	}
	got[6].Models[0] = "mutated"
	if cfg.Harnesses["zeta"].Models[0] == "mutated" {
		t.Fatalf("mutating HarnessInfo.Models mutated config")
	}
}

func TestDetectRemoteSuccessAndArgs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.DefaultConfig("")
	cfg.Harnesses["pi"] = config.HarnessConfig{
		Binary:   "pi",
		Disabled: true,
	}
	cfg.Harnesses["custom"] = config.HarnessConfig{
		Binary:       "my-agent",
		DefaultModel: "m1",
		Models:       []string{"m1"},
	}

	runner := &fakeRunner{
		runFunc: func(ctx context.Context, dir string, name string, args ...string) ([]byte, []byte, error) {
			if name != "ssh" {
				t.Fatalf("expected ssh command, got %q", name)
			}
			wantPrefix := []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "dev@remote-box", "sh", "-lc"}
			if len(args) != len(wantPrefix)+1 {
				t.Fatalf("unexpected ssh args len=%d: %#v", len(args), args)
			}
			for i, w := range wantPrefix {
				if args[i] != w {
					t.Errorf("ssh arg[%d] = %q, want %q", i, args[i], w)
				}
			}
			script := args[len(args)-1]
			for _, mustContain := range []string{remotePathExport, "command -v", "claude", "agy", "codex", "opencode", "my-agent"} {
				if !strings.Contains(script, mustContain) {
					t.Errorf("remote script missing %q: %s", mustContain, script)
				}
			}
			if strings.Contains(script, "pi=1") || strings.Contains(script, "'pi'") {
				t.Errorf("remote script should not check disabled harness pi: %s", script)
			}
			out := "claude=1\nagy=0\ncodex=1\nopencode=0\ncustom=1\n"
			return []byte(out), nil, nil
		},
	}

	reg := NewRegistry(cfg, runner)
	infos, err := reg.DetectRemote(context.Background(), "dev@remote-box")
	if err != nil {
		t.Fatalf("DetectRemote returned error: %v", err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("expected 1 ssh call, got %d", len(runner.calls))
	}

	wantOrder := []string{"claude", "agy", "codex", "opencode", "custom"}
	wantInstalled := map[string]bool{
		"claude":   true,
		"agy":      false,
		"codex":    true,
		"opencode": false,
		"custom":   true,
	}
	if len(infos) != len(wantOrder) {
		t.Fatalf("got %d infos, want %d", len(infos), len(wantOrder))
	}
	for i, name := range wantOrder {
		if infos[i].Name != name {
			t.Errorf("infos[%d].Name = %q, want %q", i, infos[i].Name, name)
		}
		if infos[i].Installed != wantInstalled[name] {
			t.Errorf("%s installed = %v, want %v", name, infos[i].Installed, wantInstalled[name])
		}
	}
}

func TestDetectRemoteErrors(t *testing.T) {
	cfg := config.DefaultConfig("")
	runner := &fakeRunner{
		runFunc: func(ctx context.Context, dir string, name string, args ...string) ([]byte, []byte, error) {
			return nil, []byte("Permission denied (publickey)"), errors.New("exit status 255")
		},
	}
	reg := NewRegistry(cfg, runner)

	if _, err := reg.DetectRemote(context.Background(), "   "); err == nil {
		t.Fatalf("expected error for empty ssh target")
	}

	_, err := reg.DetectRemote(context.Background(), "bad-host")
	if err == nil {
		t.Fatalf("expected error on ssh failure")
	}
	if !strings.Contains(err.Error(), "Permission denied") {
		t.Errorf("expected stderr in error message, got %v", err)
	}
}

func TestDiscoverModelsDynamicAllAdaptersAndCache(t *testing.T) {
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")

	if err := os.MkdirAll(filepath.Join(homeDir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(homeDir, ".claude", "settings.json"), []byte(`{"model":"user-claude-model"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(homeDir, ".claude-work"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(homeDir, ".claude-work", "settings.json"), []byte(`{"model":"work-claude-model"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(homeDir, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	codexToml := "# user config\nmodel = \"user-codex-model\" # comment\n\n[profiles.other]\nmodel = \"ignored-section-model\"\n"
	if err := os.WriteFile(filepath.Join(homeDir, ".codex", "config.toml"), []byte(codexToml), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig("")
	cfg.Harnesses["agy"] = config.HarnessConfig{
		Binary: "agy",
		Models: []string{"user-pinned-agy"},
	}

	var observedDeadlines []time.Duration
	runner := &fakeRunner{
		lookPath: map[string]string{
			"agy":      "/usr/local/bin/agy",
			"pi":       "/usr/local/bin/pi",
			"opencode": "/usr/local/bin/opencode",
		},
		runFunc: func(ctx context.Context, dir string, name string, args ...string) ([]byte, []byte, error) {
			deadline, ok := ctx.Deadline()
			if !ok {
				t.Errorf("expected discovery context to have deadline for %s", name)
			} else {
				observedDeadlines = append(observedDeadlines, time.Until(deadline))
			}
			switch name {
			case "agy":
				if !reflect.DeepEqual(args, []string{"models"}) {
					t.Errorf("unexpected agy args: %#v", args)
				}
				stdout := strings.Join([]string{
					"Fetching available models...",
					"ID\tNAME",
					"---\t---",
					"\x1b[32mmodel-neon-high\x1b[0m\tModel Neon (High)",
					"model-carbon-high\tModel Carbon (High)",
					"model-neon-high\tModel Neon (High)",
				}, "\n")
				return []byte(stdout), nil, nil
			case "pi":
				if !reflect.DeepEqual(args, []string{"--list-models"}) {
					t.Errorf("unexpected pi args: %#v", args)
				}
				stdout := strings.Join([]string{
					`Warning: No models match pattern "prov-a/missing"`,
					"provider     model             context  max-out  thinking  images",
					"prov-a       alpha-v1          200K     64K      yes       yes",
					"prov-b       beta-v2           1M       128K     yes       yes",
					"prov-b       beta-v2           1M       128K     yes       yes",
				}, "\n")
				return []byte(stdout), nil, nil
			case "opencode":
				if !reflect.DeepEqual(args, []string{"models"}) {
					t.Errorf("unexpected opencode args: %#v", args)
				}
				stdout := strings.Join([]string{
					"Loading models...",
					"prov-x/model-one",
					"prov-y/model-two",
					"prov-x/model-one",
				}, "\n")
				return []byte(stdout), nil, nil
			default:
				return nil, nil, errors.New("unexpected command")
			}
		},
	}

	reg := NewRegistry(cfg, runner)
	reg.SetHomeDir(homeDir)

	agyModels := reg.DiscoverModels(context.Background(), "agy")
	wantAgy := []string{"user-pinned-agy", "model-neon-high", "model-carbon-high"}
	if !reflect.DeepEqual(agyModels, wantAgy) {
		t.Errorf("agy models = %#v, want %#v", agyModels, wantAgy)
	}

	agyCached := reg.DiscoverModels(context.Background(), "agy")
	if !reflect.DeepEqual(agyCached, wantAgy) {
		t.Errorf("cached agy models = %#v, want %#v", agyCached, wantAgy)
	}

	piModels := reg.DiscoverModels(context.Background(), "pi")
	wantPi := []string{"prov-a/alpha-v1", "prov-b/beta-v2"}
	if !reflect.DeepEqual(piModels, wantPi) {
		t.Errorf("pi models = %#v, want %#v", piModels, wantPi)
	}

	opencodeModels := reg.DiscoverModels(context.Background(), "opencode")
	wantOpencode := []string{"prov-x/model-one", "prov-y/model-two"}
	if !reflect.DeepEqual(opencodeModels, wantOpencode) {
		t.Errorf("opencode models = %#v, want %#v", opencodeModels, wantOpencode)
	}

	claudeModels := reg.DiscoverModels(context.Background(), "claude")
	wantClaude := []string{"user-claude-model"}
	if !reflect.DeepEqual(claudeModels, wantClaude) {
		t.Errorf("claude models = %#v, want %#v", claudeModels, wantClaude)
	}

	claudeWorkModels := reg.DiscoverModels(context.Background(), "claude-work")
	wantClaudeWork := []string{"work-claude-model"}
	if !reflect.DeepEqual(claudeWorkModels, wantClaudeWork) {
		t.Errorf("claude-work models = %#v, want %#v", claudeWorkModels, wantClaudeWork)
	}

	codexModels := reg.DiscoverModels(context.Background(), "codex")
	wantCodex := []string{"user-codex-model"}
	if !reflect.DeepEqual(codexModels, wantCodex) {
		t.Errorf("codex models = %#v, want %#v", codexModels, wantCodex)
	}

	for _, d := range observedDeadlines {
		if d <= 0 || d > 6500*time.Millisecond {
			t.Errorf("expected ~6s timeout, got remaining %v", d)
		}
	}

	if len(runner.calls) != 3 {
		t.Errorf("expected 3 runner calls (agy cached + pi + opencode), got %d", len(runner.calls))
	}
}

func TestDiscoverModelsFallbacks(t *testing.T) {
	emptyHome := t.TempDir()
	t.Setenv("HOME", emptyHome)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")

	t.Run("default empty when nothing discovered", func(t *testing.T) {
		cfg := config.DefaultConfig("")
		runner := &fakeRunner{lookPath: map[string]string{}}
		reg := NewRegistry(cfg, runner)
		reg.SetHomeDir(emptyHome)
		for _, h := range []string{"claude", "agy", "codex", "pi", "opencode"} {
			got := reg.DiscoverModels(context.Background(), h)
			if len(got) != 0 {
				t.Errorf("%s expected empty models when nothing configured or discovered, got %#v", h, got)
			}
		}
		if len(runner.calls) != 0 {
			t.Errorf("expected no Run calls when binaries not installed, got %d", len(runner.calls))
		}
	})

	cfg := config.DefaultConfig("")
	cfg.Harnesses["agy"] = config.HarnessConfig{
		Binary: "agy",
		Models: []string{"cfg-model-1", "cfg-model-2"},
	}
	cfg.Harnesses["pi"] = config.HarnessConfig{
		Binary: "pi",
		Models: []string{"cfg-pi-1"},
	}

	t.Run("not installed preserves user models", func(t *testing.T) {
		runner := &fakeRunner{lookPath: map[string]string{}}
		reg := NewRegistry(cfg, runner)
		got := reg.DiscoverModels(context.Background(), "agy")
		if !reflect.DeepEqual(got, []string{"cfg-model-1", "cfg-model-2"}) {
			t.Errorf("got %#v, want user configured models", got)
		}
		if len(runner.calls) != 0 {
			t.Errorf("expected no Run calls when binary not installed, got %d", len(runner.calls))
		}
	})

	t.Run("command fails", func(t *testing.T) {
		runner := &fakeRunner{
			lookPath: map[string]string{"agy": "/bin/agy"},
			runFunc: func(ctx context.Context, dir string, name string, args ...string) ([]byte, []byte, error) {
				return nil, []byte("boom"), errors.New("exit 1")
			},
		}
		reg := NewRegistry(cfg, runner)
		got := reg.DiscoverModels(context.Background(), "agy")
		if !reflect.DeepEqual(got, []string{"cfg-model-1", "cfg-model-2"}) {
			t.Errorf("got %#v, want user configured models", got)
		}
	})

	t.Run("empty output", func(t *testing.T) {
		runner := &fakeRunner{
			lookPath: map[string]string{"pi": "/bin/pi"},
			runFunc: func(ctx context.Context, dir string, name string, args ...string) ([]byte, []byte, error) {
				return []byte("Warning: none\nprovider model\n---\n"), nil, nil
			},
		}
		reg := NewRegistry(cfg, runner)
		got := reg.DiscoverModels(context.Background(), "pi")
		if !reflect.DeepEqual(got, []string{"cfg-pi-1"}) {
			t.Errorf("got %#v, want user configured models", got)
		}
	})

	t.Run("unknown harness", func(t *testing.T) {
		reg := NewRegistry(cfg, &fakeRunner{})
		if got := reg.DiscoverModels(context.Background(), "nonexistent"); len(got) != 0 {
			t.Errorf("expected empty for unknown harness, got %#v", got)
		}
	})
}

func TestBuildInteractiveCommandAllHarnesses(t *testing.T) {
	cfg := config.DefaultConfig("")
	cfg.Harnesses["claude"] = config.HarnessConfig{
		Binary:    "claude",
		ExtraArgs: []string{"--permission-mode", "bypassPermissions"},
	}
	cfg.Harnesses["agy"] = config.HarnessConfig{
		Binary:    "agy",
		ExtraArgs: []string{"--yolo"},
	}
	cfg.Harnesses["codex"] = config.HarnessConfig{
		Binary:    "codex",
		ExtraArgs: []string{"--full-auto"},
	}
	cfg.Harnesses["pi"] = config.HarnessConfig{
		Binary:    "pi",
		ExtraArgs: []string{"--no-color"},
	}
	cfg.Harnesses["opencode"] = config.HarnessConfig{
		Binary:    "opencode",
		ExtraArgs: []string{"--agent", "build"},
	}
	cfg.Harnesses["custom"] = config.HarnessConfig{
		Binary:    "/opt/custom agent/cli",
		ExtraArgs: []string{"--flag", "a'b"},
	}
	cfg.Harnesses["disabled_one"] = config.HarnessConfig{
		Binary:   "disabled",
		Disabled: true,
	}

	reg := NewRegistry(cfg, &fakeRunner{})
	promptPath := "/tmp/run's dir/prompt.txt"
	wantPrefix := remotePathExport + ` && PROMPT=$(cat '/tmp/run'\''s dir/prompt.txt') && `

	tests := []struct {
		name       string
		harness    string
		model      string
		effort     string
		wantScript string
	}{
		{
			name:       "claude full",
			harness:    "claude",
			model:      "model-alpha",
			effort:     "high",
			wantScript: wantPrefix + `exec 'claude' --model 'model-alpha' --effort 'high' '--permission-mode' 'bypassPermissions' "$PROMPT"`,
		},
		{
			name:       "claude minimal",
			harness:    "claude",
			model:      "",
			effort:     "",
			wantScript: wantPrefix + `exec 'claude' '--permission-mode' 'bypassPermissions' "$PROMPT"`,
		},
		{
			name:       "claude default omits model",
			harness:    "claude",
			model:      "default",
			effort:     "high",
			wantScript: wantPrefix + `exec 'claude' --effort 'high' '--permission-mode' 'bypassPermissions' "$PROMPT"`,
		},
		{
			name:       "agy full",
			harness:    "agy",
			model:      "model-beta",
			effort:     "xhigh",
			wantScript: wantPrefix + `exec 'agy' --model 'model-beta' --effort 'xhigh' '--yolo' -i "$PROMPT"`,
		},
		{
			name:       "codex full",
			harness:    "codex",
			model:      "model-gamma",
			effort:     "high",
			wantScript: wantPrefix + `exec 'codex' -m 'model-gamma' -c 'model_reasoning_effort=high' '--full-auto' "$PROMPT"`,
		},
		{
			name:       "codex default omits model",
			harness:    "codex",
			model:      "DEFAULT",
			effort:     "high",
			wantScript: wantPrefix + `exec 'codex' -c 'model_reasoning_effort=high' '--full-auto' "$PROMPT"`,
		},
		{
			name:       "pi full",
			harness:    "pi",
			model:      "prov/model-delta",
			effort:     "xhigh",
			wantScript: wantPrefix + `exec 'pi' --model 'prov/model-delta' --thinking 'xhigh' '--no-color' "$PROMPT"`,
		},
		{
			name:       "opencode default omits model",
			harness:    "opencode",
			model:      "default",
			effort:     "high",
			wantScript: wantPrefix + `exec 'opencode' '--agent' 'build' "$PROMPT"`,
		},
		{
			name:       "opencode explicit model",
			harness:    "opencode",
			model:      "prov/model-eps",
			effort:     "high",
			wantScript: wantPrefix + `exec 'opencode' --model 'prov/model-eps' '--agent' 'build' "$PROMPT"`,
		},
		{
			name:       "custom full",
			harness:    "custom",
			model:      "m'1",
			effort:     "ignored",
			wantScript: wantPrefix + `exec '/opt/custom agent/cli' --model 'm'\''1' '--flag' 'a'\''b' "$PROMPT"`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cmd, err := reg.BuildInteractiveCommand(tc.harness, tc.model, tc.effort, promptPath)
			if err != nil {
				t.Fatalf("BuildInteractiveCommand error: %v", err)
			}
			if len(cmd) != 3 || cmd[0] != "sh" || cmd[1] != "-lc" {
				t.Fatalf("expected [sh -lc <script>], got %#v", cmd)
			}
			if cmd[2] != tc.wantScript {
				t.Errorf("script mismatch:\ngot:  %s\nwant: %s", cmd[2], tc.wantScript)
			}
		})
	}

	errorCases := []struct {
		name    string
		harness string
		prompt  string
	}{
		{name: "empty harness", harness: "", prompt: promptPath},
		{name: "empty prompt", harness: "claude", prompt: ""},
		{name: "unknown harness", harness: "unknown", prompt: promptPath},
		{name: "disabled harness", harness: "disabled_one", prompt: promptPath},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := reg.BuildInteractiveCommand(tc.harness, "m", "e", tc.prompt); err == nil {
				t.Errorf("expected error for %s", tc.name)
			}
		})
	}
}

func TestBuildInteractiveCommandShellExecutionSafety(t *testing.T) {
	tmpDir := t.TempDir()
	fakeBin := filepath.Join(tmpDir, "fake's bin.sh")
	binScript := "#!/bin/sh\nfor arg in \"$@\"; do printf 'ARG:%s\\n' \"$arg\"; done\n"
	if err := os.WriteFile(fakeBin, []byte(binScript), 0o755); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}

	promptFile := filepath.Join(tmpDir, "prompt with 'quotes' & spaces.txt")
	promptBody := "Line 1: \"double\" and 'single'\nLine 2: `echo SHOULD_NOT_RUN` and $(echo NOPE) and $HOME"
	if err := os.WriteFile(promptFile, []byte(promptBody), 0o644); err != nil {
		t.Fatalf("write prompt file: %v", err)
	}

	cfg := config.DefaultConfig("")
	cfg.Harnesses["agy"] = config.HarnessConfig{
		Binary:    fakeBin,
		ExtraArgs: []string{"--note", "hello; echo INJECTED"},
	}

	reg := NewRegistry(cfg, &fakeRunner{})
	cmdSlice, err := reg.BuildInteractiveCommand("agy", "model-$(id)", "high", promptFile)
	if err != nil {
		t.Fatalf("BuildInteractiveCommand error: %v", err)
	}

	out, err := exec.Command(cmdSlice[0], cmdSlice[1:]...).CombinedOutput()
	if err != nil {
		t.Fatalf("executing built command failed: %v\noutput: %s", err, string(out))
	}

	want := strings.Join([]string{
		"ARG:--model",
		"ARG:model-$(id)",
		"ARG:--effort",
		"ARG:high",
		"ARG:--note",
		"ARG:hello; echo INJECTED",
		"ARG:-i",
		"ARG:" + promptBody,
		"",
	}, "\n")
	if string(out) != want {
		t.Errorf("execution output mismatch:\ngot:\n%s\nwant:\n%s", string(out), want)
	}
}

func TestDiscoverHomeProfilesAndOverrides(t *testing.T) {
	homeDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(homeDir, ".claude-work"), 0o755); err != nil {
		t.Fatalf("mkdir .claude-work: %v", err)
	}
	if err := os.Mkdir(filepath.Join(homeDir, ".codex-work"), 0o755); err != nil {
		t.Fatalf("mkdir .codex-work: %v", err)
	}
	if err := os.WriteFile(filepath.Join(homeDir, ".claude-file"), []byte("ignore"), 0o644); err != nil {
		t.Fatalf("write .claude-file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(homeDir, ".claude.json"), []byte("{}"), 0o644); err != nil {
		t.Fatalf("write .claude.json: %v", err)
	}

	profiles := DiscoverHomeProfiles(homeDir)
	if len(profiles) != 2 {
		t.Fatalf("expected 2 home profiles, got %d: %+v", len(profiles), profiles)
	}
	sec, ok := profiles["claude-work"]
	if !ok {
		t.Fatalf("missing claude-work profile")
	}
	if sec.Adapter != "claude" || sec.Binary != "claude" {
		t.Fatalf("unexpected claude-work adapter/binary: %+v", sec)
	}
	if sec.Env["CLAUDE_CONFIG_DIR"] != filepath.Join(homeDir, ".claude-work") {
		t.Fatalf("unexpected CLAUDE_CONFIG_DIR: %+v", sec.Env)
	}
	if len(sec.Models) != 0 || len(sec.Efforts) == 0 {
		t.Fatalf("expected inherited claude efforts with no hardcoded models: %+v", sec)
	}

	codexWork, ok := profiles["codex-work"]
	if !ok {
		t.Fatalf("missing codex-work profile")
	}
	if codexWork.Adapter != "codex" || codexWork.Binary != "codex" || codexWork.Env["CODEX_HOME"] != filepath.Join(homeDir, ".codex-work") {
		t.Fatalf("unexpected codex-work profile: %+v", codexWork)
	}

	baseDir := t.TempDir()
	cfg := config.DefaultConfig(baseDir)
	cfg.Harnesses["codex-work"] = config.HarnessConfig{
		Disabled: true,
	}
	runner := &fakeRunner{
		lookPath: map[string]string{
			"claude": "/usr/local/bin/claude",
			"codex":  "/usr/local/bin/codex",
		},
	}
	reg := NewRegistry(cfg, runner)
	reg.SetHomeDir(homeDir)

	all := reg.DetectLocal(context.Background())
	byName := make(map[string]HarnessInfo, len(all))
	for _, h := range all {
		byName[h.Name] = h
	}
	if !byName["claude-work"].AutoDetected || !byName["claude-work"].Installed || !byName["claude-work"].Enabled {
		t.Fatalf("unexpected claude-work info: %+v", byName["claude-work"])
	}
	if !byName["codex-work"].AutoDetected || byName["codex-work"].Enabled {
		t.Fatalf("expected codex-work auto-detected and disabled by config override: %+v", byName["codex-work"])
	}

	if err := reg.SetEnabled("claude-work", false); err != nil {
		t.Fatalf("SetEnabled error: %v", err)
	}
	reloaded, err := config.Load(baseDir)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if !reloaded.Harnesses["claude-work"].Disabled {
		t.Fatalf("expected claude-work disabled in saved config")
	}

	if err := reg.UpsertProfile("claude-client", config.HarnessConfig{
		Adapter: "claude",
		Env:     map[string]string{"CLAUDE_CONFIG_DIR": "~/.claude-client"},
	}); err != nil {
		t.Fatalf("UpsertProfile error: %v", err)
	}
	reloaded, err = config.Load(baseDir)
	if err != nil {
		t.Fatalf("reload config after upsert: %v", err)
	}
	clientProf, ok := reloaded.Harnesses["claude-client"]
	if !ok || clientProf.Adapter != "claude" || clientProf.Binary != "claude" || clientProf.Env["CLAUDE_CONFIG_DIR"] != "~/.claude-client" {
		t.Fatalf("unexpected upserted profile: %+v", clientProf)
	}
}

func TestBuildInteractiveCommandWithContractAndResume(t *testing.T) {
	homeDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(homeDir, ".claude-work"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	cfg := config.DefaultConfig(t.TempDir())
	cfg.Harnesses["claude-custom"] = config.HarnessConfig{
		Adapter: "claude",
		Binary:  "claude",
		Env: map[string]string{
			"CLAUDE_CONFIG_DIR": "~/.claude-custom",
		},
	}

	reg := NewRegistry(cfg, &fakeRunner{})
	reg.SetHomeDir(homeDir)

	env := map[string]string{
		"DISPATCH_RUN_ID":       "run-123",
		"DISPATCH_ARTIFACT_DIR": "/tmp/run-123/artifacts",
	}

	cmd, err := reg.BuildInteractiveCommandWithContract("claude-custom", "model-alpha", "high", "/tmp/sys.md", "/tmp/task.md", env)
	if err != nil {
		t.Fatalf("claude-custom contract cmd error: %v", err)
	}
	script := cmd[2]
	for _, want := range []string{
		remotePathExport,
		`export CLAUDE_CONFIG_DIR="$HOME/"'.claude-custom'`,
		`export DISPATCH_ARTIFACT_DIR='/tmp/run-123/artifacts'`,
		`export DISPATCH_RUN_ID='run-123'`,
		`PROMPT=$(cat '/tmp/task.md')`,
		`exec 'claude' --model 'model-alpha' --effort 'high' --append-system-prompt-file '/tmp/sys.md' "$PROMPT"`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("claude-custom script missing %q:\n%s", want, script)
		}
	}

	piCmd, err := reg.BuildInteractiveCommandWithContract("pi", "prov/model-delta", "xhigh", "/tmp/sys.md", "/tmp/task.md", env)
	if err != nil {
		t.Fatalf("pi contract cmd error: %v", err)
	}
	for _, want := range []string{
		remotePathExport,
		`SYS_PROMPT=$(cat '/tmp/sys.md')`,
		`PROMPT=$(cat '/tmp/task.md')`,
		`exec 'pi' --model 'prov/model-delta' --thinking 'xhigh' --append-system-prompt "$SYS_PROMPT" "$PROMPT"`,
	} {
		if !strings.Contains(piCmd[2], want) {
			t.Errorf("pi script missing %q:\n%s", want, piCmd[2])
		}
	}

	agyCmd, err := reg.BuildInteractiveCommandWithContract("agy", "model-beta", "high", "/tmp/sys.md", "/tmp/task.md", env)
	if err != nil {
		t.Fatalf("agy contract cmd error: %v", err)
	}
	if !strings.Contains(agyCmd[2], `printf '%s\n\n%s' "$(cat '/tmp/sys.md')" "$(cat '/tmp/task.md')"`) || !strings.Contains(agyCmd[2], `exec 'agy' --model 'model-beta' --effort 'high' -i "$PROMPT"`) {
		t.Errorf("unexpected agy combined contract script:\n%s", agyCmd[2])
	}

	resumeCases := []struct {
		harness string
		model   string
		effort  string
		want    []string
		forbid  []string
	}{
		{
			harness: "claude-work",
			model:   "model-alpha",
			effort:  "high",
			want:    []string{remotePathExport, "export CLAUDE_CONFIG_DIR=", "exec 'claude' --continue --model 'model-alpha' --effort 'high'"},
		},
		{
			harness: "claude-work",
			model:   "",
			effort:  "high",
			want:    []string{remotePathExport, "exec 'claude' --continue --effort 'high'"},
			forbid:  []string{"--model"},
		},
		{
			harness: "agy",
			model:   "model-beta",
			effort:  "max",
			want:    []string{remotePathExport, "exec 'agy' --continue --model 'model-beta' --effort 'max'"},
		},
		{
			harness: "codex",
			model:   "model-gamma",
			effort:  "high",
			want:    []string{remotePathExport, "exec 'codex' resume --last -m 'model-gamma'"},
		},
		{
			harness: "codex",
			model:   "default",
			effort:  "high",
			want:    []string{remotePathExport, "exec 'codex' resume --last"},
			forbid:  []string{" -m "},
		},
		{
			harness: "pi",
			model:   "prov/model-delta",
			effort:  "xhigh",
			want:    []string{remotePathExport, "exec 'pi' --continue --model 'prov/model-delta' --thinking 'xhigh'"},
		},
		{
			harness: "opencode",
			model:   "default",
			effort:  "",
			want:    []string{remotePathExport, "exec 'opencode'"},
			forbid:  []string{"--model"},
		},
	}
	for _, tc := range resumeCases {
		rcmd, err := reg.BuildResumeCommand(tc.harness, tc.model, tc.effort, env)
		if err != nil {
			t.Fatalf("BuildResumeCommand(%s) error: %v", tc.harness, err)
		}
		for _, w := range tc.want {
			if !strings.Contains(rcmd[2], w) {
				t.Errorf("resume(%s) missing %q:\n%s", tc.harness, w, rcmd[2])
			}
		}
		for _, f := range tc.forbid {
			if strings.Contains(rcmd[2], f) {
				t.Errorf("resume(%s) should not contain %q:\n%s", tc.harness, f, rcmd[2])
			}
		}
		if !strings.Contains(rcmd[2], "export DISPATCH_RUN_ID='run-123'") {
			t.Errorf("resume(%s) missing DISPATCH_RUN_ID export:\n%s", tc.harness, rcmd[2])
		}
	}
}

func TestBuildInteractiveCommandWithContractShellExecution(t *testing.T) {
	tmpDir := t.TempDir()
	fakeBin := filepath.Join(tmpDir, "fake-claude.sh")
	binScript := "#!/bin/sh\nprintf 'CFG=%s\\nRUN=%s\\n' \"$CLAUDE_CONFIG_DIR\" \"$DISPATCH_RUN_ID\"\nfor arg in \"$@\"; do printf 'ARG:%s\\n' \"$arg\"; done\n"
	if err := os.WriteFile(fakeBin, []byte(binScript), 0o755); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}
	sysFile := filepath.Join(tmpDir, "system_prompt.md")
	taskFile := filepath.Join(tmpDir, "task_prompt.md")
	_ = os.WriteFile(sysFile, []byte("System contract with $HOME"), 0o644)
	_ = os.WriteFile(taskFile, []byte("Task body $(echo NOPE)"), 0o644)

	cfg := config.DefaultConfig(tmpDir)
	cfg.Harnesses["claude-sec"] = config.HarnessConfig{
		Adapter: "claude",
		Binary:  fakeBin,
		Env:     map[string]string{"CLAUDE_CONFIG_DIR": "~/.claude-sec"},
	}
	reg := NewRegistry(cfg, &fakeRunner{})
	cmdSlice, err := reg.BuildInteractiveCommandWithContract("claude-sec", "model-alpha", "high", sysFile, taskFile, map[string]string{
		"DISPATCH_RUN_ID": "r-99",
	})
	if err != nil {
		t.Fatalf("BuildInteractiveCommandWithContract error: %v", err)
	}

	c := exec.Command(cmdSlice[0], cmdSlice[1:]...)
	c.Env = append(os.Environ(), "HOME="+tmpDir)
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("exec failed: %v\n%s", err, string(out))
	}
	got := string(out)
	for _, want := range []string{
		"CFG=" + filepath.Join(tmpDir, ".claude-sec"),
		"RUN=r-99",
		"ARG:--append-system-prompt-file",
		"ARG:" + sysFile,
		"ARG:Task body $(echo NOPE)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("execution output missing %q:\n%s", want, got)
		}
	}
}
