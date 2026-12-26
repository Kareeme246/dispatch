package harness

import (
	"context"
	"encoding/json"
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
	harnessName = strings.TrimSpace(harnessName)
	if r.cfg == nil || harnessName == "" {
		return []string{}
	}
	hc, ok := r.Get(harnessName)
	if !ok {
		return []string{}
	}
	if hc.Disabled {
		return nonNilStrings(dedupeStrings(hc.Models))
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if discovered, ok := r.probeModels(ctx, harnessName, hc); ok {
		_ = r.storeDiscoveredModels(harnessName, discovered)
		return nonNilStrings(mergeUniqueStrings(hc.Models, discovered))
	}
	return r.CachedModels(harnessName)
}

func (r *Registry) probeModels(ctx context.Context, harnessName string, hc config.HarnessConfig) ([]string, bool) {
	binary := binaryName(harnessName, hc)
	switch adapterName(harnessName, hc) {
	case agyAdapter:
		return r.listModels(ctx, binary, "models", parseAgyModels)
	case "pi":
		return r.listModels(ctx, binary, "--list-models", parsePiModels)
	case "opencode":
		return r.listModels(ctx, binary, "models", parseOpencodeModels)
	case "claude":
		return discoverClaudeConfigModels(hc, r.resolveHomeDir()), true
	case "codex":
		return discoverCodexConfigModels(hc, r.resolveHomeDir()), true
	default:
		return nil, true
	}
}

func (r *Registry) listModels(ctx context.Context, binary, arg string, parse func([]byte) []string) ([]string, bool) {
	if _, err := r.runner.LookPath(binary); err != nil {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(ctx, discoverTimeout)
	defer cancel()
	stdout, _, err := r.runner.Run(ctx, "", binary, arg)
	if err != nil {
		return nil, false
	}
	models := parse(stdout)
	return models, len(models) > 0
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
