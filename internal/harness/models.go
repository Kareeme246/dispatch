package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
)

type cachedModelList struct {
	Models    []string  `json:"models"`
	FetchedAt time.Time `json:"fetched_at"`
}

func (r *Registry) CachedModels(harnessName string) []string {
	harnessName = strings.TrimSpace(harnessName)
	hc, ok := r.Get(harnessName)
	if !ok {
		return []string{}
	}
	return nonNilStrings(mergeUniqueStrings(hc.Models, r.lastDiscoveredModels(harnessName)))
}

func (r *Registry) DiscoverModels(ctx context.Context, harnessName string) []string {
	models, _ := r.RefreshModels(ctx, harnessName)
	return models
}

func (r *Registry) RefreshModels(ctx context.Context, harnessName string) ([]string, error) {
	harnessName = strings.TrimSpace(harnessName)
	if r.cfg == nil || harnessName == "" {
		return []string{}, nil
	}
	hc, ok := r.Get(harnessName)
	if !ok {
		return []string{}, nil
	}
	if hc.Disabled {
		return nonNilStrings(dedupeStrings(hc.Models)), nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	discovered, ok, err := r.probeModelsWithErr(ctx, harnessName, hc)
	if err != nil {
		return r.CachedModels(harnessName), err
	}
	if ok {
		_ = r.storeDiscoveredModels(harnessName, discovered)
		return nonNilStrings(mergeUniqueStrings(hc.Models, discovered)), nil
	}
	return r.CachedModels(harnessName), nil
}

func (r *Registry) probeModels(ctx context.Context, harnessName string, hc config.HarnessConfig) ([]string, bool) {
	models, ok, _ := r.probeModelsWithErr(ctx, harnessName, hc)
	return models, ok
}

func (r *Registry) probeModelsWithErr(ctx context.Context, harnessName string, hc config.HarnessConfig) ([]string, bool, error) {
	binary := binaryName(harnessName, hc)
	switch adapterName(harnessName, hc) {
	case agyAdapter:
		return r.listModelsWithErr(ctx, binary, "models", parseAgyModels)
	case "pi":
		return r.listModelsWithErr(ctx, binary, "--list-models", parsePiModels)
	case "opencode":
		return r.listModelsWithErr(ctx, binary, "models", parseOpencodeModels)
	case "claude":
		return discoverClaudeConfigModels(hc, r.resolveHomeDir()), true, nil
	case "codex":
		return discoverCodexConfigModels(hc, r.resolveHomeDir()), true, nil
	default:
		return nil, true, nil
	}
}

func (r *Registry) listModels(ctx context.Context, binary, arg string, parse func([]byte) []string) ([]string, bool) {
	models, ok, _ := r.listModelsWithErr(ctx, binary, arg, parse)
	return models, ok
}

func (r *Registry) listModelsWithErr(ctx context.Context, binary, arg string, parse func([]byte) []string) ([]string, bool, error) {
	if _, err := r.runner.LookPath(binary); err != nil {
		return nil, false, fmt.Errorf("%s binary not found: %w", binary, err)
	}
	ctx, cancel := context.WithTimeout(ctx, discoverTimeout)
	defer cancel()
	stdout, _, err := r.runner.Run(ctx, "", binary, arg)
	if err != nil {
		return nil, false, fmt.Errorf("%s %s failed: %w", binary, arg, err)
	}
	models := parse(stdout)
	return models, len(models) > 0, nil
}

func (r *Registry) lastDiscoveredModels(harnessName string) []string {
	r.cacheMu.Lock()
	defer r.cacheMu.Unlock()
	return r.readModelCache()[harnessName].Models
}

func (r *Registry) readModelCache() map[string]cachedModelList {
	entries := make(map[string]cachedModelList)
	data, err := os.ReadFile(r.cfg.ModelCachePath())
	if err != nil {
		return entries
	}
	if err := json.Unmarshal(data, &entries); err != nil || entries == nil {
		return make(map[string]cachedModelList)
	}
	return entries
}

func (r *Registry) storeDiscoveredModels(harnessName string, models []string) error {
	r.cacheMu.Lock()
	defer r.cacheMu.Unlock()
	entries := r.readModelCache()
	entries[harnessName] = cachedModelList{Models: nonNilStrings(models), FetchedAt: time.Now().UTC()}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(r.cfg.ModelCachePath(), append(data, '\n'))
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, writeErr := tmp.Write(data)
	if closeErr := tmp.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		return writeErr
	}
	return os.Rename(tmp.Name(), path)
}
