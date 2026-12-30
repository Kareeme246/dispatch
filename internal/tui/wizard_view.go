package tui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
)

const wizardContextMinWidth = 72

func wizardShowsContext(mainWidth int) bool {
	return mainWidth >= wizardContextMinWidth
}

func (w *dispatchWizard) modelHint() string {
	switch {
	case w.modelRefreshErr:
		return "could not refresh models - showing cached"
	case w.modelEmpty:
		return "no models discovered - pick Custom model"
	default:
		return ""
	}
}

func (m *Model) wizardHint() string {
	hint := m.wizard.stepHint(m.computeLayout().mainInnerW)
	if m.wizard.canRetryIssueDetails() {
		hint = joinHints(hint, keyHint(keyText(m.keys.first(ctxMain, actRefresh)), "retry details"))
	}
	return hint
}

func (w *dispatchWizard) stepHint(mainWidth int) string {
	switch {
	case w.submitting:
		return "esc cancel"
	case w.cancelArmed:
		return "press x again to discard this draft"
	case w.currentStep() == stepIssue && w.bodyFocus:
		return "shift+enter new line · tab title · esc cancel"
	case w.currentStep() == stepIssue:
		return "tab description · esc cancel"
	case w.editingCustomModel:
		return "esc back"
	}
	showContext := wizardShowsContext(mainWidth)
	if w.currentStep() == stepContext {
		scroll := ""
		if showContext {
			scroll = "pgup/pgdn scroll issue"
		}
		return joinHints("shift+enter new line", "esc back", scroll)
	}
	var hints []string
	switch {
	case w.currentStep() == stepConfirm:
		hints = append(hints, "y dispatch", "q/esc back", "x cancel")
	case w.stepIdx == 0:
		hints = append(hints, "j/k move", "x/esc cancel")
	default:
		hints = append(hints, "j/k move", "q/esc back", "x cancel")
	}
	if showContext {
		hints = append(hints, "J/K scroll issue")
	}
	hints = append(hints, w.defaultKeyHints()...)
	if w.resolvedURL() != "" {
		hints = append(hints, "o open link")
	}
	return joinHints(hints...)
}

func (w *dispatchWizard) renderMainWorkspace(st styles, mainWidth int, mainHeight int, spinnerFrame string) []string {
	mainWidth = maxInt(1, mainWidth)
	mainHeight = maxInt(1, mainHeight)

	showContext := wizardShowsContext(mainWidth)
	if !showContext {
		return w.renderVerticalAccordion(st, mainWidth, mainHeight, spinnerFrame)
	}

	const sepW = 3
	contextW := (mainWidth - sepW) * 40 / 100
	if contextW < 28 {
		contextW = 28
	}
	wizardW := mainWidth - sepW - contextW
	if wizardW < 34 {
		wizardW = 34
		contextW = maxInt(20, mainWidth-sepW-wizardW)
	}

	leftLines := w.renderVerticalAccordion(st, wizardW, mainHeight, spinnerFrame)
	issueLines := w.contextLines(st, contextW, spinnerFrame)
	rightLines, nextScroll := renderScrolledColumn(issueLines, w.issueScroll, mainHeight, st)
	w.issueScroll = nextScroll

	sep := " " + st.dividerMuted.Render("│") + " "
	leftStyle := lipgloss.NewStyle().Width(wizardW).MaxWidth(wizardW).MaxHeight(1)
	rightStyle := lipgloss.NewStyle().Width(contextW).MaxWidth(contextW).MaxHeight(1)

	out := make([]string, mainHeight)
	for i := 0; i < mainHeight; i++ {
		l := ""
		if i < len(leftLines) {
			l = leftLines[i]
		}
		r := ""
		if i < len(rightLines) {
			r = rightLines[i]
		}
		out[i] = leftStyle.Render(l) + sep + rightStyle.Render(r)
	}
	return out
}

