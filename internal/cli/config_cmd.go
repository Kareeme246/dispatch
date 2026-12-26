package cli

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/axi"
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
				"hooks.default_delivery":      a.cfg.Hooks.DefaultDelivery,
				"hooks.split_review_block":    a.cfg.Hooks.SplitReviewBlock,
				"recovery.disconnect_timeout": a.cfg.Recovery.DisconnectTimeoutDuration().String(),
				"recovery.wake_grace":         a.cfg.Recovery.WakeGraceDuration().String(),
				"updates.check":               a.cfg.Updates.CheckEnabled(),
			}
			doc := axi.NewDoc().Object("config", [][2]any{
				{"config_path", axi.CollapseHome(a.cfg.ConfigPath())},
				{"hooks.default_design", a.cfg.Hooks.DefaultDesign},
				{"hooks.default_delivery", a.cfg.Hooks.DefaultDelivery},
				{"hooks.split_review_block", a.cfg.Hooks.SplitReviewBlock},
				{"recovery.disconnect_timeout", a.cfg.Recovery.DisconnectTimeoutDuration().String()},
				{"recovery.wake_grace", a.cfg.Recovery.WakeGraceDuration().String()},
				{"updates.check", a.cfg.Updates.CheckEnabled()},
			}).Help(
				"Run 'dispatch config set hooks.split_review_block true' to start review pipelines in a split Rex block",
				"Run 'dispatch config set recovery.disconnect_timeout 5m' to tune remote disconnect escalation grace",
				"Run 'dispatch config set updates.check false' to disable automatic update checks",
			)
			return a.writeOutput(payload, doc)
		},
	}

	setCmd := &cobra.Command{
		Use:     "set <key> <value>",
		Short:   "Update a dispatch setting in ~/.dispatch/config.yaml",
		Example: "dispatch config set hooks.split_review_block true\ndispatch config set hooks.default_delivery adversarial",
		Args: exactArgs(2, "missing required arguments <key> <value>",
			"Run 'dispatch config set hooks.split_review_block true'",
			"Run 'dispatch config show' to inspect current settings",
		),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			key := strings.ToLower(strings.TrimSpace(args[0]))
			val := strings.TrimSpace(args[1])

			var normalized any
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
				a.cfg.Hooks.SplitReviewBlock = parsed
				normalized = parsed
			case "hooks.default_delivery":
				if _, ok := a.cfg.FindDeliveryHook(val); !ok {
					return usageError(
						fmt.Sprintf("invalid delivery hook %q (valid: %s)", val, strings.Join(a.deliveryHookNames(), ", ")),
						"Run 'dispatch config show' to inspect current settings",
					)
				}
				a.cfg.Hooks.DefaultDelivery = val
				normalized = val
			case "hooks.default_design":
				if _, ok := a.cfg.FindDesignHook(val); !ok {
					return usageError(
						fmt.Sprintf("invalid design hook %q (valid: %s)", val, strings.Join(a.designHookNames(), ", ")),
						"Run 'dispatch config show' to inspect current settings",
					)
				}
				a.cfg.Hooks.DefaultDesign = val
				normalized = val
			case "recovery.disconnect_timeout":
				dur, err := time.ParseDuration(val)
				if err != nil || dur <= 0 {
					return usageError(
						fmt.Sprintf("invalid duration %q for %s (example: 5m, 2m30s)", val, key),
						"Run 'dispatch config set recovery.disconnect_timeout 5m'",
					)
				}
				a.cfg.Recovery.DisconnectTimeout = dur.String()
				normalized = dur.String()
			case "recovery.wake_grace":
				dur, err := time.ParseDuration(val)
				if err != nil || dur <= 0 {
					return usageError(
						fmt.Sprintf("invalid duration %q for %s (example: 15s, 30s)", val, key),
						"Run 'dispatch config set recovery.wake_grace 15s'",
					)
				}
				a.cfg.Recovery.WakeGrace = dur.String()
				normalized = dur.String()
			case "updates.check":
				parsed, err := strconv.ParseBool(strings.ToLower(val))
				if err != nil {
					return usageError(
						fmt.Sprintf("invalid boolean value %q for %s (valid: true, false)", val, key),
						"Run 'dispatch config set updates.check true'",
						"Run 'dispatch config set updates.check false'",
					)
				}
				a.cfg.Updates.Check = &parsed
				normalized = parsed
			default:
				return usageError(
					fmt.Sprintf("unknown config key %q (valid: hooks.split_review_block, hooks.default_delivery, hooks.default_design, recovery.disconnect_timeout, recovery.wake_grace, updates.check)", key),
					"Run 'dispatch config show' to inspect configurable keys",
				)
			}

			if err := a.cfg.Save(); err != nil {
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

	cmd.AddCommand(showCmd, setCmd)
	return cmd
}
