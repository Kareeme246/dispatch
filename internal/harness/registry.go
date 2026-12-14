package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/execx"
)

const (
	discoverTimeout  = 6 * time.Second
	modelCacheTTL    = 60 * time.Second
	remotePathExport = `export PATH="$HOME/.local/bin:$HOME/go/bin:/opt/homebrew/bin:$PATH"`
)

var knownHarnessOrder = []string{"claude", "agy", "codex", "pi", "opencode"}

var ansiPattern = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

type HarnessInfo struct {
	Name         string            `json:"name"`
	Adapter      string            `json:"adapter,omitempty"`
	Binary       string            `json:"binary"`
	Installed    bool              `json:"installed"`
	Enabled      bool              `json:"enabled"`
	AutoDetected bool              `json:"auto_detected,omitempty"`
	DefaultModel string            `json:"default_model"`
	Models       []string          `json:"models"`
	Efforts      []string          `json:"efforts"`
	Env          map[string]string `json:"env,omitempty"`
}

type modelCacheEntry struct {
	models    []string
	fetchedAt time.Time
}

type Registry struct {
	cfg        *config.Config
	runner     execx.Runner
	homeDir    string
	cacheMu    sync.RWMutex
	modelCache map[string]modelCacheEntry
}

func NewRegistry(cfg *config.Config, runner execx.Runner) *Registry {
	if cfg == nil {
		cfg = config.DefaultConfig("")
	}
	if runner == nil {
		runner = execx.NewOSRunner()
	}
	return &Registry{
		cfg:        cfg,
		runner:     runner,
		modelCache: make(map[string]modelCacheEntry),
	}
}

func (r *Registry) SetHomeDir(dir string) {
	r.homeDir = strings.TrimSpace(dir)
	r.clearModelCache("")
}

func (r *Registry) clearModelCache(harnessName string) {
	r.cacheMu.Lock()
	defer r.cacheMu.Unlock()
	if harnessName == "" {
		r.modelCache = make(map[string]modelCacheEntry)
		return
	}
	delete(r.modelCache, harnessName)
}

