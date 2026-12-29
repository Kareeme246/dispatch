package cli

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/spf13/cobra"
)

func (a *app) applySourceFlags(ctx context.Context, proj model.Project, set []string, unset []string) (model.Project, []string, error) {
	var notes []string
	for _, raw := range unset {
		name := strings.ToLower(strings.TrimSpace(raw))
		if _, ok := proj.Sources[name]; !ok {
			return proj, nil, usageError(fmt.Sprintf("project %q has no %q source", proj.Name, name),
				fmt.Sprintf("Run 'dispatch project inspect %s' to see its sources", proj.Name),
			)
		}
		proj = proj.WithoutSource(name)
	}
	for _, raw := range set {
		name, scope, _ := strings.Cut(raw, "=")
		name = strings.ToLower(strings.TrimSpace(name))
		scope = strings.TrimSpace(scope)
		if issues.IsInternal(name) {
			return proj, nil, usageError("dispatch issues are always on for every project and take no source setting",
				fmt.Sprintf("Run 'dispatch run start --project %s --title \"...\"' to dispatch an agent with a new dispatch issue", proj.Name),
			)
		}
		prov, ok := a.issues.Get(name)
		if !ok {
			return proj, nil, usageError(fmt.Sprintf("unknown issue source %q (valid: %s)", name, strings.Join(a.issues.Names(), ", ")),
				"Run 'dispatch connector ls' to list issue sources",
				"Run 'dispatch connector add <name> --command <path>' to add a connector",
			)
		}
		if name == model.SourceGitHub && scope == "" {
			return proj, nil, usageError("github needs a repository slug (owner/repo) or off",
				fmt.Sprintf("Run 'dispatch project set %s --source github=owner/repo'", proj.Name),
				fmt.Sprintf("Run 'dispatch project set %s --source github=off' to disable GitHub issues", proj.Name),
			)
		}
		if name == model.SourceLinear && scope == "" {
			return proj, nil, usageError("linear needs a team key or project name, such as --source linear=ENG or --source linear=ENG/Project",
				fmt.Sprintf("Run 'dispatch project set %s --source linear=<TEAM>' or '--source linear=<TEAM>/<Project>'", proj.Name),
			)
		}
		if !issues.ValidScope(scope) {
			return proj, nil, usageError(fmt.Sprintf("invalid scope for %s: use up to 128 printable characters", name))
		}
		if name == model.SourceGitHub || prov.Available() {
			canonical, err := prov.ValidateScope(ctx, scope)
			if err != nil {
				return proj, nil, runtimeError(fmt.Errorf("check %s scope %q: %w", name, scope, err),
					"Run 'dispatch connector ls' to check the connector",
				)
			}
			scope = canonical
		} else {
			notes = append(notes, fmt.Sprintf("%s is not set up yet (%s); %q was saved unchecked", prov.DisplayName(), prov.StatusNote(), scope))
		}
		proj = proj.WithSource(name, scope)
	}
	return proj, notes, nil
}

func (a *app) newProjectSetCmd() *cobra.Command {
	var (
		setSources   []string
		unsetSources []string
		setSandbox   string
	)
	cmd := &cobra.Command{
		Use:   "set <name>",
		Short: "Change a registered project's issue sources or sandbox provider",
		Example: strings.Join([]string{
			"dispatch project set app --source linear=ENG",
			"dispatch project set ios-app --sandbox tart",
			"dispatch project set ios-app --sandbox inherit",
		}, "\n"),
		Args: exactArgs(1, "missing required argument <name>",
			"Run 'dispatch project ls' to list registered projects",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			sandboxChanged := cmd.Flags().Changed("sandbox")
			if len(setSources) == 0 && len(unsetSources) == 0 && !sandboxChanged {
				return usageError("nothing to change: pass --source, --unset-source, or --sandbox",
					fmt.Sprintf("Run 'dispatch project set %s --source linear=<TEAM>'", args[0]),
					fmt.Sprintf("Run 'dispatch project set %s --sandbox tart'", args[0]),
				)
			}
			proj, err := a.store.GetProject(args[0])
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return runtimeError(fmt.Errorf("project %q not found", args[0]),
						"Run 'dispatch project ls' to list registered projects",
					)
				}
				return runtimeError(err, "Run 'dispatch project ls' to list registered projects")
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			updated, notes, err := a.applySourceFlags(ctx, proj, setSources, unsetSources)
			if err != nil {
				return err
			}
			if sandboxChanged {
				raw := strings.ToLower(strings.TrimSpace(setSandbox))
				switch raw {
				case "", "inherit":
					updated.SandboxProvider = ""
				case "none":
					return usageError("projects cannot disable sandboxing with --sandbox none; pass --sandbox inherit to follow the global sandbox.provider",
						fmt.Sprintf("Run 'dispatch project set %s --sandbox inherit'", args[0]),
						fmt.Sprintf("Run 'dispatch project set %s --sandbox tart'", args[0]),
					)
				default:
					provider, perr := model.ParseSandboxProvider(raw)
					if perr != nil {
						return usageError(perr.Error(), fmt.Sprintf("Run 'dispatch project set %s --sandbox tart'", args[0]))
					}
					updated.SandboxProvider = provider
				}
			}
			saved, err := a.store.UpsertProject(updated)
			if err != nil {
				return runtimeError(fmt.Errorf("save project: %w", err))
			}
			notes = append(notes, fmt.Sprintf("Run 'dispatch issue ls --project %s' to browse its issues", saved.Name))
			return a.writeOutput(saved, projectDetailDoc(saved, notes...))
		},
	}
	cmd.Flags().StringArrayVar(&setSources, "source", nil, "Issue source to enable as name=scope, such as linear=ENG (repeatable)")
	cmd.Flags().StringArrayVar(&unsetSources, "unset-source", nil, "Issue source to remove (repeatable)")
	cmd.Flags().StringVar(&setSandbox, "sandbox", "", "Project sandbox provider override (inherit|docker|openshell|tart)")
	return cmd
}

