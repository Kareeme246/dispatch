package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/execx"
)

type trustEnv struct {
	root     string
	home     string
	repo     string
	worktree string
	registry *Registry
}

func newTrustEnv(t *testing.T) trustEnv {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := trustEnv{
		root:     root,
		home:     filepath.Join(root, "users", "me"),
		repo:     filepath.Join(root, "repos", "app"),
		worktree: filepath.Join(root, "pool.d", "it's 1", "app"),
	}
	for _, dir := range []string{filepath.Join(env.home, ".local", "bin"), env.repo} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", env.home)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, name := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "PI_CODING_AGENT_DIR"} {
		t.Setenv(name, "")
	}
	initTrustRepo(t, env.repo)
	env.addWorktree(t, env.worktree)
	cfg := config.DefaultConfig(filepath.Join(root, "dispatch"))
	env.registry = NewRegistry(cfg, execx.NewOSRunner())
	return env
}

func initTrustRepo(t *testing.T, dir string) {
	t.Helper()
	runTrustGit(t, dir, "init", "-q", "-b", "main")
	runTrustGit(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init")
}

func runTrustGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func (e trustEnv) addWorktree(t *testing.T, path string) {
	t.Helper()
	runTrustGit(t, e.repo, "worktree", "add", "-q", "--detach", path)
}

func (e trustEnv) write(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (e trustEnv) trust(t *testing.T, harnessName string) TrustOutcome {
	t.Helper()
	outcome, err := e.registry.TrustWorktree(context.Background(), TrustTarget{Harness: harnessName, RepoPath: e.repo, WorktreePath: e.worktree})
	if err != nil {
		t.Fatalf("trust %s: %v", harnessName, err)
	}
	return outcome
}

func readTrustFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func claudeTrusts(t *testing.T, path, worktree string) bool {
	t.Helper()
	var state struct {
		Projects map[string]map[string]any `json:"projects"`
	}
	if err := json.Unmarshal([]byte(readTrustFile(t, path)), &state); err != nil {
		t.Fatal(err)
	}
	return state.Projects[worktree]["hasTrustDialogAccepted"] == true
}

func TestTrustClaudeRecordsOnlyTheWorktree(t *testing.T) {
	env := newTrustEnv(t)
	before := "{\n  \"big\": 12345678901234567890,\n  \"projects\": {\n    \"/other\": {\"hasTrustDialogAccepted\": false}\n  },\n  \"z\": \"<&>\"\n}\n"
	target := env.write(t, filepath.Join(env.root, "dotfiles", "claude.json"), before)
	link := filepath.Join(env.home, ".claude.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	outcome := env.trust(t, "claude")
	if !outcome.Recorded || outcome.RecordPath != target || len(outcome.LaunchArgs) != 0 {
		t.Fatalf("unexpected outcome %+v", outcome)
	}
	added := "\n    \"" + env.worktree + "\": {\"hasTrustDialogAccepted\": true},"
	after := readTrustFile(t, target)
	if strings.Replace(after, added, "", 1) != before || !strings.Contains(after, added) {
		t.Fatalf("expected a single insertion, got:\n%s", after)
	}
	info, err := os.Stat(target)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected the file mode to be kept, got %v %v", info, err)
	}
	if linked, err := os.Readlink(link); err != nil || linked != target {
		t.Fatalf("expected the symlink to survive, got %q %v", linked, err)
	}
	if left, _ := filepath.Glob(target + ".*"); len(left) != 0 {
		t.Fatalf("left files behind: %v", left)
	}
	if again := env.trust(t, "claude"); again.Recorded || again.Skipped != "" || readTrustFile(t, target) != after {
		t.Fatalf("expected no second write, got %+v", again)
	}
}

func TestTrustClaudeFindsTheStateFileOfTheProfile(t *testing.T) {
	env := newTrustEnv(t)
	home := env.write(t, filepath.Join(env.home, ".claude.json"), "{}")
	profile := env.write(t, filepath.Join(env.home, ".claude-work", ".claude.json"), "{}")
	if outcome := env.trust(t, "claude-work"); !outcome.Recorded || outcome.RecordPath != profile {
		t.Fatalf("unexpected outcome %+v", outcome)
	}
	if !claudeTrusts(t, profile, env.worktree) || readTrustFile(t, home) != "{}" {
		t.Fatal("expected only the profile's state to change")
	}
	legacy := env.write(t, filepath.Join(env.home, ".claude-work", ".config.json"), "{}")
	if outcome := env.trust(t, "claude-work"); outcome.RecordPath != legacy || !claudeTrusts(t, legacy, env.worktree) {
		t.Fatalf("expected the older state file to win, got %+v", outcome)
	}
}

func TestTrustClaudeLeavesStateAlone(t *testing.T) {
	env := newTrustEnv(t)
	if outcome := env.trust(t, "claude"); outcome.Recorded || !strings.Contains(outcome.Skipped, "not been set up") {
		t.Fatalf("unexpected outcome without state: %+v", outcome)
	}
	path := filepath.Join(env.home, ".claude.json")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected no state file to be created, got %v", err)
	}
	trusted := fmt.Sprintf(`{"projects":{%q:{"hasTrustDialogAccepted":true}}}`, env.repo)
	env.write(t, path, trusted)
	if outcome := env.trust(t, "claude"); outcome.Recorded || outcome.Skipped != "" || readTrustFile(t, path) != trusted {
		t.Fatalf("a trusted main checkout already covers its worktrees, got %+v", outcome)
	}
	env.write(t, path, "{broken")
	_, err := env.registry.TrustWorktree(context.Background(), TrustTarget{Harness: "claude", RepoPath: env.repo, WorktreePath: env.worktree})
	if err == nil || readTrustFile(t, path) != "{broken" {
		t.Fatalf("expected an unreadable state file to be reported and kept, got %v", err)
	}
}

func TestTrustClaudeWaitsForTheLockAndKeepsConcurrentEdits(t *testing.T) {
	env := newTrustEnv(t)
	path := env.write(t, filepath.Join(env.home, ".claude.json"), "{}")
	if err := os.Mkdir(path+".lock", 0o755); err != nil {
		t.Fatal(err)
	}
	worktrees := make([]string, 8)
	for i := range worktrees {
		worktrees[i] = filepath.Join(env.root, "pool.d", fmt.Sprint("extra", i), "app")
		env.addWorktree(t, worktrees[i])
	}
	var wg sync.WaitGroup
	for _, worktree := range worktrees {
		wg.Go(func() {
			outcome, err := env.registry.TrustWorktree(context.Background(), TrustTarget{Harness: "claude", RepoPath: env.repo, WorktreePath: worktree})
			if err != nil || !outcome.Recorded {
				t.Errorf("trust %s: %+v %v", worktree, outcome, err)
			}
		})
	}
	time.Sleep(300 * time.Millisecond)
	if got := readTrustFile(t, path); got != "{}" {
		t.Errorf("wrote while the lock was held: %s", got)
	}
	if err := os.Rename(env.write(t, path+".tmp", `{"writtenByClaude":1}`), path); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path + ".lock"); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	for _, worktree := range worktrees {
		if !claudeTrusts(t, path, worktree) {
			t.Errorf("lost the record for %s", worktree)
		}
	}
	if !strings.Contains(readTrustFile(t, path), `"writtenByClaude":1`) {
		t.Error("lost an edit made while waiting for the lock")
	}
}

