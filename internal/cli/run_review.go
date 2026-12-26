package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/daemon"
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/rex"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/spf13/cobra"
)

func resolveSplitReviewFlag(splitOn, splitOff bool, cfgDefault bool) (*bool, error) {
	if splitOn && splitOff {
		return nil, usageError("cannot combine --split-review and --no-split-review",
			"Pass --split-review to enable or --no-split-review to disable split-screen review blocks",
		)
	}
	val := cfgDefault
	if splitOn {
		val = true
	} else if splitOff {
		val = false
	}
	return &val, nil
}

type standaloneReviewOutput struct {
	BlockID     string   `json:"block_id"`
	Command     []string `json:"command,omitempty"`
	AlreadyOpen bool     `json:"already_open,omitempty"`
	Standalone  bool     `json:"standalone,omitempty"`
}

func (a *app) newRunReviewCmd() *cobra.Command {
	var (
		intent string
		skip   string
		yes    bool
		anchor string
	)
	cmd := &cobra.Command{
		Use:   "review [run-id]",
		Short: "Start the no-mistakes review pipeline in a split-screen Rex block on the right",
		Example: strings.Join([]string{
			"dispatch run review",
			"dispatch run review --intent \"Add split review pane support\"",
			"dispatch run review 20261211-120000-github42-ab12 --yes",
			"dispatch run review --anchor blk-42 --intent \"Implement feature\"",
		}, "\n"),
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			var runID string
			if len(args) == 1 {
				runID = strings.TrimSpace(args[0])
			} else {
				runID = strings.TrimSpace(os.Getenv("DISPATCH_RUN_ID"))
			}

			params := ipc.StartReviewParams{
				ID:     runID,
				Intent: strings.TrimSpace(intent),
				Skip:   strings.TrimSpace(skip),
				Yes:    yes,
			}

			if runID != "" {
				if a.client.Ping(ctx) {
					if _, err := a.client.GetRun(ctx, runID); err == nil {
						res, err := a.client.StartReview(ctx, params)
						if err != nil {
							return runtimeError(err,
								fmt.Sprintf("Run 'dispatch run inspect %s' to check run state", runID),
								"Run 'dispatch run ls' to list live runs",
							)
						}
						return a.writeOutput(res, reviewResultDoc(res))
					}
				}
				if _, err := a.store.GetRun(runID); err == nil {
					d := daemon.New(a.cfg, a.store, a.runner)
					res, err := d.StartReview(ctx, params)
					if err != nil {
						return runtimeError(err,
							fmt.Sprintf("Run 'dispatch run inspect %s' to check run state", runID),
							"Run 'dispatch run ls' to list live runs",
						)
					}
					return a.writeOutput(res, reviewResultDoc(res))
				} else if !errors.Is(err, store.ErrNotFound) {
					return runtimeError(err, "Run 'dispatch run ls' to list live runs")
				}
				if len(args) == 1 && strings.TrimSpace(anchor) == "" && strings.TrimSpace(os.Getenv("REX_BLOCK")) == "" {
					return runtimeError(fmt.Errorf("run %q: %w", runID, store.ErrNotFound),
						"Run 'dispatch run ls' to list live runs",
						"Pass --anchor <block-id> to split a Rex block directly without daemon state",
					)
				}
			}

			anchorBlock := strings.TrimSpace(anchor)
			if anchorBlock == "" {
				anchorBlock = strings.TrimSpace(os.Getenv("REX_BLOCK"))
			}
			if anchorBlock == "" {
				return usageError("missing run ID and anchor Rex block",
					"Pass a run ID: dispatch run review RUN_ID",
					"Or pass --anchor <block-id> (inside Rex, $REX_BLOCK provides it automatically)",
				)
			}

			cwd, err := os.Getwd()
			if err != nil {
				cwd = ""
			}
			reviewCmd := daemon.BuildReviewCommand(params.Intent, params.Skip, params.Yes)
			blockID, err := a.rex.SplitBlock(ctx, rex.SplitBlockOptions{
				AnchorBlockID: anchorBlock,
				Direction:     "right",
				Cwd:           cwd,
				Label:         "review",
				KeepOpen:      true,
				Focus:         false,
				Command:       reviewCmd,
			})
			if err != nil {
				return runtimeError(err,
					"Verify 'rex' is installed and the anchor block ID is active",
					"Run 'rex split --help' to inspect split options",
				)
			}
			out := standaloneReviewOutput{
				BlockID:    blockID,
				Command:    reviewCmd,
				Standalone: true,
			}
			doc := axi.NewDoc().Object("review", [][2]any{
				{"block_id", blockID},
				{"command", strings.Join(reviewCmd, " ")},
				{"standalone", true},
			})
			return a.writeOutput(out, doc)
		},
	}
	cmd.Flags().StringVar(&intent, "intent", "", "Intent summary for non-interactive 'no-mistakes axi run' (omit for interactive no-mistakes CLI)")
	cmd.Flags().StringVar(&skip, "skip", "", "Comma-separated pipeline steps to skip")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Auto-resolve eligible gates or accept defaults")
	cmd.Flags().StringVar(&anchor, "anchor", "", "Anchor Rex block ID for standalone mode (defaults to $REX_BLOCK)")
	return cmd
}

