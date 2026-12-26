package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/daemon"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/worktree"
	"github.com/spf13/cobra"
)

func (a *app) newRunReleaseCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:     "release <run-id>",
		Short:   "Close the agent of a run with an open PR, keep its worktree and track the PR until it merges",
		Example: "dispatch run release 20261211-120000-github42-ab12",
		Args: exactArgs(1, "missing required argument <run-id>",
			"Run 'dispatch run ls' to find a run ID",
			"Run 'dispatch run release <run-id>'",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			params := ipc.ReleaseRunParams{ID: strings.TrimSpace(args[0]), Force: force}
			var (
				res ipc.CloseRunResult
				err error
			)
			if a.client.Ping(ctx) {
				res, err = a.client.ReleaseRun(ctx, params)
			} else {
				res, err = daemon.New(a.cfg, a.store, a.runner).ReleaseRun(ctx, params)
			}
			if err != nil {
				return runtimeError(err,
					fmt.Sprintf("Run 'dispatch run inspect %s' to check the run and its PR", params.ID),
					"Run 'dispatch run ls' to list live runs",
				)
			}
			if res.NeedsForce {
				reason := res.KeepReason
				if reason != "remote host is unreachable" {
					reason = worktree.DescribeKeepReason(reason)
				}
				return runtimeError(
					fmt.Errorf("refusing to release run %s without --force: %s", res.Run.ID, reason),
					fmt.Sprintf("Run 'dispatch run release %s --force' to close the agent anyway; the worktree is kept as it is, and an unreachable agent is stopped once its host reconnects", res.Run.ID),
				)
			}
			return a.writeOutput(res.Run, runDetailDoc(res.Run, runNextSteps(res.Run)...))
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Release even if the worktree has work that is not in the PR, or its host is unreachable (nothing is discarded)")
	return cmd
}

func releaseHints(run model.Run) []string {
	if run.Status == model.RunAwaitingMerge {
		return awaitingMergeSteps(run)
	}
	if !run.CanReleaseAgent() {
		return nil
	}
	return []string{fmt.Sprintf("Run 'dispatch run release %s' to close the agent and keep tracking PR #%d", run.ID, run.PRNumber)}
}

func awaitingMergeSteps(run model.Run) []string {
	return []string{
		fmt.Sprintf("Run 'dispatch run wait %s --until done' to block until PR #%d is merged or closed", run.ID, run.PRNumber),
		fmt.Sprintf("Run 'dispatch run resume %s' to bring the agent back to answer review comments", run.ID),
		fmt.Sprintf("Run 'dispatch run close %s' to stop tracking the PR and return the worktree", run.ID),
	}
}