func (r *Registry) resolveHomeDir() string {
	if r.homeDir != "" {
		return r.homeDir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

func DiscoverHomeProfiles(homeDir string) map[string]config.HarnessConfig {
	out := make(map[string]config.HarnessConfig)
	dir := strings.TrimSpace(homeDir)
	if dir == "" {
		h, err := os.UserHomeDir()
		if err != nil || strings.TrimSpace(h) == "" {
			return out
		}
		dir = h
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}

	defaults := config.DefaultConfig("")
	claudeDef := defaults.Harnesses["claude"]
	codexDef := defaults.Harnesses["codex"]

	for _, entry := range entries {
		if !isDirectoryEntry(dir, entry) {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".claude-") {
			suffix := strings.TrimPrefix(name, ".claude-")
			if suffix == "" {
				continue
			}
			profileName := "claude-" + suffix
			out[profileName] = config.HarnessConfig{
				Adapter:      "claude",
				Binary:       "claude",
				DefaultModel: claudeDef.DefaultModel,
				Models:       cloneStrings(claudeDef.Models),
				Efforts:      cloneStrings(claudeDef.Efforts),
				Env: map[string]string{
					"CLAUDE_CONFIG_DIR": filepath.Join(dir, name),
				},
			}
		} else if strings.HasPrefix(name, ".codex-") {
			suffix := strings.TrimPrefix(name, ".codex-")
			if suffix == "" {
				continue
			}
			profileName := "codex-" + suffix
			out[profileName] = config.HarnessConfig{
				Adapter:      "codex",
				Binary:       "codex",
				DefaultModel: codexDef.DefaultModel,
				Models:       cloneStrings(codexDef.Models),
				Efforts:      cloneStrings(codexDef.Efforts),
				Env: map[string]string{
					"CODEX_HOME": filepath.Join(dir, name),
				},
			}
		}
	}

	return out
}

func isDirectoryEntry(parent string, entry os.DirEntry) bool {
	if entry.IsDir() {
		return true
	}
	if entry.Type()&os.ModeSymlink != 0 {
		info, err := os.Stat(filepath.Join(parent, entry.Name()))
		return err == nil && info.IsDir()
	}
	return false
}

func (r *Registry) effectiveHarnesses() (map[string]config.HarnessConfig, map[string]bool) {
	homeProfiles := DiscoverHomeProfiles(r.resolveHomeDir())
	merged := make(map[string]config.HarnessConfig, len(homeProfiles)+len(r.cfg.Harnesses))
	autoDetected := make(map[string]bool, len(homeProfiles))

	for name, hc := range homeProfiles {
		merged[name] = cloneHarnessConfig(hc)
		autoDetected[name] = true
	}

	defaults := config.DefaultConfig("")
	if r.cfg != nil {
		for name, override := range r.cfg.Harnesses {
			if base, ok := merged[name]; ok {
				merged[name] = mergeHarnessOverride(base, override)
				continue
			}
			resolved := cloneHarnessConfig(override)
			if adapter := strings.TrimSpace(resolved.Adapter); adapter != "" && adapter != name {
				base, ok := r.cfg.Harnesses[adapter]
				if !ok {
					base, ok = defaults.Harnesses[adapter]
				}
				if ok {
					resolved = inheritAdapterDefaults(base, resolved)
				}
			}
			merged[name] = resolved
		}
	}

	return merged, autoDetected
}

func (r *Registry) Get(name string) (config.HarnessConfig, bool) {
	name = strings.TrimSpace(name)
	if name == "" || r.cfg == nil {
		return config.HarnessConfig{}, false
	}
	profiles, _ := r.effectiveHarnesses()
	hc, ok := profiles[name]
	return hc, ok
}

func (r *Registry) SetEnabled(name string, enabled bool) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("harness name is required")
	}
	if r.cfg == nil {
		return fmt.Errorf("registry config is nil")
	}
	if r.cfg.Harnesses == nil {
		r.cfg.Harnesses = make(map[string]config.HarnessConfig)
	}
	hc, ok := r.cfg.Harnesses[name]
	if !ok {
		profiles, _ := r.effectiveHarnesses()
		if eff, exists := profiles[name]; exists {
			hc = eff
		} else {
			return fmt.Errorf("unknown harness %q", name)
		}
	}
	hc.Disabled = !enabled
	r.cfg.Harnesses[name] = hc
	r.clearModelCache(name)
	return r.cfg.Save()
}

func (r *Registry) UpsertProfile(name string, hc config.HarnessConfig) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("harness name is required")
	}
	if r.cfg == nil {
		return fmt.Errorf("registry config is nil")
	}
	if r.cfg.Harnesses == nil {
		r.cfg.Harnesses = make(map[string]config.HarnessConfig)
	}
	resolved := cloneHarnessConfig(hc)
	if adapter := strings.TrimSpace(resolved.Adapter); adapter != "" && adapter != name {
		defaults := config.DefaultConfig("")
		base, ok := r.cfg.Harnesses[adapter]
		if !ok {
			base, ok = defaults.Harnesses[adapter]
		}
		if ok {
			resolved = inheritAdapterDefaults(base, resolved)
		}
	}
	r.cfg.Harnesses[name] = resolved
	r.clearModelCache(name)
	return r.cfg.Save()
}

func (r *Registry) DetectLocal(ctx context.Context) []HarnessInfo {
	profiles, autoDetected := r.effectiveHarnesses()
	names := orderedProfileNames(profiles, true)
	out := make([]HarnessInfo, 0, len(names))
	for _, name := range names {
		hc := profiles[name]
		binary := binaryName(name, hc)
		_, err := r.runner.LookPath(binary)
		out = append(out, HarnessInfo{
			Name:         name,
			Adapter:      adapterName(name, hc),
			Binary:       binary,
			Installed:    err == nil,
			Enabled:      !hc.Disabled,
			AutoDetected: autoDetected[name],
			DefaultModel: hc.DefaultModel,
			Models:       cloneStrings(hc.Models),
			Efforts:      cloneStrings(hc.Efforts),
			Env:          cloneEnvMap(hc.Env),
		})
	}
	return out
}

func (r *Registry) DetectInstalledEnabled(ctx context.Context) []HarnessInfo {
	all := r.DetectLocal(ctx)
	out := make([]HarnessInfo, 0, len(all))
	for _, info := range all {
		if info.Installed && info.Enabled {
			out = append(out, info)
		}
	}
	return out
}

