package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/spf13/cobra"
)

func (a *app) newIssueCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "issue",
		Short:   "Browse and create project issues, and close or reopen dispatch issues",
		Example: "dispatch issue ls --project app\ndispatch issue view 42 --project app\ndispatch issue create --project app --title \"Fix bug\"\ndispatch issue close D-3 --project app",
		Args:    groupArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a.renderHelp(cmd)
			return nil
		},
	}

	var (
		lsProject string
		lsSource  string
		lsState   string
		lsLimit   int
		lsFields  string
	)
	lsCmd := &cobra.Command{
		Use:     "ls",
		Short:   "List issues for a registered project",
		Example: "dispatch issue ls --project app\ndispatch issue ls --project app --source linear --state open --limit 20\ndispatch issue ls --project app --fields id,title,state",
		Args:    exactArgs(0, "dispatch issue ls accepts no positional arguments", "Run 'dispatch issue ls --project <name>'"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			lsProject = strings.TrimSpace(lsProject)
			if lsProject == "" {
				return usageError("missing required flag --project",
					"Run 'dispatch project ls' to list registered projects",
					"Run 'dispatch issue ls --project <name>' to list issues",
				)
			}
			proj, err := a.store.GetProject(lsProject)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return runtimeError(fmt.Errorf("project %q not found", lsProject),
						"Run 'dispatch project ls' to view registered projects",
						"Run 'dispatch project add /path/to/repo' to register a project",
					)
				}
				return runtimeError(err, "Run 'dispatch project ls' to view registered projects")
			}

			source := strings.ToLower(strings.TrimSpace(lsSource))
			if _, known := a.issues.Get(source); !known && source != "" && source != "all" {
				return usageError(
					fmt.Sprintf("invalid --source %q (valid: %s, all)", lsSource, strings.Join(a.issues.Names(), ", ")),
					fmt.Sprintf("Run 'dispatch issue ls --project %s' to list every source set up for the project", proj.Name),
					"Run 'dispatch connector ls' to list issue sources",
				)
			}

			state := strings.ToLower(strings.TrimSpace(lsState))
			switch state {
			case "", "open", "closed", "all":
				if state == "" {
					state = "open"
				}
			default:
				return usageError(
					fmt.Sprintf("invalid --state %q (valid: open, closed, all)", lsState),
					fmt.Sprintf("Run 'dispatch issue ls --project %s --state open'", proj.Name),
					fmt.Sprintf("Run 'dispatch issue ls --project %s --state all'", proj.Name),
				)
			}

			if lsLimit <= 0 {
				lsLimit = 30
			}

			providers := make([]issues.Provider, 0, 2)
			if source == "" || source == "all" {
				providers = a.issues.ForProject(proj)
				if len(providers) == 0 {
					return runtimeError(fmt.Errorf("project %q has no ready issue source", proj.Name), append(a.skippedSources(proj),
						"Run 'dispatch connector ls' to check issue sources",
						fmt.Sprintf("Run 'dispatch project set %s --source linear=<TEAM>' to add a Linear team", proj.Name),
					)...)
				}
			} else {
				p, _ := a.issues.Get(source)
				if !p.Available() {
					return runtimeError(fmt.Errorf("issue source %q unavailable: %s", p.Name(), p.StatusNote()),
						"Run 'dispatch connector ls' to check issue sources",
					)
				}
				if !p.Enabled(proj) {
					return runtimeError(fmt.Errorf("project %q does not use %s issues", proj.Name, p.DisplayName()),
						fmt.Sprintf("Run 'dispatch project set %s --source %s=<scope>' to enable it", proj.Name, p.Name()),
					)
				}
				providers = append(providers, p)
			}

			allIssues := make([]model.Issue, 0)
			var failures []string
			for _, p := range providers {
				list, lerr := p.List(ctx, proj, state, lsLimit)
				if lerr != nil {
					if len(providers) > 1 {
						failures = append(failures, fmt.Sprintf("%s failed: %v", p.DisplayName(), lerr))
						continue
					}
					return runtimeError(lerr,
						"Run 'dispatch connector ls' to check issue sources",
						fmt.Sprintf("Run 'dispatch project inspect %s' to verify its sources", proj.Name),
					)
				}
				allIssues = append(allIssues, list...)
			}
			if len(allIssues) == 0 && len(failures) > 0 && len(failures) >= len(issues.ConfigurableOnly(providers)) {
				return runtimeError(errors.New(strings.Join(failures, "; ")), "Run 'dispatch connector ls' to check issue sources")
			}

			if a.jsonOut {
				return a.writeJSON(allIssues)
			}

			allCols := []string{"id", "source", "state", "title", "author", "created", "labels", "url"}
			allRows := make([][]string, 0, len(allIssues))
			for _, it := range allIssues {
				allRows = append(allRows, []string{
					it.ID,
					it.Source,
					it.State,
					it.Title,
					it.Author,
					it.Created,
					strings.Join(it.Labels, " "),
					it.URL,
				})
			}
			cols, rows, err := axi.FilterColumns(allCols, allRows, lsFields)
			if err != nil {
				return usageError(err.Error(),
					fmt.Sprintf("Run 'dispatch issue ls --project %s --fields id,title,state'", proj.Name),
					fmt.Sprintf("Run 'dispatch issue ls --project %s' to show all fields", proj.Name),
				)
			}

			var hints []string
			if source == "" || source == "all" {
				hints = append(hints, a.skippedSources(proj)...)
			}
			hints = append(hints, failures...)
			if len(allIssues) > 0 {
				first := allIssues[0]
				hints = append(hints,
					fmt.Sprintf("Run 'dispatch issue view %s --project %s --source %s' to inspect an issue", first.ID, proj.Name, first.Source),
					fmt.Sprintf("Run 'dispatch run start --project %s --issue %s --source %s --harness claude' to dispatch an agent", proj.Name, first.ID, first.Source),
				)
			} else {
				hints = append(hints,
					fmt.Sprintf("Run 'dispatch run start --project %s --title \"...\" --harness claude' to start an agent without an existing issue", proj.Name),
					fmt.Sprintf("Run 'dispatch issue ls --project %s --state all' to include closed issues", proj.Name),
					fmt.Sprintf("Run 'dispatch project inspect %s' to verify repository metadata", proj.Name),
				)
			}

			doc := axi.NewDoc().Table("issues", cols, rows).Help(hints...)
			return a.writeDoc(doc)
		},
	}
	lsCmd.Flags().StringVar(&lsProject, "project", "", "Registered project name (required)")
	lsCmd.Flags().StringVar(&lsSource, "source", "", "Issue source such as github or linear (default: every source set up for the project)")
	lsCmd.Flags().StringVar(&lsState, "state", "open", "Issue state (open|closed|all, default=open)")
	lsCmd.Flags().IntVar(&lsLimit, "limit", 30, "Maximum number of issues to return")
	lsCmd.Flags().StringVar(&lsFields, "fields", "", "Comma-separated columns (id,source,state,title,author,created,labels,url)")

	var (
		viewProject string
		viewSource  string
	)
	viewCmd := &cobra.Command{
		Use:     "view <id>",
		Short:   "View full details and comments for an issue",
		Example: "dispatch issue view 42 --project app\ndispatch issue view ENG-123 --project app\ndispatch issue view 42 --project app --source github --json",
		Args: exactArgs(1, "missing required argument <id>",
			"Run 'dispatch issue ls --project <name>' to find issue IDs",
			"Run 'dispatch issue view <id> --project <name>' to inspect an issue",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			viewProject = strings.TrimSpace(viewProject)
			if viewProject == "" {
				return usageError("missing required flag --project",
					"Run 'dispatch project ls' to list registered projects",
					fmt.Sprintf("Run 'dispatch issue view %s --project <name>'", args[0]),
				)
			}
			proj, err := a.store.GetProject(viewProject)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return runtimeError(fmt.Errorf("project %q not found", viewProject),
						"Run 'dispatch project ls' to list registered projects",
					)
				}
				return runtimeError(err, "Run 'dispatch project ls' to list registered projects")
			}

			prov, err := a.resolveIssueSource(proj, viewSource, args[0],
				fmt.Sprintf("Run 'dispatch issue view %s --project %s --source %%s'", args[0], proj.Name))
			if err != nil {
				return err
			}
			source := prov.Name()

			detail, err := prov.Get(ctx, proj, args[0])
			if err != nil {
				return runtimeError(err,
					fmt.Sprintf("Run 'dispatch issue ls --project %s --source %s' to verify the issue ID", proj.Name, source),
				)
			}

			if a.jsonOut {
				return a.writeJSON(detail)
			}

			fields := [][2]any{
				{"id", detail.ID},
				{"source", detail.Source},
				{"project", proj.Name},
				{"title", detail.Title},
				{"state", detail.State},
				{"author", detail.Author},
				{"created", detail.Created},
			}
			if detail.Type != "" {
				fields = append(fields, [2]any{"type", detail.Type})
			}
			if len(detail.Labels) > 0 {
				fields = append(fields, [2]any{"labels", strings.Join(detail.Labels, ",")})
			}
			if detail.URL != "" {
				fields = append(fields, [2]any{"url", detail.URL})
			}
			if strings.TrimSpace(detail.Body) != "" {
				fields = append(fields, [2]any{"body", strings.TrimSpace(detail.Body)})
			}

			doc := axi.NewDoc().Object("issue", fields)
			commentRows := make([][]string, 0, len(detail.Comments))
			for _, c := range detail.Comments {
				commentRows = append(commentRows, []string{c.Author, c.Created, strings.TrimSpace(c.Body)})
			}
			if len(commentRows) > 0 {
				doc.Table("comments", []string{"author", "created", "body"}, commentRows)
			}
			doc.Help(
				fmt.Sprintf("Run 'dispatch run start --project %s --issue %s --source %s --harness claude' to dispatch an agent", proj.Name, detail.ID, detail.Source),
				fmt.Sprintf("Run 'dispatch run start --project %s --issue %s --task design --design-hook lavish-axi --harness claude' to start a design run", proj.Name, detail.ID),
			)
			return a.writeDoc(doc)
		},
	}
	viewCmd.Flags().StringVar(&viewProject, "project", "", "Registered project name (required)")
	viewCmd.Flags().StringVar(&viewSource, "source", "", "Issue source such as github or linear (default: inferred from the ID)")

	cmd.AddCommand(lsCmd, viewCmd, a.newIssueCreateCmd(), a.newIssueStateCmd(model.IssueStateClosed), a.newIssueStateCmd(model.IssueStateOpen))
	return cmd
}

