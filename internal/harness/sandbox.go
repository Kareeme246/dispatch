package harness

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
)

var (
	profileEnv = []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME"}
	hostEnv    = []string{"*_TOKEN", "*_KEY", "*_SECRET", "*_PASSWORD", "*_BASE_URL", "*_PROXY", "SSH_*", "SSL_*", "NODE_EXTRA_CA_CERTS"}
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

func envName(key string) string {
	return strings.ToUpper(strings.TrimSpace(key))
}
