package cli

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/spf13/cobra"
)

type startIssueFlags struct {
	issues   []string
	source   string
	title    string
	body     string
	bodyFile string
}

type startTarget struct {
	source  string
	issueID string
	title   string
	issues  []model.RunIssue
	draft   *model.IssueDraft
	flags   string
}

func (f *startIssueFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringArrayVar(&f.issues, "issue", nil, "Issue ID or number (repeatable, comma-separated, or source:id; required unless --title creates a dispatch issue)")
	cmd.Flags().StringVar(&f.source, "source", "", "Issue source such as github, linear or dispatch (default: inferred from the ID)")
	cmd.Flags().StringVar(&f.title, "title", "", "Without --issue: title of a new dispatch issue to create and run. With --issue: override for the issue title")
	cmd.Flags().StringVar(&f.body, "body", "", "Description of the new dispatch issue (with --title, without --issue)")
	cmd.Flags().StringVar(&f.bodyFile, "body-file", "", "Read the new dispatch issue's description from a UTF-8 file, or - for stdin")
}

func (a *app) prepareStartTarget(cmd *cobra.Command, projectName string, f startIssueFlags) (startTarget, error) {
	proj, err := a.store.GetProject(projectName)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return startTarget{}, runtimeError(fmt.Errorf("project %q not found", projectName),
				"Run 'dispatch project ls' to view registered projects",
				"Run 'dispatch project add /path/to/repo' to register a project",
			)
		}
		return startTarget{}, runtimeError(err, "Run 'dispatch project ls' to view registered projects")
	}
	title := strings.TrimSpace(f.title)
	hasBody := strings.TrimSpace(f.body) != "" || strings.TrimSpace(f.bodyFile) != ""

	if len(f.issues) == 0 {
		if title == "" && !hasBody {
			return startTarget{}, missingIssueError(proj.Name)
		}
		return newIssueTarget(cmd, proj, f)
	}
	if hasBody {
		return startTarget{}, usageError("--body and --body-file describe a new dispatch issue, so they cannot be used with --issue",
			"Drop --issue to create a dispatch issue from --title and --body",
		)
	}
	resolved, err := a.resolveStartIssues(proj, f.issues, f.source)
	if err != nil {
		return startTarget{}, err
	}
	if title != "" {
		resolved[0].Title = title
	}
	return startTarget{
		source:  resolved[0].Source,
		issueID: resolved[0].ID,
		title:   title,
		issues:  resolved,
		flags:   issueFlagHint(resolved),
	}, nil
}

func newIssueTarget(cmd *cobra.Command, proj model.Project, f startIssueFlags) (startTarget, error) {
	if src := strings.TrimSpace(f.source); src != "" && !issues.IsInternal(src) {
		return startTarget{}, usageError(fmt.Sprintf("--title without --issue creates a dispatch issue, so --source %s does not apply", src),
			fmt.Sprintf("Run 'dispatch run start --project %s --title \"...\" --harness claude' without --source", proj.Name),
			fmt.Sprintf("Run 'dispatch issue create --project %s --source %s --title \"...\"' to create the issue there first", proj.Name, src),
		)
	}
	body := f.body
	if path := strings.TrimSpace(f.bodyFile); path != "" {
		if cmd.Flags().Changed("body") {
			return startTarget{}, usageError("pass either --body or --body-file, not both")
		}
		raw, err := readBodyFile(cmd.InOrStdin(), path)
		if err != nil {
			return startTarget{}, usageError(err.Error(), "Pass a readable UTF-8 file path to --body-file, or - for stdin")
		}
		body = raw
	}
	draft, err := issues.NormalizeDispatchDraft(model.IssueDraft{Title: f.title, Body: body})
	if err != nil {
		return startTarget{}, usageError("cannot create a dispatch issue: "+err.Error(),
			fmt.Sprintf("Run 'dispatch run start --project %s --title \"...\" --body \"...\" --harness claude'", proj.Name),
		)
	}
	return startTarget{
		source: model.SourceDispatch,
		draft:  &draft,
		flags:  "--title " + strconv.Quote(draft.Title),
	}, nil
}

func issueFlagHint(items []model.RunIssue) string {
	if len(items) == 1 {
		return "--issue " + items[0].ID
	}
	refs := make([]string, 0, len(items))
	for _, it := range items {
		refs = append(refs, it.Source+":"+it.ID)
	}
	return "--issue " + strings.Join(refs, ",")
}

func missingIssueError(project string) error {
	return usageError("missing required flag --issue (or --title to create a dispatch issue)",
		fmt.Sprintf("Run 'dispatch issue ls --project %s' to browse open issues", project),
		fmt.Sprintf("Run 'dispatch run start --project %s --issue <id> --harness claude'", project),
		fmt.Sprintf("Run 'dispatch run start --project %s --title \"Fix the flaky test\" --body \"...\" --harness claude' to start an agent without an existing issue", project),
	)
}
