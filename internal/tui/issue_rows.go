package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	issueRowMinTitle = 20
	issueColumnGap   = 2
)

type issueColumns struct {
	label    int
	assignee int
}

func (m *Model) issueColumnWidths() (issueColumns, int) {
	var cols issueColumns
	widestTitle := 0
	for _, issue := range m.issues {
		cols.label = max(cols.label, m.styles.rowLabelPart(issue).width())
		cols.assignee = max(cols.assignee, m.styles.assigneePart(issue.Assignee, rowNameMaxWidth).width())
		widestTitle = max(widestTitle, lipgloss.Width(issue.Title))
	}
	return cols, widestTitle
}

func (c issueColumns) width() int {
	total := 0
	if c.label > 0 {
		total += issueColumnGap + c.label
	}
	if c.assignee > 0 {
		total += issueColumnGap + c.assignee
	}
	return total
}

func (c issueColumns) fit(room, widestTitle int) issueColumns {
	need := min(issueRowMinTitle, widestTitle)
	if room-c.width() < need {
		c.label = 0
	}
	if room-c.width() < need {
		c.assignee = 0
	}
	return c
}

func (m *Model) renderIssueRow(issue model.Issue, width int, highlighted bool, cursorMark bool) string {
	st := m.styles
	var lead metaPart
	add := func(part metaPart) {
		lead.plain += part.plain
		lead.styled += part.styled
	}
	space := metaPart{plain: " ", styled: " "}

	if m.selectedIssueCount() > 0 {
		if m.isIssueSelected(issue) {
			add(metaPart{plain: "✓ ", styled: st.checkEnabled.Render("✓") + " "})
		} else {
			add(metaPart{plain: "· ", styled: st.checkDisabled.Render("·") + " "})
		}
	}
	add(st.stateGlyphPart(issue))
	if cursorMark {
		add(metaPart{plain: cursorMarkGlyph, styled: st.cursorGap(true)})
	} else {
		add(space)
	}
	add(st.issueIDPart(issue.Source, m.alignedIssueBadge(issue)))
	add(space)
	add(space)

	cols, widestTitle := m.issueColumnWidths()
	room := width - lead.width()
	cols = cols.fit(room, widestTitle)
	titleWidth := max(1, room-cols.width())
	title := truncateText(issue.Title, titleWidth)
	if cols.width() > 0 {
		title += strings.Repeat(" ", max(0, titleWidth-lipgloss.Width(title)))
	}
	row := metaPart{plain: lead.plain + title, styled: lead.styled + st.rowNormal.Render(title)}
	appendColumn := func(part metaPart, columnWidth int) {
		if columnWidth == 0 {
			return
		}
		gap := strings.Repeat(" ", issueColumnGap)
		pad := strings.Repeat(" ", max(0, columnWidth-part.width()))
		row.plain += gap + part.plain + pad
		row.styled += gap + part.styled + pad
	}
	appendColumn(st.rowLabelPart(issue), cols.label)
	appendColumn(st.assigneePart(issue.Assignee, rowNameMaxWidth), cols.assignee)

	if highlighted {
		return st.rowSelected.Width(width).MaxWidth(width).MaxHeight(1).Render(truncateText(row.plain, width))
	}
	return lipgloss.NewStyle().MaxWidth(width).MaxHeight(1).Render(row.styled)
}
