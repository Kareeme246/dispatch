package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/spf13/cobra"
)

const maxCLIBodyFileBytes = 256 << 10

func (a *app) newIssueCreateCmd() *cobra.Command {
	var (
		projectName string
		sourceName  string
		title       string
		body        string
		bodyFile    string
		labels      []string
		priority    string
		assignees   []string
		rawFields   []string
		showSchema  bool
	)

	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create an issue in a project's configured issue source",
		Example: strings.Join([]string{
			`dispatch issue create --project app --title "Fix login timeout"`,
			`dispatch issue create --project app --source linear --title "Add search" --priority high --label feature`,
			`dispatch issue create --project app --source github --title "Crash on empty input" --body-file issue.md --label bug`,
			`dispatch issue create --project app --source dispatch --title "Bump lipgloss"`,
			`dispatch issue create --project app --source linear --schema`,
		}, "\n"),
		Args: exactArgs(0, "dispatch issue create accepts no positional arguments",
			`Run 'dispatch issue create --project <name> --title "<title>"'`,
			`Run 'dispatch issue create --project <name> --schema' to inspect source fields`,
		),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			proj, err := a.resolveProjectOrCWD(projectName)
			if err != nil {
				return err
			}
			prov, err := a.resolveCreateProvider(ctx, proj, sourceName)
			if err != nil {
				return err
			}

			if showSchema {
				schema, serr := issues.ProviderCreateSchema(ctx, prov, proj)
				if serr != nil {
					if errors.Is(serr, issues.ErrUnsupported) {
						return runtimeError(fmt.Errorf("issue source %q does not support creating issues", prov.Name()),
							"Run 'dispatch connector ls' to check issue sources",
						)
					}
					return runtimeError(serr,
						"Run 'dispatch connector ls' to check issue sources",
						fmt.Sprintf("Run 'dispatch project inspect %s' to verify its sources", proj.Name),
					)
				}
				return a.writeCreateSchema(proj, schema)
			}

			title = strings.TrimSpace(title)
			if title == "" {
				return usageError("missing required flag --title",
					fmt.Sprintf(`Run 'dispatch issue create --project %s --source %s --title "<title>"'`, proj.Name, prov.Name()),
					fmt.Sprintf("Run 'dispatch issue create --project %s --source %s --schema' to inspect available fields", proj.Name, prov.Name()),
				)
			}

			bodyFile = strings.TrimSpace(bodyFile)
			if bodyFile != "" && cmd.Flags().Changed("body") {
				return usageError("pass either --body or --body-file, not both",
					fmt.Sprintf(`Run 'dispatch issue create --project %s --source %s --title %q --body-file %s'`, proj.Name, prov.Name(), title, bodyFile),
				)
			}
			if bodyFile != "" {
				raw, rerr := readBodyFile(cmd.InOrStdin(), bodyFile)
				if rerr != nil {
					return usageError(rerr.Error(), "Pass a readable UTF-8 file path to --body-file")
				}
				body = raw
			}

			fields, err := parseCreateFieldFlags(rawFields)
			if err != nil {
				return usageError(err.Error(),
					fmt.Sprintf("Run 'dispatch issue create --project %s --source %s --schema' to see supported fields", proj.Name, prov.Name()),
				)
			}

			req := issues.CreateIssueRequest{
				Title:     title,
				Body:      body,
				Labels:    labels,
				Priority:  priority,
				Assignees: assignees,
				Fields:    fields,
			}

			detail, err := issues.CreateProjectIssue(ctx, prov, proj, req)
			if err != nil {
				if errors.Is(err, issues.ErrUnsupported) {
					return runtimeError(fmt.Errorf("issue source %q does not support creating issues", prov.Name()),
						"Run 'dispatch connector ls' to check issue sources",
					)
				}
				return runtimeError(err,
					fmt.Sprintf("Run 'dispatch issue create --project %s --source %s --schema' to verify field options", proj.Name, prov.Name()),
					"Run 'dispatch connector ls' to check issue sources",
				)
			}

			return a.writeCreatedIssue(proj, detail)
		},
	}

	cmd.Flags().StringVar(&projectName, "project", "", "Registered project name (defaults to project matching current directory)")
	cmd.Flags().StringVar(&sourceName, "source", "", "Issue source such as github, linear, dispatch (kept by dispatch itself), or an external connector")
	cmd.Flags().StringVar(&title, "title", "", "Issue title (required unless --schema is set)")
	cmd.Flags().StringVar(&body, "body", "", "Issue description in markdown")
	cmd.Flags().StringVar(&bodyFile, "body-file", "", "Read issue description from a UTF-8 file, or - for stdin")
	cmd.Flags().StringArrayVar(&labels, "label", nil, "Label to attach (repeatable)")
	cmd.Flags().StringVar(&priority, "priority", "", "Issue priority (e.g. urgent, high, medium, low, none)")
	cmd.Flags().StringArrayVar(&assignees, "assignee", nil, "Assignee login, name, or email (repeatable)")
	cmd.Flags().StringArrayVar(&rawFields, "field", nil, "Source-specific field as key=value (repeatable)")
	cmd.Flags().BoolVar(&showSchema, "schema", false, "Print the versioned issue creation schema for the source")

	return cmd
}

