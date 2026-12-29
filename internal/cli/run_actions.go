package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/daemon"
	"github.com/Kareeme246/dispatch/internal/delivery"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/Kareeme246/dispatch/internal/worktree"
	"github.com/spf13/cobra"
)

func (a *app) newRunSuspendCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "suspend <run-id>",
		Short:   "Stop an active agent's Rex terminal while preserving its worktree (parked)",
		Example: "dispatch run suspend 20261211-120000-github42-ab12",
		Args: exactArgs(1, "missing required argument <run-id>",
			"Run 'dispatch run ls' to find a live run ID",
			"Run 'dispatch run suspend <run-id>'",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			id := strings.TrimSpace(args[0])
			var run model.Run
			ops, err := a.opsForRun(ctx, id)
			if err == nil {
				run, err = ops.SuspendRun(ctx, id)
			}
			if err != nil {
				return runtimeError(err,
					"Run 'dispatch run ls' to inspect live runs",
					fmt.Sprintf("Run 'dispatch run close %s' to close and clean up a run instead", id),
				)
			}
			doc := runDetailDoc(run,
				fmt.Sprintf("Run 'dispatch run resume %s' to restart the agent in its kept %s", run.ID, run.WorkspaceKind()),
				fmt.Sprintf("Run 'dispatch run close %s' to close and return the %s", run.ID, run.WorkspaceKind()),
			)
			return a.writeOutput(run, doc)
		},
	}
}

