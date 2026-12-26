package tui

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/model"
)

type issueDetailFetchState struct {
	loading     bool
	err         string
	unavailable bool
}

func (m *Model) issueDetailState(key string) issueDetailFetchState {
	if m.issueDetailStates == nil {
		return issueDetailFetchState{}
	}
	return m.issueDetailStates[key]
}

func (m *Model) markIssueDetailLoading(key string) {
	if m.issueDetailStates == nil {
		m.issueDetailStates = make(map[string]issueDetailFetchState)
	}
	m.issueDetailStates[key] = issueDetailFetchState{loading: true}
}

func (m *Model) markIssueDetailFailed(key, reason string) {
	if m.issueDetailStates == nil {
		m.issueDetailStates = make(map[string]issueDetailFetchState)
	}
	m.issueDetailStates[key] = issueDetailFetchState{err: strings.TrimSpace(reason)}
}

func (m *Model) clearIssueDetailState(key string) {
	delete(m.issueDetailStates, key)
}

func issueDetailRetryHint(km keyMap) string {
	if hint := strings.TrimSpace(km.hint(ctxMain, actRefresh, "retry")); hint != "" {
		return hint
	}
	return "r retry"
}

func (m *Model) issueDetailRetryHint() string {
	return issueDetailRetryHint(m.keys)
}

func (m *Model) issueUnavailableReason(source string) string {
	prov := m.providerFor(source)
	if prov == nil {
		return "issue source unavailable"
	}
	if prov.Available() {
		return ""
	}
	if note := strings.TrimSpace(prov.StatusNote()); note != "" {
		return note
	}
	return "issue source unavailable"
}

func (m *Model) issueDetailFetchCmd(proj model.Project, issue model.Issue) tea.Cmd {
	prov := m.providerFor(issue.Source)
	if prov == nil || !prov.Available() {
		return nil
	}
	key := issueDetailKey(proj.Name, issue.Source, issue.ID)
	m.markIssueDetailLoading(key)
	issueID := issue.ID
	project := proj
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		detail, err := prov.Get(ctx, project, issueID)
		return issueDetailLoadedMsg{key: key, detail: detail, err: err}
	}
}

func (m *Model) invalidateProjectIssueDetails(project string) {
	project = strings.TrimSpace(project)
	if project == "" {
		return
	}
	prefix := project + ":"
	for k := range m.issueDetailCache {
		if strings.HasPrefix(k, prefix) {
			delete(m.issueDetailCache, k)
		}
	}
	for k := range m.issueDetailStates {
		if strings.HasPrefix(k, prefix) {
			delete(m.issueDetailStates, k)
		}
	}
}

func (m *Model) projectNamed(name string) (model.Project, bool) {
	name = strings.TrimSpace(name)
	for _, p := range m.projects {
		if p.Name == name {
			return p, true
		}
	}
	return model.Project{}, false
}

func (m *Model) syncIssueDetailFromList() {
	if m.issueDetail == nil {
		return
	}
	if m.issuesProject != "" && m.issueDetail.project != "" && m.issuesProject != m.issueDetail.project {
		return
	}
	for _, issue := range m.issues {
		if strings.EqualFold(issue.Source, m.issueDetail.source) && issue.ID == m.issueDetail.issue.ID {
			m.issueDetail.issue = issue
			return
		}
	}
}

func (w *dispatchWizard) issueDetailStateFor(key string) issueDetailFetchState {
	if w.issueDetailStates == nil {
		return issueDetailFetchState{}
	}
	return w.issueDetailStates[key]
}

func (w *dispatchWizard) ensureIssueDetailStates() {
	if w.issueDetailStates == nil {
		w.issueDetailStates = make(map[string]issueDetailFetchState)
	}
}

func (w *dispatchWizard) setIssueDetailLoading(key string) {
	w.ensureIssueDetailStates()
	w.issueDetailStates[key] = issueDetailFetchState{loading: true}
}

func (w *dispatchWizard) setIssueDetailError(key, reason string) {
	w.ensureIssueDetailStates()
	w.issueDetailStates[key] = issueDetailFetchState{err: strings.TrimSpace(reason)}
}

func (w *dispatchWizard) setIssueDetailUnavailable(key, reason string) {
	w.ensureIssueDetailStates()
	w.issueDetailStates[key] = issueDetailFetchState{err: strings.TrimSpace(reason), unavailable: true}
}

