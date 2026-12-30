package tui

import (
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/model"
)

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

	step := 1 + w.minStepRows(width)
	limit := min(max(cliPreviewMinLines, room-w.stepIdx-step-1), room-step-1)
	if limit <= 0 {
		return nil
	}
	if len(lines) > limit {
		lines = lines[:limit]
		lines[limit-1] = truncateText(lines[limit-1]+" …", width)
	}
	return lines
}

func countTrue(flags ...bool) int {
	count := 0
	for _, flag := range flags {
		if flag {
			count++
		}
	}
	return count
}

func (w *dispatchWizard) minStepRows(width int) int {
	notices := countTrue(w.submitting, w.submitErr != "", w.defaultNotice != "")
	switch w.currentStep() {
	case stepIssue:
		return issueStepMinRows + notices + countTrue(w.issueErr != "", w.draftRestored)
	case stepContext:
		return len(contextQuestionLines(width)) + contextFieldMinRows + notices
	default:
		return max(1, min(len(w.optionsForStep(w.currentStep())), cliPreviewOptions))
	}
}

func formatDispatchCLI(req model.DispatchRequest) string {
	parts := []string{"dispatch", "run", "start"}
	if req.Project != "" {
		parts = append(parts, "--project", cliQuote(req.Project))
	}
	parts = append(parts, formatDispatchCLIIssues(req)...)
	if req.Task != "" {
		parts = append(parts, "--task", cliQuote(string(req.Task)))
	}
	if req.DesignHook != "" {
		parts = append(parts, "--design-hook", cliQuote(req.DesignHook))
	}
	if req.Context != "" {
		parts = append(parts, "--context", cliQuote(req.Context))
	}
	if req.Harness != "" {
		parts = append(parts, "--harness", cliQuote(req.Harness))
	}
	if req.Model != "" {
		parts = append(parts, "--model", cliQuote(req.Model))
	}
	if req.Effort != "" {
		parts = append(parts, "--effort", cliQuote(req.Effort))
	}
	if req.Subagents != "" {
		parts = append(parts, "--subagents", cliQuote(string(req.Subagents)))
	}
	if req.TargetHost != "" {
		parts = append(parts, "--host", cliQuote(req.TargetHost))
	}
	if req.Priority != "" {
		parts = append(parts, "--priority", cliQuote(string(req.Priority)))
	}
	if req.ReviewMethod != "" {
		parts = append(parts, "--review", cliQuote(req.ReviewMethod))
	}
	if req.MergePolicy != "" {
		parts = append(parts, "--merge", cliQuote(string(req.MergePolicy)))
	}
	return strings.Join(parts, " ")
}

func cliQuote(s string) string {
	if s == "" {
		return `""`
	}
	if strings.ContainsAny(s, "\n\t") {
		r := strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\n", `\n`, "\t", `\t`)
		return "$'" + r.Replace(s) + "'"
	}
	if !strings.ContainsAny(s, " \t\n\"'\\") {
		return s
	}
	return fmt.Sprintf("%q", s)
}