func (w *dispatchWizard) renderVerticalAccordion(st styles, width int, height int, spinnerFrame string) []string {
	width = maxInt(1, width)
	height = maxInt(1, height)
	headerPlain := formatWizardHeader(w)

	header := []string{
		st.paneTitleAct.Render(truncateText(headerPlain, width)),
		st.dividerActive.Render(strings.Repeat("─", width)),
	}
	short := height < shortBelowHeight-1
	if short {
		header = header[:1]
	}

	cliWrapped := w.cliPreview(width, height-len(header))
	footer := make([]string, 0, len(cliWrapped)+1)
	if len(cliWrapped) > 0 {
		footer = append(footer, st.dividerMuted.Render(strings.Repeat("─", width)))
	}
	for i, cl := range cliWrapped {
		if i == 0 && strings.HasPrefix(cl, "cli: ") {
			footer = append(footer, st.detailLabel.Render("cli: ")+st.toastCLI.Render(strings.TrimPrefix(cl, "cli: ")))
		} else {
			footer = append(footer, st.toastCLI.Render(cl))
		}
	}
	if short {
		footer = nil
	}

	bodyH := maxInt(4, height-len(header)-len(footer))

	completed := make([]string, 0, w.stepIdx)
	for i := 0; i < w.stepIdx && i < len(w.steps); i++ {
		step := w.steps[i]
		lbl := fmt.Sprintf("%-11s", w.stepTitle(step))
		val := truncateText(w.chosenValue(step), maxInt(8, width-16))
		completed = append(completed, " "+st.stepDone.Render("✓")+"  "+st.rowMuted.Render(lbl)+" "+st.detailValue.Render(val))
	}

	if short {
		completed = nil
	}

	curStep := w.currentStep()
	curTitle := " ▾  " + w.stepTitle(curStep)
	if curStep == stepModel && w.loadingModel {
		frame := strings.TrimSpace(spinnerFrame)
		if frame == "" {
			frame = "⠋"
		}
		curTitle += "  " + frame + " " + w.loadingModelLabel()
	}
	active := make([]string, 0, bodyH)
	active = append(active, st.stepCurrent.Render(truncateText(curTitle, width)))
	if w.submitting {
		frame := strings.TrimSpace(spinnerFrame)
		if frame == "" {
			frame = "⠋"
		}
		active = append(active, "   "+st.overlayAuto.Render(frame+" Starting run..."))
	}
	if w.submitErr != "" {
		active = append(active, "   "+st.errorLine.Render(truncateText(w.submitErr, maxInt(10, width-3))))
	}
	if w.defaultNotice != "" {
		active = append(active, "   "+st.rowMuted.Render(truncateText(w.defaultNotice, maxInt(10, width-3))))
	}

	upcomingCount := maxInt(0, len(w.steps)-w.stepIdx-1)
	if short {
		upcomingCount = 0
	}
	if short && curStep == stepIssue {
		active = append(active, w.renderFocusedIssueField(st, width, bodyH-len(active))...)
	} else if curStep == stepIssue {
		active = append(active, w.renderIssueStep(st, width, maxInt(issueStepMinRows, bodyH-len(completed)-len(active)-upcomingCount))...)
	}
	if curStep == stepContext {
		active = append(active, w.renderContextStep(st, width, bodyH-len(completed)-len(active)-upcomingCount)...)
	}
	if curStep == stepConfirm {
		active = append(active, w.renderConfirmStep(st, width)...)
	}

	var customLines []string
	if curStep == stepModel && w.editingCustomModel {
		customLines = append(customLines,
			"",
			"   "+st.stepCurrent.Render("custom model id"),
			"   "+renderPaneFormField(st, &w.customModelInput, maxInt(16, width-4), true),
		)
		if short {
			customLines = customLines[1:]
		}
		if w.customModelErr != "" {
			customLines = append(customLines, "   "+st.errorLine.Render(truncateText(w.customModelErr, maxInt(10, width-3))))
		}
	}

	modelHint := ""
	if curStep == stepModel && !w.editingCustomModel {
		modelHint = w.modelHint()
	}
	hintReserve := 0
	if modelHint != "" {
		hintReserve = 1
	}
	opts := w.optionsForStep(curStep)
	if len(opts) > 0 {
		minListRows := minInt(len(opts), 2)
		maxCompleted := maxInt(0, bodyH-len(active)-len(customLines)-hintReserve-minListRows)
		if len(completed) > maxCompleted {
			completed = completed[len(completed)-maxCompleted:]
		}
		listBudget := maxInt(1, bodyH-len(completed)-len(active)-len(customLines)-hintReserve)
		visibleOpts := len(opts)
		showMore := false
		if len(opts) > listBudget {
			if listBudget > 1 {
				visibleOpts = listBudget - 1
				showMore = true
			} else {
				visibleOpts = 1
			}
		}
		offset := clampScrollWindow(w.cursor, 0, len(opts), visibleOpts)
		end := minInt(len(opts), offset+visibleOpts)

		for i := offset; i < end; i++ {
			opt := opts[i]
			line := opt.Label
			if w.isSavedDefault(curStep, opt.Value) {
				line += " (default)"
			}
			if opt.Description != "" {
				candidate := line + " · " + opt.Description
				if lipgloss.Width(candidate) <= width-6 {
					line = candidate
				} else if width >= 40 {
					line = truncateText(candidate, width-6)
				}
			}
			if i == w.cursor {
				active = append(active, "   "+st.rowSelected.Width(maxInt(10, width-3)).MaxHeight(1).Render(truncateText("▸ "+line, maxInt(10, width-3))))
			} else {
				active = append(active, "   "+st.rowNormal.MaxHeight(1).Render(truncateText("  "+line, maxInt(10, width-3))))
			}
		}
		if showMore {
			more := fmt.Sprintf("   ↕ more · %d-%d of %d options", offset+1, end, len(opts))
			active = append(active, st.rowMuted.MaxHeight(1).Render(truncateText(more, maxInt(10, width-3))))
		}
	}

	if curStep == stepHarness && len(opts) == 0 {
		active = append(active, "   "+st.errorLine.Render(truncateText("no installed harness, turn one on in Settings", maxInt(10, width-3))))
	}
	if modelHint != "" {
		active = append(active, "   "+st.overlayMuted.Render(truncateText(modelHint, maxInt(10, width-3))))
	}
	active = append(active, customLines...)

	if len(completed)+len(active) > bodyH {
		keep := maxInt(0, bodyH-len(active))
		completed = completed[len(completed)-keep:]
	}
	body := make([]string, 0, bodyH)
	body = append(body, completed...)
	body = append(body, active...)

	upcomingRoom := maxInt(0, bodyH-len(body))
	for i := w.stepIdx + 1; i < len(w.steps) && upcomingRoom > 0; i++ {
		body = append(body, " "+st.stepPending.Render("·  "+w.stepTitle(w.steps[i])))
		upcomingRoom--
	}

	if len(body) > bodyH {
		body = body[:bodyH]
	}
	for len(body) < bodyH {
		body = append(body, "")
	}

	clamp := lipgloss.NewStyle().MaxWidth(width).MaxHeight(1)
	lines := make([]string, 0, height)
	for _, h := range header {
		lines = append(lines, clamp.Render(h))
	}
	for _, b := range body {
		lines = append(lines, clamp.Render(b))
	}
	for _, f := range footer {
		lines = append(lines, clamp.Render(f))
	}
	return lines[:minInt(len(lines), height)]
}