func (a *app) resolveProjectOrCWD(raw string) (model.Project, error) {
	name := strings.TrimSpace(raw)
	if name != "" {
		proj, err := a.store.GetProject(name)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return model.Project{}, runtimeError(fmt.Errorf("project %q not found", name),
					"Run 'dispatch project ls' to view registered projects",
					"Run 'dispatch project add /path/to/repo' to register a project",
				)
			}
			return model.Project{}, runtimeError(err, "Run 'dispatch project ls' to view registered projects")
		}
		return proj, nil
	}

	wd, err := os.Getwd()
	if err == nil && wd != "" {
		if proj, ok := a.matchProjectByPath(wd); ok {
			return proj, nil
		}
	}
	return model.Project{}, usageError("missing required flag --project",
		"Run 'dispatch project ls' to list registered projects",
		`Run 'dispatch issue create --project <name> --title "<title>"'`,
	)
}

func (a *app) matchProjectByPath(wd string) (model.Project, bool) {
	projects, err := a.store.ListProjects()
	if err != nil || len(projects) == 0 {
		return model.Project{}, false
	}
	cleanWD := cleanRealPath(wd)
	var best model.Project
	bestLen := -1
	for _, p := range projects {
		if strings.TrimSpace(p.LocalPath) == "" {
			continue
		}
		cleanProj := cleanRealPath(p.LocalPath)
		if cleanWD == cleanProj || strings.HasPrefix(cleanWD, cleanProj+string(os.PathSeparator)) {
			if len(cleanProj) > bestLen {
				best = p
				bestLen = len(cleanProj)
			}
		}
	}
	return best, bestLen >= 0
}

func cleanRealPath(p string) string {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	return clean
}

func (a *app) resolveCreateProvider(ctx context.Context, proj model.Project, rawSource string) (issues.Provider, error) {
	source := strings.ToLower(strings.TrimSpace(rawSource))
	if source != "" {
		prov, ok := a.issues.Get(source)
		if !ok {
			return nil, usageError(
				fmt.Sprintf("unknown issue source %q (valid: %s)", rawSource, strings.Join(a.issues.Names(), ", ")),
				"Run 'dispatch connector ls' to list issue sources",
			)
		}
		if !prov.Available() {
			return nil, runtimeError(fmt.Errorf("issue source %q unavailable: %s", prov.Name(), prov.StatusNote()),
				"Run 'dispatch connector ls' to check issue sources",
			)
		}
		if !prov.Enabled(proj) {
			return nil, runtimeError(fmt.Errorf("project %q does not use %s issues", proj.Name, prov.DisplayName()),
				fmt.Sprintf("Run 'dispatch project set %s --source %s=<scope>' to enable it", proj.Name, prov.Name()),
			)
		}
		if !issues.ProviderSupportsCreate(ctx, prov) {
			return nil, runtimeError(fmt.Errorf("issue source %q does not support creating issues", prov.Name()),
				"Run 'dispatch connector ls' to check issue sources",
			)
		}
		return prov, nil
	}

	enabled := issues.ConfigurableOnly(a.issues.ForProject(proj))
	creatable := make([]issues.Provider, 0, len(enabled))
	for _, p := range enabled {
		if issues.ProviderSupportsCreate(ctx, p) {
			creatable = append(creatable, p)
		}
	}
	switch len(creatable) {
	case 0:
		dispatchHint := fmt.Sprintf(`Run 'dispatch issue create --project %s --source dispatch --title "<title>"' to keep the issue in dispatch`, proj.Name)
		if len(enabled) > 0 {
			return nil, runtimeError(fmt.Errorf("project %q has no issue source that supports creating issues", proj.Name),
				"Run 'dispatch connector ls' to check connector capabilities",
				dispatchHint,
			)
		}
		skipped := a.skippedSources(proj)
		if internal, ok := a.issues.Get(model.SourceDispatch); ok && len(skipped) == 0 && internal.Available() {
			return internal, nil
		}
		return nil, runtimeError(fmt.Errorf("project %q has no ready issue source", proj.Name), append(skipped,
			dispatchHint,
			"Run 'dispatch connector ls' to check issue sources",
			fmt.Sprintf("Run 'dispatch project set %s --source linear=<TEAM>' to enable Linear", proj.Name),
		)...)
	case 1:
		return creatable[0], nil
	default:
		names := make([]string, 0, len(creatable))
		for _, p := range creatable {
			names = append(names, p.Name())
		}
		return nil, usageError(
			fmt.Sprintf("project %q has multiple creatable issue sources (%s); pass --source", proj.Name, strings.Join(names, ", ")),
			fmt.Sprintf(`Run 'dispatch issue create --project %s --source %s --title "<title>"'`, proj.Name, names[0]),
			fmt.Sprintf("Run 'dispatch issue create --project %s --source %s --schema' to inspect source fields", proj.Name, names[0]),
		)
	}
}

