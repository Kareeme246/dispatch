package cli

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/daemon"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/spf13/cobra"
)

func (a *app) newPruneCmd() *cobra.Command {
	var (
		apply         bool
		olderThan     string
		allRuns       bool
		project       string
		host          string
		includeParked bool
		force         bool
		saveProgress  bool
		pruneOrphans  bool
		noPools       bool
		noLogs        bool
	)

	cmd := &cobra.Command{
		Use:   "prune",
		Short: "Prune old runs, stale worktrees, unused treehouse pools, and daemon logs",
		Example: strings.Join([]string{
			"dispatch prune",
			"dispatch prune --yes",
			"dispatch prune --older-than 14d --yes",
			"dispatch prune --all --include-parked --save-progress --yes",
			"dispatch prune --project app --host pro16 --yes",
			"dispatch prune --prune-orphans --yes",
		}, "\n"),
		Args: exactArgs(0, "dispatch prune accepts flags only, no positional arguments",
			"Run 'dispatch prune' to preview what would be cleaned up",
			"Run 'dispatch prune --yes' to apply storage cleanup",
		),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}

			if allRuns && cmd.Flags().Changed("older-than") {
				return usageError(
					"cannot combine --all with --older-than",
					"Run 'dispatch prune --all' to include terminal runs of any age",
					"Run 'dispatch prune --older-than 7d' to prune runs older than 7 days",
				)
			}
			if force && saveProgress {
				return usageError(
					"cannot combine --force with --save-progress",
					"Run 'dispatch prune --save-progress' to snapshot dirty or unpushed worktrees before returning them",
					"Run 'dispatch prune --force' to discard dirty or unpushed worktrees without saving",
				)
			}
			if !allRuns && strings.TrimSpace(olderThan) != "" {
				if _, _, err := daemon.ParsePruneDuration(olderThan); err != nil {
					return usageError(
						err.Error(),
						"Run 'dispatch prune --older-than 7d'",
						"Run 'dispatch prune --all'",
					)
				}
			}

			params := ipc.PruneParams{
				Apply:         apply,
				OlderThan:     strings.TrimSpace(olderThan),
				All:           allRuns,
				Project:       strings.TrimSpace(project),
				Host:          strings.TrimSpace(host),
				IncludeParked: includeParked,
				Force:         force,
				SaveProgress:  saveProgress,
				PruneOrphans:  pruneOrphans,
				SkipPools:     noPools,
				SkipLogs:      noLogs,
			}

			var (
				res ipc.PruneResult
				err error
			)
			if a.client.Ping(ctx) {
				res, err = a.client.Prune(ctx, params)
			} else {
				d := daemon.New(a.cfg, a.store, a.runner)
				res, err = d.Prune(ctx, params)
			}
			if err != nil {
				return runtimeError(err,
					"Run 'dispatch prune' to preview cleanup candidates",
					"Run 'dispatch run ls' to inspect current runs",
				)
			}
			return a.writePruneOutput(res, params)
		},
	}

	cmd.Flags().BoolVarP(&apply, "yes", "y", false, "Delete listed candidates instead of running a dry-run preview")
	cmd.Flags().StringVar(&olderThan, "older-than", "7d", "Only prune terminal runs and orphan dirs older than this duration (e.g. 7d, 24h, 30m)")
	cmd.Flags().BoolVar(&allRuns, "all", false, "Prune all eligible terminal runs regardless of age")
	cmd.Flags().StringVar(&project, "project", "", "Limit pruning to a single project")
	cmd.Flags().StringVar(&host, "host", "", "Limit pruning to a single host alias (e.g. local, pro16)")
	cmd.Flags().BoolVar(&includeParked, "include-parked", false, "Also include eligible parked runs (safe-only unless --force)")
	cmd.Flags().BoolVar(&force, "force", false, "Force-return dirty or unpushed retained worktrees on eligible runs")
	cmd.Flags().BoolVar(&saveProgress, "save-progress", false, "Snapshot dirty or unpushed worktrees onto dispatch/saved/... git branches before returning them")
	cmd.Flags().BoolVar(&pruneOrphans, "prune-orphans", false, "Pass --prune-orphans to treehouse prune --all")
	cmd.Flags().BoolVar(&noPools, "no-pools", false, "Skip pruning unused treehouse worktree pools")
	cmd.Flags().BoolVar(&noLogs, "no-logs", false, "Skip trimming daemon.log")

	return cmd
}

