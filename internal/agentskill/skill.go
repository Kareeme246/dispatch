package agentskill

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

//go:embed guide.md
var guide string

const (
	SkillName      = "dispatch"
	contextCommand = "dispatch skill context"
	stubMarker     = "dispatch-stub:"
	namedHookGroup = "dispatch"
	hookTimeout    = 10
)

//go:embed stub.md
var stub string

func Guide() string { return guide }

func Stub() string { return stub }

type Env struct {
	Home     string
	Getenv   func(string) string
	LookPath func(string) (string, error)
}

type hookStyle int

const (
	hookNone hookStyle = iota
	hookNested
	hookNamed
)

type Agent struct {
	ID        string
	Name      string
	binary    string
	configDir func(Env) string
	skillsDir func(Env) string
	hookFile  func(Env) string
	style     hookStyle
}

func envOr(env Env, key, fallback string) string {
	if v := strings.TrimSpace(env.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func sharedSkills(env Env) string { return filepath.Join(env.Home, ".agents", "skills") }

func claudeDir(env Env) string {
	return envOr(env, "CLAUDE_CONFIG_DIR", filepath.Join(env.Home, ".claude"))
}

func codexDir(env Env) string { return envOr(env, "CODEX_HOME", filepath.Join(env.Home, ".codex")) }

func antigravityDir(env Env) string { return filepath.Join(env.Home, ".gemini", "config") }

func opencodeDir(env Env) string {
	return filepath.Join(envOr(env, "XDG_CONFIG_HOME", filepath.Join(env.Home, ".config")), "opencode")
}

func noHook(Env) string { return "" }

var agents = []Agent{
	{ID: "claude", Name: "Claude Code", binary: "claude", configDir: claudeDir,
		skillsDir: func(env Env) string { return filepath.Join(claudeDir(env), "skills") },
		hookFile:  func(env Env) string { return filepath.Join(claudeDir(env), "settings.json") }, style: hookNested},
	{ID: "codex", Name: "Codex", binary: "codex", configDir: codexDir, skillsDir: sharedSkills,
		hookFile: func(env Env) string { return filepath.Join(codexDir(env), "hooks.json") }, style: hookNested},
	{ID: "antigravity", Name: "Antigravity", binary: "agy", configDir: antigravityDir, skillsDir: sharedSkills,
		hookFile: func(env Env) string { return filepath.Join(antigravityDir(env), "hooks.json") }, style: hookNamed},
	{ID: "opencode", Name: "OpenCode", binary: "opencode", configDir: opencodeDir, skillsDir: sharedSkills, hookFile: noHook},
	{ID: "pi", Name: "Pi", binary: "pi", configDir: func(env Env) string { return filepath.Join(env.Home, ".pi") }, skillsDir: sharedSkills, hookFile: noHook},
}

var sharedAgent = Agent{ID: "shared", Name: "Other agents (~/.agents/skills)", configDir: sharedSkills, skillsDir: sharedSkills, hookFile: noHook}

func AgentIDs() []string {
	ids := make([]string, len(agents))
	for i, a := range agents {
		ids[i] = a.ID
	}
	return ids
}

func (a Agent) found(env Env) bool {
	if a.ID == sharedAgent.ID {
		return true
	}
	if info, err := os.Stat(a.configDir(env)); err == nil && info.IsDir() {
		return true
	}
	if env.LookPath != nil && a.binary != "" {
		if _, err := env.LookPath(a.binary); err == nil {
			return true
		}
	}
	return false
}

func (a Agent) skillPath(env Env) string {
	return filepath.Join(a.skillsDir(env), SkillName, "SKILL.md")
}

func HookCommand(agentID string) string {
	return fmt.Sprintf("/bin/sh -c '%s --agent %s 2>/dev/null || true'", contextCommand, agentID)
}

type State string

const (
	StateCurrent     State = "current"
	StateOutdated    State = "outdated"
	StateMissing     State = "missing"
	StateConflict    State = "conflict"
	StateUnsupported State = "unsupported"
)

type AgentStatus struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Found     bool   `json:"found"`
	SkillPath string `json:"skill_path"`
	Skill     State  `json:"skill"`
	HookPath  string `json:"hook_path,omitempty"`
	Hook      State  `json:"hook"`
}

type Change struct {
	Agent  string `json:"agent"`
	Item   string `json:"item"`
	Path   string `json:"path"`
	Action string `json:"action"`
}

type Options struct {
	Agents  []string
	DryRun  bool
	Force   bool
	NoHooks bool
}

func selectAgents(env Env, ids []string, onlyFound bool) ([]Agent, error) {
	if len(ids) == 0 {
		var out []Agent
		for _, a := range agents {
			if !onlyFound || a.found(env) {
				out = append(out, a)
			}
		}
		if len(out) == 0 {
			out = append(out, sharedAgent)
		}
		return out, nil
	}
	var out []Agent
	for _, id := range ids {
		id = strings.ToLower(strings.TrimSpace(id))
		idx := slices.IndexFunc(agents, func(a Agent) bool { return a.ID == id })
		if idx < 0 {
			return nil, fmt.Errorf("unknown agent %q (valid: %s)", id, strings.Join(AgentIDs(), ", "))
		}
		out = append(out, agents[idx])
	}
	return out, nil
}

func skillState(path string) State {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return StateMissing
	}
	switch {
	case err != nil:
		return StateConflict
	case string(data) == stub:
		return StateCurrent
	case strings.Contains(string(data), stubMarker):
		return StateOutdated
	default:
		return StateConflict
	}
}

