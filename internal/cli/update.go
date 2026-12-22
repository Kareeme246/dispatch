package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/tools"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

func (a *app) newUpdateCmd() *cobra.Command {
	var (
		checkOnly bool
		force     bool
	)
	cmd := &cobra.Command{
		Use:     "update",
		Short:   "Check for or install the latest dispatch release",
		Example: "dispatch update --check\ndispatch update\ndispatch update --force\ndispatch update --json",
		Args: exactArgs(0, "dispatch update accepts no arguments",
			"Run 'dispatch update --check' to check for updates",
			"Run 'dispatch update' to update dispatch",
		),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}

			var (
				res tools.SelfUpdateResult
				err error
			)
			label := "Updating dispatch..."
			if checkOnly {
				label = "Checking for dispatch updates..."
			}
			a.withSpinner(label, func() {
				res, err = a.tools.SelfUpdateWithOptions(ctx, tools.SelfUpdateOptions{
					CurrentVersion: a.opts.Version,
					CheckOnly:      checkOnly,
					Force:          force,
					CachePath:      a.cfg.UpdateCheckPath(),
				})
			})
			if err != nil {
				hints := []string{
					"Run 'dispatch update --check' to check release availability",
				}
				if res.UpdateCommand != "" {
					hints = append(hints, fmt.Sprintf("Run '%s' to update manually", res.UpdateCommand))
				}
				hints = append(hints, "Run 'dispatch doctor' to check your environment")
				return runtimeError(err, hints...)
			}

			hints := a.updateHints(ctx, res, checkOnly)

			if a.jsonOut {
				return a.writeJSON(res)
			}

			doc := axi.NewDoc().
				KV("current_version", res.CurrentVersion).
				KV("latest_version", res.LatestVersion)
			if res.ReleaseURL != "" {
				doc.KV("release_url", res.ReleaseURL)
			}
			doc.
				KV("update_available", res.UpdateAvail).
				KV("updated", res.Updated)
			if res.InstallMethod != "" {
				doc.KV("install_method", string(res.InstallMethod))
			}
			doc.KV("can_self_update", res.CanSelfUpdate)
			if res.UpdateCommand != "" {
				doc.KV("update_command", res.UpdateCommand)
			}
			if res.Method != "" {
				doc.KV("method", res.Method)
			}
			if res.Output != "" {
				doc.KV("output", res.Output)
			}
			doc.Help(hints...)
			return a.writeDoc(doc)
		},
	}
	cmd.Flags().BoolVar(&checkOnly, "check", false, "Check whether a newer dispatch release is available without installing")
	cmd.Flags().BoolVar(&force, "force", false, "Reinstall even when already running the latest version")
	return cmd
}

func (a *app) updateHints(ctx context.Context, res tools.SelfUpdateResult, checkOnly bool) []string {
	hints := make([]string, 0, 4)
	switch {
	case res.Updated:
		if a.client != nil && a.client.Ping(ctx) {
			hints = append(hints, "Run 'dispatch daemon stop && dispatch daemon start' to restart the daemon with the new binary")
		}
		hints = append(hints,
			"Run 'dispatch version' to verify the installed version",
			"Run 'dispatch tools update --all' to update companion tools",
		)
	case checkOnly:
		if res.UpdateAvail {
			if res.CanSelfUpdate {
				hints = append(hints, "Run 'dispatch update' to install the latest dispatch release")
			} else if res.UpdateCommand != "" {
				hints = append(hints, fmt.Sprintf("Run '%s' to update dispatch", res.UpdateCommand))
			}
		}
		hints = append(hints,
			"Run 'dispatch tools ls' to inspect companion tools",
			"Run 'dispatch tools update --all' to update installed companion tools",
		)
	case !res.CanSelfUpdate && res.UpdateCommand != "":
		hints = append(hints,
			fmt.Sprintf("Run '%s' to update dispatch", res.UpdateCommand),
			"Run 'dispatch version' to inspect the current version",
		)
	default:
		if !res.UpdateAvail && res.LatestVersion != "" {
			hints = append(hints, "Run 'dispatch update --force' to reinstall the latest release")
		}
		hints = append(hints,
			"Run 'dispatch version' to inspect the current version",
			"Run 'dispatch tools ls' to inspect companion tools",
		)
	}
	return hints
}

