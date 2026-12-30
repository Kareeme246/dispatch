package config

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
	"gopkg.in/yaml.v3"
)

type Thresholds struct {
	MaxCPUPct          float64  `yaml:"max_cpu_pct" json:"max_cpu_pct"`
	MaxMemPct          float64  `yaml:"max_mem_pct" json:"max_mem_pct"`
	DisallowedVerdicts []string `yaml:"disallowed_verdicts" json:"disallowed_verdicts"`
}

type SchedulerConfig struct {
	PollInterval         string         `yaml:"poll_interval" json:"poll_interval"`
	StatusPollInterval   string         `yaml:"status_poll_interval" json:"status_poll_interval"`
	MaxConcurrentPerHost int            `yaml:"max_concurrent_per_host" json:"max_concurrent_per_host"`
	HostLimits           map[string]int `yaml:"host_limits,omitempty" json:"host_limits,omitempty"`
	AllowBusyForCritical bool           `yaml:"allow_busy_for_critical" json:"allow_busy_for_critical"`
	Thresholds           Thresholds     `yaml:"thresholds" json:"thresholds"`
}

func (s SchedulerConfig) PollDuration() time.Duration {
	d, err := time.ParseDuration(s.PollInterval)
	if err != nil || d <= 0 {
		return 15 * time.Second
	}
	return d
}

func (s SchedulerConfig) StatusPollDuration() time.Duration {
	d, err := time.ParseDuration(s.StatusPollInterval)
	if err != nil || d <= 0 {
		return 3 * time.Second
	}
	return d
}

type HostConfig struct {
	Alias        string `yaml:"alias" json:"alias"`
	Transport    string `yaml:"transport,omitempty" json:"transport,omitempty"`
	SSH          string `yaml:"ssh,omitempty" json:"ssh,omitempty"`
	RexHost      string `yaml:"rex_host,omitempty" json:"rex_host,omitempty"`
	ResourceHost string `yaml:"resource_host,omitempty" json:"resource_host,omitempty"`
	ProjectsRoot string `yaml:"projects_root,omitempty" json:"projects_root,omitempty"`
	Server       bool   `yaml:"server,omitempty" json:"server,omitempty"`
	Socket       string `yaml:"socket,omitempty" json:"socket,omitempty"`
}

type HarnessConfig struct {
	Adapter      string            `yaml:"adapter,omitempty" json:"adapter,omitempty"`
	Binary       string            `yaml:"binary,omitempty" json:"binary,omitempty"`
	DefaultModel string            `yaml:"default_model,omitempty" json:"default_model,omitempty"`
	Models       []string          `yaml:"models,omitempty" json:"models,omitempty"`
	Efforts      []string          `yaml:"efforts,omitempty" json:"efforts,omitempty"`
	ExtraArgs    []string          `yaml:"extra_args,omitempty" json:"extra_args,omitempty"`
	Env          map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
	Approval     ApprovalConfig    `yaml:"approval,omitempty" json:"approval,omitzero"`
	Disabled     bool              `yaml:"disabled,omitempty" json:"disabled,omitempty"`
}

type ApprovalConfig struct {
	Approve  []string `yaml:"approve,omitempty" json:"approve,omitempty"`
	Deny     []string `yaml:"deny,omitempty" json:"deny,omitempty"`
	Disabled bool     `yaml:"disabled,omitempty" json:"disabled,omitempty"`
}

func (a ApprovalConfig) Merge(over ApprovalConfig) ApprovalConfig {
	if len(over.Approve) > 0 {
		a.Approve = over.Approve
	}
	if len(over.Deny) > 0 {
		a.Deny = over.Deny
	}
	a.Disabled = a.Disabled || over.Disabled
	return a
}

