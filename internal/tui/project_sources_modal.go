package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
)

const projectSourcesMaxRows = 9

type projectSourceChoiceKind int

const (
	sourceChoiceDefault projectSourceChoiceKind = iota
	sourceChoiceScope
	sourceChoiceCustom
	sourceChoiceDisable
)

type projectSourceChoice struct {
	kind   projectSourceChoiceKind
	label  string
	scope  string
	active bool
}

type projectScopesLoadedMsg struct {
	source string
	scopes []issues.ScopeOption
	err    error
	seq    int
}

type projectScopeValidatedMsg struct {
	source string
	scope  string
	err    error
	seq    int
}

type projectSettingsState struct {
	project        model.Project
	providers      []issues.Provider
	providerCursor int
	picking        bool
	pickingSandbox bool
	sandboxCursor  int
	choiceCursor   int
	choiceOffset   int
	remoteScopes   map[string][]issues.ScopeOption
	loading        map[string]bool
	loadErr        map[string]string
	editing        bool
	validating     bool
	validateSeq    int
	validateCancel context.CancelFunc
	scopeSeq       map[string]int
	scopeCancel    map[string]context.CancelFunc
	input          textinput.Model
	updatedProject *model.Project
}

func newProjectSettingsState(proj model.Project, providers []issues.Provider) *projectSettingsState {
	in := newFormInput("", 128, 54)

	return &projectSettingsState{
		project:      proj.Normalized(),
		providers:    issues.ConfigurableOnly(providers),
		remoteScopes: make(map[string][]issues.ScopeOption),
		loading:      make(map[string]bool),
		loadErr:      make(map[string]string),
		scopeSeq:     make(map[string]int),
		scopeCancel:  make(map[string]context.CancelFunc),
		input:        in,
	}
}

func (p *projectSettingsState) loadScopesCmd(prov issues.Provider) tea.Cmd {
	if p == nil || prov == nil {
		return nil
	}
	name := prov.Name()
	if cancel := p.scopeCancel[name]; cancel != nil {
		cancel()
		delete(p.scopeCancel, name)
	}
	seq := nextRequestSeq()
	p.scopeSeq[name] = seq
	p.loading[name] = true
	p.loadErr[name] = ""
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	p.scopeCancel[name] = cancel
	pr := prov
	return func() tea.Msg {
		scopes, err := issues.ListProviderScopes(ctx, pr)
		return projectScopesLoadedMsg{source: name, scopes: scopes, err: err, seq: seq}
	}
}

func (p *projectSettingsState) retryScopesCmd() tea.Cmd {
	prov := p.selectedProvider()
	if prov == nil {
		return nil
	}
	if _, ok := issues.Unwrap(prov).(issues.ScopeLister); !ok {
		return nil
	}
	return p.loadScopesCmd(prov)
}

func (p *projectSettingsState) inSubView() bool {
	return p != nil && (p.picking || p.pickingSandbox || p.editing)
}

