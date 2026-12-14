package cli

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/tools"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
)

func (a *app) newToolsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "tools",
		Short:   "Inspect, install, and update companion CLI tools",
		Example: "dispatch tools ls\ndispatch tools install --all\ndispatch tools install gh-axi\ndispatch tools update --all",
		Args:    groupArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a.renderHelp(cmd)
			return nil
		},
	}

	var lsFields string
	lsCmd := &cobra.Command{
		Use:     "ls",
		Short:   "List companion CLI tools and installation status",
		Example: "dispatch tools ls\ndispatch tools ls --fields name,installed,path\ndispatch tools ls --json",
		Args:    exactArgs(0, "dispatch tools ls accepts no arguments", "Run 'dispatch tools ls'"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			statuses := a.tools.CheckAll()
			if a.jsonOut {
				return a.writeJSON(statuses)
			}

			allCols := []string{"name", "role", "required", "installed", "can_install", "can_update", "path"}
			allRows := make([][]string, 0, len(statuses))
			for _, st := range statuses {
				allRows = append(allRows, []string{
					st.Name,
					st.Role,
					strconv.FormatBool(st.Required),
					strconv.FormatBool(st.Installed),
					strconv.FormatBool(st.CanInstall),
					strconv.FormatBool(st.CanUpdate),
					axi.CollapseHome(st.Path),
				})
			}

			cols, rows, err := axi.FilterColumns(allCols, allRows, lsFields)
			if err != nil {
				return usageError(err.Error(),
					"Run 'dispatch tools ls --fields name,installed,path'",
					"Run 'dispatch tools ls' to show all fields",
				)
			}

			doc := axi.NewDoc().
				Table("tools", cols, rows).
				Help(
					"Run 'dispatch tools install --all' to install missing companion tools",
					"Run 'dispatch tools update --all' to update installed companion tools",
					"Run 'dispatch update --check' to check for dispatch CLI updates",
				)
			return a.writeDoc(doc)
		},
	}
	lsCmd.Flags().StringVar(&lsFields, "fields", "", "Comma-separated columns (name,role,required,installed,can_install,can_update,path)")

	var installAll bool
	installCmd := &cobra.Command{
		Use:     "install [name]",
		Short:   "Install a companion CLI tool or all missing tools",
		Example: "dispatch tools install gh-axi\ndispatch tools install --all\ndispatch tools install --all --json",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 {
				return usageError(
					fmt.Sprintf("too many arguments for %s (expected at most 1, got %d)", cmd.CommandPath(), len(args)),
					"Run 'dispatch tools install <name>' to install one tool",
					"Run 'dispatch tools install --all' to install all missing tools",
				)
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if installAll && len(args) > 0 {
				return usageError(
					"cannot combine <name> and --all",
					"Run 'dispatch tools install <name>' to install one tool",
					"Run 'dispatch tools install --all' to install all missing tools",
				)
			}
			if !installAll && len(args) == 0 {
				return usageError(
					"missing tool <name> or --all",
					"Run 'dispatch tools ls' to list companion tools",
					"Run 'dispatch tools install <name>' to install a specific tool",
					"Run 'dispatch tools install --all' to install all missing tools",
				)
			}
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}

			var results []tools.ActionResult
			if installAll {
				a.withSpinner("Installing missing companion tools...", func() {
					results = a.tools.InstallMissing(ctx)
				})
			} else {
				name := strings.TrimSpace(args[0])
				a.withSpinner(fmt.Sprintf("Installing %s...", name), func() {
					results = []tools.ActionResult{a.tools.Install(ctx, name)}
				})
			}

			failed := countFailedToolResults(results)
			var hints []string
			switch {
			case len(results) == 0:
				hints = []string{
					"All auto-installable companion tools are already installed",
					"Run 'dispatch tools ls' to inspect companion tools",
					"Run 'dispatch tools update --all' to update installed companion tools",
				}
			case failed > 0:
				hints = []string{
					"Run 'dispatch tools ls' to inspect companion tools and manual install options",
					"Run 'dispatch doctor' to check your environment",
				}
			default:
				hints = []string{
					"Run 'dispatch tools ls' to verify installed tool paths",
					"Run 'dispatch doctor' to verify tools and harnesses",
				}
			}
			return a.writeToolActionResults(results, failed, hints)
		},
	}
	installCmd.Flags().BoolVar(&installAll, "all", false, "Install all missing auto-installable companion tools")

	var updateAll bool
	updateCmd := &cobra.Command{
		Use:     "update [name]",
		Short:   "Update a companion CLI tool or all installed tools",
		Example: "dispatch tools update gh-axi\ndispatch tools update --all\ndispatch tools update --all --json",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 {
				return usageError(
					fmt.Sprintf("too many arguments for %s (expected at most 1, got %d)", cmd.CommandPath(), len(args)),
					"Run 'dispatch tools update <name>' to update one tool",
					"Run 'dispatch tools update --all' to update all installed tools",
				)
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if updateAll && len(args) > 0 {
				return usageError(
					"cannot combine <name> and --all",
					"Run 'dispatch tools update <name>' to update one tool",
					"Run 'dispatch tools update --all' to update all installed tools",
				)
			}
			if !updateAll && len(args) == 0 {
				return usageError(
					"missing tool <name> or --all",
					"Run 'dispatch tools ls' to list companion tools",
					"Run 'dispatch tools update <name>' to update a specific tool",
					"Run 'dispatch tools update --all' to update all installed tools",
				)
			}
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}

			var results []tools.ActionResult
			if updateAll {
				a.withSpinner("Updating installed companion tools...", func() {
					results = a.tools.UpdateInstalled(ctx)
				})
			} else {
				name := strings.TrimSpace(args[0])
				a.withSpinner(fmt.Sprintf("Updating %s...", name), func() {
					results = []tools.ActionResult{a.tools.Update(ctx, name)}
				})
			}

			failed := countFailedToolResults(results)
			var hints []string
			switch {
			case len(results) == 0:
				hints = []string{
					"No installed auto-updatable companion tools found",
					"Run 'dispatch tools ls' to inspect companion tools",
					"Run 'dispatch tools install --all' to install missing companion tools",
				}
			case failed > 0:
				hints = []string{
					"Run 'dispatch tools ls' to inspect companion tools",
					"Run 'dispatch doctor' to check your environment",
				}
			default:
				hints = []string{
					"Run 'dispatch tools ls' to verify installed tool paths",
					"Run 'dispatch update --check' to check for dispatch CLI updates",
				}
			}
			return a.writeToolActionResults(results, failed, hints)
		},
	}
	updateCmd.Flags().BoolVar(&updateAll, "all", false, "Update all installed auto-updatable companion tools")

	cmd.AddCommand(lsCmd, installCmd, updateCmd)
	return cmd
}

