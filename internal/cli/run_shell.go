package cli

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/spf13/cobra"
)

func (a *app) newRunShellCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "shell <run-id>",
		Short:   "Open a shell in the sandbox of a run that is not active",
		Example: "dispatch run shell 20261211-120000-github42-ab12",
		Args: exactArgs(1, "missing required argument <run-id>",
			"Run 'dispatch run ls --history' to list past runs",
			"Run 'dispatch run shell <run-id>'",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			return a.runShell(cmd.Context(), args[0])
		},
	}
}

func (a *app) runShell(ctx context.Context, id string) error {
	if err := a.ensureDaemon(ctx); err != nil {
		return runtimeError(err, "Run 'dispatch daemon start' to start the background scheduler")
	}
	run, err := a.loadRun(ctx, id)
	if err != nil {
		return err
	}
	if run.IsMirror() {
		return a.onServer(ctx, run.Owner, "run", "shell", run.ID)
	}
	inspect := fmt.Sprintf("Run 'dispatch run inspect %s' to see its state", run.ID)
	if !run.Sandboxed() {
		where := "it has no worktree any more"
		if run.WorktreePath != "" {
			where = "its worktree is " + axi.CollapseHome(run.WorktreePath)
		}
		return runtimeError(fmt.Errorf("run %s has no sandbox; %s", run.ID, where), inspect)
	}
	if !a.isInteractive() {
		return runtimeError(errors.New("a shell needs a terminal"), fmt.Sprintf("Run 'dispatch run shell %s' in a terminal yourself", run.ID))
	}
	a.step("Starting the sandbox of run " + run.ID)
	session, err := a.client.OpenShell(ctx, run.ID)
	if err != nil {
		return runtimeError(err, inspect)
	}
	err = a.attach(ctx, session.Argv)
	a.step("Stopping the sandbox")
	closed := session.Close()
	var ended *exec.ExitError
	if err != nil && !errors.As(err, &ended) {
		return runtimeError(errors.Join(fmt.Errorf("open the shell: %w", err), closed), inspect)
	}
	if closed != nil {
		return runtimeError(closed, inspect)
	}
	return a.writeOutput(map[string]any{"run_id": run.ID, "sandbox": strings.TrimSpace(run.Sandbox.Name)},
		axi.NewDoc().Object("shell_closed", [][2]any{{"run_id", run.ID}, {"sandbox", run.Sandbox.Name}}).
			Help(fmt.Sprintf("Run 'dispatch run resume %s' to let its agent carry on", run.ID),
				fmt.Sprintf("Run 'dispatch run cleanup %s' to remove the sandbox", run.ID)))
}
