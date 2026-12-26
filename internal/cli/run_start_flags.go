package cli

import (
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/spf13/cobra"
)

func addContextFlags(cmd *cobra.Command, extra, legacyNote *string) {
	cmd.Flags().StringVar(extra, "context", "", "Additional context from you, added to the agent's prompt")
	cmd.Flags().StringVar(legacyNote, "subagents-note", "", "Deprecated alias for --context")
	_ = cmd.Flags().MarkHidden("subagents-note")
}

func (a *app) validateStartEffort(projectName, issueFlags, harnessName string, hc config.HarnessConfig, modelName, effort string) (string, error) {
	effort = strings.TrimSpace(effort)
	base := fmt.Sprintf("Run 'dispatch run start --project %s %s --harness %s", projectName, issueFlags, harnessName)
	if effort != "" && len(hc.Efforts) > 0 && !containsString(hc.Efforts, effort) {
		return "", usageError(
			fmt.Sprintf("invalid --effort %q for harness %q (valid: %s)", effort, harnessName, strings.Join(hc.Efforts, ", ")),
			fmt.Sprintf("%s --effort %s'", base, hc.Efforts[0]),
		)
	}
	if _, _, err := a.harnesses.ResolveModelEffort(harnessName, hc, modelName, effort); err != nil {
		return "", usageError(err.Error(),
			fmt.Sprintf("%s --model %s'", base, strings.TrimSpace(modelName)),
			"Run 'dispatch harness ls' to compare models and effort tiers",
		)
	}
	return effort, nil
}
