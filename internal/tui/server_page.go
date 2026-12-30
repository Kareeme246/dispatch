package tui

import (
	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/tools"
)

const (
	serverFrameLines = 8
	addServerChoice  = "+ add remote rex server (guided picker or manual address)"
)

type serverChoice struct {
	label   string
	primary string
}

type serverPageInput struct {
	cursor     int
	innerWidth int
	maxHeight  int
	spinner    string
	choices    []serverChoice
	nav        []string
	back       string
}

type serverPage struct {
	body    []string
	status  []string
	hint    string
	primary string
	cancel  string
	scroll  *int
	minBody int
}

func (s *serverActions) page(st styles, in serverPageInput) serverPage {
	rows := s.rows()
	compact := in.maxHeight > 0 && in.maxHeight < overlayRoomyHeight
	page := serverPage{body: s.pageBody(st, in, rows, compact), cancel: in.back, minBody: settingsMinBodyLines}
	outcome := s.outcomeLines(st, in.innerWidth)
	if s != nil {
		room := in.maxHeight - serverFrameLines
		s.report = in.maxHeight > 0 && len(outcome) > maxInt(room/2, room-len(page.body))
		if s.report {
			return serverPage{body: outcome, hint: "j/k scroll", cancel: " esc back ", scroll: &s.scroll, minBody: settingsMinBodyLines}
		}
		page.status = append(s.busyLines(st, in.innerWidth, in.spinner), outcome...)
	}
	if !compact {
		page.minBody = maxInt(settingsMinBodyLines, len(page.body)+3)
	}
	if s.working() {
		page.cancel = " esc cancel "
		return page
	}
	page.hint, page.primary = s.pageKeys(in, rows)
	return page
}

func (s *serverActions) pageBody(st styles, in serverPageInput, rows []serverRow, compact bool) []string {
	var body []string
	if !compact {
		subtitle := " servers over Rex, updated only when you ask"
		if local := s.localVersion(); local != "" {
			subtitle = " this machine runs " + tools.ShortVersion(local) + " · servers change only when you ask"
		}
		body = append(body,
			st.overlaySection.Render(" remote rex servers"),
			st.overlaySubtitle.Render(truncateText(subtitle, in.innerWidth)),
			"",
		)
	}
	if len(rows) == 0 {
		body = append(body, st.overlayMuted.Render(truncateText("   no remote servers configured yet", in.innerWidth)))
	}
	body = append(body, renderServerRows(st, in.innerWidth, rows, in.cursor)...)
	switch {
	case in.cursor >= 0 && in.cursor < len(rows) && rows[in.cursor].detail != "":
		body = append(body, st.overlayMuted.Render("   "+truncateText(rows[in.cursor].detail, maxInt(1, in.innerWidth-4))))
	case !compact:
		body = append(body, "")
	}
	for i, choice := range in.choices {
		body = append(body, renderOverlayChoiceRow(st, in.innerWidth, choice.label, in.cursor == len(rows)+i))
	}
	return body
}

func (s *serverActions) pageKeys(in serverPageInput, rows []serverRow) (hint, primary string) {
	var hints []string
	if len(rows)+len(in.choices) > 1 {
		hints = append(hints, "j/k move")
	}
	var row serverRow
	selected := in.cursor >= 0 && in.cursor < len(rows)
	if selected {
		row = rows[in.cursor]
	}
	idle := s != nil && s.run == nil
	if idle && selected {
		if s.updateRefusal(row) == "" {
			hints = append(hints, keyHint("u", "update"))
		}
		if s.setupRefusal(row) == "" {
			hints = append(hints, keyHint("s", "set up"))
		}
		switch row.buttonKey() {
		case "u":
			primary = " u update "
		case "s":
			primary = " s set up "
		}
	}
	if idle {
		if _, refusal := s.planUpdateAll(rows); refusal.text == "" {
			hints = append(hints, keyHint(keyText("U"), "update all"))
		}
	}
	hints = append(hints, in.nav...)
	if selected {
		hints = append(hints, keyHint("y", "copy command"))
	}
	if choice := in.cursor - len(rows); choice >= 0 && choice < len(in.choices) {
		primary = in.choices[choice].primary
	}
	return joinHints(hints...), primary
}

func (s *serverActions) busyLines(st styles, innerWidth int, spinner string) []string {
	if s.run == nil {
		return nil
	}
	width := maxInt(10, innerWidth-4)
	lines := []string{st.overlayLine.Render(" ") + renderStatusIconWith(st, model.RunWorking, spinner) + st.overlayLine.Render(" ") + st.overlaySubtitle.Render(truncateText(s.run.busyText(), width))}
	if s.run.step != "" {
		lines = append(lines, st.overlayMuted.Render("   "+truncateText(s.run.step, width)))
	}
	return lines
}

func (s *serverActions) outcomeLines(st styles, innerWidth int) []string {
	if s == nil {
		return nil
	}
	var lines []string
	for _, line := range s.outcome {
		style := map[serverTone]lipgloss.Style{serverToneDone: st.overlayDone, serverToneWarn: st.overlayWarn, serverToneErr: st.overlayErr}[line.tone]
		for _, wrapped := range wrapText(line.text, maxInt(10, innerWidth-2)) {
			lines = append(lines, style.Render(" "+wrapped))
		}
	}
	return lines
}