func (p *projectSettingsState) initCmd() tea.Cmd {
	if p == nil {
		return nil
	}
	var cmds []tea.Cmd
	for _, prov := range p.providers {
		if !prov.Available() {
			continue
		}
		if _, ok := issues.Unwrap(prov).(issues.ScopeLister); !ok {
			continue
		}
		if cmd := p.loadScopesCmd(prov); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

func (p *projectSettingsState) refreshProviders(providers []issues.Provider) tea.Cmd {
	if p == nil {
		return nil
	}
	p.providers = issues.ConfigurableOnly(providers)
	if p.providerCursor >= p.totalRows() {
		p.providerCursor = maxInt(0, p.totalRows()-1)
	}
	return p.initCmd()
}

func (p *projectSettingsState) selectedProvider() issues.Provider {
	if p == nil || len(p.providers) == 0 || p.providerCursor < 0 || p.providerCursor >= len(p.providers) {
		return nil
	}
	return p.providers[p.providerCursor]
}

func (p *projectSettingsState) providerSummary(prov issues.Provider) (text string, enabled bool) {
	name := prov.Name()
	scope, hasExplicit := p.project.SourceScope(name)
	if name == model.SourceGitHub {
		if hasExplicit {
			if strings.EqualFold(scope, "off") || strings.EqualFold(scope, "none") {
				return "disabled", false
			}
			return scope, true
		}
		if strings.TrimSpace(p.project.Owner) != "" && strings.TrimSpace(p.project.Repo) != "" {
			return fmt.Sprintf("default (%s/%s)", p.project.Owner, p.project.Repo), true
		}
		return "not configured", false
	}
	if hasExplicit && scope != "" {
		return scope, true
	}
	if hasExplicit {
		return "enabled", true
	}
	return "not configured", false
}

func (p *projectSettingsState) choicesForSelected() []projectSourceChoice {
	prov := p.selectedProvider()
	if prov == nil {
		return nil
	}
	name := prov.Name()
	currentScope, hasExplicit := p.project.SourceScope(name)
	choices := make([]projectSourceChoice, 0, 8)

	if name == model.SourceGitHub {
		hasRemote := strings.TrimSpace(p.project.Owner) != "" && strings.TrimSpace(p.project.Repo) != ""
		isDisabled := hasExplicit && (strings.EqualFold(currentScope, "off") || strings.EqualFold(currentScope, "none"))
		if hasRemote {
			slug := p.project.Owner + "/" + p.project.Repo
			choices = append(choices, projectSourceChoice{
				kind:   sourceChoiceDefault,
				label:  fmt.Sprintf("default (%s from git remote)", slug),
				active: !hasExplicit,
			})
		}
		if hasExplicit && !isDisabled && currentScope != "" {
			choices = append(choices, projectSourceChoice{
				kind:   sourceChoiceScope,
				label:  fmt.Sprintf("%s (custom)", currentScope),
				scope:  currentScope,
				active: true,
			})
		}
		choices = append(choices,
			projectSourceChoice{
				kind:  sourceChoiceCustom,
				label: "custom owner/repo…",
			},
			projectSourceChoice{
				kind:   sourceChoiceDisable,
				label:  "none (disable github issues)",
				active: isDisabled || (!hasExplicit && !hasRemote),
			},
		)
		return choices
	}

	remote := p.remoteScopes[name]
	matchedRemote := false
	for _, opt := range remote {
		if hasExplicit && strings.EqualFold(currentScope, opt.Scope) {
			matchedRemote = true
			break
		}
	}
	if hasExplicit && currentScope != "" && !matchedRemote {
		choices = append(choices, projectSourceChoice{
			kind:   sourceChoiceScope,
			label:  fmt.Sprintf("%s (current)", currentScope),
			scope:  currentScope,
			active: true,
		})
	}
	for _, opt := range remote {
		choices = append(choices, projectSourceChoice{
			kind:   sourceChoiceScope,
			label:  opt.Label,
			scope:  opt.Scope,
			active: hasExplicit && strings.EqualFold(currentScope, opt.Scope),
		})
	}
	choices = append(choices,
		projectSourceChoice{
			kind:  sourceChoiceCustom,
			label: "custom scope…",
		},
		projectSourceChoice{
			kind:   sourceChoiceDisable,
			label:  fmt.Sprintf("none (disable %s)", name),
			active: !hasExplicit,
		},
	)
	return choices
}

func (p *projectSettingsState) syncChoiceCursor() {
	choices := p.choicesForSelected()
	p.choiceCursor = 0
	for i, c := range choices {
		if c.active {
			p.choiceCursor = i
			break
		}
	}
	p.choiceOffset = clampScrollWindow(p.choiceCursor, 0, len(choices), projectSourcesMaxRows)
}

func (p *projectSettingsState) openCustomInput() tea.Cmd {
	prov := p.selectedProvider()
	if prov == nil {
		return nil
	}
	name := prov.Name()
	currentScope, hasExplicit := p.project.SourceScope(name)
	p.editing = true
	switch name {
	case model.SourceGitHub:
		p.input.Placeholder = "owner/repo"
		switch {
		case hasExplicit && !strings.EqualFold(currentScope, "off") && !strings.EqualFold(currentScope, "none"):
			p.input.SetValue(currentScope)
		case p.project.Owner != "" && p.project.Repo != "":
			p.input.SetValue(p.project.Owner + "/" + p.project.Repo)
		default:
			p.input.SetValue("")
		}
	case model.SourceLinear:
		p.input.Placeholder = "TEAM, TEAM/Project, or project:Name"
		p.input.SetValue(currentScope)
	default:
		p.input.Placeholder = "scope value"
		p.input.SetValue(currentScope)
	}
	p.input.Focus()
	return textinput.Blink
}

func (m *harnessSettingsModal) handleProjectAsyncMsg(msg tea.Msg) (handled bool, changed bool, cmd tea.Cmd) {
	p := m.project
	if p == nil {
		return false, false, nil
	}
	switch msg := msg.(type) {
	case projectScopesLoadedMsg:
		if msg.seq != 0 && msg.seq != p.scopeSeq[msg.source] {
			return true, false, nil
		}
		if cancel := p.scopeCancel[msg.source]; cancel != nil {
			cancel()
			delete(p.scopeCancel, msg.source)
		}
		p.loading[msg.source] = false
		if msg.err != nil {
			p.loadErr[msg.source] = msg.err.Error()
			return true, false, nil
		}
		p.loadErr[msg.source] = ""
		p.remoteScopes[msg.source] = msg.scopes
		if prov := p.selectedProvider(); p.picking && prov != nil && prov.Name() == msg.source {
			p.syncChoiceCursor()
		}
		return true, false, nil

	case projectScopeValidatedMsg:
		if msg.seq != 0 && msg.seq != p.validateSeq {
			return true, false, nil
		}
		if p.validateCancel != nil {
			p.validateCancel()
			p.validateCancel = nil
		}
		p.validating = false
		if msg.err != nil {
			m.errText = msg.err.Error()
			return true, false, nil
		}
		p.editing = false
		p.picking = false
		p.input.Blur()
		p.project = p.project.WithSource(msg.source, msg.scope)
		cp := p.project
		p.updatedProject = &cp
		m.statusMsg = fmt.Sprintf("saved %s=%s", msg.source, msg.scope)
		m.errText = ""
		return true, true, nil
	}
	return false, false, nil
}

func (m *harnessSettingsModal) updateProjectSubView(msg tea.Msg) (bool, bool, bool, tea.Cmd) {
	p := m.project
	if p.pickingSandbox {
		return m.updateProjectSandboxPicker(msg)
	}
	if p.editing {
		keyMsg, ok := msg.(tea.KeyMsg)
		if !ok {
			if !p.validating {
				m.errText = ""
				var tiCmd tea.Cmd
				p.input, tiCmd = p.input.Update(msg)
				return false, false, false, tiCmd
			}
			return false, false, false, nil
		}
		if p.validating {
			if keyMsg.String() == "esc" {
				if p.validateCancel != nil {
					p.validateCancel()
					p.validateCancel = nil
				}
				p.validateSeq = nextRequestSeq()
				p.validating = false
				m.errText = ""
				m.statusMsg = "Canceled validating scope"
			}
			return false, false, false, nil
		}
		m.errText = ""
		switch keyMsg.String() {
		case "esc":
			p.editing = false
			p.input.Blur()
			return false, false, false, nil
		case "enter":
			return m.submitProjectCustomScope()
		}
		var tiCmd tea.Cmd
		p.input, tiCmd = p.input.Update(keyMsg)
		return false, false, false, tiCmd
	}

	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return false, false, false, nil
	}
	m.errText = ""
	switch keyMsg.String() {
	case "esc":
		p.picking = false
		return false, false, false, nil
	case "r":
		if cmd := p.retryScopesCmd(); cmd != nil {
			m.statusMsg = ""
			return false, false, false, cmd
		}
		return false, false, false, nil
	case "/":
		m.statusMsg = ""
		return false, false, false, p.openCustomInput()
	}

	choices := p.choicesForSelected()
	if len(choices) == 0 {
		return false, false, false, nil
	}
	if handleListNavKey(keyMsg.String(), &p.choiceCursor, len(choices)) {
		p.choiceOffset = clampScrollWindow(p.choiceCursor, p.choiceOffset, len(choices), projectSourcesMaxRows)
		return false, false, false, nil
	}
	if keyMsg.String() == "enter" {
		return m.applyProjectChoice(choices[p.choiceCursor])
	}
	return false, false, false, nil
}

func (m *harnessSettingsModal) updateProjectTab(keyMsg tea.KeyMsg) (bool, bool, bool, tea.Cmd) {
	p := m.project
	if p == nil {
		return false, false, false, nil
	}
	if handleListNavKey(keyMsg.String(), &p.providerCursor, p.totalRows()) {
		return false, false, false, nil
	}
	switch keyMsg.String() {
	case "enter":
		if p.onSandboxRow() {
			p.pickingSandbox = true
			p.syncSandboxChoiceCursor()
			m.statusMsg = ""
			m.errText = ""
			return false, false, false, nil
		}
		if len(p.providers) == 0 {
			return false, false, false, nil
		}
		p.picking = true
		p.syncChoiceCursor()
		m.statusMsg = ""
		m.errText = ""
	case "o":
		return true, false, true, nil
	}
	return false, false, false, nil
}

func (m *harnessSettingsModal) applyProjectChoice(choice projectSourceChoice) (bool, bool, bool, tea.Cmd) {
	p := m.project
	prov := p.selectedProvider()
	if prov == nil {
		return false, false, false, nil
	}
	name := prov.Name()
	switch choice.kind {
	case sourceChoiceCustom:
		m.statusMsg = ""
		return false, false, false, p.openCustomInput()
	case sourceChoiceDefault:
		p.project = p.project.WithoutSource(name)
		m.statusMsg = fmt.Sprintf("%s set to git remote default", name)
	case sourceChoiceDisable:
		if name == model.SourceGitHub {
			p.project = p.project.WithSource(name, "off")
		} else {
			p.project = p.project.WithoutSource(name)
		}
		m.statusMsg = fmt.Sprintf("disabled %s for %s", name, p.project.Name)
	case sourceChoiceScope:
		p.project = p.project.WithSource(name, choice.scope)
		m.statusMsg = fmt.Sprintf("saved %s=%s", name, choice.scope)
	}
	p.picking = false
	cp := p.project
	p.updatedProject = &cp
	return false, true, false, nil
}

func (m *harnessSettingsModal) submitProjectCustomScope() (bool, bool, bool, tea.Cmd) {
	p := m.project
	prov := p.selectedProvider()
	if prov == nil {
		return false, false, false, nil
	}
	raw := strings.TrimSpace(p.input.Value())
	if raw == "" {
		m.errText = "Scope cannot be empty (press Esc to cancel)"
		return false, false, false, nil
	}
	if !issues.ValidScope(raw) {
		m.errText = "Invalid scope: use up to 128 printable characters"
		return false, false, false, nil
	}
	name := prov.Name()
	if name == model.SourceGitHub || prov.Available() {
		if p.validateCancel != nil {
			p.validateCancel()
		}
		p.validating = true
		seq := nextRequestSeq()
		p.validateSeq = seq
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		p.validateCancel = cancel
		pr := prov
		return false, false, false, func() tea.Msg {
			canonical, err := pr.ValidateScope(ctx, raw)
			return projectScopeValidatedMsg{source: name, scope: canonical, err: err, seq: seq}
		}
	}
	p.editing = false
	p.picking = false
	p.input.Blur()
	p.project = p.project.WithSource(name, raw)
	cp := p.project
	p.updatedProject = &cp
	m.statusMsg = fmt.Sprintf("saved %s=%s (unchecked)", name, raw)
	return false, true, false, nil
}

func (m *harnessSettingsModal) takeUpdatedProject() *model.Project {
	if m == nil || m.project == nil || m.project.updatedProject == nil {
		return nil
	}
	out := m.project.updatedProject
	m.project.updatedProject = nil
	return out
}

func (m *harnessSettingsModal) renderProjectTab(st styles, innerWidth int) ([]string, string, string) {
	p := m.project
	if p == nil {
		return []string{st.overlayMuted.Render("   select a project to configure its issue sources and sandbox")}, "q/e section  o setup", ""
	}
	body := []string{
		st.overlaySection.Render(truncateText(" project · "+p.project.Name, innerWidth)),
		st.overlaySubtitle.Render(truncateText(" configure issue sources and sandbox override for this repository", innerWidth)),
		"",
	}
	for i, prov := range p.providers {
		summary, enabled := p.providerSummary(prov)
		state := checkDisabledState
		if enabled {
			state = checkEnabledState
		}
		budget := maxInt(8, innerWidth-20)
		shortSum := truncateText(summary, budget)
		body = append(body, renderOverlayCheckRow(
			st,
			innerWidth,
			state,
			prov.Name(),
			10,
			shortSum,
			st.overlayMuted.Render(shortSum),
			i == p.providerCursor,
		))
	}
	sbSummary, sbEnabled := m.projectSandboxSummary()
	sbState := checkDisabledState
	if sbEnabled {
		sbState = checkEnabledState
	}
	shortSB := truncateText(sbSummary, maxInt(8, innerWidth-20))
	body = append(body,
		"",
		st.overlaySection.Render(" sandbox override"),
		renderOverlayCheckRow(
			st,
			innerWidth,
			sbState,
			"sandbox",
			10,
			shortSB,
			st.overlayMuted.Render(shortSB),
			p.onSandboxRow(),
		),
	)
	return body, "j/k select  q/e section  o setup", " ↵ configure "
}

func (m *harnessSettingsModal) viewProjectSubView(st styles, boxWidth, innerWidth int, maxHeight int, spinnerFrame string) string {
	p := m.project
	if p.pickingSandbox {
		return m.viewProjectSandboxPicker(st, boxWidth, innerWidth, maxHeight, spinnerFrame)
	}
	prov := p.selectedProvider()
	name := ""
	if prov != nil {
		name = prov.Name()
	}

	if p.editing {
		subtitle := fmt.Sprintf(" enter a custom %s scope for %s", name, p.project.Name)
		label := " scope"
		switch name {
		case model.SourceGitHub:
			subtitle = " enter owner/repo (or off to disable github issues)"
			label = " repository (owner/repo)"
		case model.SourceLinear:
			subtitle = " enter a team key (ENG), team/project (ENG/dispatch), or project:Name"
			label = " linear team or project"
		}
		body := []string{
			st.overlaySection.Render(truncateText(" "+p.project.Name+" · custom "+name+" scope", innerWidth)),
			st.overlaySubtitle.Render(truncateText(subtitle, innerWidth)),
			"",
			st.overlaySection.Render(" ▸" + label),
			renderOverlayFormField(st, &p.input, innerWidth, true),
		}
		statusLines := m.settingsStatusLines(st, innerWidth, spinnerFrame)
		hint, primaryLabel, cancelLabel := "paste or type  enter save", " ↵ save ", " esc back "
		if p.validating {
			statusLines = append([]string{st.overlayLine.Render(" ") + renderStatusIconWith(st, model.RunWorking, spinnerFrame) + st.overlayLine.Render(" ") + st.overlaySubtitle.Render("validating scope...")}, statusLines...)
			hint, primaryLabel, cancelLabel = "validating scope...  esc cancel", "", " esc cancel "
		}
		return m.renderSettingsOverlay(st, boxWidth, maxHeight, body, statusLines, hint, primaryLabel, cancelLabel)
	}

	subtitle := fmt.Sprintf(" choose a %s scope for %s", name, p.project.Name)
	switch name {
	case model.SourceGitHub:
		subtitle = fmt.Sprintf(" choose the github repository for %s", p.project.Name)
	case model.SourceLinear:
		subtitle = fmt.Sprintf(" choose a linear project or team for %s", p.project.Name)
	}
	body := []string{
		st.overlaySection.Render(truncateText(" "+p.project.Name+" · "+name+" scope", innerWidth)),
		st.overlaySubtitle.Render(truncateText(subtitle, innerWidth)),
		"",
	}
	if name == model.SourceLinear && prov != nil && !prov.Available() {
		body = append(body, st.overlayMuted.Render(truncateText(" set a linear api key in the connectors tab to browse projects", innerWidth)), "")
	} else if p.loading[name] {
		body = append(body, st.overlayLine.Render(" ")+renderStatusIconWith(st, model.RunWorking, spinnerFrame)+st.overlayLine.Render(" ")+st.overlaySubtitle.Render("loading "+name+" scopes..."), "")
	} else if loadErr := p.loadErr[name]; loadErr != "" {
		body = append(body, st.overlayErr.Render(truncateText(" could not load scopes: "+loadErr, maxInt(10, innerWidth-2))), "")
	}

	choices := p.choicesForSelected()
	end := minInt(len(choices), p.choiceOffset+projectSourcesMaxRows)
	for i := p.choiceOffset; i < end; i++ {
		c := choices[i]
		state := checkDisabledState
		if c.active {
			state = checkEnabledState
		} else if c.kind == sourceChoiceCustom {
			state = checkNone
		}
		body = append(body, renderOverlayCheckRow(
			st,
			innerWidth,
			state,
			truncateText(c.label, maxInt(10, innerWidth-8)),
			0,
			"",
			"",
			i == p.choiceCursor,
		))
	}
	statusLines := m.settingsStatusLines(st, innerWidth, spinnerFrame)
	hint := "j/k select  / custom"
	if p.loadErr[name] != "" {
		hint += "  r retry"
	}
	return m.renderSettingsOverlay(st, boxWidth, maxHeight, body, statusLines, hint, " ↵ apply ", " esc back ")
}

func (m *Model) targetProjectForSettings() *model.Project {
	switch {
	case m.projectInfo != nil:
		cp := m.projectInfo.project
		return &cp
	case m.activePane == paneProjects && m.projectCursor >= 1 && m.projectCursor <= len(m.projects):
		cp := m.projects[m.projectCursor-1]
		return &cp
	default:
		if p, ok := m.selectedProject(); ok {
			return &p
		}
		return nil
	}
}

func (m *Model) openSettings() tea.Cmd {
	target := m.targetProjectForSettings()
	m.settingsModal = newSettingsModalWithConnectors(m.harnessReg, m.toolMgr, m.cfg, m.runner, m.issueReg, target, m.issueProviders)
	if m.version != "" {
		m.settingsModal.version = m.version
	}
	m.settingsModal.updateNotice = m.updateNotice
	m.settingsModal.copyText = m.copyText
	m.settingsModal.workflow.sandbox = m.sandboxSettings()
	m.settingsModal.reloadTools()
	return m.settingsModal.initCmd()
}

func (m *Model) applyProjectSourcesUpdate(updated model.Project) tea.Cmd {
	if m.store != nil {
		if saved, err := m.store.UpsertProject(updated); err == nil {
			updated = saved
		} else {
			m.setToast("Failed to save project sources: "+err.Error(), true)
		}
	}
	for i, p := range m.projects {
		if p.Name == updated.Name {
			m.projects[i] = updated
			break
		}
	}
	if m.projectInfo != nil && m.projectInfo.project.Name == updated.Name {
		m.projectInfo.project = updated
	}
	prefix := updated.Name + "|"
	for k := range m.issuesCache {
		if strings.HasPrefix(k, prefix) {
			delete(m.issuesCache, k)
		}
	}
	for k := range m.issuesErrs {
		if strings.HasPrefix(k, prefix) {
			delete(m.issuesErrs, k)
		}
	}
	if updated.Name == m.selectedProjectName {
		return m.loadIssuesCmd()
	}
	return nil
}
