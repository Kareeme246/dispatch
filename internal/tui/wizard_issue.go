package tui

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func newIssueWizard(
	cfg *config.Config,
	project model.Project,
	harnesses []harness.HarnessInfo,
	hosts []model.HostMetrics,
	harnessReg *harness.Registry,
) *dispatchWizard {
	w := newDispatchWizard(cfg, project, model.Issue{Source: model.SourceDispatch}, harnesses, hosts, harnessReg)
	w.newIssue = true
	w.req.Source = ""
	w.req.IssueID = ""
	w.req.IssueTitle = ""
	w.req.IdempotencyKey = "tui-new-issue-" + randomToken()
	w.titleInput = newFormInput("what should the agent do?", maxIssueTitleRunes, 36)
	w.bodyInput = newIssueBodyInput()
	w.steps = w.stepsForTask(model.TaskDesignImplement)
	w.stepIdx = 0
	w.syncCursorForCurrentStep()
	return w
}

const (
	maxIssueTitleRunes = 200
	maxIssueBodyRunes  = 16000
	issueStepMinRows   = 6
)

func newIssueBodyInput() textarea.Model {
	ta := newFormTextarea("details, context, acceptance criteria", maxIssueBodyRunes, 36, 4)
	ta.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("shift+enter", "ctrl+j", "alt+enter"))
	return ta
}

func randomToken() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func (w *dispatchWizard) stepsForTask(task model.TaskType) []wizardStep {
	steps := stepsForTask(task)
	if w.newIssue {
		steps = append([]wizardStep{stepIssue}, steps...)
	}
	return steps
}

func (w *dispatchWizard) issueDraft() model.IssueDraft {
	return model.IssueDraft{
		Title: strings.TrimSpace(w.titleInput.Value()),
		Body:  strings.TrimSpace(w.bodyInput.Value()),
	}
}

func (w *dispatchWizard) saveDraftToStore() {
	if !w.newIssue || w.draftStore == nil || strings.TrimSpace(w.req.Project) == "" {
		return
	}
	title, body := w.titleInput.Value(), w.bodyInput.Value()
	if strings.TrimSpace(title) == "" && strings.TrimSpace(body) == "" {
		_ = w.draftStore.DeleteIssueDraft(w.req.Project, model.SourceDispatch)
		return
	}
	_ = w.draftStore.SaveIssueDraft(w.req.Project, model.SourceDispatch, store.IssueDraftRecord{
		Title: title,
		Body:  body,
	})
}

func (w *dispatchWizard) restoreDraftFromStore() {
	if !w.newIssue || w.draftStore == nil || strings.TrimSpace(w.req.Project) == "" {
		return
	}
	rec, ok, err := w.draftStore.LoadIssueDraft(w.req.Project, model.SourceDispatch)
	if err != nil || !ok {
		return
	}
	w.titleInput.SetValue(rec.Title)
	w.bodyInput.SetValue(rec.Body)
	w.draftRestored = true
	w.focusIssueField(false)
}

func (w *dispatchWizard) clearStoredDraft() {
	if w.draftStore == nil || strings.TrimSpace(w.req.Project) == "" {
		return
	}
	_ = w.draftStore.DeleteIssueDraft(w.req.Project, model.SourceDispatch)
}

func (w *dispatchWizard) focusIssueField(body bool) tea.Cmd {
	w.bodyFocus = body
	if body {
		w.titleInput.Blur()
		return w.bodyInput.Focus()
	}
	w.bodyInput.Blur()
	return w.titleInput.Focus()
}

func (w *dispatchWizard) updateIssueStep(msg tea.Msg) (done bool, cancelled bool, req model.DispatchRequest, cmd tea.Cmd) {
	keyMsg, isKey := msg.(tea.KeyMsg)
	if isKey {
		key := keyMsg.String()
		switch key {
		case "ctrl+x":
			return false, true, model.DispatchRequest{}, nil
		case "esc":
			return false, true, model.DispatchRequest{}, nil
		case "tab", "shift+tab":
			w.issueErr = ""
			return false, false, model.DispatchRequest{}, w.focusIssueField(!w.bodyFocus)
		case "enter":
			draft := w.issueDraft()
			if draft.Title == "" {
				w.issueErr = "A title is required"
				return false, false, model.DispatchRequest{}, w.focusIssueField(false)
			}
			if !w.bodyFocus {
				w.issueErr = ""
				return false, false, model.DispatchRequest{}, w.focusIssueField(true)
			}
			w.issueErr = ""
			w.req.NewIssue = &draft
			w.titleInput.Blur()
			w.bodyInput.Blur()
			return w.advance()
		}
		w.issueErr = ""
	}
	var c tea.Cmd
	if w.bodyFocus {
		w.bodyInput, c = w.bodyInput.Update(msg)
	} else {
		w.titleInput, c = w.titleInput.Update(msg)
	}
	return false, false, model.DispatchRequest{}, c
}