func (a *app) newIssueStateCmd(state string) *cobra.Command {
	verb, done := "close", "closed"
	short := "Close a dispatch issue (one kept by dispatch itself, like D-3)"
	if state == model.IssueStateOpen {
		verb, done = "reopen", "reopened"
		short = "Reopen a closed dispatch issue"
	}
	var project string
	c := &cobra.Command{
		Use:     verb + " <id>",
		Short:   short,
		Example: fmt.Sprintf("dispatch issue %s D-3 --project app", verb),
		Args: exactArgs(1, "missing required argument <id>",
			"Run 'dispatch issue ls --project <name> --source dispatch --state all' to find dispatch issue IDs",
		),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			project = strings.TrimSpace(project)
			if project == "" {
				return usageError("missing required flag --project",
					"Run 'dispatch project ls' to list registered projects",
					fmt.Sprintf("Run 'dispatch issue %s %s --project <name>'", verb, args[0]),
				)
			}
			if _, err := a.store.GetProject(project); err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return runtimeError(fmt.Errorf("project %q not found", project), "Run 'dispatch project ls' to list registered projects")
				}
				return runtimeError(err, "Run 'dispatch project ls' to list registered projects")
			}
			id := strings.TrimSpace(args[0])
			if p, ok := a.issues.Get(model.SourceDispatch); !ok || !p.MatchesID(id) {
				return usageError(fmt.Sprintf("%q is not a dispatch issue ID (like D-3); close issues from other sources in their own tracker", id),
					fmt.Sprintf("Run 'dispatch issue ls --project %s --source dispatch --state all' to list dispatch issues", project),
				)
			}
			issue, err := a.store.SetIssueState(project, id, state)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return runtimeError(fmt.Errorf("dispatch issue %s not found in project %q", store.CanonicalIssueID(id), project),
						fmt.Sprintf("Run 'dispatch issue ls --project %s --source dispatch --state all' to list dispatch issues", project),
					)
				}
				return runtimeError(err)
			}
			if a.jsonOut {
				return a.writeJSON(issue)
			}
			hint := fmt.Sprintf("Run 'dispatch issue reopen %s --project %s' to reopen it", issue.ID, project)
			if state == model.IssueStateOpen {
				hint = fmt.Sprintf("Run 'dispatch run start --project %s --issue %s --harness claude' to dispatch an agent", project, issue.ID)
			}
			doc := axi.NewDoc().KV("result", "dispatch issue "+issue.ID+" "+done).Object("issue", [][2]any{
				{"id", issue.ID},
				{"source", model.SourceDispatch},
				{"project", project},
				{"title", issue.Title},
				{"state", issue.State},
			}).Help(hint)
			return a.writeDoc(doc)
		},
	}
	c.Flags().StringVar(&project, "project", "", "Registered project name (required)")
	return c
}