func Inspect(env Env, ids []string) ([]AgentStatus, error) {
	selected, err := selectAgents(env, ids, false)
	if err != nil {
		return nil, err
	}
	out := make([]AgentStatus, 0, len(selected))
	for _, a := range selected {
		st := AgentStatus{ID: a.ID, Name: a.Name, Found: a.found(env), SkillPath: a.skillPath(env), Skill: skillState(a.skillPath(env)), Hook: StateUnsupported}
		if hp := a.hookFile(env); hp != "" {
			st.HookPath = hp
			st.Hook = hookState(hp, a)
		}
		out = append(out, st)
	}
	return out, nil
}

func Setup(env Env, opts Options) ([]Change, error) {
	selected, err := selectAgents(env, opts.Agents, true)
	if err != nil {
		return nil, err
	}
	var changes []Change
	written := map[string]bool{}
	for _, a := range selected {
		path := a.skillPath(env)
		key := resolved(path)
		if !written[key] {
			written[key] = true
			action, err := installSkill(path, opts)
			if err != nil {
				return changes, fmt.Errorf("%s skill: %w", a.Name, err)
			}
			changes = append(changes, Change{Agent: a.ID, Item: "skill", Path: path, Action: action})
		}
		hp := a.hookFile(env)
		if hp == "" || opts.NoHooks {
			continue
		}
		action := "unchanged"
		if hookState(hp, a) != StateCurrent {
			action = "installed"
			if hookState(hp, a) == StateOutdated {
				action = "updated"
			}
			if !opts.DryRun {
				if err := editHook(hp, a, false); err != nil {
					return changes, fmt.Errorf("%s hook: %w", a.Name, err)
				}
			}
		}
		changes = append(changes, Change{Agent: a.ID, Item: "hook", Path: hp, Action: action})
	}
	return changes, nil
}

func Remove(env Env, opts Options) ([]Change, error) {
	selected, err := selectAgents(env, opts.Agents, false)
	if err != nil {
		return nil, err
	}
	if len(opts.Agents) == 0 {
		selected = append(selected, sharedAgent)
	}
	var changes []Change
	removed := map[string]bool{}
	for _, a := range selected {
		path := a.skillPath(env)
		if key := resolved(path); !removed[key] {
			removed[key] = true
			if st := skillState(path); st == StateCurrent || st == StateOutdated {
				if !opts.DryRun {
					if err := removeSkill(path); err != nil {
						return changes, fmt.Errorf("%s skill: %w", a.Name, err)
					}
				}
				changes = append(changes, Change{Agent: a.ID, Item: "skill", Path: path, Action: "removed"})
			}
		}
		hp := a.hookFile(env)
		if hp == "" {
			continue
		}
		if st := hookState(hp, a); st == StateCurrent || st == StateOutdated {
			if !opts.DryRun {
				if err := editHook(hp, a, true); err != nil {
					return changes, fmt.Errorf("%s hook: %w", a.Name, err)
				}
			}
			changes = append(changes, Change{Agent: a.ID, Item: "hook", Path: hp, Action: "removed"})
		}
	}
	return changes, nil
}