func (a *app) newRunCloseCmd() *cobra.Command {
	var (
		force        bool
		saveProgress bool
	)
	cmd := &cobra.Command{
		Use:     "close <run-id>",
		Short:   "Close an agent session, return its worktree, and move the run to history",
		Example: "dispatch run close 20261211-120000-github42-ab12\ndispatch run close <run-id> --save-progress\ndispatch run close <run-id> --force",
		Args: exactArgs(1, "missing required argument <run-id>",
			"Run 'dispatch run ls' to find a run ID",
			"Run 'dispatch run close <run-id>'",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			id := strings.TrimSpace(args[0])
			if force && saveProgress {
				return usageError(
					"cannot combine --force with --save-progress",
					fmt.Sprintf("Run 'dispatch run close %s --save-progress' to snapshot changes onto a dispatch/saved/... git branch before returning the worktree", id),
					fmt.Sprintf("Run 'dispatch run close %s --force' to close and discard the worktree without saving", id),
				)
			}
			params := ipc.CloseRunParams{ID: id, Force: force, SaveProgress: saveProgress}
			var res ipc.CloseRunResult
			ops, err := a.opsForRun(ctx, id)
			if err == nil {
				res, err = ops.CloseRunWithOptions(ctx, params)
			}
			if err != nil {
				return runtimeError(err,
					fmt.Sprintf("Run 'dispatch run inspect %s' to check run state", id),
					"Run 'dispatch run ls' to list live runs",
				)
			}
			if res.NeedsForce && res.Run.Status == model.RunProvisioning {
				return runtimeError(
					fmt.Errorf("refusing to close run %s without --force: it is still provisioning", res.Run.ID),
					fmt.Sprintf("Run 'dispatch run close %s --force' to cancel provisioning and move it to History", res.Run.ID),
				)
			}
			if res.NeedsForce && res.KeepReason == "Rex is not answering" {
				return runtimeError(
					fmt.Errorf("cannot close run %s: Rex is not answering, so its agent and %s cannot be checked", res.Run.ID, res.Run.WorkspaceKind()),
					"Check that Rex is running where the agent runs, then try again",
				)
			}
			if res.NeedsForce {
				reason := strings.TrimSpace(res.KeepReason)
				if reason == "" {
					reason = "unverified changes"
				}
				return runtimeError(
					fmt.Errorf("refusing to close run %s without --force: %s", res.Run.ID, worktree.DescribeKeepReason(res.Run.WorkspaceKind(), reason)),
					unsavedWorkHints(res.Run)...,
				)
			}
			hints := []string{
				"Run 'dispatch run ls' to view remaining live runs",
				"Run 'dispatch run ls --history' to view finished and closed runs",
			}
			if res.Run.SavedBranch != "" {
				hints = append([]string{fmt.Sprintf("Progress saved on git branch %s (recover with: git checkout %s)", res.Run.SavedBranch, res.Run.SavedBranch)}, hints...)
			}
			doc := runDetailDoc(res.Run, hints...)
			return a.writeOutput(res.Run, doc)
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Discard uncommitted or unpushed worktree changes without prompting")
	cmd.Flags().BoolVar(&saveProgress, "save-progress", false, "Snapshot uncommitted and unpushed worktree changes onto a dispatch/saved/... git branch before returning the worktree")
	return cmd
}

func (a *app) newRunCleanupCmd() *cobra.Command {
	var saveProgress bool
	cmd := &cobra.Command{
		Use:     "cleanup <run-id>",
		Short:   "Return the leased treehouse worktree for a run",
		Example: "dispatch run cleanup 20261211-120000-github42-ab12\ndispatch run cleanup <run-id> --save-progress",
		Args: exactArgs(1, "missing required argument <run-id>",
			"Run 'dispatch run ls' to find a run ID",
			"Run 'dispatch run cleanup <run-id>'",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			id := strings.TrimSpace(args[0])
			params := ipc.CleanupRunParams{ID: id, SaveProgress: saveProgress}
			var run model.Run
			ops, err := a.opsForRun(ctx, id)
			if err == nil {
				run, err = ops.CleanupRunWithOptions(ctx, params)
			}
			if err != nil {
				return runtimeError(err,
					fmt.Sprintf("Run 'dispatch run inspect %s' to inspect worktree state", id),
				)
			}
			hints := []string{"Run 'dispatch run ls' to list runs"}
			if run.SavedBranch != "" {
				hints = append([]string{fmt.Sprintf("Progress saved on git branch %s (recover with: git checkout %s)", run.SavedBranch, run.SavedBranch)}, hints...)
			}
			doc := runDetailDoc(run, hints...)
			return a.writeOutput(run, doc)
		},
	}
	cmd.Flags().BoolVar(&saveProgress, "save-progress", false, "Snapshot uncommitted and unpushed worktree changes onto a dispatch/saved/... git branch before returning the worktree")
	return cmd
}

func (a *app) newRunFinishCmd() *cobra.Command {
	var (
		wait     bool
		force    bool
		timeout  time.Duration
		interval time.Duration
		message  string
	)
	cmd := &cobra.Command{
		Use:   "finish [run-id]",
		Short: "Verify clean worktree and merged PR/CI checks, then close out the run",
		Example: strings.Join([]string{
			"dispatch run finish --wait",
			"dispatch run finish 20261211-120000-github42-ab12 --wait --timeout 15m",
			"dispatch run finish --force -m \"completed manually\"",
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
			if runID == "" {
				return usageError("missing run ID",
					"Pass a run ID: dispatch run finish RUN_ID",
					"Inside a dispatched agent session, $DISPATCH_RUN_ID provides it automatically",
				)
			}
			if interval <= 0 {
				interval = 15 * time.Second
			}
			if timeout <= 0 {
				timeout = 15 * time.Minute
			}
			callerBlock := strings.TrimSpace(os.Getenv("REX_BLOCK"))

			params := ipc.FinishRunParams{
				ID:          runID,
				Force:       force,
				Message:     strings.TrimSpace(message),
				CallerBlock: callerBlock,
			}

			res, err := a.executeFinish(ctx, params, wait, timeout, interval)
			if errors.Is(err, store.ErrNotFound) {
				return runtimeError(err, "Run 'dispatch run ls' to list live runs")
			}
			if err != nil {
				return runtimeError(err,
					"Fix any uncommitted changes, failing CI checks, or unmerged PRs and re-run 'dispatch run finish --wait'",
				)
			}
			if !res.Closed {
				reason := strings.TrimSpace(res.Reason)
				if reason == "" {
					reason = "delivery checks did not pass"
				}
				return runtimeError(errors.New(reason),
					"Run 'dispatch run finish --wait' after addressing CI checks or merging the PR",
				)
			}
			doc := finishResultDoc(res)
			return a.writeOutput(res, doc)
		},
	}
	cmd.Flags().BoolVar(&wait, "wait", false, "Wait for pending CI checks until merged, failing, or --timeout")
	cmd.Flags().DurationVar(&timeout, "timeout", 15*time.Minute, "Maximum time to wait when --wait is set")
	cmd.Flags().DurationVar(&interval, "interval", 15*time.Second, "Polling interval when --wait is set")
	cmd.Flags().BoolVar(&force, "force", false, "Bypass delivery and worktree cleanliness checks")
	cmd.Flags().StringVarP(&message, "message", "m", "", "Optional completion summary message")
	return cmd
}

func (a *app) executeFinish(ctx context.Context, params ipc.FinishRunParams, wait bool, timeout, interval time.Duration) (ipc.FinishRunResult, error) {
	deadline := time.Now().Add(timeout)
	useDaemon := false
	useLocalStore := false
	ownDaemon := false
	localSelfClose := false

	if a.client.Ping(ctx) {
		if _, err := a.client.GetRun(ctx, params.ID); err == nil {
			useDaemon = true
		}
	}
	if !useDaemon {
		if run, err := a.store.GetRun(params.ID); err == nil && (a.needsDaemon(run.ID) || daemon.IsLockHeld(a.cfg)) {
			useDaemon, ownDaemon = true, true
		} else if err == nil {
			useLocalStore = true
			localSelfClose = params.CallerBlock != "" && params.CallerBlock == strings.TrimSpace(run.RexBlockID)
		} else if !errors.Is(err, store.ErrNotFound) {
			return ipc.FinishRunResult{}, err
		}
	}

	if !useDaemon && !useLocalStore {
		if params.ID == "" || params.ID != strings.TrimSpace(os.Getenv("DISPATCH_RUN_ID")) {
			return ipc.FinishRunResult{}, fmt.Errorf("run %q: %w", params.ID, store.ErrNotFound)
		}
		return a.finishStandalone(ctx, params, wait, deadline, interval)
	}

	var localDaemon *daemon.Daemon
	if useLocalStore {
		localDaemon = daemon.New(a.cfg, a.store, a.runner)
		params.SkipBlockClose = localSelfClose
	}

	for {
		var (
			res ipc.FinishRunResult
			err error
		)
		if useDaemon {
			if ownDaemon {
				a.ensureDaemonBestEffort(ctx)
			}
			res, err = a.client.FinishRun(ctx, params)
		} else {
			res, err = localDaemon.FinishRun(ctx, params)
		}
		var remoteErr *ipc.RemoteError
		if err != nil && useDaemon && wait && ctx.Err() == nil && !errors.As(err, &remoteErr) {
			res, err = ipc.FinishRunResult{Waiting: true, Reason: fmt.Sprintf("could not reach daemon: %v", err)}, nil
		}
		if err != nil {
			return res, err
		}
		if res.Closed && localSelfClose {
			a.closeCallerBlockAsync(ctx, params.CallerBlock)
		}
		if res.Closed || !res.Waiting || !wait {
			return res, nil
		}
		if time.Now().After(deadline) {
			res.Reason = fmt.Sprintf("timed out after %s: %s", timeout, res.Reason)
			return res, nil
		}
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		case <-time.After(interval):
		}
	}
}

func (a *app) finishStandalone(ctx context.Context, params ipc.FinishRunParams, wait bool, deadline time.Time, interval time.Duration) (ipc.FinishRunResult, error) {
	if params.Force {
		a.closeCallerBlockAsync(ctx, params.CallerBlock)
		msg := params.Message
		if msg == "" {
			msg = "forced close requested"
		}
		return ipc.FinishRunResult{Closed: true, Reason: msg}, nil
	}

	stdout, stderr, err := a.runner.Run(ctx, "", "git", "status", "--porcelain")
	if err != nil {
		return ipc.FinishRunResult{}, fmt.Errorf("git status: %s: %w", strings.TrimSpace(string(stderr)), err)
	}
	if strings.TrimSpace(string(stdout)) != "" {
		return ipc.FinishRunResult{
			Closed: false,
			Reason: "worktree has uncommitted changes; commit or push before finishing",
		}, nil
	}

	branch := strings.TrimSpace(os.Getenv("DISPATCH_BRANCH"))
	if branch == "" {
		bOut, _, bErr := a.runner.Run(ctx, "", "git", "rev-parse", "--abbrev-ref", "HEAD")
		if bErr == nil {
			branch = strings.TrimSpace(string(bOut))
		}
	}
	if branch == "" || branch == "HEAD" {
		return ipc.FinishRunResult{
			Closed: false,
			Reason: "could not determine branch for standalone finish check",
		}, nil
	}
	repo := strings.TrimSpace(os.Getenv("DISPATCH_REPO"))
	checker := delivery.NewChecker(a.runner)

	for {
		res, err := a.standaloneFinishAttempt(ctx, checker, repo, branch, params)
		if err != nil || res.Closed || !res.Waiting || !wait {
			return res, err
		}
		if time.Now().After(deadline) {
			res.Reason = fmt.Sprintf("timed out waiting: %s", res.Reason)
			return res, nil
		}
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		case <-time.After(interval):
		}
	}
}

func (a *app) standaloneFinishAttempt(ctx context.Context, checker *delivery.Checker, repo, branch string, params ipc.FinishRunParams) (ipc.FinishRunResult, error) {
	state, err := checker.FindPR(ctx, repo, branch)
	if err != nil {
		return ipc.FinishRunResult{Waiting: true, Reason: fmt.Sprintf("could not check delivery: %v", err)}, nil
	}
	res := ipc.FinishRunResult{PRNumber: state.PRNumber, PRURL: state.PRURL, PRState: state.PRState}
	switch state.PRState {
	case delivery.PRMerged:
	case delivery.PROpen:
		checks, cerr := checker.InspectPRChecks(ctx, repo, state.PRNumber)
		if cerr != nil {
			res.Waiting = true
			res.Reason = fmt.Sprintf("PR #%d is open (could not inspect CI checks: %v)", state.PRNumber, cerr)
			return res, nil
		}
		res.ChecksInfo = checks.Summary()
		merged, waiting, reason := delivery.EvaluateOpenPR(state.PRNumber, checks)
		if !merged {
			res.Waiting, res.Reason = waiting, reason
			return res, nil
		}
		res.PRState = delivery.PRMerged
	case delivery.PRClosed:
		res.Reason = fmt.Sprintf("PR #%d was closed without merging", state.PRNumber)
		return res, nil
	default:
		res.Reason = fmt.Sprintf("no merged PR found for branch %s", branch)
		return res, nil
	}
	if !a.headDelivered(ctx, state.PRHeadOID) {
		res.Reason = fmt.Sprintf("worktree has unpushed commits not in merged PR #%d; push them before finishing", state.PRNumber)
		return res, nil
	}
	a.closeCallerBlockAsync(ctx, params.CallerBlock)
	res.Closed = true
	res.Reason = params.Message
	if res.Reason == "" {
		res.Reason = fmt.Sprintf("delivered: PR #%d merged", state.PRNumber)
	}
	return res, nil
}

func (a *app) headDelivered(ctx context.Context, oid string) bool {
	if oid = strings.TrimSpace(oid); oid != "" {
		if _, _, err := a.runner.Run(ctx, "", "git", "merge-base", "--is-ancestor", "HEAD", oid); err == nil {
			return true
		}
	}
	out, _, err := a.runner.Run(ctx, "", "git", "rev-list", "--count", "HEAD", "--not", "--remotes")
	return err == nil && strings.TrimSpace(string(out)) == "0"
}

func (a *app) closeCallerBlockAsync(ctx context.Context, callerBlock string) {
	if strings.TrimSpace(callerBlock) == "" {
		return
	}
	_, _, _ = a.runner.Run(ctx, "", "sh", "-c", `(sleep 0.2; rex block close "$1") >/dev/null 2>&1 &`, "_", callerBlock)
}

func finishResultDoc(res ipc.FinishRunResult) *axi.Doc {
	fields := [][2]any{
		{"closed", res.Closed},
	}
	if res.Run.ID != "" {
		fields = append(fields, [2]any{"run_id", res.Run.ID})
		fields = append(fields, [2]any{"status", string(res.Run.Status)})
	}
	if res.Reason != "" {
		fields = append(fields, [2]any{"reason", res.Reason})
	}
	if res.PRNumber != 0 {
		prStr := fmt.Sprintf("#%d", res.PRNumber)
		if res.PRState != "" {
			prStr += " " + res.PRState
		}
		if res.PRURL != "" {
			prStr += " " + res.PRURL
		}
		fields = append(fields, [2]any{"pr", prStr})
	}
	if res.ChecksInfo != "" {
		fields = append(fields, [2]any{"checks", res.ChecksInfo})
	}
	return axi.NewDoc().Object("finish", fields)
}

func unsavedWorkHints(run model.Run) []string {
	hints := []string{}
	running := run.Status.IsActive() && run.Status != model.RunProvisioning && run.Status != model.RunDisconnected
	switch {
	case !run.Sandboxed():
		hints = append(hints, fmt.Sprintf("Run 'dispatch run close %s --save-progress' to snapshot changes onto a dispatch/saved/... git branch and return the worktree", run.ID))
	case !running:
		hints = append(hints, fmt.Sprintf("Run 'dispatch run shell %s' to look at the work and push it", run.ID))
	}
	hints = append(hints, fmt.Sprintf("Run 'dispatch run close %s --force' to close and discard the %s", run.ID, run.WorkspaceKind()))
	if running {
		hints = append(hints, fmt.Sprintf("Run 'dispatch run suspend %s' to stop the agent while keeping its %s", run.ID, run.WorkspaceKind()))
	}
	return hints
}
