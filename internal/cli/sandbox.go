package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/sandbox"
	"github.com/Kareeme246/dispatch/internal/service"
	"github.com/spf13/cobra"
)

const sandboxProviderKey = "sandbox.provider"

func (a *app) newSandboxCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "sandbox",
		Short:   "Set up, check and test the sandboxes that agents run in",
		Example: "dispatch sandbox setup openshell\ndispatch sandbox check\ndispatch sandbox test --harness claude",
		Args:    groupArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a.renderHelp(cmd)
			return nil
		},
	}
	cmd.AddCommand(a.newSandboxSetupCmd(), a.newSandboxCheckCmd(), a.newSandboxTestCmd())
	return cmd
}

func sandboxTool(raw string) (model.SandboxProvider, error) {
	provider, err := model.ParseSandboxProvider(strings.ToLower(strings.TrimSpace(raw)))
	if err == nil && provider == model.SandboxNone {
		err = errors.New("none needs no sandbox tool (valid: docker, openshell, tart)")
	}
	if err != nil {
		return "", usageError(err.Error(), "Run 'dispatch sandbox setup docker'", "Run 'dispatch sandbox setup tart'")
	}
	return provider, nil
}

func (a *app) newSandboxSetupCmd() *cobra.Command {
	var agents []string
	var opts sandbox.SetupOptions
	var host string
	cmd := &cobra.Command{
		Use:     "setup <docker|openshell|tart>",
		Short:   "Build missing agent images and set missing credentials for sandboxes",
		Example: "dispatch sandbox setup docker\ndispatch sandbox setup tart --agent claude,codex\ndispatch sandbox setup openshell --host worker1",
		Args: exactArgs(1, "missing required argument <docker|openshell|tart>",
			"Run 'dispatch sandbox setup docker'",
			"Run 'dispatch sandbox setup tart'",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			provider, err := sandboxTool(args[0])
			if err != nil {
				return err
			}
			if err := a.initRuntime(); err != nil {
				return err
			}
			if host != "" && !strings.EqualFold(host, "local") {
				remote := []string{"sandbox", "setup", string(provider)}
				if len(agents) > 0 {
					remote = append(remote, "--agent", strings.Join(agents, ","))
				}
				if opts.RebuildImages {
					remote = append(remote, "--rebuild-images")
				}
				if opts.ReplaceCredentials {
					remote = append(remote, "--replace-credentials")
				}
				return a.onServer(cmd.Context(), host, remote...)
			}
			return a.setupSandbox(cmd.Context(), provider, agents, opts)
		},
	}
	cmd.Flags().StringSliceVar(&agents, "agent", nil, "Agents to prepare (claude|codex|agy, default=the installed ones)")
	cmd.Flags().StringVar(&host, "host", "", "Server to set up over ssh (default=this machine)")
	cmd.Flags().BoolVar(&opts.RebuildImages, "rebuild-images", false, "Build the images again, to update the agents in them")
	cmd.Flags().BoolVar(&opts.ReplaceCredentials, "replace-credentials", false, "Ask for the credentials again, also when they are already set")
	return cmd
}