func parseCreateFieldFlags(rawFields []string) (map[string]string, error) {
	if len(rawFields) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(rawFields))
	for _, item := range rawFields {
		k, v, ok := strings.Cut(item, "=")
		k = strings.ToLower(strings.TrimSpace(k))
		if !ok || !issues.ValidCreateFieldKey(k) {
			return nil, fmt.Errorf("invalid --field %q (expected key=value with lowercase key)", item)
		}
		out[k] = v
	}
	return out, nil
}

func readBodyFile(stdin io.Reader, path string) (string, error) {
	src := stdin
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			return "", fmt.Errorf("read --body-file %q: %w", path, err)
		}
		defer func() { _ = f.Close() }()
		src = f
	}
	data, err := io.ReadAll(io.LimitReader(src, maxCLIBodyFileBytes+1))
	if err != nil {
		return "", fmt.Errorf("read --body-file %q: %w", path, err)
	}
	if len(data) > maxCLIBodyFileBytes {
		return "", fmt.Errorf("--body-file %q exceeds maximum size of %d bytes", path, maxCLIBodyFileBytes)
	}
	return string(data), nil
}

func (a *app) writeCreateSchema(proj model.Project, schema issues.CreateSchema) error {
	if a.jsonOut {
		return a.writeJSON(schema)
	}
	doc := axi.NewDoc().Object("schema", [][2]any{
		{"schema_version", schema.SchemaVersion},
		{"source", schema.Source},
		{"display_name", schema.DisplayName},
		{"project", proj.Name},
	})
	rows := make([][]string, 0, len(schema.Fields))
	for _, f := range schema.Fields {
		reqLabel := "no"
		if f.Required {
			reqLabel = "yes"
		}
		opts := make([]string, 0, len(f.Options))
		for _, o := range f.Options {
			opts = append(opts, o.Value)
		}
		rows = append(rows, []string{
			f.Key,
			f.Label,
			f.Type,
			reqLabel,
			f.Default,
			strings.Join(opts, ","),
			f.Placeholder,
		})
	}
	doc.Table("fields", []string{"key", "label", "type", "required", "default", "options", "placeholder"}, rows)
	doc.Help(
		fmt.Sprintf(`Run 'dispatch issue create --project %s --source %s --title "<title>"' to create an issue`, proj.Name, schema.Source),
	)
	return a.writeDoc(doc)
}

func (a *app) writeCreatedIssue(proj model.Project, detail *model.IssueDetail) error {
	if a.jsonOut {
		return a.writeJSON(detail)
	}
	fields := [][2]any{
		{"id", detail.ID},
		{"source", detail.Source},
		{"project", proj.Name},
		{"title", detail.Title},
		{"state", detail.State},
	}
	if detail.Author != "" {
		fields = append(fields, [2]any{"author", detail.Author})
	}
	if detail.Created != "" {
		fields = append(fields, [2]any{"created", detail.Created})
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
	doc := axi.NewDoc().Object("issue", fields).Help(
		fmt.Sprintf("Run 'dispatch issue view %s --project %s' to inspect the issue", model.IssueSpec(detail.Source, detail.ID), proj.Name),
		fmt.Sprintf("Run 'dispatch run start --project %s --issue %s --harness claude' to dispatch an agent", proj.Name, model.IssueSpec(detail.Source, detail.ID)),
	)
	return a.writeDoc(doc)
}