func reviewResultDoc(res ipc.StartReviewResult) *axi.Doc {
	fields := [][2]any{
		{"run_id", res.Run.ID},
		{"block_id", res.BlockID},
		{"already_open", res.AlreadyOpen},
	}
	if len(res.Command) > 0 {
		fields = append(fields, [2]any{"command", strings.Join(res.Command, " ")})
	}
	hints := []string{
		fmt.Sprintf("Run 'dispatch run inspect %s' to inspect run details", res.Run.ID),
		fmt.Sprintf("Run 'dispatch run focus %s' to focus the agent tab in Rex", res.Run.ID),
	}
	return axi.NewDoc().Object("review", fields).Help(hints...)
}

func runDetailDoc(r model.Run, hints ...string) *axi.Doc {
	fields := [][2]any{
		{"id", r.ID},
		{"project", r.Project},
		{"source", r.Source},
		{"issue", r.IssueID},
		{"title", r.IssueTitle},
		{"task", string(r.Task)},
		{"harness", r.Harness},
		{"subagents", string(r.Subagents)},
		{"requested_host", r.RequestedHost},
		{"priority", string(r.Priority)},
		{"status", string(r.Status)},
	}
	if chosen := r.Delivery(); chosen.Review != "" {
		fields = append(fields, [2]any{"review", chosen.Review}, [2]any{"merge", string(chosen.Merge)})
	}
	if r.IsMultiIssue() {
		fields = append(fields, [2]any{"issues", strings.Join(r.IssueRefs(), ", ")})
	}
	if r.SplitReviewBlock {
		fields = append(fields, [2]any{"split_review_block", true})
	}
	if r.IdempotencyKey != "" {
		fields = append(fields, [2]any{"idempotency_key", r.IdempotencyKey})
	}
	if r.Model != "" {
		fields = append(fields, [2]any{"model", r.Model})
	}
	if r.HarnessSessionID != "" {
		fields = append(fields, [2]any{"harness_session_id", r.HarnessSessionID})
	}
	if r.DesignHook != "" {
		fields = append(fields, [2]any{"design_hook", r.DesignHook})
	}
	if r.Effort != "" {
		fields = append(fields, [2]any{"effort", r.Effort})
	}
	if extra := r.AdditionalContext(); extra != "" {
		fields = append(fields, [2]any{"context", extra})
	}
	if r.AssignedHost != "" {
		fields = append(fields, [2]any{"assigned_host", r.AssignedHost})
	}
	if r.StatusMsg != "" {
		fields = append(fields, [2]any{"status_msg", r.StatusMsg})
	}
	if r.ErrorMsg != "" {
		fields = append(fields, [2]any{"error_msg", r.ErrorMsg})
	}
	if r.StopReason != "" {
		fields = append(fields, [2]any{"stop_reason", r.StopReason})
	}
	if r.ExitCode != nil {
		fields = append(fields, [2]any{"exit_code", *r.ExitCode})
	}
	if s := optTimeStr(r.DisconnectedAt); s != "" {
		fields = append(fields, [2]any{"disconnected_at", s})
	}
	if r.PendingCleanup {
		fields = append(fields, [2]any{"pending_cleanup", true})
	}
	if r.PendingWorktreeCleanup {
		fields = append(fields, [2]any{"pending_worktree_cleanup", true})
	}
	if strings.TrimSpace(r.LastOutputTail) != "" {
		fields = append(fields, [2]any{"last_output_tail", r.LastOutputTail})
	}
	if r.Branch != "" {
		fields = append(fields, [2]any{"branch", r.Branch})
	}
	if r.SavedBranch != "" {
		fields = append(fields, [2]any{"saved_branch", r.SavedBranch})
	}
	if r.PRNumber != 0 {
		fields = append(fields, [2]any{"pr", strings.TrimSpace(prLabel(r) + " " + r.PRURL)})
	}
	if r.PRProblem != "" {
		fields = append(fields, [2]any{"pr_problem", r.PRProblem})
	}
	if r.WorktreePath != "" {
		fields = append(fields, [2]any{"worktree", axi.CollapseHome(r.WorktreePath)})
	}
	if r.RexHost != "" {
		fields = append(fields, [2]any{"rex_host", r.RexHost})
	}
	if r.RexSessionID != "" {
		fields = append(fields, [2]any{"rex_session", r.RexSessionID})
	}
	if r.RexBlockID != "" {
		fields = append(fields, [2]any{"rex_block", r.RexBlockID})
	}
	if r.ReviewBlockID != "" {
		fields = append(fields, [2]any{"review_block", r.ReviewBlockID})
	}
	if r.RunDir != "" {
		fields = append(fields, [2]any{"run_dir", axi.CollapseHome(r.RunDir)})
		fields = append(fields, [2]any{"debug_log", axi.CollapseHome(debuglog.RunLogPath(r.RunDir))})
	}
	if r.ArtifactDir != "" {
		fields = append(fields, [2]any{"artifact_dir", axi.CollapseHome(r.ArtifactDir)})
	}
	if !r.CreatedAt.IsZero() {
		fields = append(fields, [2]any{"created_at", shortTime(r.CreatedAt)})
	}
	if s := optTimeStr(r.StartedAt); s != "" {
		fields = append(fields, [2]any{"started_at", s})
	}
	if f := optTimeStr(r.FinishedAt); f != "" {
		fields = append(fields, [2]any{"finished_at", f})
	}
	doc := axi.NewDoc().Object("run", fields)
	attachRunIssuesTable(doc, r)
	if len(hints) > 0 {
		doc.Help(hints...)
	}
	return doc
}