func (a *app) setupSandbox(ctx context.Context, provider model.SandboxProvider, agents []string, opts sandbox.SetupOptions) error {
	if !a.isInteractive() {
		return runtimeError(errors.New("setup asks for credentials, so it needs a terminal"),
			fmt.Sprintf("Run 'dispatch sandbox setup %s' in a terminal yourself", provider))
	}
	if err := a.useLoginPath(ctx); err != nil {
		return runtimeError(err)
	}
	agents, err := a.sandboxAgents(ctx, agents)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "dispatch-sandbox-")
	if err != nil {
		return runtimeError(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	retry := fmt.Sprintf("Run 'dispatch sandbox setup %s' again after fixing it", provider)
	release, err := a.cfg.Lock("sandbox-setup-"+string(provider)+".lock", false)
	if errors.Is(err, config.ErrLocked) {
		return runtimeError(fmt.Errorf("another %s sandbox setup is running on this machine", provider),
			fmt.Sprintf("Wait for it to finish, then run 'dispatch sandbox setup %s' again", provider))
	}
	if err != nil {
		return runtimeError(err, retry)
	}
	defer release()
	if err := a.runSetupSteps(ctx, provider, agents, dir, opts); err != nil {
		return runtimeError(err, retry)
	}
	if err := sandbox.NoteUsed(a.cfg.BaseDir, provider); err != nil {
		return runtimeError(err, retry)
	}
	return a.checkSandbox(ctx, ipc.SandboxParams{Provider: provider},
		fmt.Sprintf("Run 'dispatch sandbox test --provider %s' to try the credentials", provider),
		fmt.Sprintf("Run 'dispatch config set %s %s' to run every new agent in a sandbox", sandboxProviderKey, provider),
	)
}

func (a *app) runSetupSteps(ctx context.Context, provider model.SandboxProvider, agents []string, dir string, opts sandbox.SetupOptions) error {
	settings := func() (config.SandboxConfig, error) { return config.ReadSandbox(a.cfg.BaseDir) }
	for {
		steps, err := sandbox.SetupSteps(ctx, provider, settings, agents, dir, opts)
		if err != nil {
			return err
		}
		if len(steps) == 0 {
			return a.reportNothingToSetUp(provider, agents, settings)
		}
		for _, step := range steps {
			a.step(step.Title)
			if err := a.attach(ctx, step.Argv); err != nil {
				return fmt.Errorf("%s: %w", strings.ToLower(step.Title), err)
			}
		}
		if steps[0].ID != sandbox.LoginStep {
			return nil
		}
		opts.AfterLogin = true
	}
}

func (a *app) reportNothingToSetUp(provider model.SandboxProvider, agents []string, settings func() (config.SandboxConfig, error)) error {
	current, err := settings()
	if err != nil {
		return err
	}
	message := "Everything is ready for " + strings.Join(agents, ", ") + "; there was nothing to set up."
	if slices.ContainsFunc(agents, func(agent string) bool { return current.Image[agent] == "" }) {
		message += fmt.Sprintf(" To update the agents in the images, run 'dispatch sandbox setup %s --rebuild-images'.", provider)
	}
	a.note(message)
	return nil
}

func (a *app) sandboxAgents(ctx context.Context, asked []string) ([]string, error) {
	agents := []string{}
	for _, agent := range asked {
		agent = strings.ToLower(strings.TrimSpace(agent))
		if !slices.Contains(config.SandboxAgents, agent) {
			return nil, usageError(fmt.Sprintf("%q cannot run in a sandbox (valid: %s)", agent, strings.Join(config.SandboxAgents, ", ")))
		}
		if !slices.Contains(agents, agent) {
			agents = append(agents, agent)
		}
	}
	if len(agents) > 0 {
		return agents, nil
	}
	for _, info := range a.harnesses.DetectInstalledEnabled(ctx) {
		if agent, err := a.harnesses.SandboxAgent(info.Name); err == nil && !slices.Contains(agents, agent) {
			agents = append(agents, agent)
		}
	}
	if len(agents) == 0 {
		return nil, usageError("no agent that can run in a sandbox is installed here; name the ones to prepare", "Run the command again with '--agent claude'")
	}
	return agents, nil
}

func (a *app) useLoginPath(ctx context.Context) error {
	if os.Getenv("SSH_CONNECTION") == "" {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	return os.Setenv("PATH", service.LoginPath(ctx, a.runner, home, os.Getenv("SHELL")))
}

func (a *app) attach(ctx context.Context, argv []string) error {
	if a.opts.Attach != nil {
		return a.opts.Attach(ctx, argv)
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "SSH_AUTH_SOCK=") })
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func (a *app) newSandboxCheckCmd() *cobra.Command {
	var harness string
	cmd := &cobra.Command{
		Use:     "check [docker|openshell|tart]",
		Short:   "Check whether agents can start in a sandbox, and say how to fix it",
		Example: "dispatch sandbox check\ndispatch sandbox check tart --harness claude",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			params := ipc.SandboxParams{Harness: strings.TrimSpace(harness)}
			if len(args) > 0 {
				provider, err := sandboxTool(args[0])
				if err != nil {
					return err
				}
				params.Provider = provider
			}
			if err := a.initRuntime(); err != nil {
				return err
			}
			return a.checkSandbox(cmd.Context(), params, "Run 'dispatch sandbox test' to start one and ask its agent for an answer")
		},
	}
	cmd.Flags().StringVar(&harness, "harness", "", "Check only this harness (default=every enabled harness that can run in a sandbox)")
	return cmd
}