func (r *Registry) DetectRemote(ctx context.Context, sshTarget string) ([]HarnessInfo, error) {
	sshTarget = strings.TrimSpace(sshTarget)
	if sshTarget == "" {
		return nil, fmt.Errorf("ssh target is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	profiles, autoDetected := r.effectiveHarnesses()
	names := orderedProfileNames(profiles, false)
	if len(names) == 0 {
		return []HarnessInfo{}, nil
	}

	checks := make([]string, 0, len(names))
	for _, name := range names {
		hc := profiles[name]
		binary := binaryName(name, hc)
		checks = append(checks, fmt.Sprintf(
			"if command -v %s >/dev/null 2>&1; then printf '%%s=1\\n' %s; else printf '%%s=0\\n' %s; fi",
			shellQuote(binary),
			shellQuote(name),
			shellQuote(name),
		))
	}
	remoteScript := remotePathExport + "; " + strings.Join(checks, "; ")

	stdout, stderr, err := r.runner.Run(
		ctx,
		"",
		"ssh",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=5",
		sshTarget,
		"sh", "-lc", shellQuote(remoteScript),
	)
	if err != nil {
		errText := strings.TrimSpace(string(stderr))
		if errText != "" {
			return nil, fmt.Errorf("remote harness detection on %s failed: %w (%s)", sshTarget, err, errText)
		}
		return nil, fmt.Errorf("remote harness detection on %s failed: %w", sshTarget, err)
	}

	installedByName := make(map[string]bool, len(names))
	for _, line := range strings.Split(string(stdout), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		installedByName[strings.TrimSpace(key)] = strings.TrimSpace(val) == "1"
	}

	out := make([]HarnessInfo, 0, len(names))
	for _, name := range names {
		hc := profiles[name]
		out = append(out, HarnessInfo{
			Name:         name,
			Adapter:      adapterName(name, hc),
			Binary:       binaryName(name, hc),
			Installed:    installedByName[name],
			Enabled:      !hc.Disabled,
			AutoDetected: autoDetected[name],
			DefaultModel: hc.DefaultModel,
			Models:       cloneStrings(hc.Models),
			Efforts:      cloneStrings(hc.Efforts),
			Env:          cloneEnvMap(hc.Env),
		})
	}
	return out, nil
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
	base := dedupeStrings(hc.Models)
	if hc.Disabled {
		if len(base) == 0 {
			return []string{}
		}
		return base
	}
	if ctx == nil {
		ctx = context.Background()
	}

	if cached, hit := r.getCachedModels(harnessName); hit {
		return nonNilStrings(mergeUniqueStrings(base, cached))
	}

	binary := binaryName(harnessName, hc)
	adapter := adapterName(harnessName, hc)

	var discovered []string
	shouldCache := false

	switch adapter {
	case "agy":
		if _, err := r.runner.LookPath(binary); err == nil {
			discCtx, cancel := context.WithTimeout(ctx, discoverTimeout)
			stdout, _, runErr := r.runner.Run(discCtx, "", binary, "models")
			cancel()
			if runErr == nil {
				discovered = parseAgyModels(stdout)
				shouldCache = true
			}
		}
	case "pi":
		if _, err := r.runner.LookPath(binary); err == nil {
			discCtx, cancel := context.WithTimeout(ctx, discoverTimeout)
			stdout, _, runErr := r.runner.Run(discCtx, "", binary, "--list-models")
			cancel()
			if runErr == nil {
				discovered = parsePiModels(stdout)
				shouldCache = true
			}
		}
	case "opencode":
		if _, err := r.runner.LookPath(binary); err == nil {
			discCtx, cancel := context.WithTimeout(ctx, discoverTimeout)
			stdout, _, runErr := r.runner.Run(discCtx, "", binary, "models")
			cancel()
			if runErr == nil {
				discovered = parseOpencodeModels(stdout)
				shouldCache = true
			}
		}
	case "claude":
		discovered = discoverClaudeConfigModels(hc, r.resolveHomeDir())
		shouldCache = true
	case "codex":
		discovered = discoverCodexConfigModels(hc, r.resolveHomeDir())
		shouldCache = true
	default:
		return nonNilStrings(base)
	}

	if shouldCache {
		r.setCachedModels(harnessName, discovered)
	}
	return nonNilStrings(mergeUniqueStrings(base, discovered))
}

func (r *Registry) getCachedModels(harnessName string) ([]string, bool) {
	r.cacheMu.RLock()
	defer r.cacheMu.RUnlock()
	if r.modelCache == nil {
		return nil, false
	}
	entry, ok := r.modelCache[harnessName]
	if !ok || time.Since(entry.fetchedAt) >= modelCacheTTL {
		return nil, false
	}
	return cloneStrings(entry.models), true
}

func (r *Registry) setCachedModels(harnessName string, models []string) {
	r.cacheMu.Lock()
	defer r.cacheMu.Unlock()
	if r.modelCache == nil {
		r.modelCache = make(map[string]modelCacheEntry)
	}
	r.modelCache[harnessName] = modelCacheEntry{
		models:    cloneStrings(models),
		fetchedAt: time.Now(),
	}
}

func nonNilStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	return in
}

func effectiveModelFlag(modelName string) string {
	m := strings.TrimSpace(modelName)
	if m == "" || strings.EqualFold(m, "default") {
		return ""
	}
	return m
}

func expandHomePath(p, homeDir string) string {
	p = strings.TrimSpace(p)
	if p == "" || homeDir == "" {
		return p
	}
	if p == "~" {
		return homeDir
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(homeDir, strings.TrimPrefix(p, "~/"))
	}
	return p
}

func discoverClaudeConfigModels(hc config.HarnessConfig, homeDir string) []string {
	configDir := strings.TrimSpace(hc.Env["CLAUDE_CONFIG_DIR"])
	if configDir == "" {
		configDir = strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR"))
	}
	if configDir == "" && homeDir != "" {
		configDir = filepath.Join(homeDir, ".claude")
	}
	configDir = expandHomePath(configDir, homeDir)
	if configDir == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(configDir, "settings.json"))
	if err != nil {
		return nil
	}
	var settings struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil
	}
	m := effectiveModelFlag(settings.Model)
	if m == "" {
		return nil
	}
	return []string{m}
}