func (a *app) newUpdateCmd() *cobra.Command {
	var checkOnly bool
	cmd := &cobra.Command{
		Use:     "update",
		Short:   "Check for or install the latest dispatch release",
		Example: "dispatch update --check\ndispatch update\ndispatch update --json",
		Args: exactArgs(0, "dispatch update accepts no arguments",
			"Run 'dispatch update --check' to check for updates",
			"Run 'dispatch update' to update dispatch",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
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
			label := "Downloading and installing latest dispatch release..."
			if checkOnly {
				label = "Checking for dispatch updates..."
			}
			a.withSpinner(label, func() {
				res, err = a.tools.SelfUpdate(ctx, a.opts.Version, checkOnly)
			})
			if err != nil {
				return runtimeError(err,
					"Run 'dispatch update --check' to check release availability",
					"Run 'dispatch doctor' to check your environment",
				)
			}

			hints := make([]string, 0, 3)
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
					hints = append(hints, "Run 'dispatch update' to install the latest dispatch release")
				}
				hints = append(hints,
					"Run 'dispatch tools ls' to inspect companion tools",
					"Run 'dispatch tools update --all' to update installed companion tools",
				)
			default:
				hints = append(hints,
					"Run 'dispatch version' to inspect the current version",
					"Run 'dispatch tools ls' to inspect companion tools",
				)
			}

			if a.jsonOut {
				return a.writeJSON(res)
			}

			doc := axi.NewDoc().
				KV("current_version", res.CurrentVersion).
				KV("latest_version", res.LatestVersion).
				KV("update_available", res.UpdateAvail).
				KV("updated", res.Updated)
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
	return cmd
}

func countFailedToolResults(results []tools.ActionResult) int {
	failed := 0
	for _, r := range results {
		if !r.OK {
			failed++
		}
	}
	return failed
}

func (a *app) writeToolActionResults(results []tools.ActionResult, failed int, hints []string) error {
	if a.jsonOut {
		if err := a.writeJSON(results); err != nil {
			return err
		}
		if failed > 0 {
			return &ExitError{Code: 1, Silent: true}
		}
		return nil
	}

	rows := make([][]string, 0, len(results))
	for _, r := range results {
		rows = append(rows, []string{
			r.Name,
			r.Action,
			strconv.FormatBool(r.OK),
			r.Command,
			r.Output,
			r.Error,
		})
	}
	doc := axi.NewDoc().
		KV("ok", failed == 0).
		Table("results", []string{"name", "action", "ok", "command", "output", "error"}, rows).
		Help(hints...)
	if err := a.writeDoc(doc); err != nil {
		return err
	}
	if failed > 0 {
		return &ExitError{Code: 1, Silent: true}
	}
	return nil
}

func (a *app) withSpinner(label string, fn func()) {
	f, ok := a.stderr.(*os.File)
	if !ok || (!isatty.IsTerminal(f.Fd()) && !isatty.IsCygwinTerminal(f.Fd())) {
		fn()
		return
	}
	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(80 * time.Millisecond)
		defer ticker.Stop()
		idx := 0
		_, _ = fmt.Fprintf(f, "\r%s %s", frames[idx], label)
		for {
			select {
			case <-done:
				_, _ = fmt.Fprint(f, "\r\033[K")
				return
			case <-ticker.C:
				idx = (idx + 1) % len(frames)
				_, _ = fmt.Fprintf(f, "\r%s %s", frames[idx], label)
			}
		}
	}()
	fn()
	close(done)
	<-stopped
}
