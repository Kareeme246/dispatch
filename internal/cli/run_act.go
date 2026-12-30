package cli

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/rex"
	"github.com/spf13/cobra"
)

func (a *app) openURL(ctx context.Context, url string) error {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	if _, stderr, err := a.runner.Run(ctx, "", opener, url); err != nil {
		return fmt.Errorf("%s %s failed: %w: %s", opener, url, err, strings.TrimSpace(string(stderr)))
	}
	return nil
}

func (a *app) forwardRun(ctx context.Context, run model.Run, target string, urlOnly bool) (string, string, func(context.Context) error, error) {
	noHold := func(context.Context) error { return nil }
	if a.client.Ping(ctx) {
		res, err := a.client.ForwardRun(ctx, ipc.ForwardRunParams{ID: run.ID, Target: target})
		if err != nil {
			return "", "", noHold, err
		}
		if !urlOnly {
			err = a.openURL(ctx, res.URL)
		}
		return res.Target, res.URL, noHold, err
	}
	if target == "" {
		target = strings.TrimSpace(run.RexBlockID)
	}
	if target == "" {
		return "", "", noHold, fmt.Errorf("run %s has no rex block ID and --target was not provided", run.ID)
	}
	fwd, err := a.rex.StartForward(ctx, rex.ForwardOptions{RexHost: run.RexHost, SessionID: run.RexSessionID, Target: target, URLOnly: urlOnly})
	if err != nil {
		return "", "", noHold, err
	}
	return target, fwd.URL, func(ctx context.Context) error {
		if !fwd.Alive() {
			return nil
		}
		defer fwd.Close()
		_, _ = fmt.Fprintln(os.Stderr, "Forwarding until you press Ctrl+C (start the dispatch daemon to keep forwards in the background)")
		select {
		case <-ctx.Done():
		case <-fwd.Done():
		}
		return nil
	}, nil
}

func (a *app) newRunActionsCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "actions [run-id]",
		Short:   "List what agents are waiting on you for and how to answer",
		Example: "dispatch run actions\ndispatch run actions 20261211-120000-github42-ab12",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			if len(args) == 1 {
				run, err := a.loadRun(ctx, args[0])
				if err != nil {
					return err
				}
				return a.writeRunActions(run)
			}
			runs, err := a.actionableRuns(ctx)
			if err != nil {
				return err
			}
			return a.writeActionableRuns(runs)
		},
	}
}

func (a *app) actionableRuns(ctx context.Context) ([]model.Run, error) {
	var (
		all []model.Run
		err error
	)
	if a.client.Ping(ctx) {
		all, err = a.client.ListRuns(ctx, "", "")
	} else {
		all, err = a.store.ListActiveRuns()
	}
	if err != nil {
		return nil, runtimeError(err, "Run 'dispatch run ls' to list runs")
	}
	runs := make([]model.Run, 0, len(all))
	for _, r := range all {
		if len(r.AvailableActions()) > 0 {
			runs = append(runs, r)
		}
	}
	return runs, nil
}

func actionKinds(run model.Run) string {
	kinds := make([]string, 0, len(run.AvailableActions()))
	for _, act := range run.AvailableActions() {
		kinds = append(kinds, string(act.Kind))
	}
	return strings.Join(kinds, " ")
}

func (a *app) writeActionableRuns(runs []model.Run) error {
	if a.jsonOut {
		return a.writeJSON(runs)
	}
	doc := axi.NewDoc()
	if len(runs) == 0 {
		doc.KV("actions", "no agent is waiting for you")
		return a.writeDoc(doc)
	}
	rows := make([][]string, 0, len(runs))
	for _, r := range runs {
		rows = append(rows, []string{r.ID, r.Project, runIssueColumn(r), string(r.Status), r.StatusMsg, actionKinds(r)})
	}
	doc.Table("runs", []string{"id", "project", "issue", "status", "msg", "actions"}, rows)
	doc.Help(
		"Run 'dispatch run actions <run-id>' to read a permission prompt in full",
		"Run 'dispatch run act <run-id> <action>' to do one",
	)
	return a.writeDoc(doc)
}

