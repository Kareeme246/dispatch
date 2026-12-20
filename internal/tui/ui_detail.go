package tui

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/model"
)

const detailLabelWidth = 12

func renderHyperlink(st styles, url string, label string) string {
	url = strings.TrimSpace(url)
	if label == "" {
		label = url
	}
	styled := st.linkStyle.Render(label)
	if url == "" {
		return styled
	}
	return "\x1b]8;;" + url + "\x1b\\" + styled + "\x1b]8;;\x1b\\"
}

func shortDisplayURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimPrefix(trimmed, "https://")
	trimmed = strings.TrimPrefix(trimmed, "http://")
	return trimmed
}

type externalURLOpenedMsg struct {
	url string
	err error
}

func openExternalURLCmd(url string) tea.Cmd {
	u := strings.TrimSpace(url)
	if u == "" {
		return nil
	}
	return func() tea.Msg {
		var cmd *exec.Cmd
		switch runtime.GOOS {
		case "darwin":
			cmd = exec.Command("open", u)
		case "windows":
			cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
		default:
			cmd = exec.Command("xdg-open", u)
		}
		err := cmd.Start()
		return externalURLOpenedMsg{url: u, err: err}
	}
}

func buildIssueContextLines(st styles, issue model.Issue, detail *model.IssueDetail, width int) []string {
	width = maxInt(20, width)
	title := issue.Title
	state := issue.State
	author := issue.Author
	url := issue.URL
	labels := issue.Labels
	body := ""
	if detail != nil {
		if strings.TrimSpace(detail.Title) != "" {
			title = detail.Title
		}
		if strings.TrimSpace(detail.State) != "" {
			state = detail.State
		}
		if strings.TrimSpace(detail.Author) != "" {
			author = detail.Author
		}
		if strings.TrimSpace(detail.URL) != "" {
			url = detail.URL
		}
		if len(detail.Labels) > 0 {
			labels = detail.Labels
		}
		body = strings.TrimSpace(detail.Body)
	}

	badge := formatIssueBadge(issue.Source, issue.ID)
	srcTag := formatIssueSourceTag(issue.Source)

	lines := make([]string, 0, 24)
	lines = append(lines, st.paneTitleAct.Render(truncateText(srcTag+" "+badge, width)))
	for _, tl := range wrapText(title, width) {
		lines = append(lines, st.previewTitle.Render(tl))
	}

	var metaParts []string
	if state != "" {
		metaParts = append(metaParts, state)
	}
	if author != "" {
		metaParts = append(metaParts, "@"+strings.TrimPrefix(author, "@"))
	}
	if len(labels) > 0 {
		metaParts = append(metaParts, strings.Join(labels, ", "))
	}
	if len(metaParts) > 0 {
		lines = append(lines, st.previewMeta.Render(truncateText(strings.Join(metaParts, " · "), width)))
	}

	if strings.TrimSpace(url) != "" {
		linkLabel := "↗ " + truncateText(shortDisplayURL(url), maxInt(10, width-2))
		lines = append(lines, renderHyperlink(st, url, linkLabel))
	}

	lines = append(lines, st.dividerMuted.Render(strings.Repeat("─", width)))

	if body == "" {
		lines = append(lines, st.rowMuted.Render("(no description)"))
	} else {
		lines = append(lines, renderMarkdownWith(st, body, width)...)
	}
	return lines
}

func renderScrolledColumn(lines []string, scroll int, height int, st styles) ([]string, int) {
	if height <= 0 {
		return nil, 0
	}
	maxScroll := len(lines) - height
	if maxScroll < 0 {
		maxScroll = 0
	}
	if scroll > maxScroll {
		scroll = maxScroll
	}
	if scroll < 0 {
		scroll = 0
	}

	end := minInt(len(lines), scroll+height)
	out := make([]string, 0, height)
	out = append(out, lines[scroll:end]...)
	for len(out) < height {
		out = append(out, "")
	}
	if maxScroll > 0 && height > 1 {
		indicator := st.syncTag.Render(fmt.Sprintf("↕ %d/%d", scroll+1, maxScroll+1))
		out[height-1] = indicator
	}
	return out, scroll
}

func (m *Model) renderIssuePreview(width int, maxLines int) []string {
	if maxLines <= 0 {
		return nil
	}
	if len(m.availableIssueSources()) == 0 {
		return nil
	}
	if len(m.issues) == 0 || m.issueCursor < 0 || m.issueCursor >= len(m.issues) {
		return []string{m.styles.rowMuted.MaxWidth(width).MaxHeight(1).Render(truncateText("Select an issue: Enter to dispatch, Shift+I to explore, o to open link.", width))}
	}
	issue := m.issues[m.issueCursor]
	proj, _ := m.selectedProject()
	detail := m.issueDetailCache[issueDetailKey(proj.Name, issue.Source, issue.ID)]

	out := make([]string, 0, maxLines)
	out = append(out, m.styles.previewTitle.MaxWidth(width).MaxHeight(1).Render(truncateText(formatIssueSourceTag(issue.Source)+" "+formatIssueBadge(issue.Source, issue.ID)+" "+issue.Title, width)))

	metaParts := make([]string, 0, 4)
	if issue.State != "" {
		metaParts = append(metaParts, "state:"+issue.State)
	}
	if issue.Author != "" {
		metaParts = append(metaParts, "@"+issue.Author)
	}
	if issue.Created != "" {
		metaParts = append(metaParts, issue.Created)
	}
	labels := issue.Labels
	if detail != nil && len(detail.Labels) > 0 {
		labels = detail.Labels
	}
	if len(labels) > 0 {
		metaParts = append(metaParts, "["+strings.Join(labels, ", ")+"]")
	}
	if len(metaParts) > 0 && len(out) < maxLines {
		out = append(out, m.styles.previewMeta.MaxWidth(width).MaxHeight(1).Render(truncateText(strings.Join(metaParts, " · "), width)))
	}

	url := strings.TrimSpace(issue.URL)
	if detail != nil && strings.TrimSpace(detail.URL) != "" {
		url = strings.TrimSpace(detail.URL)
	}
	if url != "" && len(out) < maxLines {
		linkLabel := "↗ " + truncateText(shortDisplayURL(url), maxInt(10, width-2))
		out = append(out, lipgloss.NewStyle().MaxWidth(width).MaxHeight(1).Render(renderHyperlink(m.styles, url, linkLabel)))
	}

	if detail != nil && strings.TrimSpace(detail.Body) != "" {
		for _, bl := range renderMarkdownWith(m.styles, detail.Body, width) {
			if len(out) >= maxLines {
				break
			}
			out = append(out, bl)
		}
	}

	return out[:minInt(len(out), maxLines)]
}