func (a *app) checkSandbox(ctx context.Context, params ipc.SandboxParams, hints ...string) error {
	if err := a.ensureDaemon(ctx); err != nil {
		return runtimeError(err, "Run 'dispatch daemon start' to start the background scheduler")
	}
	report, err := a.client.CheckSandbox(ctx, params)
	if err != nil {
		return runtimeError(err, "Run 'dispatch sandbox check openshell' to check one before you turn it on", "Run 'dispatch config show' to see the current setting")
	}
	doc := axi.NewDoc().Object("sandbox", [][2]any{{"provider", string(report.Provider)}, {"ready", report.Ready}})
	doc.Table("checks", []string{"host", "harness", "check", "ok", "message", "fix"}, sandboxCheckRows(report.Checks))
	if !report.Ready {
		hints = []string{fmt.Sprintf("Run 'dispatch sandbox setup %s' to set up what is missing", report.Provider)}
	}
	if err := a.writeOutput(report, doc.Help(hints...)); err != nil {
		return err
	}
	if !report.Ready {
		return &ExitError{Code: 1, Msg: report.Problem(), Silent: true}
	}
	return nil
}

func sandboxCheckRows(checks []ipc.SandboxCheck) [][]string {
	rows := [][]string{}
	at := map[ipc.SandboxCheck]int{}
	for _, check := range checks {
		key := check
		key.Harness = ""
		if i, seen := at[key]; seen {
			rows[i][1] += " " + check.Harness
			continue
		}
		at[key] = len(rows)
		rows = append(rows, []string{check.Host, check.Harness, check.ID, strconv.FormatBool(check.OK), check.Message, check.Fix})
	}
	return rows
}

func (a *app) newSandboxTestCmd() *cobra.Command {
	var provider, harness, project string
	cmd := &cobra.Command{
		Use:     "test",
		Short:   "Start a sandbox, clone a repository, ask the agent for one answer and remove it",
		Example: "dispatch sandbox test\ndispatch sandbox test --harness claude --project app",
		Args:    exactArgs(0, "dispatch sandbox test accepts no positional arguments", "Run 'dispatch sandbox test --harness claude'"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			params := ipc.SandboxParams{Harness: strings.TrimSpace(harness), Project: strings.TrimSpace(project)}
			if provider != "" {
				named, err := sandboxTool(provider)
				if err != nil {
					return err
				}
				params.Provider = named
			}
			if err := a.initRuntime(); err != nil {
				return err
			}
			if err := a.ensureDaemon(cmd.Context()); err != nil {
				return runtimeError(err, "Run 'dispatch daemon start' to start the background scheduler")
			}
			a.step("Starting a sandbox and asking its agent for an answer")
			result, err := a.client.TestSandbox(cmd.Context(), params)
			if err != nil {
				return runtimeError(err, "Run 'dispatch sandbox check' to see what is missing")
			}
			doc := axi.NewDoc().Object("sandbox_test", [][2]any{
				{"provider", string(result.Provider)},
				{"harness", result.Harness},
				{"repo", result.Repo},
				{"answer", result.Answer},
			}).Help(fmt.Sprintf("Run 'dispatch config set %s %s' to run every new agent in a sandbox", sandboxProviderKey, result.Provider))
			return a.writeOutput(result, doc)
		},
	}
	cmd.Flags().StringVar(&provider, "provider", "", "Sandbox tool to test (docker|openshell|tart, default=the sandbox.provider setting)")
	cmd.Flags().StringVar(&harness, "harness", "", "Harness to ask (default=the first one that can run in a sandbox)")
	cmd.Flags().StringVar(&project, "project", "", "Registered project to clone (default=the first one on github.com)")
	return cmd
}

func (a *app) sandboxSetting(ctx context.Context, value string, force bool) (func(*config.Config), error) {
	provider, err := model.ParseSandboxProvider(strings.ToLower(value))
	if err != nil {
		return nil, usageError(err.Error(), "Run 'dispatch config set sandbox.provider openshell'", "Run 'dispatch config set sandbox.provider none'")
	}
	if provider != model.SandboxNone && !force {
		if err := a.sandboxReady(ctx, provider); err != nil {
			return nil, runtimeError(fmt.Errorf("no machine can start %s sandboxes: %w", provider, err),
				fmt.Sprintf("Run 'dispatch sandbox setup %s' to set it up", provider),
				fmt.Sprintf("Run 'dispatch config set %s %s --force' to set it anyway; new runs wait until a machine is ready", sandboxProviderKey, provider),
			)
		}
	}
	return func(c *config.Config) { c.Sandbox.Provider = provider }, nil
}

func (a *app) sandboxReady(ctx context.Context, provider model.SandboxProvider) error {
	if err := a.ensureDaemon(ctx); err != nil {
		return err
	}
	report, err := a.client.CheckSandbox(ctx, ipc.SandboxParams{Provider: provider})
	switch {
	case err != nil:
		return err
	case !report.Ready:
		return errors.New(report.Problem())
	default:
		return nil
	}
}