func (a *app) writeRunActions(run model.Run) error {
	actions := run.AvailableActions()
	if a.jsonOut {
		if actions == nil {
			actions = []model.RunAction{}
		}
		return a.writeJSON(map[string]any{"run_id": run.ID, "status": run.Status, "blocked_on": run.BlockedOn, "actions": actions})
	}
	doc := axi.NewDoc().Object("run", [][2]any{{"id", run.ID}, {"status", string(run.Status)}, {"msg", run.StatusMsg}})
	if len(actions) == 0 {
		doc.KV("actions", "nothing to do for this run")
		return a.writeDoc(doc)
	}
	rows := make([][]string, 0, len(actions))
	var hints []string
	for _, act := range actions {
		since := ""
		if act.Pending && !act.Since.IsZero() {
			since = time.Since(act.Since).Round(time.Second).String()
		}
		rows = append(rows, []string{string(act.Kind), since, act.URL, act.Note})
		command := fmt.Sprintf("dispatch run act %s %s", run.ID, act.Kind)
		if act.PromptHash != "" {
			command += " --prompt " + act.PromptHash
		}
		hints = append(hints, "Run '"+command+"'")
	}
	doc.Table("actions", []string{"action", "waiting", "url", "note"}, rows)
	if approve, ok := run.Action(model.ActionApprove); ok {
		doc.List("prompt", strings.Split(approve.Prompt, "\n"))
	}
	doc.Help(hints...)
	return a.writeDoc(doc)
}

func (a *app) newRunActCmd() *cobra.Command {
	var (
		promptHash string
		urlOnly    bool
	)
	kinds := make([]string, 0, len(model.AllRunActionKinds))
	for _, k := range model.AllRunActionKinds {
		kinds = append(kinds, string(k))
	}
	cmd := &cobra.Command{
		Use:     "act <run-id> <action>",
		Short:   "Answer an agent: " + strings.Join(kinds, ", "),
		Example: "dispatch run act <run-id> open-board\ndispatch run act <run-id> approve --prompt 3f9c2a7d10b4e865",
		Args: exactArgs(2, "missing required arguments <run-id> <action>",
			"Run 'dispatch run actions' to see what agents are waiting for",
			"Run 'dispatch run act <run-id> <action>'",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			id, kind := strings.TrimSpace(args[0]), model.RunActionKind(strings.TrimSpace(args[1]))
			if !model.ValidRunActionKind(kind) {
				return usageError(fmt.Sprintf("unknown action %q", kind), "Use one of: "+strings.Join(kinds, ", "))
			}
			hash := strings.TrimSpace(promptHash)
			if hash == "" && (kind == model.ActionApprove || kind == model.ActionDeny) {
				return usageError(fmt.Sprintf("%s needs --prompt with the hash of the prompt you read", kind),
					fmt.Sprintf("Run 'dispatch run actions %s' to read the prompt and get its hash", id))
			}
			if err := a.client.EnsureRunning(ctx, a.cfg); err != nil {
				return runtimeError(err, "Run 'dispatch daemon start' to start the daemon")
			}
			res, err := a.client.RunAction(ctx, ipc.RunActionParams{
				ID: id, Kind: kind, PromptHash: hash, ViewerBlock: strings.TrimSpace(os.Getenv("REX_BLOCK")),
			})
			if err == nil && res.URL != "" && !urlOnly {
				err = a.openURL(ctx, res.URL)
			}
			if err != nil {
				return runtimeError(err,
					fmt.Sprintf("Run 'dispatch run actions %s' to see what the agent is waiting for now", id),
					fmt.Sprintf("Run 'dispatch run focus %s' to answer in its terminal", id),
				)
			}
			fields := [][2]any{{"run_id", res.Run.ID}, {"action", string(res.Kind)}, {"result", res.Message}}
			if res.URL != "" {
				fields = append(fields, [2]any{"url", res.URL})
			}
			return a.writeOutput(res, axi.NewDoc().Object("acted", fields).
				Help(fmt.Sprintf("Run 'dispatch run inspect %s' to check the run", res.Run.ID)))
		},
	}
	cmd.Flags().StringVar(&promptHash, "prompt", "", "Hash of the permission prompt you read (approve and deny refuse if it changed)")
	cmd.Flags().BoolVar(&urlOnly, "url-only", false, "Print the board URL without opening a browser")
	return cmd
}