func (w *dispatchWizard) draftPreview() (model.Issue, *model.IssueDetail) {
	draft := w.issueDraft()
	title := draft.Title
	if title == "" {
		title = "Untitled issue"
	}
	issue := model.Issue{Source: model.SourceDispatch, ID: "new issue", Title: title}
	return issue, &model.IssueDetail{Issue: issue, Body: draft.Body}
}

func (w *dispatchWizard) contextLines(st styles, width int, spinnerFrame string) []string {
	switch {
	case w.newIssue:
		issue, detail := w.draftPreview()
		return buildIssueContextLines(st, issue, detail, width)
	case len(w.issues) > 1:
		return buildMultiIssueContextLinesWithState(st, w.issues, w.issueDetails, w.issueDetailStates, w.req.Project, spinnerFrame, "", width)
	default:
		key := issueDetailKey(w.req.Project, w.issue.Source, w.issue.ID)
		state := w.issueDetailStateFor(key)
		detail := w.issueDetail
		if cached := w.issueDetails[key]; cached != nil {
			detail = cached
		}
		return buildIssueContextLinesWithState(st, w.issue, detail, state, "", spinnerFrame, "", width)
	}
}

func formatNewIssueCLI(draft model.IssueDraft) []string {
	title := strings.TrimSpace(draft.Title)
	if title == "" {
		return nil
	}
	parts := []string{"--title", cliQuote(title)}
	if body := strings.TrimSpace(draft.Body); body != "" {
		parts = append(parts, "--body", cliQuote(body))
	}
	return parts
}

func (w *dispatchWizard) renderIssueStep(st styles, width int, budget int) []string {
	fieldW := maxInt(16, width-4)
	label := func(text string, focused bool) string {
		if focused {
			return "   " + st.stepCurrent.Render(text)
		}
		return "   " + st.rowMuted.Render(text)
	}
	lines := []string{
		label("title", !w.bodyFocus),
		"   " + renderPaneFormField(st, &w.titleInput, fieldW, !w.bodyFocus),
		"",
		label("description (optional)", w.bodyFocus),
	}
	reserve := 0
	if w.issueErr != "" {
		reserve++
	}
	if w.draftRestored {
		reserve++
	}
	bodyH := minInt(8, maxInt(2, budget-len(lines)-reserve))
	lines = append(lines, renderPaneTextArea(st, &w.bodyInput, fieldW, bodyH, w.bodyFocus)...)
	if w.draftRestored {
		lines = append(lines, "   "+st.overlayAuto.Render("↺ draft restored"))
	}
	if w.issueErr != "" {
		lines = append(lines, "   "+st.errorLine.Render(truncateText(w.issueErr, maxInt(10, width-3))))
	}
	return lines
}

func (w *dispatchWizard) renderFocusedIssueField(st styles, width, room int) []string {
	fieldW := maxInt(16, width-4)
	var notes []string
	if w.issueErr != "" {
		notes = append(notes, "   "+st.errorLine.Render(truncateText(w.issueErr, maxInt(10, width-3))))
	}
	if w.draftRestored {
		notes = append(notes, "   "+st.overlayAuto.Render("↺ draft restored"))
	}
	if !w.bodyFocus {
		return append([]string{
			"   " + st.stepCurrent.Render("title"),
			"   " + renderPaneFormField(st, &w.titleInput, fieldW, true),
		}, notes...)
	}
	lines := []string{"   " + st.stepCurrent.Render("description (optional)")}
	rows := maxInt(1, room-len(lines)-len(notes))
	return append(append(lines, renderPaneTextArea(st, &w.bodyInput, fieldW, rows, true)...), notes...)
}
