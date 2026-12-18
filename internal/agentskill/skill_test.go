package agentskill

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testEnv(t *testing.T, binaries ...string) Env {
	t.Helper()
	home := t.TempDir()
	return Env{
		Home:   home,
		Getenv: func(string) string { return "" },
		LookPath: func(name string) (string, error) {
			for _, b := range binaries {
				if b == name {
					return "/usr/local/bin/" + name, nil
				}
			}
			return "", errors.New("not found")
		},
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRepoSkillMatchesEmbeddedStub(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "skills", "dispatch", "SKILL.md"))
	if err != nil {
		t.Fatalf("read repo skill: %v", err)
	}
	if string(data) != Stub() {
		t.Fatalf("skills/dispatch/SKILL.md must match internal/agentskill/stub.md")
	}
	if !strings.Contains(Stub(), "name: dispatch") || !strings.Contains(Stub(), "dispatch skill show") {
		t.Fatalf("stub must name the skill and point at dispatch skill show")
	}
	if !strings.Contains(Guide(), "dispatch run start") || !strings.Contains(Guide(), "parked") {
		t.Fatalf("guide must cover dispatching and the lifecycle")
	}
}

func TestSetupPreservesSettingsAndIsIdempotent(t *testing.T) {
	env := testEnv(t)
	settings := filepath.Join(env.Home, ".claude", "settings.json")
	writeFile(t, settings, `{"model":"opus","hooks":{"SessionStart":[{"matcher":"","hooks":[{"type":"command","command":"gh-axi 2>/dev/null","timeout":10}]}],"Stop":[]},"theme":"auto"}`)

	changes, err := Setup(env, Options{})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	if len(changes) != 2 || changes[0].Action != "installed" || changes[1].Action != "installed" {
		t.Fatalf("expected the claude skill and hook installed, got %+v", changes)
	}
	got := readFile(t, settings)
	order := []string{`"model"`, `"hooks"`, `"SessionStart"`, `gh-axi 2>/dev/null`, `dispatch skill context --agent claude`, `"Stop"`, `"theme"`}
	last := -1
	for _, key := range order {
		idx := strings.Index(got, key)
		if idx <= last {
			t.Fatalf("expected %s after the previous keys, file:\n%s", key, got)
		}
		last = idx
	}
	if info, _ := os.Stat(settings); info.Mode().Perm() != 0o600 {
		t.Fatalf("expected the settings file mode kept, got %v", info.Mode().Perm())
	}
	if readFile(t, filepath.Join(env.Home, ".claude", "skills", "dispatch", "SKILL.md")) != Stub() {
		t.Fatalf("expected the stub skill written")
	}

	again, err := Setup(env, Options{})
	if err != nil {
		t.Fatalf("setup again: %v", err)
	}
	for _, c := range again {
		if c.Action != "unchanged" {
			t.Fatalf("expected a second setup to change nothing, got %+v", again)
		}
	}
	if readFile(t, settings) != got {
		t.Fatalf("expected the settings file untouched by a second setup")
	}
}

func TestSetupReplacesOutdatedHookWithoutDuplicating(t *testing.T) {
	env := testEnv(t, "codex")
	hooks := filepath.Join(env.Home, ".codex", "hooks.json")
	writeFile(t, hooks, `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"dispatch skill context --old","timeout":5},{"type":"command","command":"herdr","timeout":5}]}]}}`)

	if st, _ := Inspect(env, []string{"codex"}); st[0].Hook != StateOutdated {
		t.Fatalf("expected an outdated hook, got %s", st[0].Hook)
	}
	changes, err := Setup(env, Options{Agents: []string{"codex"}})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	if changes[1].Action != "updated" {
		t.Fatalf("expected the hook updated, got %+v", changes)
	}
	got := readFile(t, hooks)
	if strings.Count(got, "dispatch skill context") != 1 || !strings.Contains(got, "herdr") || !strings.Contains(got, HookCommand("codex")) {
		t.Fatalf("expected exactly one current dispatch hook and herdr kept:\n%s", got)
	}
	if readFile(t, filepath.Join(env.Home, ".agents", "skills", "dispatch", "SKILL.md")) != Stub() {
		t.Fatalf("expected codex to get the shared skill")
	}
}

