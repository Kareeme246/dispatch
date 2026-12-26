package harness

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
)

const agyAdapter = "agy"

var agyEffortSuffixes = []string{"none", "low", "medium", "high", "xhigh", "max"}

func modelPinnedEffort(adapter, modelName string) string {
	if adapter != agyAdapter {
		return ""
	}
	idx := strings.LastIndex(modelName, "-")
	if idx <= 0 {
		return ""
	}
	if suffix := modelName[idx+1:]; slices.Contains(agyEffortSuffixes, suffix) {
		return suffix
	}
	return ""
}

func (h HarnessInfo) EffortSelectable(modelName string, listed []string) bool {
	modelName = effectiveModelFlag(modelName)
	if modelName == "" {
		modelName = effectiveModelFlag(h.DefaultModel)
	}
	if h.Adapter != agyAdapter || modelName == "" {
		return true
	}
	if modelPinnedEffort(h.Adapter, modelName) != "" {
		return false
	}
	if !slices.Contains(listed, modelName) {
		return true
	}
	return slices.ContainsFunc(listed, func(other string) bool {
		pinned := modelPinnedEffort(h.Adapter, other)
		return pinned != "" && other == modelName+"-"+pinned
	})
}

func ResolveModelEffort(harnessName string, hc config.HarnessConfig, modelName, effort string) (string, string, error) {
	modelName = effectiveModelFlag(modelName)
	if modelName == "" {
		modelName = effectiveModelFlag(hc.DefaultModel)
	}
	effort = strings.TrimSpace(effort)
	pinned := modelPinnedEffort(adapterName(harnessName, hc), modelName)
	if pinned != "" && effort != "" && effort != pinned {
		return "", "", fmt.Errorf("model %q already sets effort %q, which conflicts with effort %q; omit the effort or pick a different model", modelName, pinned, effort)
	}
	return modelName, effort, nil
}
