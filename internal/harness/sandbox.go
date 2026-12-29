package harness

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
)

const noHomeDir = "/nonexistent"

var (
	profileEnv   = []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME"}
	sandboxFlags = map[string][]sandboxFlag{
		"claude": {{add: []string{"--dangerously-skip-permissions"}, unless: []string{"--dangerously-skip-permissions", "--permission-mode"}}},
		"codex": {
			{add: []string{"--dangerously-bypass-approvals-and-sandbox"}, unless: []string{"--dangerously-bypass-approvals-and-sandbox", "--yolo", "--full-auto", "-a", "--ask-for-approval", "-s", "--sandbox"}},
		},
		"agy": {{add: []string{"--dangerously-skip-permissions"}, unless: []string{"--dangerously-skip-permissions", "--mode"}}},
	}
	hostEnv = []string{"*_TOKEN", "*_KEY", "*_SECRET", "*_PASSWORD", "*_BASE_URL", "*_PROXY", "SSH_*", "SSL_*", "NODE_EXTRA_CA_CERTS"}
)

func (r *Registry) SandboxAgent(name string) (string, error) {
	hc, ok := r.Get(name)
	if !ok {
		return "", fmt.Errorf("unknown harness %q", name)
	}
	agent := adapterName(strings.TrimSpace(name), hc)
	if !slices.Contains(config.SandboxAgents, agent) {
		return "", fmt.Errorf("%s cannot run in a sandbox; use %s", name, strings.Join(config.SandboxAgents, ", "))
	}
	for _, key := range slices.Sorted(maps.Keys(hc.Env)) {
		if slices.Contains(profileEnv, envName(key)) {
			return "", fmt.Errorf("%s uses an account folder on this machine (%s), which a sandbox cannot read; use %s", name, envName(key), agent)
		}
	}
	return agent, nil
}

func (r *Registry) SandboxEnvProblem(name string) string {
	hc, _ := r.Get(name)
	for _, key := range slices.Sorted(maps.Keys(hc.Env)) {
		upper := envName(key)
		if slices.Contains(profileEnv, upper) || slices.ContainsFunc(hostEnv, func(pattern string) bool {
			matched, _ := path.Match(pattern, upper)
			return matched
		}) {
			return key
		}
	}
	return ""
}

type sandboxFlag struct {
	add    []string
	unless []string
}

func (r *Registry) ForSandbox(name string) (*Registry, error) {
	agent, err := r.SandboxAgent(name)
	if err != nil {
		return nil, err
	}
	if key := r.SandboxEnvProblem(name); key != "" {
		return nil, fmt.Errorf("the env entry %s of harness %s cannot be used in a sandbox", key, name)
	}
	hc, _ := r.Get(name)
	hc.Binary = agent
	hc.ExtraArgs = cloneStrings(hc.ExtraArgs)
	for _, flag := range sandboxFlags[agent] {
		if !slices.ContainsFunc(hc.ExtraArgs, func(arg string) bool {
			given, _, _ := strings.Cut(arg, "=")
			return slices.Contains(flag.unless, given)
		}) {
			hc.ExtraArgs = append(hc.ExtraArgs, flag.add...)
		}
	}
	if agent == "codex" && !slices.ContainsFunc(hc.ExtraArgs, func(arg string) bool {
		return arg == "--dangerously-bypass-approvals-and-sandbox" || arg == "--yolo"
	}) {
		hc.ExtraArgs = append(withoutFlag(hc.ExtraArgs, "-s", "--sandbox", "--full-auto"), "--sandbox", "danger-full-access")
	}
	cfg := *r.cfg
	cfg.Harnesses = map[string]config.HarnessConfig{strings.TrimSpace(name): hc}
	view := NewRegistry(&cfg, nil)
	view.homeDir = noHomeDir
	return view, nil
}

func (r *Registry) OneAnswerCommand(name, prompt string) []string {
	hc, _ := r.Get(name)
	switch hc.Binary {
	case "codex":
		return append(append([]string{hc.Binary, "exec"}, hc.ExtraArgs...), prompt)
	default:
		return append(append([]string{hc.Binary}, hc.ExtraArgs...), "-p", prompt)
	}
}

func withoutFlag(args []string, names ...string) []string {
	kept := []string{}
	for i := 0; i < len(args); i++ {
		name, _, joined := strings.Cut(args[i], "=")
		if !slices.Contains(names, name) {
			kept = append(kept, args[i])
			continue
		}
		if !joined && name != "--full-auto" {
			i++
		}
	}
	return kept
}

func envName(key string) string {
	return strings.ToUpper(strings.TrimSpace(key))
}