func discoverCodexConfigModels(hc config.HarnessConfig, homeDir string) []string {
	codexHome := strings.TrimSpace(hc.Env["CODEX_HOME"])
	if codexHome == "" {
		codexHome = strings.TrimSpace(os.Getenv("CODEX_HOME"))
	}
	if codexHome == "" && homeDir != "" {
		codexHome = filepath.Join(homeDir, ".codex")
	}
	codexHome = expandHomePath(codexHome, homeDir)
	if codexHome == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
	if err != nil {
		return nil
	}
	m := effectiveModelFlag(parseCodexConfigModel(data))
	if m == "" {
		return nil
	}
	return []string{m}
}

func parseCodexConfigModel(data []byte) string {
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			return ""
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) != "model" {
			continue
		}
		return parseTOMLStringValue(val)
	}
	return ""
}

func parseTOMLStringValue(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if s[0] == '"' {
		escaped := false
		for i := 1; i < len(s); i++ {
			if escaped {
				escaped = false
				continue
			}
			if s[i] == '\\' {
				escaped = true
				continue
			}
			if s[i] == '"' {
				if unq, err := strconv.Unquote(s[:i+1]); err == nil {
					return strings.TrimSpace(unq)
				}
				return strings.TrimSpace(s[1:i])
			}
		}
		return ""
	}
	if s[0] == '\'' {
		if end := strings.IndexByte(s[1:], '\''); end >= 0 {
			return strings.TrimSpace(s[1 : end+1])
		}
		return ""
	}
	if idx := strings.IndexByte(s, '#'); idx >= 0 {
		s = s[:idx]
	}
	return strings.TrimSpace(s)
}

func (r *Registry) BuildInteractiveCommand(harnessName string, modelName string, effort string, promptFilePath string) ([]string, error) {
	return r.BuildInteractiveCommandWithContract(harnessName, modelName, effort, "", promptFilePath, nil)
}