func TestTrustRefusesUnexpectedDirectories(t *testing.T) {
	env := newTrustEnv(t)
	state := env.write(t, filepath.Join(env.home, ".claude.json"), "{}")
	other := filepath.Join(env.root, "repos", "other")
	plain := filepath.Join(env.root, "plain")
	nested := filepath.Join(env.worktree, "nested")
	homeLink := filepath.Join(env.root, "home-link")
	for _, dir := range []string{other, plain, nested} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	initTrustRepo(t, other)
	if err := os.Symlink(env.home, homeLink); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"":                              "no leased worktree",
		"/":                             "home directory or a parent",
		"~":                             "home directory or a parent",
		homeLink:                        "home directory or a parent",
		filepath.Dir(env.home):          "home directory or a parent",
		filepath.Join(env.root, "gone"): "missing",
		plain:                           "not the root of a git worktree",
		nested:                          "not the root of a git worktree",
		other:                           "not a worktree of the registered",
		env.repo:                        "own checkout",
	} {
		outcome, err := env.registry.TrustWorktree(context.Background(), TrustTarget{Harness: "claude", RepoPath: env.repo, WorktreePath: path})
		if err != nil || outcome.Recorded || !strings.Contains(outcome.Skipped, want) {
			t.Errorf("%q: got %+v %v, want refusal %q", path, outcome, err, want)
		}
	}
	if got := readTrustFile(t, state); got != "{}" {
		t.Fatalf("a refused path changed the record: %s", got)
	}
}

