package tui

import (
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (m *Model) availableIssueSources() []issues.Provider {
	proj, hasProj := m.selectedProject()
	out := make([]issues.Provider, 0, len(m.issueProviders))
	for _, p := range m.issueProviders {
		if p.Available() && (!hasProj || p.Enabled(proj)) {
			out = append(out, p)
		}
	}
	return out
}

func (m *Model) providerFor(source string) issues.Provider {
	for _, p := range m.issueProviders {
		if strings.EqualFold(p.Name(), source) {
			return p
		}
	}
	return nil
}

func (m *Model) issuesErrText() string {
	proj, ok := m.selectedProject()
	if !ok {
		return ""
	}
	parts := m.skippedSourceNotes(proj)
	for _, p := range m.availableIssueSources() {
		if e := m.issuesErrs[issuesCacheKey(proj.Name, p.Name())]; e != "" {
			parts = append(parts, p.DisplayName()+": "+e)
		}
	}
	return strings.Join(parts, " · ")
}

func (m *Model) skippedSourceNotes(proj model.Project) []string {
	var notes []string
	for _, p := range m.issueProviders {
		if p.Enabled(proj) && !p.Available() {
			notes = append(notes, p.DisplayName()+" skipped: "+p.StatusNote())
		}
	}
	return notes
}

func (m *Model) issueSourceWarning() string {
	proj, ok := m.selectedProject()
	if !ok || len(m.issues) == 0 {
		return ""
	}
	var names []string
	for _, p := range m.issueProviders {
		failed := p.Available() && m.issuesErrs[issuesCacheKey(proj.Name, p.Name())] != ""
		if p.Enabled(proj) && (!p.Available() || failed) {
			names = append(names, p.DisplayName())
		}
	}
	if len(names) == 0 {
		return ""
	}
	return strings.Join(names, ", ") + " unavailable"
}

func (m *Model) sourceDisplayName(source string) string {
	if p := m.providerFor(source); p != nil {
		return p.DisplayName()
	}
	return providerDisplayName(source)
}

func issueDetailSourceName(source, sourceName string) string {
	if s := strings.TrimSpace(sourceName); s != "" {
		return s
	}
	return providerDisplayName(source)
}

func (m *Model) noIssueSourcesNote() string {
	proj, hasProj := m.selectedProject()
	notes := make([]string, 0, len(m.issueProviders))
	configured := false
	for _, p := range issues.ConfigurableOnly(m.issueProviders) {
		if hasProj && !p.Enabled(proj) {
			continue
		}
		configured = true
		if note := strings.TrimSpace(p.StatusNote()); note != "" {
			notes = append(notes, p.DisplayName()+": "+note)
		}
	}
	if hasProj && !configured {
		return "No issue source for " + proj.Name + ". Press , for Settings (project tab), or run: dispatch project set " + proj.Name + " --source linear=TEAM"
	}
	if len(notes) == 0 {
		return "No issue sources are available."
	}
	return strings.Join(notes, " · ")
}

const (
	maxAlignedBadgeWidth  = 16
	maxAlignedSourceWidth = 14
)

func formatIssueSourceTag(source string) string {
	src := strings.ToLower(strings.TrimSpace(source))
	if src == "" {
		src = model.SourceGitHub
	}
	return "(" + src + ")"
}

func (m *Model) alignedIssueSourceTag(issue model.Issue) string {
	tag := formatIssueSourceTag(issue.Source)
	widest := 0
	for _, it := range m.issues {
		widest = max(widest, lipgloss.Width(formatIssueSourceTag(it.Source)))
	}
	if pad := min(widest, maxAlignedSourceWidth) - lipgloss.Width(tag); pad > 0 {
		tag += strings.Repeat(" ", pad)
	}
	return tag
}

func (m *Model) alignedIssueBadge(issue model.Issue) string {
	badge := formatIssueBadge(issue.Source, issue.ID)
	widest := 0
	for _, it := range m.issues {
		widest = max(widest, lipgloss.Width(formatIssueBadge(it.Source, it.ID)))
	}
	if pad := min(widest, maxAlignedBadgeWidth) - lipgloss.Width(badge); pad > 0 {
		badge += strings.Repeat(" ", pad)
	}
	return badge
}

func projectSourcesLabel(p model.Project) string {
	parts := make([]string, 0, 2)
	if _, hasExplicitGH := p.SourceScope(model.SourceGitHub); !hasExplicitGH && p.Owner != "" && p.Repo != "" {
		parts = append(parts, model.SourceGitHub)
	}
	if summary := p.SourceSummary(); summary != "" {
		parts = append(parts, summary)
	}
	return strings.Join(parts, " ")
}

func issueUID(issue model.Issue) string {
	return strings.ToLower(strings.TrimSpace(issue.Source)) + ":" + strings.TrimPrefix(strings.TrimSpace(issue.ID), "#")
}

func issuesCacheKey(project, source string) string {
	return project + "|" + strings.ToLower(strings.TrimSpace(source))
}

func issueDetailKey(project, source, id string) string {
	return project + ":" + strings.ToLower(source) + ":" + id
}

func cloneIssues(src []model.Issue) []model.Issue {
	if src == nil {
		return nil
	}
	out := make([]model.Issue, len(src))
	copy(out, src)
	return out
}
