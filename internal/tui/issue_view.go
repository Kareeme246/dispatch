package tui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/model"
)

func mergeIssue(issue model.Issue, detail *model.IssueDetail) model.Issue {
	if detail == nil {
		return issue
	}
	pick := func(current *string, next string) {
		if strings.TrimSpace(next) != "" {
			*current = next
		}
	}
	pick(&issue.Title, detail.Title)
	pick(&issue.State, detail.State)
	pick(&issue.Author, detail.Author)
	pick(&issue.Created, detail.Created)
	pick(&issue.URL, detail.URL)
	pick(&issue.Assignee, detail.Assignee)
	pick(&issue.StateType, detail.StateType)
	pick(&issue.PriorityLabel, detail.PriorityLabel)
	if detail.Priority > 0 {
		issue.Priority = detail.Priority
	}
	if len(detail.Labels) > 0 {
		issue.Labels = detail.Labels
		issue.LabelColors = detail.LabelColors
	}
	return issue
}

func (s styles) issueMetaParts(issue model.Issue, withState, withAssignee bool) []metaPart {
	var parts []metaPart
	add := func(part metaPart) {
		if part.plain != "" {
			parts = append(parts, part)
		}
	}
	if withState {
		add(s.statePart(issue))
	}
	add(s.priorityPart(issue))
	if withAssignee {
		add(s.assigneeOrNonePart(issue))
	}
	for _, label := range issue.Labels {
		add(s.labelPart(issue, label, maxIssueNameWidth))
	}
	return parts
}

func flowMetaParts(parts []metaPart, width int) []string {
	var lines []string
	line, used := "", 0
	for _, part := range parts {
		if used > 0 && used+issueColumnGap+part.width() > width {
			lines = append(lines, line)
			line, used = "", 0
		}
		if used > 0 {
			line += strings.Repeat(" ", issueColumnGap)
			used += issueColumnGap
		}
		line += part.styled
		used += part.width()
	}
	if used > 0 {
		lines = append(lines, line)
	}
	return lines
}

func joinMetaParts(st styles, parts []metaPart, width int) string {
	lines := flowMetaParts(parts, width)
	if len(lines) <= 1 {
		return strings.Join(lines, "")
	}
	for shown := len(parts) - 1; shown > 0; shown-- {
		more := fmt.Sprintf("+%d", len(parts)-shown)
		candidate := append(append([]metaPart(nil), parts[:shown]...), metaPart{plain: more, styled: st.rowMuted.Render(more)})
		if fitted := flowMetaParts(candidate, width); len(fitted) == 1 {
			return fitted[0]
		}
	}
	return lines[0]
}

func issueByline(issue model.Issue) string {
	var parts []string
	if author := strings.TrimPrefix(issue.Author, "@"); author != "" {
		parts = append(parts, author)
	}
	if issue.Created != "" {
		parts = append(parts, issue.Created)
	}
	return strings.Join(parts, " · ")
}

func issueLink(st styles, url, key string, width int) string {
	trail := ""
	if key != "" {
		trail = " " + st.keyCap.Render(capText(key))
	}
	return renderHyperlink(st, url, truncateText("↗ "+shortDisplayURL(url), max(10, width-lipgloss.Width(trail)))) + trail
}

func issueOpenedLines(st styles, issue model.Issue, key string, width int) []string {
	byline := issueByline(issue)
	if byline != "" {
		byline = "opened by " + byline
	}
	url := strings.TrimSpace(issue.URL)
	switch {
	case byline == "" && url == "":
		return nil
	case url == "":
		return []string{st.previewMeta.Render(truncateText(byline, width))}
	case byline == "":
		return []string{issueLink(st, url, key, width)}
	}
	room := width - lipgloss.Width(byline) - 3
	capWidth := 0
	if key != "" {
		capWidth = lipgloss.Width(st.keyCap.Render(capText(key))) + 1
	}
	if room-capWidth >= min(24, lipgloss.Width(shortDisplayURL(url))+2) {
		return []string{st.previewMeta.Render(byline+" · ") + issueLink(st, url, key, room)}
	}
	return []string{st.previewMeta.Render(truncateText(byline, width)), issueLink(st, url, key, width)}
}