func resolved(path string) string {
	dir := filepath.Dir(path)
	if target, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Join(target, filepath.Base(path))
	}
	return path
}

func installSkill(path string, opts Options) (string, error) {
	switch skillState(path) {
	case StateCurrent:
		return "unchanged", nil
	case StateConflict:
		if !opts.Force {
			return "skipped: a skill named dispatch that dispatch did not install is in the way (pass --force to replace it)", nil
		}
	}
	action := "installed"
	if skillState(path) != StateMissing {
		action = "updated"
	}
	if opts.DryRun {
		return action, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	return action, writeAtomic(path, []byte(stub))
}

func removeSkill(path string) error {
	dir := filepath.Dir(path)
	if info, err := os.Lstat(dir); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return os.Remove(dir)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) == 0 {
		return os.Remove(dir)
	}
	return nil
}

func writeAtomic(path string, data []byte) error {
	perm := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}
	tmp := fmt.Sprintf("%s.dispatch-%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

type hookHandler struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

type hookGroup struct {
	Matcher string        `json:"matcher"`
	Hooks   []hookHandler `json:"hooks"`
}

type namedGroup struct {
	SessionStart []hookHandler `json:"SessionStart"`
}

func hookEntry(a Agent) (json.RawMessage, error) {
	handler := hookHandler{Type: "command", Command: HookCommand(a.ID), Timeout: hookTimeout}
	if a.style == hookNamed {
		return marshal(namedGroup{SessionStart: []hookHandler{handler}})
	}
	return marshal(hookGroup{Matcher: "", Hooks: []hookHandler{handler}})
}

func hookState(path string, a Agent) State {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return StateMissing
	}
	if err != nil {
		return StateConflict
	}
	obj, err := parseObject(data)
	if err != nil {
		return StateConflict
	}
	want, err := hookEntry(a)
	if err != nil {
		return StateConflict
	}
	if a.style == hookNamed {
		raw, ok := obj.get(namedHookGroup)
		if !ok {
			return StateMissing
		}
		if sameJSON(raw, want) {
			return StateCurrent
		}
		return StateOutdated
	}
	entries := sessionStartEntries(obj)
	state := StateMissing
	for _, e := range entries {
		if sameJSON(e, want) {
			return StateCurrent
		}
		if _, changed, _ := withoutOurHooks([]json.RawMessage{e}, true); changed {
			state = StateOutdated
		}
	}
	return state
}

func sessionStartEntries(obj object) []json.RawMessage {
	hooksRaw, ok := obj.get("hooks")
	if !ok {
		return nil
	}
	hooks, err := parseObject(hooksRaw)
	if err != nil {
		return nil
	}
	raw, _ := hooks.get("SessionStart")
	entries, _ := parseArray(raw)
	return entries
}

func sameJSON(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return string(xa) == string(ya)
}

func editHook(path string, a Agent, remove bool) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	obj, err := parseObject(data)
	if err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	want, err := hookEntry(a)
	if err != nil {
		return err
	}
	if a.style == hookNamed {
		if remove {
			obj = obj.without(namedHookGroup)
		} else {
			obj = obj.set(namedHookGroup, want)
		}
	} else {
		hooks := object{}
		if raw, ok := obj.get("hooks"); ok {
			if hooks, err = parseObject(raw); err != nil {
				return fmt.Errorf("parse %s hooks: %w", path, err)
			}
		}
		entries, _, err := withoutOurHooks(sessionStartEntries(obj), true)
		if err != nil {
			return err
		}
		if !remove {
			entries = append(entries, want)
		}
		if len(entries) == 0 {
			hooks = hooks.without("SessionStart")
		} else {
			arr, err := marshalArray(entries)
			if err != nil {
				return err
			}
			hooks = hooks.set("SessionStart", arr)
		}
		if len(hooks) == 0 && remove {
			obj = obj.without("hooks")
		} else {
			raw, err := hooks.compact()
			if err != nil {
				return err
			}
			obj = obj.set("hooks", raw)
		}
	}
	out, err := obj.pretty()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeAtomic(path, out)
}
