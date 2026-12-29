package tui

import (
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/model"
)

func (m *issueDetailView) render(st styles, km keyMap, innerWidth int, height int, spinnerFrame string) []string {
	issue := mergeIssue(m.issue, m.detail)

	glyph, colour := st.sourceMark(m.source)
	heading := glyph + " " + formatIssueBadge(m.source, issue.ID) + " · " + issueDetailSourceName(m.source, m.sourceName)
	if m.project != "" {
		heading += " · " + m.project
	}
	headerLines := []string{st.tinted(colour).Bold(true).Render(truncateText(heading, innerWidth))}
	for _, tl := range wrapText(issue.Title, innerWidth) {
		headerLines = append(headerLines, st.previewTitle.Render(tl))
	}
	headerLines = append(headerLines, flowMetaParts(st.issueMetaParts(issue, true, false), innerWidth)...)
	divider := st.dividerMuted.Render(strings.Repeat("─", innerWidth))
	headerLines = append(headerLines, divider)

	body := make([]string, 0, 40)
	field := func(name, value string) {
		body = append(body, st.detailLabel.Render(fmt.Sprintf("%-*s", detailLabelWidth, name))+" "+value)
	}
	valueWidth := maxInt(10, innerWidth-detailLabelWidth-1)
	if assignee := st.assigneeOrNonePart(issue); assignee.plain != "" {
		field("assignee", assignee.styled)
	}
	if byline := issueByline(issue); byline != "" {
		field("opened by", st.detailValue.Render(truncateText(byline, valueWidth)))
	}
	if url := strings.TrimSpace(issue.URL); url != "" {
		field("link", issueLink(st, url, km.first(ctxDetail, actOpenBrowser), valueWidth))
	}

	if m.errText != "" {
		body = append(body, "")
		for _, line := range wrapText("▲ Detail fetch failed: "+m.errText, innerWidth) {
			body = append(body, st.errorLine.Render(line))
		}
		if retry := km.firstOutside(ctxMain, actRefresh, ctxDetail); retry != "" {
			body = append(body, st.capFor(capText(retry), "retry", st.detailValue))
		}
	}

	body = append(body, "", st.sectionLabel.Render("◆ DESCRIPTION"))
	switch {
	case m.detail == nil && m.loading:
		body = append(body, renderStatusIconWith(st, model.RunWorking, spinnerFrame)+" "+st.rowMuted.Render("Loading full issue details..."))
	case m.detail != nil && strings.TrimSpace(m.detail.Body) != "":
		body = append(body, renderMarkdownWith(st, m.detail.Body, innerWidth)...)
	case m.detail != nil:
		body = append(body, st.rowMuted.Render("(No description)"))
	case strings.TrimSpace(m.unavailableReason) != "":
		for _, line := range wrapText("(Full description unavailable: "+strings.TrimSpace(m.unavailableReason)+")", innerWidth) {
			body = append(body, st.rowMuted.Render(line))
		}
	default:
		body = append(body, st.rowMuted.Render("(Full description unavailable)"))
	}

	if m.detail != nil {
		body = append(body, "", st.sectionLabel.Render(fmt.Sprintf("◆ COMMENTS (%d)", len(m.detail.Comments))))
		body = append(body, issueCommentLines(st, m.detail.Comments, innerWidth)...)
	}

	m.overflow = len(body) > maxInt(1, height-len(headerLines))
	return layoutDetailPane(st, innerWidth, height, headerLines, body, &m.scroll)
}

func issueCommentLines(st styles, comments []model.IssueComment, width int) []string {
	if len(comments) == 0 {
		return []string{st.rowMuted.Render("No comments.")}
	}
	var lines []string
	for i, c := range comments {
		if i > 0 {
			lines = append(lines, "")
		}
		author := strings.TrimSpace(c.Author)
		if author == "" {
			author = "unknown"
		}
		header := st.assigneePart(author, maxIssueNameWidth).styled
		if created := strings.TrimSpace(c.Created); created != "" {
			header += " " + st.rowMuted.Render("· "+created)
		}
		lines = append(lines, header)
		text := strings.TrimSpace(c.Body)
		if text == "" {
			lines = append(lines, "  "+st.rowMuted.Render("(empty comment)"))
			continue
		}
		for _, line := range renderMarkdownWith(st, text, maxInt(10, width-2)) {
			lines = append(lines, "  "+line)
		}
	}
	return lines
}
