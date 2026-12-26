package prompt

import (
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

type promptIssueEntry struct {
	issue  model.RunIssue
	detail *model.IssueDetail
}

func RenderTaskPromptMulti(run model.Run, details []*model.IssueDetail) string {
	if len(details) <= 1 && !run.IsMultiIssue() {
		var single *model.IssueDetail
		if len(details) == 1 {
			single = details[0]
		}
		return RenderTaskPrompt(run, single)
	}

	entries := mergePromptIssues(run, details)
	if len(entries) <= 1 {
		var single *model.IssueDetail
		if len(entries) == 1 {
			single = entries[0].detail
		}
		return RenderTaskPrompt(run, single)
	}

	project := firstNonEmpty(run.Project, firstEntryProject(entries))

	var b strings.Builder
	fmt.Fprintf(&b, "# Dispatch Task (%d Issues)\n\n", len(entries))

	b.WriteString("## Issues Overview\n")
	if project != "" {
		fmt.Fprintf(&b, "- Project: `%s`\n", project)
	}
	for i, entry := range entries {
		src := firstNonEmpty(entry.issue.Source, detailSource(entry.detail), model.SourceGitHub)
		id := firstNonEmpty(entry.issue.ID, detailID(entry.detail))
		ref := model.IssueRef(src, id)
		title := firstNonEmpty(detailTitle(entry.detail), entry.issue.Title)
		url := firstNonEmpty(detailURL(entry.detail), entry.issue.URL)

		var line strings.Builder
		fmt.Fprintf(&line, "- %d. [`%s`] `%s`", i+1, src, ref)
		if title != "" {
			line.WriteString(" - " + title)
		}
		var meta []string
		if entry.detail != nil && strings.TrimSpace(entry.detail.State) != "" {
			meta = append(meta, "state: "+strings.TrimSpace(entry.detail.State))
		}
		if entry.detail != nil && len(entry.detail.Labels) > 0 {
			meta = append(meta, "labels: "+strings.Join(entry.detail.Labels, ", "))
		}
		if url != "" {
			meta = append(meta, url)
		}
		if len(meta) > 0 {
			line.WriteString(" (" + strings.Join(meta, "; ") + ")")
		}
		b.WriteString(line.String() + "\n")
	}

	for i, entry := range entries {
		src := firstNonEmpty(entry.issue.Source, detailSource(entry.detail), model.SourceGitHub)
		id := firstNonEmpty(entry.issue.ID, detailID(entry.detail))
		ref := model.IssueRef(src, id)
		title := firstNonEmpty(detailTitle(entry.detail), entry.issue.Title)
		url := firstNonEmpty(detailURL(entry.detail), entry.issue.URL)

		heading := fmt.Sprintf("## Issue %d: %s", i+1, ref)
		if title != "" {
			heading += " - " + title
		}
		b.WriteString("\n" + heading + "\n\n")

		fmt.Fprintf(&b, "- Source: `%s`\n", src)
		if title != "" {
			fmt.Fprintf(&b, "- Issue: `%s` - %s\n", ref, title)
		} else {
			fmt.Fprintf(&b, "- Issue: `%s`\n", ref)
		}
		if url != "" {
			fmt.Fprintf(&b, "- URL: %s\n", url)
		}
		if entry.detail != nil {
			if entry.detail.State != "" {
				fmt.Fprintf(&b, "- State: %s\n", entry.detail.State)
			}
			if entry.detail.Author != "" {
				fmt.Fprintf(&b, "- Author: %s\n", entry.detail.Author)
			}
			if entry.detail.Type != "" && entry.detail.Type != "none" {
				fmt.Fprintf(&b, "- Type: %s\n", entry.detail.Type)
			}
			if len(entry.detail.Labels) > 0 {
				fmt.Fprintf(&b, "- Labels: %s\n", strings.Join(entry.detail.Labels, ", "))
			}
		}

		b.WriteString("\n### Description\n\n")
		if entry.detail != nil && strings.TrimSpace(entry.detail.Body) != "" {
			b.WriteString(strings.TrimSpace(entry.detail.Body))
			b.WriteString("\n")
		} else {
			b.WriteString("_No issue description provided._\n")
		}

		if entry.detail != nil && len(entry.detail.Comments) > 0 {
			b.WriteString("\n### Comments\n")
			for j, c := range entry.detail.Comments {
				header := fmt.Sprintf("Comment %d", j+1)
				if c.Author != "" {
					header += " - " + c.Author
				}
				if c.Created != "" {
					header += " (" + c.Created + ")"
				}
				fmt.Fprintf(&b, "\n#### %s\n\n", header)
				if strings.TrimSpace(c.Body) != "" {
					b.WriteString(strings.TrimSpace(c.Body))
					b.WriteString("\n")
				}
			}
		}
	}

	return b.String()
}

func RenderMulti(cfg *config.Config, run model.Run, details []*model.IssueDetail) string {
	contract := strings.TrimSpace(RenderSystemContract(cfg, run))
	task := strings.TrimSpace(RenderTaskPromptMulti(run, details))
	if contract == "" {
		return task + "\n"
	}
	if task == "" {
		return contract + "\n"
	}
	return contract + "\n\n" + task + "\n"
}

func mergePromptIssues(run model.Run, details []*model.IssueDetail) []promptIssueEntry {
	detailByKey := make(map[string]*model.IssueDetail, len(details))
	detailOrder := make([]*model.IssueDetail, 0, len(details))
	for _, d := range details {
		if d == nil {
			continue
		}
		ri := model.RunIssue{Source: d.Source, ID: d.ID}.Normalized()
		if ri.ID == "" {
			continue
		}
		key := ri.Key()
		if _, seen := detailByKey[key]; !seen {
			detailByKey[key] = d
			detailOrder = append(detailOrder, d)
		}
	}

	all := run.AllIssues()
	entries := make([]promptIssueEntry, 0, max(len(all), len(detailOrder)))
	used := make(map[string]bool, len(all))
	for _, ri := range all {
		key := ri.Key()
		d := detailByKey[key]
		if d == nil && ri.Source == "" {
			for k, cand := range detailByKey {
				if strings.EqualFold(model.NormalizeIssueID(cand.ID), ri.ID) {
					d = cand
					used[k] = true
					break
				}
			}
		} else if d != nil {
			used[key] = true
		}
		entries = append(entries, promptIssueEntry{issue: ri, detail: d})
	}
	for _, d := range detailOrder {
		ri := model.RunIssue{Source: d.Source, ID: d.ID, Title: d.Title, URL: d.URL}.Normalized()
		if used[ri.Key()] {
			continue
		}
		entries = append(entries, promptIssueEntry{issue: ri, detail: d})
	}
	return entries
}

func firstEntryProject(entries []promptIssueEntry) string {
	for _, e := range entries {
		if p := detailProject(e.detail); p != "" {
			return p
		}
	}
	return ""
}

func detailURL(d *model.IssueDetail) string {
	if d == nil {
		return ""
	}
	return strings.TrimSpace(d.URL)
}
