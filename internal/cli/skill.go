package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/agentskill"
	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/spf13/cobra"
)

func agentEnv() (agentskill.Env, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return agentskill.Env{}, err
	}
	return agentskill.Env{Home: home, Getenv: os.Getenv, LookPath: exec.LookPath}, nil
}

func (a *app) newSkillCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "skill",
		Short: "Teach coding agents (Claude Code, Codex, Antigravity, ...) to use dispatch",
		Example: "dispatch skill setup\n" +
			"dispatch skill status\n" +
			"dispatch skill show",
		Args: groupArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a.renderHelp(cmd)
			return nil
		},
	}

	var opts agentskill.Options
	agentFlagHelp := "Only this agent: " + strings.Join(agentskill.AgentIDs(), ", ") + " (repeatable; default: every agent found)"
	setupCmd := &cobra.Command{
		Use:   "setup",
		Short: "Install the dispatch skill and a session-start hook into the coding agents on this machine",
		Example: "dispatch skill setup\n" +
			"dispatch skill setup --agent claude --agent codex\n" +
			"dispatch skill setup --dry-run",
		Args: exactArgs(0, "dispatch skill setup accepts no positional arguments", "Run 'dispatch skill setup'"),
		RunE: func(_ *cobra.Command, _ []string) error {
			env, err := agentEnv()
			if err != nil {
				return runtimeError(err)
			}
			changes, err := agentskill.Setup(env, opts)
			if err != nil {
				return usageError(err.Error(), "Run 'dispatch skill status' to see each agent's state")
			}
			return a.writeSkillChanges(changes, opts.DryRun,
				"Start a new agent session to pick up the skill and hook",
				"If an agent asks you to approve a new hook, approve the one that runs 'dispatch skill context'",
				"Run 'dispatch skill status' to check every agent",
			)
		},
	}
	setupCmd.Flags().StringArrayVar(&opts.Agents, "agent", nil, agentFlagHelp)
	setupCmd.Flags().BoolVar(&opts.DryRun, "dry-run", false, "Report what would change without changing anything")
	setupCmd.Flags().BoolVar(&opts.Force, "force", false, "Replace a skill named dispatch that dispatch did not install")
	setupCmd.Flags().BoolVar(&opts.NoHooks, "no-hooks", false, "Install only the skill, not the session-start hook")

	var removeOpts agentskill.Options
	removeCmd := &cobra.Command{
		Use:     "remove",
		Short:   "Remove the dispatch skill and hook from coding agents",
		Example: "dispatch skill remove\ndispatch skill remove --agent codex",
		Args:    exactArgs(0, "dispatch skill remove accepts no positional arguments", "Run 'dispatch skill remove'"),
		RunE: func(_ *cobra.Command, _ []string) error {
			env, err := agentEnv()
			if err != nil {
				return runtimeError(err)
			}
			changes, err := agentskill.Remove(env, removeOpts)
			if err != nil {
				return usageError(err.Error(), "Run 'dispatch skill status' to see each agent's state")
			}
			return a.writeSkillChanges(changes, removeOpts.DryRun, "Run 'dispatch skill setup' to install it again")
		},
	}
	removeCmd.Flags().StringArrayVar(&removeOpts.Agents, "agent", nil, "Only this agent: "+strings.Join(agentskill.AgentIDs(), ", ")+" (repeatable; default: all)")
	removeCmd.Flags().BoolVar(&removeOpts.DryRun, "dry-run", false, "Report what would change without changing anything")

	statusCmd := &cobra.Command{
		Use:     "status",
		Short:   "Report whether each agent has the dispatch skill and hook",
		Example: "dispatch skill status\ndispatch skill status --json",
		Args:    exactArgs(0, "dispatch skill status accepts no positional arguments", "Run 'dispatch skill status'"),
		RunE: func(_ *cobra.Command, _ []string) error {
			env, err := agentEnv()
			if err != nil {
				return runtimeError(err)
			}
			statuses, err := agentskill.Inspect(env, nil)
			if err != nil {
				return runtimeError(err)
			}
			if a.jsonOut {
				return a.writeJSON(statuses)
			}
			rows := make([][]string, 0, len(statuses))
			needsSetup := false
			for _, s := range statuses {
				found := "no"
				if s.Found {
					found = "yes"
					needsSetup = needsSetup || s.Skill != agentskill.StateCurrent || (s.Hook != agentskill.StateCurrent && s.Hook != agentskill.StateUnsupported)
				}
				rows = append(rows, []string{s.ID, s.Name, found, string(s.Skill), string(s.Hook), axi.CollapseHome(s.SkillPath), axi.CollapseHome(s.HookPath)})
			}
			hints := []string{"Run 'dispatch skill show' to read the guide agents get"}
			if needsSetup {
				hints = append([]string{"Run 'dispatch skill setup' to install or update the skill and hooks"}, hints...)
			}
			doc := axi.NewDoc().Table("agents", []string{"id", "name", "found", "skill", "hook", "skill_path", "hook_path"}, rows).Help(hints...)
			return a.writeDoc(doc)
		},
	}

	showCmd := &cobra.Command{
		Use:     "show",
		Short:   "Print the guide the dispatch skill gives agents",
		Example: "dispatch skill show",
		Args:    exactArgs(0, "dispatch skill show accepts no positional arguments", "Run 'dispatch skill show'"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprint(cmd.OutOrStdout(), agentskill.Guide())
			return err
		},
	}

	var contextAgent string
	contextCmd := &cobra.Command{
		Use:    "context",
		Short:  "Print the session-start context the agent hooks inject",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			text := a.sessionContext()
			if contextAgent == "antigravity" {
				payload := map[string]any{"injectSteps": []any{map[string]any{"systemMessage": map[string]any{"systemMessage": text}}}}
				return json.NewEncoder(cmd.OutOrStdout()).Encode(payload)
			}
			_, err := fmt.Fprint(cmd.OutOrStdout(), text)
			return err
		},
	}
	contextCmd.Flags().StringVar(&contextAgent, "agent", "claude", "Agent whose hook format to print")

	cmd.AddCommand(setupCmd, statusCmd, removeCmd, showCmd, contextCmd)
	return cmd
}

