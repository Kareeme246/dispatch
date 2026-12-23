package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/spf13/cobra"
)

func (a *app) newRunResumeCmd() *cobra.Command {
	var (
		resumeAll         bool
		resumeInterrupted bool
	)
	resumeCmd := &cobra.Command{
		Use:   "resume [run-id]",
		Short: "Resume a parked run (or all interrupted/parked runs) in their preserved worktrees",
		Example: strings.Join([]string{
			"dispatch run resume 20261211-120000-github42-ab12",
			"dispatch run resume --interrupted",
			"dispatch run resume --all",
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
			bulk := resumeAll || resumeInterrupted
			if bulk && len(args) > 0 {
				return usageError(
					"cannot combine <run-id> with --all or --interrupted",
					"Run 'dispatch run resume <run-id>' for one run",
					"Run 'dispatch run resume --interrupted' to resume all crashed or interrupted runs",
				)
			}
			if !bulk && len(args) == 0 {
				return usageError(
					"missing required argument <run-id> (or pass --all / --interrupted)",
					"Run 'dispatch run ls --status parked' to list parked runs",
					"Run 'dispatch run resume --interrupted' to resume interrupted runs",
				)
			}

			if err := a.ensureDaemon(ctx); err != nil {
				return runtimeError(err,
					"Run 'dispatch daemon start' to start the background scheduler",
					"Run 'dispatch run ls' to inspect runs",
				)
			}

			if bulk {
				interruptedOnly := resumeInterrupted && !resumeAll
				res, err := a.client.ResumeAllRuns(ctx, interruptedOnly)
				if err != nil {
					return runtimeError(err, "Run 'dispatch run ls --status parked' to inspect parked runs")
				}
				return a.writeResumeAllOutput(res, interruptedOnly)
			}

			id := strings.TrimSpace(args[0])
			run, err := a.client.ResumeRun(ctx, id)
			if err != nil {
				return runtimeError(err,
					fmt.Sprintf("Run 'dispatch run inspect %s' to inspect run status and worktree", id),
					"Run 'dispatch run ls' to list all runs",
				)
			}
			doc := runDetailDoc(run,
				fmt.Sprintf("Run 'dispatch run focus %s' to focus the resumed agent terminal", run.ID),
				fmt.Sprintf("Run 'dispatch run inspect %s' to view transitions and artifacts", run.ID),
			)
			return a.writeOutput(run, doc)
		},
	}
	resumeCmd.Flags().BoolVar(&resumeAll, "all", false, "Resume every parked run that has a preserved worktree")
	resumeCmd.Flags().BoolVar(&resumeInterrupted, "interrupted", false, "Resume only crashed or unexpectedly interrupted parked runs (skip manual suspends)")
	return resumeCmd
}

func (a *app) writeResumeAllOutput(res ipc.ResumeAllResult, interruptedOnly bool) error {
	if a.jsonOut {
		return a.writeJSON(res)
	}
	doc := axi.NewDoc()
	resumedRows := make([][]string, 0, len(res.Resumed))
	for _, r := range res.Resumed {
		resumedRows = append(resumedRows, []string{
			r.ID,
			r.Project,
			runIssueColumn(r),
			r.AssignedHost,
			string(r.Status),
			r.StatusMsg,
		})
	}
	doc.Table("resumed", []string{"id", "project", "issue", "host", "status", "msg"}, resumedRows)
	if len(res.Failed) > 0 {
		failRows := make([][]string, 0, len(res.Failed))
		for _, f := range res.Failed {
			failRows = append(failRows, []string{f.RunID, f.Error})
		}
		doc.Table("failed", []string{"id", "error"}, failRows)
	}
	var hints []string
	switch {
	case len(res.Resumed) > 0:
		hints = append(hints, "Run 'dispatch run ls' to monitor resumed runs")
	case len(res.Failed) > 0:
		hints = append(hints, "No run could be resumed; run 'dispatch run inspect <id>' for details, or retry once the host is reachable")
	case interruptedOnly:
		hints = append(hints,
			"No interrupted parked runs were found to resume",
			"Run 'dispatch run resume --all' to also resume manually suspended runs",
		)
	default:
		hints = append(hints, "No parked runs with preserved worktrees were found to resume")
	}
	doc.Help(hints...)
	return a.writeDoc(doc)
}
