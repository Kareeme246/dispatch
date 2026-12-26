package harness

import (
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
)

type ResumeOptions struct {
	RecoveryPromptFile string
	SystemPromptFile   string
	TaskPromptFile     string
	SessionID          string
	LogFile            string
}

func (r *Registry) BuildResumeCommand(harnessName string, modelName string, effort string, env map[string]string) ([]string, error) {
	return r.BuildResumeCommandWithRecovery(harnessName, modelName, effort, env, ResumeOptions{})
}

func (r *Registry) BuildResumeCommandWithRecovery(harnessName string, modelName string, effort string, env map[string]string, opts ResumeOptions) ([]string, error) {
	harnessName = strings.TrimSpace(harnessName)
	modelName = effectiveModelFlag(modelName)
	effort = strings.TrimSpace(effort)
	recoveryFile := strings.TrimSpace(opts.RecoveryPromptFile)
	systemFile := strings.TrimSpace(opts.SystemPromptFile)
	taskFile := strings.TrimSpace(opts.TaskPromptFile)
	sessionID := strings.TrimSpace(opts.SessionID)
	logFile := strings.TrimSpace(opts.LogFile)

	if harnessName == "" {
		return nil, fmt.Errorf("harness name is required")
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

	scriptSteps := []string{remotePathExport}
	scriptSteps = append(scriptSteps, buildEnvExports(hc.Env, env)...)

	if recoveryFile == "" {
		parts := buildContinueInvocation(adapter, binary, modelName, effort, hc, false, sessionID, logFile)
		scriptSteps = append(scriptSteps, "exec "+strings.Join(parts, " "))
		return []string{"sh", "-lc", strings.Join(scriptSteps, " && ")}, nil
	}

	scriptSteps = append(scriptSteps, fmt.Sprintf("RESUME_PROMPT=$(cat %s)", shellQuotePath(recoveryFile)))
	primaryParts := buildContinueInvocation(adapter, binary, modelName, effort, hc, true, sessionID, logFile)
	primaryCmd := strings.Join(primaryParts, " ")

	if taskFile == "" && systemFile == "" {
		scriptSteps = append(scriptSteps, "exec "+primaryCmd)
		return []string{"sh", "-lc", strings.Join(scriptSteps, " && ")}, nil
	}

	fallbackPrep, fallbackCmd := buildFallbackInvocation(adapter, binary, modelName, effort, hc, systemFile, taskFile, sessionID, logFile)
	fallbackBody := "exec " + fallbackCmd
	if fallbackPrep != "" {
		fallbackBody = fallbackPrep + " && exec " + fallbackCmd
	}

	wrapper := fmt.Sprintf(
		`DISPATCH_RESUME_START=$(date +%%s); %s; DISPATCH_RESUME_EC=$?; DISPATCH_RESUME_END=$(date +%%s); if [ "$DISPATCH_RESUME_EC" -ne 0 ] && [ "$DISPATCH_RESUME_EC" -lt 128 ] && [ $((DISPATCH_RESUME_END - DISPATCH_RESUME_START)) -lt 10 ]; then %s; fi; exit "$DISPATCH_RESUME_EC"`,
		primaryCmd,
		fallbackBody,
	)

	return []string{"sh", "-lc", strings.Join(scriptSteps, " && ") + " && " + wrapper}, nil
}

func buildContinueInvocation(adapter, binary, modelName, effort string, hc config.HarnessConfig, withPrompt bool, sessionID, logFile string) []string {
	parts := []string{shellQuote(binary)}
	switch adapter {
	case "claude":
		if sessionID != "" {
			parts = append(parts, "--resume", shellQuote(sessionID))
		} else {
			parts = append(parts, "--continue")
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
		if withPrompt {
			parts = append(parts, `"$RESUME_PROMPT"`)
		}
	case "agy":
		if logFile != "" {
			parts = append(parts, "--log-file", shellQuotePath(logFile))
		}
		if sessionID != "" {
			parts = append(parts, "--conversation", shellQuote(sessionID))
		} else {
			parts = append(parts, "--continue")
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
		if withPrompt {
			parts = append(parts, "-i", `"$RESUME_PROMPT"`)
		}
	case "codex":
		parts = append(parts, "resume")
		if sessionID == "" {
			parts = append(parts, "--last")
		}
		if modelName != "" {
			parts = append(parts, "-m", shellQuote(modelName))
		}
		if effort != "" {
			parts = append(parts, "-c", shellQuote("model_reasoning_effort="+effort))
		}
		for _, extra := range hc.ExtraArgs {
			parts = append(parts, shellQuote(extra))
		}
		if sessionID != "" {
			parts = append(parts, shellQuote(sessionID))
		}
		if withPrompt {
			parts = append(parts, `"$RESUME_PROMPT"`)
		}
	case "pi":
		if sessionID != "" {
			parts = append(parts, "--session-id", shellQuote(sessionID))
		} else {
			parts = append(parts, "--continue")
		}
		if modelName != "" {
			parts = append(parts, "--model", shellQuote(modelName))
		}
		if effort != "" {
			parts = append(parts, "--thinking", shellQuote(effort))
		}
		for _, extra := range hc.ExtraArgs {
			parts = append(parts, shellQuote(extra))
		}
		if withPrompt {
			parts = append(parts, `"$RESUME_PROMPT"`)
		}
	case "opencode":
		if sessionID != "" {
			parts = append(parts, "--session", shellQuote(sessionID))
		} else {
			parts = append(parts, "--continue")
		}
		if modelName != "" {
			parts = append(parts, "--model", shellQuote(modelName))
		}
		for _, extra := range hc.ExtraArgs {
			parts = append(parts, shellQuote(extra))
		}
		if withPrompt {
			parts = append(parts, `"$RESUME_PROMPT"`)
		}
	default:
		if modelName != "" {
			parts = append(parts, "--model", shellQuote(modelName))
		}
		for _, extra := range hc.ExtraArgs {
			parts = append(parts, shellQuote(extra))
		}
		if withPrompt {
			parts = append(parts, `"$RESUME_PROMPT"`)
		}
	}
	return parts
}

func buildFallbackInvocation(adapter, binary, modelName, effort string, hc config.HarnessConfig, systemFile, taskFile, sessionID, logFile string) (string, string) {
	parts := []string{shellQuote(binary)}
	var prep []string

	combinedTask := buildFallbackTaskPromptStep(taskFile)
	combinedAll := buildFallbackAllPromptStep(systemFile, taskFile)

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
		if systemFile != "" {
			parts = append(parts, "--append-system-prompt-file", shellQuotePath(systemFile))
		}
		for _, extra := range hc.ExtraArgs {
			parts = append(parts, shellQuote(extra))
		}
		parts = append(parts, `"$FALLBACK_PROMPT"`)
		prep = append(prep, combinedTask)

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
		parts = append(parts, "-i", `"$FALLBACK_PROMPT"`)
		prep = append(prep, combinedAll)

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
		parts = append(parts, `"$FALLBACK_PROMPT"`)
		prep = append(prep, combinedAll)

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
		if systemFile != "" {
			prep = append(prep, fmt.Sprintf("SYS_PROMPT=$(cat %s)", shellQuotePath(systemFile)))
			parts = append(parts, "--append-system-prompt", `"$SYS_PROMPT"`)
		}
		for _, extra := range hc.ExtraArgs {
			parts = append(parts, shellQuote(extra))
		}
		parts = append(parts, `"$FALLBACK_PROMPT"`)
		prep = append(prep, combinedTask)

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
		parts = append(parts, `"$FALLBACK_PROMPT"`)
		prep = append(prep, combinedAll)

	default:
		if modelName != "" {
			parts = append(parts, "--model", shellQuote(modelName))
		}
		for _, extra := range hc.ExtraArgs {
			parts = append(parts, shellQuote(extra))
		}
		parts = append(parts, `"$FALLBACK_PROMPT"`)
		prep = append(prep, combinedAll)
	}

	return strings.Join(prep, " && "), strings.Join(parts, " ")
}

func buildFallbackTaskPromptStep(taskFile string) string {
	if taskFile == "" {
		return `FALLBACK_PROMPT="$RESUME_PROMPT"`
	}
	return fmt.Sprintf(`FALLBACK_PROMPT=$(printf '%%s\n\n%%s' "$RESUME_PROMPT" "$(cat %s)")`, shellQuotePath(taskFile))
}

func buildFallbackAllPromptStep(systemFile, taskFile string) string {
	switch {
	case systemFile != "" && taskFile != "":
		return fmt.Sprintf(`FALLBACK_PROMPT=$(printf '%%s\n\n%%s\n\n%%s' "$(cat %s)" "$RESUME_PROMPT" "$(cat %s)")`, shellQuotePath(systemFile), shellQuotePath(taskFile))
	case taskFile != "":
		return buildFallbackTaskPromptStep(taskFile)
	case systemFile != "":
		return fmt.Sprintf(`FALLBACK_PROMPT=$(printf '%%s\n\n%%s' "$(cat %s)" "$RESUME_PROMPT")`, shellQuotePath(systemFile))
	default:
		return `FALLBACK_PROMPT="$RESUME_PROMPT"`
	}
}