func (r *Registry) BuildInteractiveCommandWithContract(harnessName, modelName, effort, systemPromptFile, taskPromptFile string, env map[string]string) ([]string, error) {
	harnessName = strings.TrimSpace(harnessName)
	modelName = effectiveModelFlag(modelName)
	effort = strings.TrimSpace(effort)
	systemPromptFile = strings.TrimSpace(systemPromptFile)
	taskPromptFile = strings.TrimSpace(taskPromptFile)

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
	binary := binaryName(harnessName, hc)
	parts := []string{"exec", shellQuote(binary)}

	scriptSteps := []string{remotePathExport}
	scriptSteps = append(scriptSteps, buildEnvExports(hc.Env, env)...)

	switch adapter {
	case "claude":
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

func (r *Registry) BuildResumeCommand(harnessName string, modelName string, effort string, env map[string]string) ([]string, error) {
	harnessName = strings.TrimSpace(harnessName)
	modelName = effectiveModelFlag(modelName)
	effort = strings.TrimSpace(effort)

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
	binary := binaryName(harnessName, hc)
	parts := []string{"exec", shellQuote(binary)}

	switch adapter {
	case "claude":
		parts = append(parts, "--continue")
		if modelName != "" {
			parts = append(parts, "--model", shellQuote(modelName))
		}
		if effort != "" {
			parts = append(parts, "--effort", shellQuote(effort))
		}
		for _, extra := range hc.ExtraArgs {
			parts = append(parts, shellQuote(extra))
		}
	case "agy":
		parts = append(parts, "--continue")
		if modelName != "" {
			parts = append(parts, "--model", shellQuote(modelName))
		}
		if effort != "" {
			parts = append(parts, "--effort", shellQuote(effort))
		}
		for _, extra := range hc.ExtraArgs {
			parts = append(parts, shellQuote(extra))
		}
	case "codex":
		parts = append(parts, "resume", "--last")
		if modelName != "" {
			parts = append(parts, "-m", shellQuote(modelName))
		}
		for _, extra := range hc.ExtraArgs {
			parts = append(parts, shellQuote(extra))
		}
	case "pi":
		parts = append(parts, "--continue")
		if modelName != "" {
			parts = append(parts, "--model", shellQuote(modelName))
		}
		if effort != "" {
			parts = append(parts, "--thinking", shellQuote(effort))
		}
		for _, extra := range hc.ExtraArgs {
			parts = append(parts, shellQuote(extra))
		}
	default:
		for _, extra := range hc.ExtraArgs {
			parts = append(parts, shellQuote(extra))
		}
	}

	scriptSteps := []string{remotePathExport}
	scriptSteps = append(scriptSteps, buildEnvExports(hc.Env, env)...)
	scriptSteps = append(scriptSteps, strings.Join(parts, " "))
	return []string{"sh", "-lc", strings.Join(scriptSteps, " && ")}, nil
}

func buildCombinedPromptStep(systemPromptFile, taskPromptFile string) string {
	if systemPromptFile == "" {
		return fmt.Sprintf("PROMPT=$(cat %s)", shellQuotePath(taskPromptFile))
	}
	return fmt.Sprintf(
		`PROMPT=$(printf '%%s\n\n%%s' "$(cat %s)" "$(cat %s)")`,
		shellQuotePath(systemPromptFile),
		shellQuotePath(taskPromptFile),
	)
}

func buildEnvExports(baseEnv, extraEnv map[string]string) []string {
	if len(baseEnv) == 0 && len(extraEnv) == 0 {
		return nil
	}
	merged := make(map[string]string, len(baseEnv)+len(extraEnv))
	for k, v := range baseEnv {
		key := strings.TrimSpace(k)
		if key != "" {
			merged[key] = v
		}
	}
	for k, v := range extraEnv {
		key := strings.TrimSpace(k)
		if key != "" {
			merged[key] = v
		}
	}
	if len(merged) == 0 {
		return nil
	}
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, fmt.Sprintf("export %s=%s", k, shellQuoteEnvValue(merged[k])))
	}
	return out
}

func orderedProfileNames(profiles map[string]config.HarnessConfig, includeDisabled bool) []string {
	if len(profiles) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(profiles))
	out := make([]string, 0, len(profiles))
	for _, name := range knownHarnessOrder {
		hc, ok := profiles[name]
		if !ok {
			seen[name] = true
			continue
		}
		seen[name] = true
		if hc.Disabled && !includeDisabled {
			continue
		}
		out = append(out, name)
	}
	extras := make([]string, 0)
	for name, hc := range profiles {
		if seen[name] {
			continue
		}
		if hc.Disabled && !includeDisabled {
			continue
		}
		extras = append(extras, name)
	}
	sort.Strings(extras)
	out = append(out, extras...)
	return out
}

