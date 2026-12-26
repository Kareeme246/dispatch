package cli

import (
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/model"
)

type cliIssueSpec struct {
	source string
	id     string
}

func parseStartIssueSpecs(rawFlags []string, defaultSource string) ([]cliIssueSpec, error) {
	defaultSrc := strings.ToLower(strings.TrimSpace(defaultSource))
	specs := make([]cliIssueSpec, 0, len(rawFlags))
	for _, raw := range rawFlags {
		for _, part := range strings.Split(raw, ",") {
			tok := strings.TrimSpace(part)
			if tok == "" {
				continue
			}
			src := defaultSrc
			id := tok
			if prefix, rest, hasColon := strings.Cut(tok, ":"); hasColon {
				src = strings.ToLower(strings.TrimSpace(prefix))
				id = strings.TrimSpace(rest)
				if src == "" || id == "" {
					return nil, usageError(
						fmt.Sprintf("invalid --issue %q (expected <id> or <source>:<id>)", tok),
						"Run 'dispatch run start --project <name> --issue linear:OFF-19 --issue github:42 --harness claude'",
					)
				}
			}
			if !model.ValidIssueID(id) {
				return nil, usageError(
					fmt.Sprintf("invalid --issue %q", tok),
					"Run 'dispatch issue ls --project <name>' to browse valid issue IDs",
				)
			}
			specs = append(specs, cliIssueSpec{source: src, id: id})
		}
	}
	return specs, nil
}

func (a *app) resolveStartIssues(proj model.Project, rawFlags []string, defaultSource string) ([]model.RunIssue, error) {
	specs, err := parseStartIssueSpecs(rawFlags, defaultSource)
	if err != nil {
		return nil, err
	}
	if len(specs) == 0 {
		return nil, missingIssueError(proj.Name)
	}
	resolved := make([]model.RunIssue, 0, len(specs))
	for _, spec := range specs {
		prov, rerr := a.resolveIssueSource(proj, spec.source, spec.id,
			fmt.Sprintf("Run 'dispatch run start --project %s --issue %s --source %%s --harness claude'", proj.Name, spec.id))
		if rerr != nil {
			return nil, rerr
		}
		resolved = append(resolved, model.RunIssue{
			Source: prov.Name(),
			ID:     model.NormalizeIssueID(spec.id),
		})
	}
	return model.DeduplicateRunIssues(resolved), nil
}

func runIssueColumn(r model.Run) string {
	if r.IsMultiIssue() {
		return r.IssueBadge()
	}
	return r.IssueID
}

func attachRunIssuesTable(doc *axi.Doc, r model.Run) {
	if !r.IsMultiIssue() {
		return
	}
	all := r.AllIssues()
	rows := make([][]string, 0, len(all))
	for _, it := range all {
		rows = append(rows, []string{it.Source, it.ID, it.Title})
	}
	doc.Table("issues", []string{"source", "id", "title"}, rows)
}