func TestTrustResolvesSymlinkedWorktree(t *testing.T) {
	env := newTrustEnv(t)
	path := env.write(t, filepath.Join(env.home, ".claude.json"), "{}")
	resolved := env.worktree
	env.worktree = filepath.Join(env.root, "link")
	if err := os.Symlink(resolved, env.worktree); err != nil {
		t.Fatal(err)
	}
	if outcome := env.trust(t, "claude"); !outcome.Recorded || !claudeTrusts(t, path, resolved) {
		t.Fatalf("expected the resolved path to be recorded, got %+v", outcome)
	}
}

func TestTrustAgyRecordsWorkspace(t *testing.T) {
	env := newTrustEnv(t)
	if outcome := env.trust(t, "agy"); !strings.Contains(outcome.Skipped, "not been set up") {
		t.Fatalf("unexpected outcome without agy: %+v", outcome)
	}
	path := filepath.Join(env.home, ".gemini", "antigravity-cli", "settings.json")
	for _, before := range []string{
		"",
		"{}",
		"{\n  \"model\": \"x\",\n  \"trustedWorkspaces\": [\n    \"/a\"\n  ]\n}\n",
		string(utf8BOM) + `{"trustedWorkspaces":[]}`,
		`{"trustedWorkspaces":null}`,
	} {
		env.write(t, path, before)
		if outcome := env.trust(t, "agy"); !outcome.Recorded {
			t.Fatalf("%q: unexpected outcome %+v", before, outcome)
		}
		var settings struct {
			Trusted []string `json:"trustedWorkspaces"`
		}
		after := readTrustFile(t, path)
		if err := json.Unmarshal(withoutBOM([]byte(after)), &settings); err != nil || !slices.Contains(settings.Trusted, env.worktree) {
			t.Fatalf("%q: got %s (%v)", before, after, err)
		}
		if strings.Contains(before, "/a") && !slices.Contains(settings.Trusted, "/a") {
			t.Fatalf("lost an existing workspace: %s", after)
		}
		if outcome := env.trust(t, "agy"); outcome.Recorded {
			t.Fatalf("expected no second write, got %+v", outcome)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if outcome := env.trust(t, "agy"); !outcome.Recorded || !strings.Contains(readTrustFile(t, path), "trustedWorkspaces") {
		t.Fatalf("expected default settings to gain a file, got %+v", outcome)
	}
}

func TestTrustCodexUsesASessionOverride(t *testing.T) {
	env := newTrustEnv(t)
	want := []string{"-c", `projects={"` + env.worktree + `"={trust_level="trusted"}}`}
	if outcome := env.trust(t, "codex"); !slices.Equal(outcome.LaunchArgs, want) || outcome.Recorded {
		t.Fatalf("unexpected outcome %+v", outcome)
	}
	path := filepath.Join(env.home, ".codex-work", "config.toml")
	env.write(t, path, fmt.Sprintf("[projects.%q]\ntrust_level = \"untrusted\"\n", env.repo))
	if outcome := env.trust(t, "codex-work"); len(outcome.LaunchArgs) != 0 || !strings.Contains(outcome.Skipped, "untrusted") {
		t.Fatalf("expected an untrusted project to be respected, got %+v", outcome)
	}
	env.write(t, path, fmt.Sprintf("[projects.%q]\ntrust_level = \"trusted\"\n", env.repo))
	if outcome := env.trust(t, "codex-work"); len(outcome.LaunchArgs) != 0 || outcome.Skipped != "" {
		t.Fatalf("expected a trusted project to need nothing, got %+v", outcome)
	}
}

func TestTrustPiUsesApproveFlagWhenAvailable(t *testing.T) {
	env := newTrustEnv(t)
	binary := filepath.Join(env.home, ".local", "bin", "pi")
	install := func(help string) {
		env.write(t, binary, "#!/bin/sh\necho '"+help+"'\n")
		if err := os.Chmod(binary, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	install("--print")
	if outcome := env.trust(t, "pi"); len(outcome.LaunchArgs) != 0 || !strings.Contains(outcome.Skipped, "--approve") {
		t.Fatalf("unexpected outcome for an older pi: %+v", outcome)
	}
	install("--approve, -a")
	if outcome := env.trust(t, "pi"); !slices.Equal(outcome.LaunchArgs, []string{"--approve"}) {
		t.Fatalf("unexpected outcome %+v", outcome)
	}
	agentDir := filepath.Join(env.home, ".pi", "agent")
	env.write(t, filepath.Join(agentDir, "settings.json"), `{"defaultProjectTrust":"never"}`)
	if outcome := env.trust(t, "pi"); len(outcome.LaunchArgs) != 0 || !strings.Contains(outcome.Skipped, "never") {
		t.Fatalf("expected the never setting to be respected, got %+v", outcome)
	}
	env.write(t, filepath.Join(agentDir, "trust.json"), fmt.Sprintf(`{%q:false,%q:null}`, filepath.Dir(env.worktree), env.worktree))
	if outcome := env.trust(t, "pi"); len(outcome.LaunchArgs) != 0 || !strings.Contains(outcome.Skipped, "not trusted") {
		t.Fatalf("expected a saved refusal to be respected, got %+v", outcome)
	}
}

func TestTrustIgnoresHarnessesWithoutATrustPrompt(t *testing.T) {
	env := newTrustEnv(t)
	if outcome := env.trust(t, "opencode"); len(outcome.LaunchArgs) != 0 || outcome.Skipped != "" || outcome.Recorded {
		t.Fatalf("unexpected outcome %+v", outcome)
	}
}

func TestTrustRecordsOnTheRemoteHost(t *testing.T) {
	env := newTrustEnv(t)
	remoteHome := filepath.Join(env.root, "remote-home")
	path := env.write(t, filepath.Join(remoteHome, ".claude-work", ".claude.json"), "{}")
	local := env.write(t, filepath.Join(env.home, ".claude-work", ".claude.json"), "{}")
	bin := filepath.Join(env.root, "bin")
	script := "#!/bin/sh\nwhile [ \"$1\" = -o ]; do shift 2; done\n[ \"$1\" = box ] || exit 255\nshift\necho 'Welcome to box'\nHOME='" + remoteHome + "' exec sh -c \"$*\"\n"
	if err := os.Chmod(env.write(t, filepath.Join(bin, "ssh"), script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	env.registry.cfg.Harnesses["claude-work"] = config.HarnessConfig{Adapter: "claude", Env: map[string]string{"CLAUDE_CONFIG_DIR": "~/.claude-work"}}

	target := TrustTarget{Harness: "claude-work", SSHTarget: "box", RepoPath: env.repo, WorktreePath: env.worktree}
	outcome, err := env.registry.TrustWorktree(context.Background(), target)
	if err != nil || !outcome.Recorded || outcome.RecordPath != path {
		t.Fatalf("unexpected outcome %+v %v", outcome, err)
	}
	if !claudeTrusts(t, path, env.worktree) || readTrustFile(t, local) != "{}" {
		t.Fatal("expected only the remote record to change")
	}
	target.SSHTarget = "unreachable"
	if _, err := env.registry.TrustWorktree(context.Background(), target); err == nil {
		t.Fatal("expected an unreachable host to be reported")
	}
}

func TestTrustStopsWaitingForASilentHost(t *testing.T) {
	env := newTrustEnv(t)
	bin := filepath.Join(env.root, "bin")
	if err := os.Chmod(env.write(t, filepath.Join(bin, "ssh"), "#!/bin/sh\nsleep 30 &\nwait\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := env.registry.TrustWorktree(ctx, TrustTarget{Harness: "claude", SSHTarget: "box", RepoPath: env.repo, WorktreePath: env.worktree})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 15*time.Second {
		t.Fatalf("expected the check to give up at the deadline, got %v after %s", err, time.Since(start))
	}
}

func TestWithLaunchArgsReachesStartAndResume(t *testing.T) {
	registry := NewRegistry(config.DefaultConfig(t.TempDir()), execx.NewOSRunner())
	registry.SetHomeDir(t.TempDir())
	view := registry.WithLaunchArgs("codex", []string{"-c", "projects={x}"})
	start, err := view.BuildInteractiveCommand("codex", "", "", "/tmp/p")
	if err != nil || !strings.Contains(start[2], "'-c' 'projects={x}'") {
		t.Fatalf("start command misses the arguments: %v %v", start, err)
	}
	resume, err := view.BuildResumeCommand("codex", "", "", nil)
	if err != nil || !strings.Contains(resume[2], "'-c' 'projects={x}'") {
		t.Fatalf("resume command misses the arguments: %v %v", resume, err)
	}
	plain, err := registry.BuildInteractiveCommand("codex", "", "", "/tmp/p")
	if err != nil || strings.Contains(plain[2], "projects=") {
		t.Fatalf("arguments leaked into later launches: %v %v", plain, err)
	}
}