func adapterName(name string, hc config.HarnessConfig) string {
	if a := strings.TrimSpace(hc.Adapter); a != "" {
		return a
	}
	return name
}

func binaryName(name string, hc config.HarnessConfig) string {
	if b := strings.TrimSpace(hc.Binary); b != "" {
		return b
	}
	if a := strings.TrimSpace(hc.Adapter); a != "" {
		return a
	}
	return name
}

func cloneHarnessConfig(hc config.HarnessConfig) config.HarnessConfig {
	return config.HarnessConfig{
		Adapter:      hc.Adapter,
		Binary:       hc.Binary,
		DefaultModel: hc.DefaultModel,
		Models:       cloneStrings(hc.Models),
		Efforts:      cloneStrings(hc.Efforts),
		ExtraArgs:    cloneStrings(hc.ExtraArgs),
		Env:          cloneEnvMap(hc.Env),
		Disabled:     hc.Disabled,
	}
}

func mergeHarnessOverride(base, override config.HarnessConfig) config.HarnessConfig {
	out := cloneHarnessConfig(base)
	if override.Adapter != "" {
		out.Adapter = override.Adapter
	}
	if override.Binary != "" {
		out.Binary = override.Binary
	}
	if override.DefaultModel != "" {
		out.DefaultModel = override.DefaultModel
	}
	if len(override.Models) > 0 {
		out.Models = cloneStrings(override.Models)
	}
	if len(override.Efforts) > 0 {
		out.Efforts = cloneStrings(override.Efforts)
	}
	if len(override.ExtraArgs) > 0 {
		out.ExtraArgs = cloneStrings(override.ExtraArgs)
	}
	if len(override.Env) > 0 {
		if out.Env == nil {
			out.Env = make(map[string]string, len(override.Env))
		}
		for k, v := range override.Env {
			out.Env[k] = v
		}
	}
	out.Disabled = override.Disabled
	return out
}

func inheritAdapterDefaults(base, profile config.HarnessConfig) config.HarnessConfig {
	out := cloneHarnessConfig(profile)
	if out.Binary == "" {
		out.Binary = base.Binary
	}
	if out.DefaultModel == "" {
		out.DefaultModel = base.DefaultModel
	}
	if len(out.Models) == 0 {
		out.Models = cloneStrings(base.Models)
	}
	if len(out.Efforts) == 0 {
		out.Efforts = cloneStrings(base.Efforts)
	}
	return out
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func shellQuotePath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "~" {
		return `"$HOME"`
	}
	if strings.HasPrefix(trimmed, "~/") {
		rest := strings.TrimPrefix(trimmed, "~/")
		return `"$HOME/"` + shellQuote(rest)
	}
	return shellQuote(trimmed)
}

func shellQuoteEnvValue(v string) string {
	if v == "~" {
		return `"$HOME"`
	}
	if strings.HasPrefix(v, "~/") {
		rest := strings.TrimPrefix(v, "~/")
		return `"$HOME/"` + shellQuote(rest)
	}
	return shellQuote(v)
}

func cloneStrings(src []string) []string {
	if src == nil {
		return nil
	}
	out := make([]string, len(src))
	copy(out, src)
	return out
}