func (a *app) skippedSources(proj model.Project) []string {
	var notes []string
	for _, p := range a.issues.All() {
		if p.Enabled(proj) && !p.Available() {
			notes = append(notes, fmt.Sprintf("%s skipped: %s", p.DisplayName(), p.StatusNote()))
		}
	}
	return notes
}

func (a *app) resolveIssueSource(proj model.Project, source, id, retry string) (issues.Provider, error) {
	prov, err := a.issues.Resolve(proj, source, id)
	switch {
	case errors.Is(err, issues.ErrUnknownSource):
		return nil, usageError(err.Error(), "Run 'dispatch connector ls' to list issue sources")
	case err != nil:
		return nil, usageError(err.Error(),
			fmt.Sprintf(retry, "<source>"),
			fmt.Sprintf("Run 'dispatch project inspect %s' to see its issue sources", proj.Name),
		)
	}
	if !prov.Available() {
		return nil, runtimeError(fmt.Errorf("issue source %q unavailable: %s", prov.Name(), prov.StatusNote()),
			"Run 'dispatch connector ls' to check issue sources",
		)
	}
	return prov, nil
}

func (a *app) newConnectorCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "connector",
		Short:   "Manage issue source connectors (GitHub, Linear and external connectors)",
		Example: "dispatch connector ls\ndispatch connector add jira --command /usr/local/bin/dispatch-connector-jira",
		Args:    groupArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a.renderHelp(cmd)
			return nil
		},
	}
	cmd.AddCommand(a.newConnectorLsCmd(), a.newConnectorAddCmd(), a.newConnectorRemoveCmd(), a.newConnectorAuthCmd())
	return cmd
}

type connectorStatus struct {
	Name         string   `json:"name"`
	DisplayName  string   `json:"display_name"`
	Kind         string   `json:"kind"`
	Status       string   `json:"status"`
	Note         string   `json:"note"`
	Capabilities []string `json:"capabilities,omitempty"`
}

func (a *app) connectorReadiness() []connectorStatus {
	connectors := a.issues.Connectors()
	out := make([]connectorStatus, 0, len(connectors))
	for _, p := range connectors {
		st := connectorStatus{Name: p.Name(), DisplayName: p.DisplayName(), Kind: "builtin", Status: "ready", Note: p.StatusNote()}
		if !issues.IsBuiltin(p.Name()) {
			st.Kind = "external"
		}
		if !p.Available() {
			st.Status = "unavailable"
		}
		out = append(out, st)
	}
	return out
}

func (a *app) connectorStatuses(ctx context.Context) []connectorStatus {
	out := a.connectorReadiness()
	for i, st := range out {
		p, _ := a.issues.Get(st.Name)
		ext, ok := issues.Unwrap(p).(*issues.ExternalProvider)
		if !ok || st.Status != "ready" {
			continue
		}
		desc, err := ext.Describe(ctx)
		if err != nil {
			out[i].Status = "error"
			out[i].Note = issues.SanitizeLine(err.Error())
			continue
		}
		out[i].Capabilities = desc.Capabilities
		out[i].DisplayName = p.DisplayName()
	}
	return out
}

func (a *app) newConnectorLsCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "ls",
		Short:   "List issue source connectors and whether they are ready",
		Example: "dispatch connector ls\ndispatch connector ls --json",
		Args:    exactArgs(0, "dispatch connector ls accepts no arguments", "Run 'dispatch connector ls'"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			statuses := a.connectorStatuses(ctx)
			if a.jsonOut {
				return a.writeJSON(statuses)
			}
			rows := make([][]string, 0, len(statuses))
			for _, st := range statuses {
				rows = append(rows, []string{st.Name, st.Kind, st.Status, st.Note})
			}
			hints := []string{
				"Run 'dispatch project set <project> --source <name>=<scope>' to use a connector in a project",
				"Run 'dispatch connector add <name> --command <path>' to add an external connector",
			}
			for _, problem := range a.issues.Problems() {
				hints = append([]string{problem}, hints...)
			}
			doc := axi.NewDoc().Table("connectors", []string{"name", "kind", "status", "note"}, rows).Help(hints...)
			return a.writeDoc(doc)
		},
	}
}