type HookConfig struct {
	Name        string `yaml:"name" json:"name"`
	Label       string `yaml:"label" json:"label"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
	Prompt      string `yaml:"prompt" json:"prompt"`
	OnComplete  string `yaml:"on_complete,omitempty" json:"on_complete,omitempty"`
}

type HooksConfig struct {
	DefaultDesign    string            `yaml:"default_design" json:"default_design"`
	DefaultReview    string            `yaml:"default_review" json:"default_review"`
	DefaultMerge     model.MergePolicy `yaml:"default_merge" json:"default_merge"`
	SplitReviewBlock bool              `yaml:"split_review_block,omitempty" json:"split_review_block,omitempty"`
	Design           []HookConfig      `yaml:"design,omitempty" json:"design,omitempty"`
	Review           []HookConfig      `yaml:"review,omitempty" json:"review,omitempty"`

	LegacyDefaultDelivery string       `yaml:"default_delivery,omitempty" json:"-"`
	LegacyDelivery        []HookConfig `yaml:"delivery,omitempty" json:"-"`
}

const (
	LinearAPIKeyEnv            = "LINEAR_API_KEY"
	LinearOAuthClientIDEnv     = "LINEAR_OAUTH_CLIENT_ID"
	DefaultLinearOAuthRedirect = "http://127.0.0.1:42819/callback"
)

type LinearConfig struct {
	APIKey           string `yaml:"api_key,omitempty" json:"-"`
	APIURL           string `yaml:"api_url,omitempty" json:"api_url,omitempty"`
	OAuthClientID    string `yaml:"oauth_client_id,omitempty" json:"oauth_client_id,omitempty"`
	OAuthRedirectURI string `yaml:"oauth_redirect_uri,omitempty" json:"oauth_redirect_uri,omitempty"`
}

type ConnectorConfig struct {
	Command string            `yaml:"command" json:"command"`
	Args    []string          `yaml:"args,omitempty" json:"args,omitempty"`
	Env     map[string]string `yaml:"env,omitempty" json:"-"`
	PassEnv []string          `yaml:"pass_env,omitempty" json:"pass_env,omitempty"`
	Timeout string            `yaml:"timeout,omitempty" json:"timeout,omitempty"`
}

func (c ConnectorConfig) TimeoutDuration() time.Duration {
	d, err := time.ParseDuration(strings.TrimSpace(c.Timeout))
	if err != nil || d <= 0 {
		return 30 * time.Second
	}
	return d
}

type RecoveryConfig struct {
	DisconnectTimeout string `yaml:"disconnect_timeout,omitempty" json:"disconnect_timeout,omitempty"`
	WakeGrace         string `yaml:"wake_grace,omitempty" json:"wake_grace,omitempty"`
}

func (r RecoveryConfig) DisconnectTimeoutDuration() time.Duration {
	d, err := time.ParseDuration(strings.TrimSpace(r.DisconnectTimeout))
	if err != nil || d <= 0 {
		return 5 * time.Minute
	}
	return d
}

func (r RecoveryConfig) WakeGraceDuration() time.Duration {
	d, err := time.ParseDuration(strings.TrimSpace(r.WakeGrace))
	if err != nil || d <= 0 {
		return 15 * time.Second
	}
	return d
}

const (
	IssueMetaBadge = "badge"
	IssueMetaLabel = "label"
)

type UIConfig struct {
	IssueMetaStyle string `yaml:"issue_meta_style,omitempty" json:"issue_meta_style,omitempty"`
}

type DispatchDefaultsConfig struct {
	Task       model.TaskType     `yaml:"task,omitempty" json:"task,omitempty"`
	Harness    string             `yaml:"harness,omitempty" json:"harness,omitempty"`
	Model      string             `yaml:"model,omitempty" json:"model,omitempty"`
	Effort     string             `yaml:"effort,omitempty" json:"effort,omitempty"`
	Subagents  model.SubagentTier `yaml:"subagents,omitempty" json:"subagents,omitempty"`
	TargetHost string             `yaml:"target_host,omitempty" json:"target_host,omitempty"`
	Priority   model.Priority     `yaml:"priority,omitempty" json:"priority,omitempty"`
}

type Config struct {
	BaseDir             string                     `yaml:"-" json:"base_dir"`
	AppVersion          string                     `yaml:"-" json:"-"`
	AppCommit           string                     `yaml:"-" json:"-"`
	AppDate             string                     `yaml:"-" json:"-"`
	Role                string                     `yaml:"role,omitempty" json:"role,omitempty"`
	PairedMaster        string                     `yaml:"paired_master,omitempty" json:"paired_master,omitempty"`
	MaxRuns             *int                       `yaml:"max_runs,omitempty" json:"max_runs,omitempty"`
	Theme               string                     `yaml:"theme,omitempty" json:"theme,omitempty"`
	OnboardingCompleted bool                       `yaml:"onboarding_completed,omitempty" json:"onboarding_completed,omitempty"`
	Updates             UpdatesConfig              `yaml:"updates,omitempty" json:"updates,omitempty"`
	Scheduler           SchedulerConfig            `yaml:"scheduler" json:"scheduler"`
	Recovery            RecoveryConfig             `yaml:"recovery,omitempty" json:"recovery,omitempty"`
	Hosts               []HostConfig               `yaml:"hosts,omitempty" json:"hosts,omitempty"`
	Harnesses           map[string]HarnessConfig   `yaml:"harnesses,omitempty" json:"harnesses,omitempty"`
	Hooks               HooksConfig                `yaml:"hooks" json:"hooks"`
	Linear              LinearConfig               `yaml:"linear,omitempty" json:"linear,omitempty"`
	UI                  UIConfig                   `yaml:"ui,omitempty" json:"ui,omitempty"`
	Connectors          map[string]ConnectorConfig `yaml:"connectors,omitempty" json:"connectors,omitempty"`
	Sandbox             SandboxConfig              `yaml:"sandbox,omitempty" json:"sandbox,omitzero"`
	Defaults            DispatchDefaultsConfig     `yaml:"defaults,omitempty" json:"defaults,omitzero"`
}

func DefaultBaseDir() string {
	if env := strings.TrimSpace(os.Getenv("DISPATCH_HOME")); env != "" {
		return env
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".dispatch"
	}
	return filepath.Join(home, ".dispatch")
}

func (c *Config) ThemesDir() string {
	if c == nil || strings.TrimSpace(c.BaseDir) == "" {
		return filepath.Join(DefaultBaseDir(), "themes")
	}
	return filepath.Join(c.BaseDir, "themes")
}

func DefaultConfig(baseDir string) *Config {
	if baseDir == "" {
		baseDir = DefaultBaseDir()
	}
	return &Config{
		BaseDir: baseDir,
		Scheduler: SchedulerConfig{
			PollInterval:         "15s",
			StatusPollInterval:   "3s",
			MaxConcurrentPerHost: 3,
			AllowBusyForCritical: true,
			Thresholds: Thresholds{
				MaxCPUPct:          80,
				MaxMemPct:          85,
				DisallowedVerdicts: []string{"saturated", "unreachable"},
			},
		},
		Sandbox: SandboxConfig{Provider: model.SandboxNone},
		Recovery: RecoveryConfig{
			DisconnectTimeout: "5m",
			WakeGrace:         "15s",
		},
		Harnesses: map[string]HarnessConfig{
			"claude": {
				Binary:  "claude",
				Efforts: []string{"low", "medium", "high", "max"},
			},
			"agy": {
				Binary:  "agy",
				Efforts: []string{"none", "low", "medium", "high", "xhigh", "max"},
			},
			"codex": {
				Binary:  "codex",
				Efforts: []string{"low", "medium", "high", "xhigh"},
			},
			"pi": {
				Binary:  "pi",
				Efforts: []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"},
			},
			"opencode": {
				Binary:  "opencode",
				Efforts: []string{"low", "medium", "high"},
			},
		},
		Hooks: HooksConfig{
			DefaultDesign: "lavish-axi",
			DefaultReview: model.ReviewAdversarial,
			DefaultMerge:  model.MergeYolo,
			Design: []HookConfig{
				{
					Name:        "lavish-axi",
					Label:       "Lavish Board (lavish-axi)",
					Description: "Interactive HTML design board reviewed via lavish-axi",
					Prompt:      "Load and follow the `lavish-axi` skill to build and iterate on an interactive HTML design board with the user. Save the board inside `$DISPATCH_ARTIFACT_DIR` ({{ARTIFACT_DIR}}), write the live Lavish session URL to `$DISPATCH_ARTIFACT_DIR/board-url.txt`, and write a concise `design-summary.md` into `$DISPATCH_ARTIFACT_DIR` once the design is approved.",
				},
				{
					Name:        "native-plan",
					Label:       "Native Plan (Harness Planning Mode)",
					Description: "Use the agent's built-in planning workflow and wait for user approval in the session",
					Prompt:      "Use your native planning mode/workflow to research the codebase and produce a thorough implementation plan for the user. Stop and wait for explicit user approval in this session, then save the finalized plan as `plan.md` inside `$DISPATCH_ARTIFACT_DIR` ({{ARTIFACT_DIR}}).",
				},
			},
			Review: defaultReviewHooks(),
		},
	}
}

func (c *Config) ConfigPath() string {
	return filepath.Join(c.BaseDir, "config.yaml")
}

func (c *Config) StatePath() string {
	return filepath.Join(c.BaseDir, "state.json")
}

func (c *Config) DBPath() string {
	return c.StatePath()
}

func (c *Config) SocketPath() string {
	return filepath.Join(c.BaseDir, "daemon.sock")
}

func (c *Config) PIDPath() string {
	return filepath.Join(c.BaseDir, "daemon.pid")
}

func (c *Config) LockPath() string {
	return filepath.Join(c.BaseDir, "daemon.lock")
}

func (c *Config) RunsDir() string {
	return filepath.Join(c.BaseDir, "runs")
}

func (c *Config) ModelCachePath() string {
	return filepath.Join(c.BaseDir, "cache", "models.json")
}

func (c *Config) LinearOAuthTokenPath() string {
	return filepath.Join(c.BaseDir, "linear-oauth.json")
}

func (c *Config) EnsureDirs() error {
	if err := os.MkdirAll(c.BaseDir, 0o755); err != nil {
		return err
	}
	return os.MkdirAll(c.RunsDir(), 0o755)
}

func Load(baseDir string) (*Config, error) {
	cfg := DefaultConfig(baseDir)
	if err := cfg.EnsureDirs(); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(cfg.ConfigPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if saveErr := cfg.Save(); saveErr != nil {
				return nil, saveErr
			}
			return cfg, nil
		}
		return nil, err
	}
	var userCfg Config
	if err := yaml.Unmarshal(data, &userCfg); err != nil {
		return nil, err
	}
	mergeConfig(cfg, &userCfg)
	if err := cfg.mergeReviewHooks(userCfg.Hooks); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (c *Config) Save() error {
	if err := c.EnsureDirs(); err != nil {
		return err
	}
	data, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	return writeFileAtomic(c.ConfigPath(), data)
}

func mergeConfig(dst, src *Config) {
	dst.Role, dst.PairedMaster, dst.MaxRuns = src.Role, src.PairedMaster, src.MaxRuns
	dst.Sandbox = src.Sandbox
	if dst.Sandbox.Provider == "" {
		dst.Sandbox.Provider = model.SandboxNone
	}
	if src.OnboardingCompleted {
		dst.OnboardingCompleted = true
	}
	if src.Updates.Check != nil {
		v := *src.Updates.Check
		dst.Updates.Check = &v
	}
	if src.Scheduler.PollInterval != "" {
		dst.Scheduler.PollInterval = src.Scheduler.PollInterval
	}
	if src.Scheduler.StatusPollInterval != "" {
		dst.Scheduler.StatusPollInterval = src.Scheduler.StatusPollInterval
	}
	if src.Scheduler.MaxConcurrentPerHost > 0 {
		dst.Scheduler.MaxConcurrentPerHost = src.Scheduler.MaxConcurrentPerHost
	}
	if len(src.Scheduler.HostLimits) > 0 {
		dst.Scheduler.HostLimits = maps.Clone(src.Scheduler.HostLimits)
	}
	if src.Scheduler.Thresholds.MaxCPUPct > 0 {
		dst.Scheduler.Thresholds.MaxCPUPct = src.Scheduler.Thresholds.MaxCPUPct
	}
	if src.Scheduler.Thresholds.MaxMemPct > 0 {
		dst.Scheduler.Thresholds.MaxMemPct = src.Scheduler.Thresholds.MaxMemPct
	}
	if len(src.Scheduler.Thresholds.DisallowedVerdicts) > 0 {
		dst.Scheduler.Thresholds.DisallowedVerdicts = src.Scheduler.Thresholds.DisallowedVerdicts
	}
	if strings.TrimSpace(src.Recovery.DisconnectTimeout) != "" {
		dst.Recovery.DisconnectTimeout = strings.TrimSpace(src.Recovery.DisconnectTimeout)
	}
	if strings.TrimSpace(src.Recovery.WakeGrace) != "" {
		dst.Recovery.WakeGrace = strings.TrimSpace(src.Recovery.WakeGrace)
	}
	if len(src.Hosts) > 0 {
		dst.Hosts = src.Hosts
	}
	if src.Defaults.Task != "" {
		dst.Defaults.Task = src.Defaults.Task
	}
	if src.Defaults.Harness != "" {
		dst.Defaults.Harness = src.Defaults.Harness
	}
	if src.Defaults.Model != "" {
		dst.Defaults.Model = src.Defaults.Model
	}
	if src.Defaults.Effort != "" {
		dst.Defaults.Effort = src.Defaults.Effort
	}
	if src.Defaults.Subagents != "" {
		dst.Defaults.Subagents = src.Defaults.Subagents
	}
	if src.Defaults.TargetHost != "" {
		dst.Defaults.TargetHost = src.Defaults.TargetHost
	}
	if src.Defaults.Priority != "" {
		dst.Defaults.Priority = src.Defaults.Priority
	}
	for k, v := range src.Harnesses {
		existing := dst.Harnesses[k]
		if v.Adapter != "" {
			existing.Adapter = v.Adapter
		}
		if v.Binary != "" {
			existing.Binary = v.Binary
		}
		if v.DefaultModel != "" {
			existing.DefaultModel = v.DefaultModel
		}
		if len(v.Models) > 0 {
			existing.Models = v.Models
		}
		if len(v.Efforts) > 0 {
			existing.Efforts = v.Efforts
		}
		if len(v.ExtraArgs) > 0 {
			existing.ExtraArgs = v.ExtraArgs
		}
		if len(v.Env) > 0 {
			if existing.Env == nil {
				existing.Env = make(map[string]string, len(v.Env))
			}
			for ek, ev := range v.Env {
				existing.Env[ek] = ev
			}
		}
		existing.Approval = existing.Approval.Merge(v.Approval)
		existing.Disabled = v.Disabled
		dst.Harnesses[k] = existing
	}
	if src.Hooks.DefaultDesign != "" {
		dst.Hooks.DefaultDesign = src.Hooks.DefaultDesign
	}
	if src.Hooks.SplitReviewBlock {
		dst.Hooks.SplitReviewBlock = true
	}
	if len(src.Hooks.Design) > 0 {
		dst.Hooks.Design = mergeHooks(dst.Hooks.Design, src.Hooks.Design)
	}
	if src.Linear.APIKey != "" {
		dst.Linear.APIKey = src.Linear.APIKey
	}
	if src.Linear.APIURL != "" {
		dst.Linear.APIURL = src.Linear.APIURL
	}
	if src.Linear.OAuthClientID != "" {
		dst.Linear.OAuthClientID = src.Linear.OAuthClientID
	}
	if src.Linear.OAuthRedirectURI != "" {
		dst.Linear.OAuthRedirectURI = src.Linear.OAuthRedirectURI
	}
	if src.UI.IssueMetaStyle != "" {
		dst.UI.IssueMetaStyle = src.UI.IssueMetaStyle
	}
	if src.Theme != "" {
		dst.Theme = src.Theme
	}
	if len(src.Connectors) > 0 {
		dst.Connectors = make(map[string]ConnectorConfig, len(src.Connectors))
		for name, c := range src.Connectors {
			dst.Connectors[strings.ToLower(strings.TrimSpace(name))] = c
		}
	}
}

func (c *Config) LinearAPIKey() (key string, origin string) {
	if env := strings.TrimSpace(os.Getenv(LinearAPIKeyEnv)); env != "" {
		return env, LinearAPIKeyEnv
	}
	if fromFile := strings.TrimSpace(c.Linear.APIKey); fromFile != "" {
		return fromFile, "linear.api_key"
	}
	return "", ""
}

func (c *Config) LinearOAuthClientID() (id string, origin string) {
	if env := strings.TrimSpace(os.Getenv(LinearOAuthClientIDEnv)); env != "" {
		return env, LinearOAuthClientIDEnv
	}
	if fromFile := strings.TrimSpace(c.Linear.OAuthClientID); fromFile != "" {
		return fromFile, "linear.oauth_client_id"
	}
	return "", ""
}

func (c *Config) LinearOAuthRedirectURI() string {
	if raw := strings.TrimSpace(c.Linear.OAuthRedirectURI); raw != "" {
		return raw
	}
	return DefaultLinearOAuthRedirect
}

func mergeHooks(defaults, overrides []HookConfig) []HookConfig {
	out := make([]HookConfig, 0, len(defaults)+len(overrides))
	idxByName := make(map[string]int, len(defaults))
	for _, h := range defaults {
		idxByName[h.Name] = len(out)
		out = append(out, h)
	}
	for _, h := range overrides {
		if idx, ok := idxByName[h.Name]; ok {
			out[idx] = h
		} else {
			idxByName[h.Name] = len(out)
			out = append(out, h)
		}
	}
	return out
}

func (c *Config) FindDesignHook(name string) (HookConfig, bool) {
	if name == "" {
		name = c.Hooks.DefaultDesign
	}
	for _, h := range c.Hooks.Design {
		if h.Name == name {
			return h, true
		}
	}
	return HookConfig{}, false
}