func issueHeadingPart(st styles, issue model.Issue) metaPart {
	return st.issueIDPart(issue.Source, formatIssueBadge(issue.Source, issue.ID))
}

func issueDetailStatusLines(st styles, state issueDetailFetchState, unavailable, spinnerFrame, retryKey string, width int) []string {
	width = maxInt(20, width)
	switch {
	case state.loading:
		frame := strings.TrimSpace(spinnerFrame)
		if frame == "" {
			frame = "⠋"
		}
		return []string{st.rowMuted.Render(truncateText(frame+" loading details...", width))}
	case state.unavailable:
		text := "(full description unavailable"
		if note := strings.TrimSpace(state.err); note != "" {
			text += ": " + note
		}
		text += ")"
		out := make([]string, 0, 2)
		for _, l := range wrapText(text, width) {
			out = append(out, st.rowMuted.Render(l))
		}
		return out
	case state.err != "":
		warn := "▲ details failed: " + state.err
		out := make([]string, 0, 2)
		for _, l := range wrapText(warn, width) {
			out = append(out, st.badgeWarn.Render(l))
		}
		if retryKey != "" {
			out = append(out, st.capFor(capText(retryKey), "retry", st.rowMuted))
		}
		return out
	case strings.TrimSpace(unavailable) != "":
		out := make([]string, 0, 2)
		for _, l := range wrapText("(full description unavailable: "+strings.TrimSpace(unavailable)+")", width) {
			out = append(out, st.rowMuted.Render(l))
		}
		return out
	}
	return nil
}

func buildIssueContextLines(st styles, issue model.Issue, detail *model.IssueDetail, width int) []string {
	return buildIssueContextLinesWithState(st, issue, detail, issueDetailFetchState{}, "", "", "", width)
}

func buildIssueContextLinesWithState(st styles, issue model.Issue, detail *model.IssueDetail, state issueDetailFetchState, unavailable, spinnerFrame, retryKey string, width int) []string {
	width = maxInt(20, width)
	issue = mergeIssue(issue, detail)

	glyph, colour := st.sourceMark(issue.Source)
	heading := glyph + " " + formatIssueBadge(issue.Source, issue.ID) + " · " + providerDisplayName(model.NormalizeIssueSource(issue.Source))
	lines := []string{st.tinted(colour).Bold(true).Render(truncateText(heading, width))}
	for _, tl := range wrapText(issue.Title, width) {
		lines = append(lines, st.previewTitle.Render(tl))
	}
	lines = append(lines, flowMetaParts(st.issueMetaParts(issue, true, true), width)...)
	lines = append(lines, issueOpenedLines(st, issue, "", width)...)
	lines = append(lines, st.dividerMuted.Render(strings.Repeat("─", width)))

	body := ""
	if detail != nil {
		body = strings.TrimSpace(detail.Body)
	}
	if body == "" {
		if detail == nil {
			if status := issueDetailStatusLines(st, state, unavailable, spinnerFrame, retryKey, width); len(status) > 0 {
				return append(lines, status...)
			}
		}
		return append(lines, st.rowMuted.Render("(no description)"))
	}
	return append(lines, renderMarkdownWith(st, body, width)...)
}

