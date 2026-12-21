package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/daemon"
	"github.com/Kareeme246/dispatch/internal/delivery"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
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
			var (
				run model.Run
				err error
			)
			if a.client.Ping(ctx) {
				run, err = a.client.SuspendRun(ctx, id)
			} else {
				d := daemon.New(a.cfg, a.store, a.runner)
				run, err = d.SuspendRun(ctx, id)
			}
			if err != nil {
				return runtimeError(err,
					"Run 'dispatch run ls' to inspect live runs",
					fmt.Sprintf("Run 'dispatch run close %s' to close and clean up a run instead", id),
				)
			}
			doc := runDetailDoc(run,
				fmt.Sprintf("Run 'dispatch run resume %s' to restart the agent in its kept worktree", run.ID),
				fmt.Sprintf("Run 'dispatch run close %s' to close and return the worktree", run.ID),
			)
			return a.writeOutput(run, doc)
		},
	}
}

func (a *app) newRunCloseCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:     "close <run-id>",
		Short:   "Close an agent session, return its worktree, and move the run to history",
		Example: "dispatch run close 20261211-120000-github42-ab12\ndispatch run close <run-id> --force",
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
			var (
				res ipc.CloseRunResult
				err error
			)
			if a.client.Ping(ctx) {
				res, err = a.client.CloseRun(ctx, id, force)
			} else {
				d := daemon.New(a.cfg, a.store, a.runner)
				res, err = d.CloseRun(ctx, id, force)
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
			if res.NeedsForce {
				reason := strings.TrimSpace(res.KeepReason)
				if reason == "" {
					reason = "unverified worktree changes"
				}
				return runtimeError(
					fmt.Errorf("refusing to close run %s without --force: worktree has %s", res.Run.ID, reason),
					fmt.Sprintf("Run 'dispatch run close %s --force' to close and discard the worktree", res.Run.ID),
					fmt.Sprintf("Run 'dispatch run suspend %s' to stop the agent while keeping its worktree", res.Run.ID),
				)
			}
			doc := runDetailDoc(res.Run,
				"Run 'dispatch run ls' to view remaining live runs",
				"Run 'dispatch run ls --history' to view finished and closed runs",
			)
			return a.writeOutput(res.Run, doc)
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Discard uncommitted or unpushed worktree changes without prompting")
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
	localSelfClose := false

	if params.ID != "" {
		if a.client.Ping(ctx) {
			if _, err := a.client.GetRun(ctx, params.ID); err == nil {
				useDaemon = true
			}
		}
		if !useDaemon {
			if run, err := a.store.GetRun(params.ID); err == nil {
				useLocalStore = true
				localSelfClose = params.CallerBlock != "" && params.CallerBlock == strings.TrimSpace(run.RexBlockID)
			} else if !errors.Is(err, store.ErrNotFound) {
				return ipc.FinishRunResult{}, err
			}
		}
	}

	if !useDaemon && !useLocalStore {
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
			res, err = a.client.FinishRun(ctx, params)
		} else {
			res, err = localDaemon.FinishRun(ctx, params)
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

type standalonePR struct {
	Number     int    `json:"number"`
	URL        string `json:"url"`
	State      string `json:"state"`
	HeadRefOid string `json:"headRefOid"`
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

	for {
		pr, err := a.standaloneFindPR(ctx, repo, branch)
		if err != nil {
			return ipc.FinishRunResult{}, err
		}
		state := strings.ToLower(strings.TrimSpace(pr.State))
		if state == delivery.PRMerged {
			if oid := strings.TrimSpace(pr.HeadRefOid); oid != "" && !a.isHeadAncestorOf(ctx, oid) {
				return ipc.FinishRunResult{
					Closed:   false,
					Reason:   fmt.Sprintf("worktree has unpushed commits not in merged PR #%d (%s)", pr.Number, oid),
					PRNumber: pr.Number,
					PRURL:    pr.URL,
					PRState:  state,
				}, nil
			}
			a.closeCallerBlockAsync(ctx, params.CallerBlock)
			msg := params.Message
			if msg == "" {
				msg = fmt.Sprintf("delivered: PR #%d merged", pr.Number)
			}
			return ipc.FinishRunResult{
				Closed:   true,
				Reason:   msg,
				PRNumber: pr.Number,
				PRURL:    pr.URL,
				PRState:  state,
			}, nil
		}

		res := ipc.FinishRunResult{
			Closed:   false,
			PRNumber: pr.Number,
			PRURL:    pr.URL,
			PRState:  state,
		}
		switch state {
		case delivery.PROpen:
			checks, cerr := a.standaloneInspectPRChecks(ctx, repo, pr.Number)
			if cerr != nil {
				res.Waiting = true
				res.Reason = fmt.Sprintf("PR #%d is open (could not inspect CI checks: %v)", pr.Number, cerr)
			} else {
				res.ChecksInfo = checks.Summary()
				if checks.State == delivery.PRMerged {
					continue
				}
				switch {
				case checks.Failed > 0:
					res.Reason = fmt.Sprintf("PR #%d has failing CI checks: %s", pr.Number, strings.Join(checks.FailedNames, ", "))
				case checks.Pending > 0:
					res.Waiting = true
					res.Reason = fmt.Sprintf("PR #%d is open; CI checks still running (%s)", pr.Number, checks.Summary())
				case checks.IsMergeBlocked():
					res.Reason = fmt.Sprintf("PR #%d merge is blocked (%s)", pr.Number, strings.ToLower(checks.MergeStateStatus))
				default:
					res.Reason = fmt.Sprintf("PR #%d checks passed, but PR is not merged yet", pr.Number)
				}
			}
		case delivery.PRClosed:
			res.Reason = fmt.Sprintf("PR #%d was closed without merging", pr.Number)
		default:
			res.Reason = fmt.Sprintf("no merged PR found for branch %s", branch)
		}

		if !res.Waiting || !wait {
			return res, nil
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

func (a *app) standaloneFindPR(ctx context.Context, repo, branch string) (standalonePR, error) {
	args := []string{"pr", "list"}
	if repo != "" {
		args = append(args, "-R", repo)
	}
	args = append(args, "--head", branch, "--state", "all", "--limit", "10", "--json", "number,url,state,headRefOid")
	out, stderr, err := a.runner.Run(ctx, "", "gh", args...)
	if err != nil {
		if msg := strings.TrimSpace(string(stderr)); msg != "" {
			return standalonePR{}, fmt.Errorf("gh pr list: %s: %w", msg, err)
		}
		return standalonePR{}, fmt.Errorf("gh pr list: %w", err)
	}
	var prs []standalonePR
	if err := json.Unmarshal(out, &prs); err != nil {
		return standalonePR{}, fmt.Errorf("parse gh pr list: %w", err)
	}
	rank := map[string]int{delivery.PRMerged: 3, delivery.PROpen: 2, delivery.PRClosed: 1}
	var best standalonePR
	bestRank := 0
	for _, pr := range prs {
		r := rank[strings.ToLower(strings.TrimSpace(pr.State))]
		if r < bestRank || (r == bestRank && pr.Number < best.Number) {
			continue
		}
		best = pr
		bestRank = r
	}
	return best, nil
}

func (a *app) standaloneInspectPRChecks(ctx context.Context, repo string, prNumber int) (delivery.PRChecks, error) {
	args := []string{"pr", "view", strconv.Itoa(prNumber)}
	if repo != "" {
		args = append(args, "-R", repo)
	}
	args = append(args, "--json", "state,mergeStateStatus,statusCheckRollup")
	out, stderr, err := a.runner.Run(ctx, "", "gh", args...)
	if err != nil {
		if msg := strings.TrimSpace(string(stderr)); msg != "" {
			return delivery.PRChecks{}, fmt.Errorf("gh pr view: %s: %w", msg, err)
		}
		return delivery.PRChecks{}, fmt.Errorf("gh pr view: %w", err)
	}
	return delivery.ParsePRChecks(out)
}

func (a *app) isHeadAncestorOf(ctx context.Context, oid string) bool {
	_, _, err := a.runner.Run(ctx, "", "git", "merge-base", "--is-ancestor", "HEAD", oid)
	return err == nil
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