func cloneEnvMap(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func dedupeStrings(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

func mergeUniqueStrings(base, extra []string) []string {
	seen := make(map[string]bool, len(base)+len(extra))
	out := make([]string, 0, len(base)+len(extra))
	for _, item := range base {
		item = strings.TrimSpace(item)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	for _, item := range extra {
		item = strings.TrimSpace(item)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

func stripANSI(s string) string {
	return ansiPattern.ReplaceAllString(s, "")
}

func isSeparatorLine(s string) bool {
	if s == "" {
		return true
	}
	for _, r := range s {
		switch r {
		case '-', '=', '_', '─', '━', ' ', '\t':
		default:
			return false
		}
	}
	return true
}

func isStatusOrWarningLine(lower string) bool {
	if strings.HasSuffix(lower, "...") {
		return true
	}
	for _, prefix := range []string{
		"fetching ",
		"loading ",
		"warning:",
		"error:",
		"note:",
		"info:",
		"no models",
		"available models",
		"using ",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func parseAgyModels(data []byte) []string {
	var out []string
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(stripANSI(rawLine))
		if line == "" || isSeparatorLine(line) {
			continue
		}
		if isStatusOrWarningLine(strings.ToLower(line)) {
			continue
		}
		var candidate string
		if before, _, hasTab := strings.Cut(line, "\t"); hasTab {
			candidate = strings.TrimSpace(before)
		} else {
			fields := strings.Fields(line)
			if len(fields) == 0 {
				continue
			}
			candidate = fields[0]
			if (candidate == "-" || candidate == "*") && len(fields) >= 2 {
				candidate = fields[1]
			}
		}
		candidate = strings.Trim(candidate, ",;:")
		if candidate == "" || strings.ContainsAny(candidate, " \t") || isSeparatorLine(candidate) {
			continue
		}
		lower := strings.ToLower(candidate)
		if lower == "id" || lower == "model" || lower == "models" || lower == "name" || lower == "available" || lower == "provider" {
			continue
		}
		out = append(out, candidate)
	}
	return dedupeStrings(out)
}

func parsePiModels(data []byte) []string {
	var out []string
	providerCol := -1
	modelCol := -1
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(stripANSI(rawLine))
		if line == "" || isSeparatorLine(line) {
			continue
		}
		if isStatusOrWarningLine(strings.ToLower(line)) {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if strings.EqualFold(fields[0], "provider") && len(fields) >= 2 {
			providerCol = 0
			modelCol = 1
			for i, f := range fields {
				if strings.EqualFold(f, "model") {
					modelCol = i
					break
				}
			}
			continue
		}
		if strings.EqualFold(fields[0], "model") {
			providerCol = -1
			modelCol = 0
			continue
		}

		var candidate string
		switch {
		case providerCol >= 0 && modelCol >= 0:
			if len(fields) <= providerCol || len(fields) <= modelCol {
				continue
			}
			prov := strings.Trim(fields[providerCol], ",;:")
			mod := strings.Trim(fields[modelCol], ",;:")
			if prov == "" || mod == "" || isSeparatorLine(prov) || isSeparatorLine(mod) {
				continue
			}
			if strings.EqualFold(prov, "provider") || strings.EqualFold(mod, "model") {
				continue
			}
			if strings.Contains(mod, "/") {
				candidate = mod
			} else {
				candidate = prov + "/" + mod
			}
		case modelCol >= 0:
			if len(fields) <= modelCol {
				continue
			}
			candidate = fields[modelCol]
		case len(fields) == 1:
			candidate = fields[0]
		case (fields[0] == "-" || fields[0] == "*") && len(fields) >= 2:
			candidate = fields[1]
		case len(fields) >= 4:
			prov := strings.Trim(fields[0], ",;:")
			mod := strings.Trim(fields[1], ",;:")
			if prov != "" && mod != "" && !strings.Contains(mod, "/") {
				candidate = prov + "/" + mod
			} else {
				candidate = mod
			}
		default:
			candidate = fields[0]
		}

		candidate = strings.Trim(candidate, ",;:")
		if candidate == "" || isSeparatorLine(candidate) {
			continue
		}
		if strings.EqualFold(candidate, "model") || strings.EqualFold(candidate, "provider") {
			continue
		}
		out = append(out, candidate)
	}
	return dedupeStrings(out)
}

func parseOpencodeModels(data []byte) []string {
	var out []string
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(stripANSI(rawLine))
		if line == "" || isSeparatorLine(line) {
			continue
		}
		if isStatusOrWarningLine(strings.ToLower(line)) {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		candidate := fields[0]
		if (candidate == "-" || candidate == "*") && len(fields) >= 2 {
			candidate = fields[1]
		}
		candidate = strings.Trim(candidate, ",;:")
		if candidate == "" || isSeparatorLine(candidate) {
			continue
		}
		lower := strings.ToLower(candidate)
		if lower == "id" || lower == "model" || lower == "models" || lower == "name" || lower == "available" || lower == "provider" {
			continue
		}
		out = append(out, candidate)
	}
	return dedupeStrings(out)
}