func (w *dispatchWizard) clearIssueDetailState(key string) {
	delete(w.issueDetailStates, key)
}

func (w *dispatchWizard) wizardIssues() []model.Issue {
	if w.newIssue {
		return nil
	}
	if len(w.issues) > 0 {
		return w.issues
	}
	if w.issue.ID != "" || w.issue.Source != "" {
		return []model.Issue{w.issue}
	}
	return nil
}

func (w *dispatchWizard) ownsIssueDetailKey(key string) bool {
	if w == nil || w.newIssue {
		return false
	}
	for _, issue := range w.wizardIssues() {
		if issueDetailKey(w.req.Project, issue.Source, issue.ID) == key {
			return true
		}
	}
	return false
}

func (w *dispatchWizard) hasFailedIssueDetails() bool {
	if w == nil {
		return false
	}
	for _, issue := range w.wizardIssues() {
		state := w.issueDetailStateFor(issueDetailKey(w.req.Project, issue.Source, issue.ID))
		if state.err != "" && !state.unavailable {
			return true
		}
	}
	return false
}

func (w *dispatchWizard) canRetryIssueDetails() bool {
	return w != nil && w.hasFailedIssueDetails() &&
		w.currentStep() != stepIssue && w.currentStep() != stepContext && !w.editingCustomModel
}

func (m *Model) retryWizardIssueDetailsCmd() tea.Cmd {
	w := m.wizard
	if w == nil || !w.hasFailedIssueDetails() {
		return nil
	}
	proj, ok := m.projectNamed(w.req.Project)
	if !ok {
		return nil
	}
	var cmds []tea.Cmd
	for _, issue := range w.wizardIssues() {
		key := issueDetailKey(proj.Name, issue.Source, issue.ID)
		state := w.issueDetailStateFor(key)
		if state.err == "" || state.unavailable {
			continue
		}
		prov := m.providerFor(issue.Source)
		if prov == nil || !prov.Available() {
			w.setIssueDetailUnavailable(key, m.issueUnavailableReason(issue.Source))
			continue
		}
		delete(m.issueDetailCache, key)
		m.clearIssueDetailState(key)
		w.setIssueDetailLoading(key)
		if cmd := m.issueDetailFetchCmd(proj, issue); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if len(cmds) == 0 {
		return nil
	}
	if len(cmds) == 1 {
		return cmds[0]
	}
	return tea.Batch(cmds...)
}

func (m *Model) handleIssueDetailLoadedMsg(msg issueDetailLoadedMsg) tea.Cmd {
	switch {
	case msg.err != nil:
		m.markIssueDetailFailed(msg.key, msg.err.Error())
	case msg.detail != nil:
		m.issueDetailCache[msg.key] = msg.detail
		m.clearIssueDetailState(msg.key)
	default:
		m.clearIssueDetailState(msg.key)
	}
	if m.issueDetail != nil && m.issueDetail.cacheKey == msg.key {
		m.issueDetail.loading = false
		switch {
		case msg.err != nil:
			m.issueDetail.errText = msg.err.Error()
		case msg.detail != nil:
			m.issueDetail.detail = msg.detail
			m.issueDetail.errText = ""
		default:
			m.issueDetail.errText = ""
		}
	}
	if m.wizard != nil && m.wizard.ownsIssueDetailKey(msg.key) {
		switch {
		case msg.err != nil:
			m.wizard.setIssueDetailError(msg.key, msg.err.Error())
		case msg.detail != nil:
			m.wizard.setIssueDetail(msg.key, msg.detail)
		default:
			m.wizard.clearIssueDetailState(msg.key)
		}
	}
	return nil
}

func (m *Model) refreshIssueDetailsCmd() tea.Cmd {
	if proj, ok := m.selectedProject(); ok {
		m.invalidateProjectIssueDetails(proj.Name)
	}
	if m.issueDetail == nil {
		return nil
	}
	d := m.issueDetail
	m.invalidateProjectIssueDetails(d.project)
	d.detail = nil
	d.errText = ""
	d.loading = false
	if reason := m.issueUnavailableReason(d.source); reason != "" {
		d.unavailableReason = reason
		return nil
	}
	d.unavailableReason = ""
	proj, ok := m.projectNamed(d.project)
	if !ok {
		return nil
	}
	cmd := m.issueDetailFetchCmd(proj, d.issue)
	if cmd != nil {
		d.loading = true
	}
	return cmd
}