func (a *app) writePruneOutput(res ipc.PruneResult, params ipc.PruneParams) error {
	if a.jsonOut {
		return a.writeJSON(res)
	}

	worktreesReturned := 0
	for _, r := range res.Runs {
		if r.WorktreeReturned {
			worktreesReturned++
		}
	}
	poolStale := 0
	for _, p := range res.Pools {
		if res.DryRun {
			poolStale += p.Candidates
		} else {
			poolStale += p.Removed
		}
	}

	mode := "applied"
	if res.DryRun {
		mode = "dry_run"
	}

	summaryFields := [][2]any{
		{"mode", mode},
		{"older_than", res.OlderThan},
		{"runs", len(res.Runs)},
		{"worktrees_returned", worktreesReturned},
		{"orphan_dirs", len(res.OrphanDirs)},
		{"pool_worktrees", poolStale},
		{"daemon_log_reclaim", formatPruneBytes(res.DaemonLog.ReclaimedBytes)},
		{"local_reclaim", formatPruneBytes(res.ReclaimedBytes)},
		{"skipped", len(res.Skipped)},
	}
	doc := axi.NewDoc().Object("prune", summaryFields)

	if len(res.Runs) > 0 {
		rows := make([][]string, 0, len(res.Runs))
		for _, r := range res.Runs {
			wtCol := "-"
			switch {
			case r.WorktreeReturned:
				wtCol = "return " + axi.CollapseHome(r.WorktreePath)
			case r.WorktreeNote != "":
				wtCol = r.WorktreeNote
			case r.WorktreePath != "":
				wtCol = axi.CollapseHome(r.WorktreePath)
			}
			remoteCol := "-"
			if r.RemoteCleaned {
				if res.DryRun {
					remoteCol = "would remove"
				} else {
					remoteCol = "removed"
				}
			}
			savedCol := "-"
			if r.SavedBranch != "" {
				savedCol = r.SavedBranch
			}
			rows = append(rows, []string{
				r.ID,
				r.Project,
				string(r.Status),
				r.Host,
				wtCol,
				savedCol,
				formatPruneBytes(r.LocalBytes),
				remoteCol,
			})
		}
		doc.Table("runs", []string{"id", "project", "status", "host", "worktree", "saved_branch", "local_size", "remote_dir"}, rows)
	}

	if len(res.OrphanDirs) > 0 {
		rows := make([][]string, 0, len(res.OrphanDirs))
		for _, d := range res.OrphanDirs {
			rows = append(rows, []string{
				d.Project,
				d.RunID,
				formatPruneBytes(d.Bytes),
				axi.CollapseHome(d.Path),
			})
		}
		doc.Table("orphan_dirs", []string{"project", "run_id", "size", "path"}, rows)
	}

	if len(res.Pools) > 0 {
		rows := make([][]string, 0, len(res.Pools))
		for _, p := range res.Pools {
			count := p.Removed
			if res.DryRun {
				count = p.Candidates
			}
			reclaim := p.ReclaimLabel
			if reclaim == "" {
				reclaim = "-"
			}
			summary := p.Summary
			if p.Error != "" {
				summary = "error: " + p.Error
			}
			rows = append(rows, []string{
				p.Host,
				strconv.FormatBool(p.Reachable),
				strconv.Itoa(count),
				strconv.Itoa(p.Skipped),
				reclaim,
				summary,
			})
		}
		doc.Table("pools", []string{"host", "reachable", "stale", "skipped", "reclaim", "summary"}, rows)
	}

	if len(res.Skipped) > 0 {
		rows := make([][]string, 0, len(res.Skipped))
		for _, s := range res.Skipped {
			rows = append(rows, []string{
				s.ID,
				s.Project,
				string(s.Status),
				s.Host,
				s.Reason,
			})
		}
		doc.Table("skipped", []string{"id", "project", "status", "host", "reason"}, rows)
	}

	if len(res.Warnings) > 0 {
		doc.List("warnings", res.Warnings)
	}

	hints := buildPruneHints(res, params, poolStale)
	doc.Help(hints...)
	return a.writeDoc(doc)
}

func buildPruneHints(res ipc.PruneResult, params ipc.PruneParams, poolStale int) []string {
	hints := make([]string, 0, 4)
	hasWork := len(res.Runs) > 0 || len(res.OrphanDirs) > 0 || poolStale > 0 || res.DaemonLog.ReclaimedBytes > 0
	if res.DryRun {
		if hasWork {
			hints = append(hints, "Run '"+formatPruneApplyCmd(params)+"' to execute this cleanup")
		} else {
			hints = append(hints, "Nothing to prune for the selected filters")
			if !params.All {
				hints = append(hints, "Run 'dispatch prune --all' to include recent terminal runs regardless of age")
			}
		}
	} else {
		hints = append(hints, "Run 'dispatch run ls' to view remaining runs")
	}

	hasDirtySkip := false
	for _, s := range res.Skipped {
		if strings.Contains(s.Reason, "--force") {
			hasDirtySkip = true
			break
		}
	}
	if hasDirtySkip && !params.Force && !params.SaveProgress {
		hints = append(hints,
			"Pass --save-progress to snapshot dirty or unpushed worktrees onto dispatch/saved/... git branches before returning them",
			"Pass --force to discard dirty or unpushed retained worktrees on eligible runs",
		)
	}
	if !params.IncludeParked {
		hints = append(hints, "Pass --include-parked to also consider old parked runs")
	}
	return hints
}

func formatPruneApplyCmd(params ipc.PruneParams) string {
	parts := []string{"dispatch prune"}
	if params.All {
		parts = append(parts, "--all")
	} else if params.OlderThan != "" && params.OlderThan != "7d" {
		parts = append(parts, "--older-than", params.OlderThan)
	}
	if params.Project != "" {
		parts = append(parts, "--project", params.Project)
	}
	if params.Host != "" {
		parts = append(parts, "--host", params.Host)
	}
	if params.IncludeParked {
		parts = append(parts, "--include-parked")
	}
	if params.Force {
		parts = append(parts, "--force")
	}
	if params.SaveProgress {
		parts = append(parts, "--save-progress")
	}
	if params.PruneOrphans {
		parts = append(parts, "--prune-orphans")
	}
	if params.SkipPools {
		parts = append(parts, "--no-pools")
	}
	if params.SkipLogs {
		parts = append(parts, "--no-logs")
	}
	parts = append(parts, "--yes")
	return strings.Join(parts, " ")
}

func formatPruneBytes(n int64) string {
	if n <= 0 {
		return "0 B"
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit && exp < 4; v /= unit {
		div *= unit
		exp++
	}
	suffixes := []string{"KiB", "MiB", "GiB", "TiB", "PiB"}
	return fmt.Sprintf("%.1f %s", float64(n)/float64(div), suffixes[exp])
}