func TestSetupSkipsForeignSkillUnlessForced(t *testing.T) {
	env := testEnv(t, "claude")
	skill := filepath.Join(env.Home, ".claude", "skills", "dispatch", "SKILL.md")
	writeFile(t, skill, "---\nname: dispatch\n---\nsomeone else's skill\n")

	changes, err := Setup(env, Options{NoHooks: true})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	if !strings.HasPrefix(changes[0].Action, "skipped") || readFile(t, skill) == Stub() {
		t.Fatalf("expected a foreign skill left alone, got %+v", changes)
	}
	if _, err := os.Stat(filepath.Join(env.Home, ".claude", "settings.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected --no-hooks to leave settings alone")
	}
	if _, err := Setup(env, Options{NoHooks: true, Force: true}); err != nil {
		t.Fatalf("setup --force: %v", err)
	}
	if readFile(t, skill) != Stub() {
		t.Fatalf("expected --force to replace the foreign skill")
	}
	removed, _ := Remove(env, Options{})
	if len(removed) != 1 || removed[0].Item != "skill" {
		t.Fatalf("expected remove to delete only dispatch's skill, got %+v", removed)
	}
	if _, err := os.Stat(filepath.Dir(skill)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected the empty skill directory removed")
	}
}

func TestAntigravityNamedHookGroup(t *testing.T) {
	env := testEnv(t)
	hooks := filepath.Join(env.Home, ".gemini", "config", "hooks.json")
	writeFile(t, hooks, `{"herdr":{"PreInvocation":[{"type":"command","command":"herdr","timeout":10}]}}`)

	if _, err := Setup(env, Options{}); err != nil {
		t.Fatalf("setup: %v", err)
	}
	got := readFile(t, hooks)
	if !strings.Contains(got, `"herdr"`) || !strings.Contains(got, `"dispatch": {`) || !strings.Contains(got, `"SessionStart"`) || !strings.Contains(got, HookCommand("antigravity")) {
		t.Fatalf("expected a dispatch SessionStart group next to herdr:\n%s", got)
	}
	if strings.Index(got, "herdr") > strings.Index(got, "dispatch") {
		t.Fatalf("expected the existing group first:\n%s", got)
	}
	if _, err := Remove(env, Options{Agents: []string{"antigravity"}}); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if got := readFile(t, hooks); strings.Contains(got, "dispatch") || !strings.Contains(got, "herdr") {
		t.Fatalf("expected only the dispatch group removed:\n%s", got)
	}
}

func TestNoAgentFoundInstallsSharedSkill(t *testing.T) {
	env := testEnv(t)
	changes, err := Setup(env, Options{})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	if len(changes) != 1 || changes[0].Agent != "shared" || readFile(t, filepath.Join(env.Home, ".agents", "skills", "dispatch", "SKILL.md")) != Stub() {
		t.Fatalf("expected only the shared skill, got %+v", changes)
	}
	if _, err := Setup(env, Options{Agents: []string{"cursor"}}); err == nil || !strings.Contains(err.Error(), "unknown agent") {
		t.Fatalf("expected an unknown agent error, got %v", err)
	}
}

func TestSymlinkedSkillDirIsWrittenOnce(t *testing.T) {
	env := testEnv(t, "claude", "codex")
	shared := filepath.Join(env.Home, ".agents", "skills", "dispatch")
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(env.Home, ".claude", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shared, filepath.Join(env.Home, ".claude", "skills", "dispatch")); err != nil {
		t.Fatal(err)
	}
	changes, err := Setup(env, Options{NoHooks: true})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	if len(changes) != 1 {
		t.Fatalf("expected the shared skill written once through the symlink, got %+v", changes)
	}
	st, _ := Inspect(env, []string{"claude", "codex"})
	if st[0].Skill != StateCurrent || st[1].Skill != StateCurrent {
		t.Fatalf("expected both agents current, got %+v", st)
	}
}