func buildMultiIssueContextLinesWithState(st styles, list []model.Issue, details map[string]*model.IssueDetail, states map[string]issueDetailFetchState, project, spinnerFrame, retryKey string, width int) []string {
	width = maxInt(20, width)
	clamp := lipgloss.NewStyle().MaxWidth(width).MaxHeight(1)
	lines := []string{
		st.paneTitleAct.Render(truncateText(fmt.Sprintf("%d issues", len(list)), width)),
		st.dividerMuted.Render(strings.Repeat("─", width)),
	}
	heading := func(index int, issue model.Issue) metaPart {
		prefix := fmt.Sprintf("%d. ", index+1)
		state, id := st.stateGlyphPart(issue), issueHeadingPart(st, issue)
		return metaPart{
			plain:  prefix + state.plain + " " + id.plain,
			styled: st.rowMuted.Render(prefix) + state.styled + " " + id.styled,
		}
	}

	for i, issue := range list {
		lead := heading(i, issue)
		title := truncateText(issue.Title, maxInt(8, width-lead.width()-2))
		lines = append(lines, clamp.Render(lead.styled+"  "+st.previewTitle.Render(title)))
	}

	for i, issue := range list {
		key := issueDetailKey(project, issue.Source, issue.ID)
		detail := details[key]
		merged := mergeIssue(issue, detail)
		lines = append(lines, "", st.dividerMuted.Render(strings.Repeat("─", width)), clamp.Render(heading(i, merged).styled))
		if merged.Title != "" {
			for _, tl := range wrapText(merged.Title, width) {
				lines = append(lines, st.previewTitle.Render(tl))
			}
		}
		lines = append(lines, flowMetaParts(st.issueMetaParts(merged, true, true), width)...)
		body := ""
		if detail != nil {
			body = strings.TrimSpace(detail.Body)
		}
		if body == "" {
			if detail == nil {
				state := issueDetailFetchState{}
				if states != nil {
					state = states[key]
				}
				if status := issueDetailStatusLines(st, state, "", spinnerFrame, retryKey, width); len(status) > 0 {
					lines = append(lines, status...)
					continue
				}
			}
			lines = append(lines, st.rowMuted.Render("(no description)"))
		} else {
			lines = append(lines, renderMarkdownWith(st, body, width)...)
		}
	}
	return lines
}

func (m *Model) renderIssuePreview(width int, maxLines int) []string {
	if maxLines <= 0 || len(m.availableIssueSources()) == 0 {
		return nil
	}
	if len(m.issues) == 0 || m.issueCursor < 0 || m.issueCursor >= len(m.issues) {
		return nil
	}
	st := m.styles
	selected := m.issues[m.issueCursor]
	proj, _ := m.selectedProject()
	key := issueDetailKey(proj.Name, selected.Source, selected.ID)
	detail := m.issueDetailCache[key]
	state := m.issueDetailState(key)
	issue := mergeIssue(selected, detail)

	clamp := lipgloss.NewStyle().MaxWidth(width).MaxHeight(1)
	head := issueHeadingPart(st, issue)
	out := []string{clamp.Render(head.styled + "  " + st.previewTitle.Render(truncateText(issue.Title, maxInt(1, width-head.width()-2))))}
	if meta := joinMetaParts(st, st.issueMetaParts(issue, true, true), width); meta != "" {
		out = append(out, clamp.Render(meta))
	}
	for _, line := range issueOpenedLines(st, issue, m.liveKey(actOpenBrowser), width) {
		out = append(out, clamp.Render(line))
	}
	switch {
	case detail != nil && strings.TrimSpace(detail.Body) != "":
		out = append(out, renderMarkdownWith(st, detail.Body, width)...)
	case detail != nil:
		out = append(out, clamp.Render(st.rowMuted.Render("(no description)")))
	default:
		unavailable := m.issueUnavailableReason(selected.Source)
		if !state.loading && state.err == "" && !state.unavailable {
			if prov := m.providerFor(selected.Source); prov != nil && prov.Available() {
				unavailable = ""
			}
		}
		for _, line := range issueDetailStatusLines(st, state, unavailable, m.spinner.View(), m.liveKey(actRefresh), width) {
			out = append(out, clamp.Render(line))
		}
	}
	return out[:minInt(len(out), maxLines)]
}
