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

func modelAcceptsEffort(adapter, modelName string, listed []string) bool {
	if adapter != agyAdapter || modelName == "" {
		return true
	}
	if modelPinnedEffort(adapter, modelName) != "" {
		return false
	}
	if !slices.Contains(listed, modelName) {
		return true
	}
	return slices.ContainsFunc(listed, func(other string) bool {
		pinned := modelPinnedEffort(adapter, other)
		return pinned != "" && other == modelName+"-"+pinned
	})
}

func (h HarnessInfo) EffortSelectable(modelName string, listed []string) bool {
	modelName = effectiveModelFlag(modelName)
	if modelName == "" {
		modelName = effectiveModelFlag(h.DefaultModel)
	}
	return modelAcceptsEffort(h.Adapter, modelName, listed)
}

func (r *Registry) ResolveModelEffort(harnessName string, hc config.HarnessConfig, modelName, effort string) (string, string, error) {
	modelName = effectiveModelFlag(modelName)
	if modelName == "" {
		modelName = effectiveModelFlag(hc.DefaultModel)
	}
	effort = strings.TrimSpace(effort)
	if effort == "" {
		return modelName, "", nil
	}
	adapter := adapterName(harnessName, hc)
	switch pinned := modelPinnedEffort(adapter, modelName); {
	case pinned == effort:
		return modelName, effort, nil
	case pinned != "":
		return "", "", fmt.Errorf("model %q already sets effort %q, which conflicts with effort %q; omit the effort or pick a different model", modelName, pinned, effort)
	case !modelAcceptsEffort(adapter, modelName, r.lastDiscoveredModels(harnessName)):
		return "", "", fmt.Errorf("model %q does not support an effort setting; omit the effort or pick a different model", modelName)
	}
	return modelName, effort, nil
}

func (r *Registry) launchEffort(harnessName, adapter, modelName, effort string) string {
	if effort == "" || modelAcceptsEffort(adapter, modelName, r.lastDiscoveredModels(harnessName)) {
		return effort
	}
	return ""
}
