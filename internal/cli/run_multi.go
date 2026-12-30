package cli

import (
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (a *app) lookupIssue(projectName, spec string) (issues.Provider, model.RunIssue, error) {
	item, err := model.ParseIssueSpec(spec)
	if err != nil {
		return nil, item, usageError(err.Error(),
			fmt.Sprintf("Write every issue as <source>:<id>, such as github:42 (sources: %s)", strings.Join(a.issues.Names(), ", ")),
			fmt.Sprintf("Run 'dispatch issue ls --project %s' to see each issue's source and ID", projectName),
		)
	}
	prov, err := a.issues.Lookup(item.Source)
	if err != nil {
		return nil, item, usageError(err.Error(), "Run 'dispatch connector ls' to list issue sources")
	}
	if !prov.Available() {
		return nil, item, runtimeError(fmt.Errorf("issue source %q unavailable: %s", prov.Name(), prov.StatusNote()),
			"Run 'dispatch connector ls' to check issue sources",
		)
	}
	return prov, item, nil
}

func (a *app) lookupStartIssues(projectName string, rawFlags []string) ([]model.RunIssue, error) {
	var items []model.RunIssue
	for _, spec := range strings.Split(strings.Join(rawFlags, ","), ",") {
		if strings.TrimSpace(spec) == "" {
			continue
		}
		_, item, err := a.lookupIssue(projectName, spec)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		return nil, missingIssueError(projectName)
	}
	return model.DeduplicateRunIssues(items), nil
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