func (a *app) newConnectorAddCmd() *cobra.Command {
	var (
		command string
		args    []string
		env     []string
		passEnv []string
		timeout string
	)
	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: "Register an external connector that speaks the dispatch connector protocol",
		Example: strings.Join([]string{
			"dispatch connector add jira --command /usr/local/bin/dispatch-connector-jira --pass-env JIRA_TOKEN",
			"dispatch connector add tracker --command tracker-connector --arg --site --arg acme --timeout 15s",
		}, "\n"),
		Args: exactArgs(1, "missing required argument <name>",
			"Run 'dispatch connector add <name> --command <path>'",
		),
		RunE: func(cmd *cobra.Command, posArgs []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			name := strings.ToLower(strings.TrimSpace(posArgs[0]))
			if issues.IsBuiltin(name) {
				return usageError(fmt.Sprintf("%q is a built-in connector", name), "Run 'dispatch connector ls' to see connectors")
			}
			if !issues.ValidConnectorName(name) {
				return usageError(fmt.Sprintf("invalid connector name %q: use 2-32 lowercase letters, digits or dashes", name))
			}
			if strings.TrimSpace(command) == "" {
				return usageError("missing required flag --command", fmt.Sprintf("Run 'dispatch connector add %s --command /path/to/connector'", name))
			}
			path, err := issues.ResolveConnectorCommand(command)
			if err != nil {
				return usageError(err.Error(), "Pass an absolute path to an executable that only you can modify")
			}
			spec := config.ConnectorConfig{Command: path, Args: args, PassEnv: passEnv, Timeout: strings.TrimSpace(timeout)}
			if spec.Timeout != "" {
				if d, perr := time.ParseDuration(spec.Timeout); perr != nil || d <= 0 {
					return usageError(fmt.Sprintf("invalid --timeout %q (use a duration such as 30s)", timeout))
				}
			}
			for _, kv := range env {
				k, v, ok := strings.Cut(kv, "=")
				if !ok {
					return usageError(fmt.Sprintf("invalid --env %q (expected NAME=value)", kv))
				}
				if spec.Env == nil {
					spec.Env = map[string]string{}
				}
				spec.Env[strings.TrimSpace(k)] = v
			}
			ext, err := issues.NewExternalProvider(name, spec)
			if err != nil {
				return usageError(err.Error())
			}
			desc, err := ext.Describe(ctx)
			if err != nil {
				return runtimeError(fmt.Errorf("connector did not pass the protocol check: %w", err),
					"Run the connector with 'describe' and check it prints a protocol 1 description",
				)
			}
			_, replaced := a.cfg.Connectors[name]
			if err := a.cfg.Update(func(c *config.Config) {
				if c.Connectors == nil {
					c.Connectors = map[string]config.ConnectorConfig{}
				}
				c.Connectors[name] = spec
			}); err != nil {
				return runtimeError(fmt.Errorf("save config: %w", err))
			}
			caps := append([]string(nil), desc.Capabilities...)
			sort.Strings(caps)
			payload := map[string]any{"name": name, "command": path, "replaced": replaced, "capabilities": caps}
			doc := axi.NewDoc().Object("connector", [][2]any{
				{"name", name},
				{"display_name", desc.DisplayName},
				{"command", path},
				{"capabilities", strings.Join(caps, ",")},
				{"replaced", replaced},
			}).Help(
				fmt.Sprintf("Run 'dispatch project set <project> --source %s=<scope>' to use it in a project", name),
				"Run 'dispatch daemon stop' so the daemon picks up the connector on its next start",
			)
			return a.writeOutput(payload, doc)
		},
	}
	cmd.Flags().StringVar(&command, "command", "", "Connector executable: an absolute path, or a name on PATH that is resolved and pinned now")
	cmd.Flags().StringArrayVar(&args, "arg", nil, "Argument passed to the connector before the operation name (repeatable)")
	cmd.Flags().StringArrayVar(&env, "env", nil, "Environment variable NAME=value set for the connector (repeatable)")
	cmd.Flags().StringArrayVar(&passEnv, "pass-env", nil, "Name of an environment variable passed through from dispatch (repeatable)")
	cmd.Flags().StringVar(&timeout, "timeout", "", "Per-call timeout (default 30s)")
	return cmd
}

func (a *app) newConnectorRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "remove <name>",
		Short:   "Remove an external connector",
		Example: "dispatch connector remove jira",
		Args:    exactArgs(1, "missing required argument <name>", "Run 'dispatch connector ls' to list connectors"),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			name := strings.ToLower(strings.TrimSpace(args[0]))
			if _, ok := a.cfg.Connectors[name]; !ok {
				return runtimeError(fmt.Errorf("no external connector named %q", name), "Run 'dispatch connector ls' to list connectors")
			}
			if err := a.cfg.Update(func(c *config.Config) { delete(c.Connectors, name) }); err != nil {
				return runtimeError(fmt.Errorf("save config: %w", err))
			}
			doc := axi.NewDoc().KV("removed", name).Help(
				"Run 'dispatch connector ls' to list the remaining connectors",
				"Run 'dispatch daemon stop' so the daemon drops it on its next start",
			)
			return a.writeOutput(map[string]any{"removed": name}, doc)
		},
	}
}
