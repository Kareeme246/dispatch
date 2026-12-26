package tui

const (
	cliPreviewMinLines = 3
	cliPreviewOptions  = 5
)

func (w *dispatchWizard) cliPreview(width, room int) []string {
	preview := w.previewRequest()
	if preview.Context != "" {
		preview.Context = truncateText(contextSummary(preview.Context), contextPreviewRunes)
	}
	if preview.NewIssue != nil && preview.NewIssue.Body != "" {
		draft := *preview.NewIssue
		draft.Body = truncateText(contextSummary(draft.Body), contextPreviewRunes)
		preview.NewIssue = &draft
	}
	lines := wrapText("cli: "+formatDispatchCLI(preview), width)

	options := len(w.optionsForStep(w.currentStep()))
	body := w.stepIdx + 1 + max(1, min(options, cliPreviewOptions))
	limit := max(cliPreviewMinLines, room-body-1)
	if len(lines) > limit {
		lines = lines[:limit]
		lines[limit-1] = truncateText(lines[limit-1]+" …", width)
	}
	return lines
}