func (a *app) newToolManager() *tools.Manager {
	mgr := tools.NewManager(a.runner)
	if a.opts.DetectInstall != nil {
		mgr.SetDetectOptionsFn(a.opts.DetectInstall)
	}
	return mgr
}

func (a *app) cachedUpdateNotice() *tools.UpdateNotice {
	if a.cfg == nil || a.tools == nil {
		return nil
	}
	return a.tools.CachedUpdateNotice(a.cfg.UpdateCheckPath(), a.opts.Version, a.cfg.Updates.CheckEnabled())
}

func formatUpdateHint(n *tools.UpdateNotice) string {
	if n == nil || !n.UpdateAvail {
		return ""
	}
	if n.CanSelfUpdate && n.InstallMethod != tools.InstallMethodHomebrew && n.InstallMethod != tools.InstallMethodDev {
		if n.UpdateCommand != "" {
			return fmt.Sprintf("Update available: dispatch %s (current %s) - run 'dispatch update' or '%s'", n.LatestVersion, n.CurrentVersion, n.UpdateCommand)
		}
		return fmt.Sprintf("Update available: dispatch %s (current %s) - run 'dispatch update'", n.LatestVersion, n.CurrentVersion)
	}
	if n.UpdateCommand != "" {
		return fmt.Sprintf("Update available: dispatch %s (current %s) - run '%s'", n.LatestVersion, n.CurrentVersion, n.UpdateCommand)
	}
	return fmt.Sprintf("Update available: dispatch %s (current %s)", n.LatestVersion, n.CurrentVersion)
}

func (a *app) runVersion() error {
	binPath := axi.BinaryPath()
	mgr := a.tools
	if mgr == nil {
		mgr = a.newToolManager()
	}
	info := mgr.DetectInstall(a.opts.Version)
	cachePath := filepath.Join(a.baseDir, "update-check.json")
	notice := mgr.CachedUpdateNotice(cachePath, a.opts.Version, updatesCheckEnabledFromDir(a.baseDir))

	if a.jsonOut {
		payload := map[string]any{
			"version":        a.opts.Version,
			"commit":         a.opts.Commit,
			"date":           a.opts.Date,
			"bin":            binPath,
			"install_method": string(info.Method),
		}
		if notice != nil {
			payload["latest_version"] = notice.LatestVersion
			payload["update_available"] = notice.UpdateAvail
			if notice.UpdateCommand != "" {
				payload["update_command"] = notice.UpdateCommand
			}
			if notice.ReleaseURL != "" {
				payload["release_url"] = notice.ReleaseURL
			}
		}
		return a.writeJSON(payload)
	}

	doc := axi.NewDoc().
		KV("version", a.opts.Version).
		KV("commit", a.opts.Commit).
		KV("date", a.opts.Date).
		KV("bin", binPath).
		KV("install_method", string(info.Method))
	if notice != nil {
		doc.
			KV("latest_version", notice.LatestVersion).
			KV("update_available", notice.UpdateAvail)
		if notice.UpdateCommand != "" {
			doc.KV("update_command", notice.UpdateCommand)
		}
		doc.Help(formatUpdateHint(notice))
	}
	return a.writeDoc(doc)
}

func updatesCheckEnabledFromDir(baseDir string) bool {
	if env := strings.ToLower(strings.TrimSpace(os.Getenv(config.NoUpdateCheckEnv))); env == "1" || env == "true" || env == "yes" {
		return false
	}
	if strings.TrimSpace(baseDir) == "" {
		return true
	}
	data, err := os.ReadFile(filepath.Join(baseDir, "config.yaml"))
	if err != nil {
		return true
	}
	var partial struct {
		Updates config.UpdatesConfig `yaml:"updates"`
	}
	if err := yaml.Unmarshal(data, &partial); err != nil {
		return true
	}
	return partial.Updates.CheckEnabled()
}