func (a *app) writeSkillChanges(changes []agentskill.Change, dryRun bool, hints ...string) error {
	if a.jsonOut {
		return a.writeJSON(changes)
	}
	rows := make([][]string, 0, len(changes))
	for _, c := range changes {
		action := c.Action
		if dryRun && action != "unchanged" {
			action = "would be " + action
		}
		rows = append(rows, []string{c.Agent, c.Item, action, axi.CollapseHome(c.Path)})
	}
	if len(rows) == 0 {
		hints = append([]string{"Nothing to change"}, hints...)
	}
	return a.writeDoc(axi.NewDoc().Table("changes", []string{"agent", "item", "action", "path"}, rows).Help(hints...))
}

func (a *app) sessionContext() string {
	var b strings.Builder
	b.WriteString("dispatch: runs coding agents on GitHub issues on this machine or on remote Rex hosts, each in its own worktree.\n")
	b.WriteString("skill: read the dispatch skill (or run `dispatch skill show`) before dispatching or managing runs\n")
	if err := a.initRuntime(); err != nil {
		return b.String()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	hostNames := make([]string, 0, 4)
	for _, h := range a.hosts.ListAll(ctx, nil, nil) {
		hostNames = append(hostNames, h.Alias)
	}
	b.WriteString("hosts: " + strings.Join(hostNames, ",") + " (dispatch host ls shows headroom)\n")
	if projects, err := a.store.ListProjects(); err == nil && len(projects) > 0 {
		names := make([]string, 0, len(projects))
		for _, p := range projects {
			names = append(names, p.Name)
		}
		b.WriteString("projects: " + strings.Join(names, ",") + "\n")
	}
	runs, err := a.store.ListRuns(store.RunFilter{})
	if err != nil {
		return b.String()
	}
	b.WriteString("live_runs: " + liveRunSummary(runs) + "\n")
	return b.String()
}

func liveRunSummary(runs []model.Run) string {
	counts := map[string]int{}
	for _, r := range runs {
		switch {
		case r.Status == model.RunBlocked || r.Status == model.RunIdle:
			counts["waiting for the user"]++
		case r.Status == model.RunParked:
			counts["parked"]++
		case r.Status == model.RunAwaitingMerge:
			counts["awaiting merge"]++
		case r.Status == model.RunDisconnected:
			counts["disconnected"]++
		case r.Status == model.RunQueued:
			counts["queued"]++
		case r.Status.IsActive():
			counts["working"]++
		}
	}
	parts := make([]string, 0, 6)
	for _, key := range []string{"working", "waiting for the user", "disconnected", "parked", "awaiting merge", "queued"} {
		if counts[key] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[key], key))
		}
	}
	if len(parts) == 0 {
		return "none (dispatch run ls --history lists past runs)"
	}
	return strings.Join(parts, ", ") + " (dispatch run ls)"
}
