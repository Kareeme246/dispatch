package harness

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type InteractiveOptions struct {
	SystemPromptFile string
	TaskPromptFile   string
	Env              map[string]string
	SessionID        string
	LogFile          string
}

func (r *Registry) AdapterFor(harnessName string) string {
	harnessName = strings.TrimSpace(harnessName)
	if harnessName == "" || r == nil || r.cfg == nil {
		return harnessName
	}
	hc, ok := r.Get(harnessName)
	if !ok {
		return harnessName
	}
	return adapterName(harnessName, hc)
}

func (r *Registry) NewSessionID(harnessName string) string {
	switch r.AdapterFor(harnessName) {
	case "claude", "pi":
		return newUUIDv4()
	case "opencode":
		return newOpenCodeSessionID()
	default:
		return ""
	}
}

func (r *Registry) NeedsSessionDiscovery(harnessName string) bool {
	switch r.AdapterFor(harnessName) {
	case "agy", "codex":
		return true
	default:
		return false
	}
}

func (r *Registry) CodexHomeRaw(harnessName string) string {
	if r != nil && r.cfg != nil {
		if hc, ok := r.Get(strings.TrimSpace(harnessName)); ok {
			if dir := strings.TrimSpace(hc.Env["CODEX_HOME"]); dir != "" {
				return dir
			}
		}
	}
	return "~/.codex"
}

func (r *Registry) CodexHomeLocal(harnessName string) string {
	return r.StateDir(harnessName, "CODEX_HOME", ".codex")
}

func (r *Registry) StateDir(harnessName, envName, underHome string) string {
	homeDir := ""
	if r != nil {
		homeDir = r.resolveHomeDir()
	}
	if r != nil && r.cfg != nil {
		if hc, ok := r.Get(strings.TrimSpace(harnessName)); ok {
			if dir := strings.TrimSpace(hc.Env[envName]); dir != "" {
				return expandHomePath(dir, homeDir)
			}
		}
	}
	if dir := strings.TrimSpace(os.Getenv(envName)); dir != "" {
		return expandHomePath(dir, homeDir)
	}
	if homeDir != "" {
		return filepath.Join(homeDir, underHome)
	}
	return ""
}

func (r *Registry) BuildInteractiveCommandWithOptions(harnessName, modelName, effort string, opts InteractiveOptions) ([]string, error) {
	harnessName = strings.TrimSpace(harnessName)
	modelName = effectiveModelFlag(modelName)
	effort = strings.TrimSpace(effort)
	systemPromptFile := strings.TrimSpace(opts.SystemPromptFile)
	taskPromptFile := strings.TrimSpace(opts.TaskPromptFile)
	sessionID := strings.TrimSpace(opts.SessionID)
	logFile := strings.TrimSpace(opts.LogFile)

	if harnessName == "" {
		return nil, fmt.Errorf("harness name is required")
	}
	if taskPromptFile == "" {
		return nil, fmt.Errorf("prompt file path is required")
	}
	if r.cfg == nil {
		return nil, fmt.Errorf("registry config is nil")
	}

	hc, ok := r.Get(harnessName)
	if !ok {
		return nil, fmt.Errorf("unknown harness %q", harnessName)
	}
	if hc.Disabled {
		return nil, fmt.Errorf("harness %q is disabled", harnessName)
	}

	adapter := adapterName(harnessName, hc)
	effort = r.launchEffort(harnessName, adapter, modelName, effort)
	binary := binaryName(harnessName, hc)
	parts := []string{"exec", shellQuote(binary)}

	scriptSteps := []string{remotePathExport}
	scriptSteps = append(scriptSteps, buildEnvExports(hc.Env, opts.Env)...)

	switch adapter {
	case "claude":
		if sessionID != "" {
			parts = append(parts, "--session-id", shellQuote(sessionID))
		}
		if modelName != "" {
			parts = append(parts, "--model", shellQuote(modelName))
		}
		if effort != "" {
			parts = append(parts, "--effort", shellQuote(effort))
		}
		if systemPromptFile != "" {
			parts = append(parts, "--append-system-prompt-file", shellQuotePath(systemPromptFile))
		}
		for _, extra := range hc.ExtraArgs {
			parts = append(parts, shellQuote(extra))
		}
		parts = append(parts, `"$PROMPT"`)
		scriptSteps = append(scriptSteps, fmt.Sprintf("PROMPT=$(cat %s)", shellQuotePath(taskPromptFile)))

	case "agy":
		if logFile != "" {
			parts = append(parts, "--log-file", shellQuotePath(logFile))
		}
		if modelName != "" {
			parts = append(parts, "--model", shellQuote(modelName))
		}
		if effort != "" {
			parts = append(parts, "--effort", shellQuote(effort))
		}
		for _, extra := range hc.ExtraArgs {
			parts = append(parts, shellQuote(extra))
		}
		parts = append(parts, "-i", `"$PROMPT"`)
		scriptSteps = append(scriptSteps, buildCombinedPromptStep(systemPromptFile, taskPromptFile))

	case "codex":
		if modelName != "" {
			parts = append(parts, "-m", shellQuote(modelName))
		}
		if effort != "" {
			parts = append(parts, "-c", shellQuote("model_reasoning_effort="+effort))
		}
		for _, extra := range hc.ExtraArgs {
			parts = append(parts, shellQuote(extra))
		}
		parts = append(parts, `"$PROMPT"`)
		scriptSteps = append(scriptSteps, buildCombinedPromptStep(systemPromptFile, taskPromptFile))

	case "pi":
		if sessionID != "" {
			parts = append(parts, "--session-id", shellQuote(sessionID))
		}
		if modelName != "" {
			parts = append(parts, "--model", shellQuote(modelName))
		}
		if effort != "" {
			parts = append(parts, "--thinking", shellQuote(effort))
		}
		if systemPromptFile != "" {
			scriptSteps = append(scriptSteps, fmt.Sprintf("SYS_PROMPT=$(cat %s)", shellQuotePath(systemPromptFile)))
			parts = append(parts, "--append-system-prompt", `"$SYS_PROMPT"`)
		}
		for _, extra := range hc.ExtraArgs {
			parts = append(parts, shellQuote(extra))
		}
		parts = append(parts, `"$PROMPT"`)
		scriptSteps = append(scriptSteps, fmt.Sprintf("PROMPT=$(cat %s)", shellQuotePath(taskPromptFile)))

	case "opencode":
		if sessionID != "" {
			parts = append(parts, "--session", shellQuote(sessionID))
		}
		if modelName != "" {
			parts = append(parts, "--model", shellQuote(modelName))
		}
		for _, extra := range hc.ExtraArgs {
			parts = append(parts, shellQuote(extra))
		}
		parts = append(parts, `"$PROMPT"`)
		scriptSteps = append(scriptSteps, buildCombinedPromptStep(systemPromptFile, taskPromptFile))

	default:
		if modelName != "" {
			parts = append(parts, "--model", shellQuote(modelName))
		}
		for _, extra := range hc.ExtraArgs {
			parts = append(parts, shellQuote(extra))
		}
		parts = append(parts, `"$PROMPT"`)
		scriptSteps = append(scriptSteps, buildCombinedPromptStep(systemPromptFile, taskPromptFile))
	}

	scriptSteps = append(scriptSteps, strings.Join(parts, " "))
	return []string{"sh", "-lc", strings.Join(scriptSteps, " && ")}, nil
}

func newUUIDv4() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16],
	)
}

func newOpenCodeSessionID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	return "ses_" + hex.EncodeToString(b[:])
}
