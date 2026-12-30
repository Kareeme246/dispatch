package cli

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/gitinfo"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/spf13/cobra"
)

func (a *app) newProjectCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "project",
		Short:   "Manage registered git repositories",
		Example: "dispatch project add /path/to/repo\ndispatch project ls\ndispatch project inspect app",
		Args:    groupArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a.renderHelp(cmd)
			return nil
		},
	}

	var (
		addName       string
		addHosts      []string
		addLinearTeam string
		addSources    []string
	)
	addCmd := &cobra.Command{
		Use:     "add <path>",
		Short:   "Register a git repository as a project",
		Example: "dispatch project add /path/to/repo\ndispatch project add . --name app --host gpu1:/srv/app --source linear=ENG",
		Args: exactArgs(1, "missing required argument <path>",
			"Run 'dispatch project add /path/to/repo' to register a repository",
			"Run 'dispatch project ls' to view existing projects",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			hostPaths := make(map[string]string, len(addHosts))
			for _, raw := range addHosts {
				alias, remotePath, ok := strings.Cut(raw, ":")
				alias = strings.TrimSpace(alias)
				remotePath = strings.TrimSpace(remotePath)
				if !ok || alias == "" || remotePath == "" {
					return usageError(
						fmt.Sprintf("invalid --host value %q (expected alias:path)", raw),
						fmt.Sprintf("Run 'dispatch project add %s --host gpu1:/path/to/repo'", args[0]),
					)
				}
				hostPaths[alias] = remotePath
			}

			info, err := gitinfo.Inspect(ctx, a.runner, args[0])
			if err != nil {
				return runtimeError(err,
					"Pass the path to an initialized git repository to 'dispatch project add <path>'",
					"Run 'dispatch project ls' to view already registered projects",
				)
			}

			name := strings.TrimSpace(addName)
			if name == "" {
				name = info.Name
			}
			if name == "" {
				return usageError("could not determine project name",
					fmt.Sprintf("Run 'dispatch project add %s --name myproject'", args[0]),
				)
			}

			proj := model.Project{
				Name:      name,
				LocalPath: info.RootPath,
				RemoteURL: info.RemoteURL,
				GitHost:   info.Host,
				Owner:     info.Owner,
				Repo:      info.Repo,
				HostPaths: hostPaths,
			}
			if team := strings.TrimSpace(addLinearTeam); team != "" {
				addSources = append(addSources, model.SourceLinear+"="+team)
			}
			proj, notes, err := a.applySourceFlags(ctx, proj, addSources, nil)
			if err != nil {
				return err
			}
			saved, err := a.store.UpsertProject(proj)
			if err != nil {
				return runtimeError(fmt.Errorf("save project: %w", err),
					"Run 'dispatch project ls' to inspect registered projects",
				)
			}

			doc := projectDetailDoc(saved, append(notes,
				fmt.Sprintf("Run 'dispatch issue ls --project %s' to browse issues", saved.Name),
				fmt.Sprintf("Run 'dispatch run start --project %s --issue <source>:<id> --harness claude' to start a run", saved.Name),
			)...)
			return a.writeOutput(saved, doc)
		},
	}
	addCmd.Flags().StringVar(&addName, "name", "", "Override project name")
	addCmd.Flags().StringArrayVar(&addHosts, "host", nil, "Remote host repo mapping in alias:path format (repeatable)")
	addCmd.Flags().StringArrayVar(&addSources, "source", nil, "Issue source to enable as name=scope, such as linear=ENG (repeatable)")
	addCmd.Flags().StringVar(&addLinearTeam, "linear-team", "", "Linear team key for issue tracking")
	_ = addCmd.Flags().MarkDeprecated("linear-team", "use --source linear=TEAM")

	var lsFields string
	lsCmd := &cobra.Command{
		Use:     "ls",
		Short:   "List registered projects",
		Example: "dispatch project ls\ndispatch project ls --fields name,repo,path\ndispatch project ls --json",
		Args:    exactArgs(0, "dispatch project ls accepts no arguments", "Run 'dispatch project ls'"),
		RunE: func(_ *cobra.Command, _ []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			projects, err := a.store.ListProjects()
			if err != nil {
				return runtimeError(fmt.Errorf("list projects: %w", err),
					"Run 'dispatch doctor' to check local state",
				)
			}
			if a.jsonOut {
				return a.writeJSON(projects)
			}

			allCols := []string{"name", "repo", "path", "git_host", "sources", "hosts"}
			allRows := make([][]string, 0, len(projects))
			for _, p := range projects {
				allRows = append(allRows, []string{
					p.Name,
					p.RepoSlug(),
					axi.CollapseHome(p.LocalPath),
					p.GitHost,
					p.SourceSummary(),
					formatHostPathsSummary(p.HostPaths),
				})
			}
			cols, rows, err := axi.FilterColumns(allCols, allRows, lsFields)
			if err != nil {
				return usageError(err.Error(),
					"Run 'dispatch project ls --fields name,repo,path'",
					"Run 'dispatch project ls' to show all fields",
				)
			}

			hints := []string{"Run 'dispatch project add /path/to/repo' to register a project"}
			if len(projects) > 0 {
				hints = append([]string{
					fmt.Sprintf("Run 'dispatch project inspect %s' to inspect project details", projects[0].Name),
					fmt.Sprintf("Run 'dispatch issue ls --project %s' to browse issues", projects[0].Name),
				}, hints...)
			}
			doc := axi.NewDoc().Table("projects", cols, rows).Help(hints...)
			return a.writeDoc(doc)
		},
	}
	lsCmd.Flags().StringVar(&lsFields, "fields", "", "Comma-separated columns (name,repo,path,git_host,sources,hosts)")

	inspectCmd := &cobra.Command{
		Use:     "inspect <name>",
		Short:   "Inspect a registered project",
		Example: "dispatch project inspect app\ndispatch project inspect app --json",
		Args: exactArgs(1, "missing required argument <name>",
			"Run 'dispatch project ls' to list registered projects",
			"Run 'dispatch project inspect <name>' to inspect a project",
		),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			proj, err := a.store.GetProject(args[0])
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return runtimeError(fmt.Errorf("project %q not found", args[0]),
						"Run 'dispatch project ls' to list registered projects",
						"Run 'dispatch project add /path/to/repo' to register a new project",
					)
				}
				return runtimeError(err, "Run 'dispatch project ls' to list registered projects")
			}

			doc := projectDetailDoc(proj,
				fmt.Sprintf("Run 'dispatch issue ls --project %s' to browse issues", proj.Name),
				fmt.Sprintf("Run 'dispatch run ls --project %s' to list runs for this project", proj.Name),
			)
			return a.writeOutput(proj, doc)
		},
	}

	removeCmd := &cobra.Command{
		Use:     "remove <name>",
		Short:   "Remove a registered project",
		Example: "dispatch project remove app",
		Args: exactArgs(1, "missing required argument <name>",
			"Run 'dispatch project ls' to list registered projects",
			"Run 'dispatch project remove <name>' to remove a project",
		),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			if err := a.store.DeleteProject(args[0]); err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return runtimeError(fmt.Errorf("project %q not found", args[0]),
						"Run 'dispatch project ls' to list registered projects",
					)
				}
				return runtimeError(err, "Run 'dispatch project ls' to list registered projects")
			}
			payload := map[string]any{
				"removed": args[0],
			}
			doc := axi.NewDoc().
				KV("removed", args[0]).
				Help(
					"Run 'dispatch project ls' to view remaining projects",
					"Run 'dispatch project add /path/to/repo' to register a project",
				)
			return a.writeOutput(payload, doc)
		},
	}

	cmd.AddCommand(addCmd, lsCmd, inspectCmd, a.newProjectSetCmd(), removeCmd)
	return cmd
}

