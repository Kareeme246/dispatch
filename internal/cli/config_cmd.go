package cli

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/spf13/cobra"
)

func (a *app) newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "config",
		Short:   "Inspect and update dispatch workflow settings",
		Example: "dispatch config show\ndispatch config set hooks.split_review_block true",
		Args:    groupArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a.renderHelp(cmd)
			return nil
		},
	}

	showCmd := &cobra.Command{
		Use:     "show",
		Short:   "Show current dispatch configuration settings",
		Example: "dispatch config show\ndispatch config show --json",
		Args:    exactArgs(0, "dispatch config show accepts no positional arguments", "Run 'dispatch config show'"),
		RunE: func(_ *cobra.Command, _ []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			payload := map[string]any{
				"config_path":                 a.cfg.ConfigPath(),
				"hooks.default_design":        a.cfg.Hooks.DefaultDesign,
				"hooks.default_review":        a.cfg.Hooks.DefaultReview,
				"hooks.default_merge":         a.cfg.Hooks.DefaultMerge,
				"hooks.split_review_block":    a.cfg.Hooks.SplitReviewBlock,
				"recovery.disconnect_timeout": a.cfg.Recovery.DisconnectTimeoutDuration().String(),
				"recovery.wake_grace":         a.cfg.Recovery.WakeGraceDuration().String(),
				maxConcurrentKey:              a.cfg.Scheduler.MaxConcurrentPerHost,
				"scheduler.host_limits":       a.cfg.Scheduler.HostLimits,
				"updates.check":               a.cfg.Updates.CheckEnabled(),
				sandboxProviderKey:            string(a.cfg.Sandbox.Provider),
				"sandbox.max_vms":             a.cfg.Sandbox.TartMaxVMs(a.cfg.IsServer()),
				"sandbox.tart_base_image":     a.cfg.Sandbox.TartBase(),
			}
			doc := axi.NewDoc().Object("config", [][2]any{
				{"config_path", axi.CollapseHome(a.cfg.ConfigPath())},
				{"hooks.default_design", a.cfg.Hooks.DefaultDesign},
				{"hooks.default_review", a.cfg.Hooks.DefaultReview},
				{"hooks.default_merge", string(a.cfg.Hooks.DefaultMerge)},
				{"hooks.split_review_block", a.cfg.Hooks.SplitReviewBlock},
				{"recovery.disconnect_timeout", a.cfg.Recovery.DisconnectTimeoutDuration().String()},
				{"recovery.wake_grace", a.cfg.Recovery.WakeGraceDuration().String()},
				{maxConcurrentKey, a.cfg.Scheduler.MaxConcurrentPerHost},
				{"scheduler.host_limits", hostLimitsText(a.cfg.Scheduler.HostLimits)},
				{"updates.check", a.cfg.Updates.CheckEnabled()},
				{sandboxProviderKey, string(a.cfg.Sandbox.Provider)},
				{"sandbox.max_vms", a.cfg.Sandbox.TartMaxVMs(a.cfg.IsServer())},
				{"sandbox.tart_base_image", a.cfg.Sandbox.TartBase()},
			}).Help(
				"Run 'dispatch config set hooks.split_review_block true' to start review pipelines in a split Rex block",
				"Run 'dispatch config set recovery.disconnect_timeout 5m' to change how long Rex may be away before a run asks for attention",
				"Run 'dispatch config set updates.check false' to disable automatic update checks",
			)
			return a.writeOutput(payload, doc)
		},
	}

	var force bool
	setCmd := &cobra.Command{
		Use:     "set <key> <value>",
		Short:   "Update a dispatch setting in ~/.dispatch/config.yaml",
		Example: "dispatch config set hooks.split_review_block true\ndispatch config set hooks.default_merge human",
		Args: exactArgs(2, "missing required arguments <key> <value>",
			"Run 'dispatch config set hooks.split_review_block true'",
			"Run 'dispatch config show' to inspect current settings",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			key := strings.ToLower(strings.TrimSpace(args[0]))
			val := strings.TrimSpace(args[1])
			if host, perHost := strings.CutPrefix(key, hostLimitPrefix); perHost {
				if state, isServer, err := a.setServerLimit(cmd.Context(), host, val); isServer {
					if err != nil {
						return err
					}
					payload := map[string]any{"key": key, "value": state.MaxRuns, "server": host}
					doc := axi.NewDoc().Object("config", [][2]any{{"key", key}, {"value", state.MaxRuns}, {"server", host}}).
						Help("Run 'dispatch server ls' to see its slots")
					return a.writeOutput(payload, doc)
				}
			}

			var normalized any
			var apply func(*config.Config)
			switch key {
			case "hooks.split_review_block":
				parsed, err := strconv.ParseBool(strings.ToLower(val))
				if err != nil {
					return usageError(
						fmt.Sprintf("invalid boolean value %q for %s (valid: true, false)", val, key),
						"Run 'dispatch config set hooks.split_review_block true'",
						"Run 'dispatch config set hooks.split_review_block false'",
					)
				}
				apply = func(c *config.Config) { c.Hooks.SplitReviewBlock = parsed }
				normalized = parsed
			case "hooks.default_review", "hooks.default_merge", "hooks.default_delivery":
				if err := a.setDefaultDelivery(key, val); err != nil {
					return err
				}
				review, merge := a.cfg.Hooks.DefaultReview, a.cfg.Hooks.DefaultMerge
				apply = func(c *config.Config) { c.Hooks.DefaultReview, c.Hooks.DefaultMerge = review, merge }
				normalized = val
			case "hooks.default_design":
				if _, ok := a.cfg.FindDesignHook(val); !ok {
					return usageError(
						fmt.Sprintf("invalid design hook %q (valid: %s)", val, strings.Join(a.designHookNames(), ", ")),
						"Run 'dispatch config show' to inspect current settings",
					)
				}
				apply = func(c *config.Config) { c.Hooks.DefaultDesign = val }
				normalized = val
			case "recovery.disconnect_timeout":
				dur, err := time.ParseDuration(val)
				if err != nil || dur <= 0 {
					return usageError(
						fmt.Sprintf("invalid duration %q for %s (example: 5m, 2m30s)", val, key),
						"Run 'dispatch config set recovery.disconnect_timeout 5m'",
					)
				}
				apply = func(c *config.Config) { c.Recovery.DisconnectTimeout = dur.String() }
				normalized = dur.String()
			case "recovery.wake_grace":
				dur, err := time.ParseDuration(val)
				if err != nil || dur <= 0 {
					return usageError(
						fmt.Sprintf("invalid duration %q for %s (example: 15s, 30s)", val, key),
						"Run 'dispatch config set recovery.wake_grace 15s'",
					)
				}
				apply = func(c *config.Config) { c.Recovery.WakeGrace = dur.String() }
				normalized = dur.String()
			case sandboxProviderKey:
				var err error
				if apply, err = a.sandboxSetting(cmd.Context(), val, force); err != nil {
					return err
				}
				normalized = strings.ToLower(val)
			case "sandbox.max_vms":
				parsed, err := strconv.Atoi(val)
				if err != nil || parsed < 1 || parsed > 2 {
					return usageError(
						fmt.Sprintf("invalid value %q for %s (valid: 1 or 2)", val, key),
						"Run 'dispatch config set sandbox.max_vms 1'",
						"Run 'dispatch config set sandbox.max_vms 2'",
					)
				}
				apply = func(c *config.Config) { c.Sandbox.MaxVMs = parsed }
				normalized = parsed
			case "sandbox.tart_base_image":
				if val == "" || strings.ContainsAny(val, " \t\r\n") {
					return usageError(
						fmt.Sprintf("invalid image %q for %s", val, key),
						"Run 'dispatch config set sandbox.tart_base_image ghcr.io/cirruslabs/macos-sequoia-xcode:latest'",
					)
				}
				apply = func(c *config.Config) { c.Sandbox.TartBaseImage = val }
				normalized = val
			case "updates.check":
				parsed, err := strconv.ParseBool(strings.ToLower(val))
				if err != nil {
					return usageError(
						fmt.Sprintf("invalid boolean value %q for %s (valid: true, false)", val, key),
						"Run 'dispatch config set updates.check true'",
						"Run 'dispatch config set updates.check false'",
					)
				}
				apply = func(c *config.Config) { c.Updates.Check = &parsed }
				normalized = parsed
			default:
				if key == maxConcurrentKey || (strings.HasPrefix(key, hostLimitPrefix) && key != hostLimitPrefix) {
					var err error
					if apply, normalized, err = schedulerSetting(key, val); err != nil {
						return err
					}
					break
				}
				return usageError(
					fmt.Sprintf("unknown config key %q (valid: hooks.split_review_block, hooks.default_review, hooks.default_merge, hooks.default_design, recovery.disconnect_timeout, recovery.wake_grace, scheduler.max_concurrent_per_host, scheduler.host_limits.<host>, updates.check, sandbox.provider, sandbox.max_vms, sandbox.tart_base_image)", key),
					"Run 'dispatch config show' to inspect configurable keys",
				)
			}

			if err := a.cfg.Update(apply); err != nil {
				return runtimeError(fmt.Errorf("save config: %w", err),
					"Check permissions on "+axi.CollapseHome(a.cfg.ConfigPath()),
				)
			}
			payload := map[string]any{
				"key":         key,
				"value":       normalized,
				"config_path": a.cfg.ConfigPath(),
			}
			doc := axi.NewDoc().Object("config", [][2]any{
				{"key", key},
				{"value", normalized},
				{"config_path", axi.CollapseHome(a.cfg.ConfigPath())},
			}).Help("Run 'dispatch config show' to verify updated settings")
			return a.writeOutput(payload, doc)
		},
	}

	setCmd.Flags().BoolVar(&force, "force", false, "Set sandbox.provider although no machine is ready for it")

	cmd.AddCommand(showCmd, setCmd)
	return cmd
}