func projectDetailDoc(p model.Project, hints ...string) *axi.Doc {
	fields := [][2]any{
		{"name", p.Name},
		{"repo", p.RepoSlug()},
		{"path", axi.CollapseHome(p.LocalPath)},
		{"remote_url", p.RemoteURL},
		{"git_host", p.GitHost},
	}
	if summary := p.SourceSummary(); summary != "" {
		fields = append(fields, [2]any{"sources", summary})
	}
	if p.SandboxProvider != "" {
		fields = append(fields, [2]any{"sandbox", string(p.SandboxProvider)})
	}
	if !p.CreatedAt.IsZero() {
		fields = append(fields, [2]any{"created_at", shortTime(p.CreatedAt)})
	}
	doc := axi.NewDoc().Object("project", fields)
	if len(p.HostPaths) > 0 {
		keys := make([]string, 0, len(p.HostPaths))
		for k := range p.HostPaths {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		rows := make([][]string, 0, len(keys))
		for _, k := range keys {
			rows = append(rows, []string{k, p.HostPaths[k]})
		}
		doc.Table("host_paths", []string{"host", "path"}, rows)
	}
	doc.Help(hints...)
	return doc
}

func formatHostPathsSummary(m map[string]string) string {
	if len(m) == 0 {
		return ""
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+m[k])
	}
	return strings.Join(parts, " ")
}
