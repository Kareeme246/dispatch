package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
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
}

type projectScopeValidatedMsg struct {
	source string
	scope  string
	err    error
}

type projectSourcesModal struct {
	project      model.Project
	providers    []issues.Provider
	tabIdx       int
	cursor       int
	offset       int
	remoteScopes map[string][]issues.ScopeOption
	loading      map[string]bool
	loadErr      map[string]string
	editing      bool
	validating   bool
	input        textinput.Model
	statusMsg    string
	errText      string
}

func newProjectSourcesModal(proj model.Project, providers []issues.Provider) *projectSourcesModal {
	in := textinput.New()
	in.CharLimit = 128
	in.SetWidth(54)

	m := &projectSourcesModal{
		project:      proj.Normalized(),
		providers:    append([]issues.Provider(nil), providers...),
		remoteScopes: make(map[string][]issues.ScopeOption),
		loading:      make(map[string]bool),
		loadErr:      make(map[string]string),
		input:        in,
	}
	m.syncCursorToActive()
	return m
}

func (m *projectSourcesModal) initCmd() tea.Cmd {
	var cmds []tea.Cmd
	for _, p := range m.providers {
		if !p.Available() {
			continue
		}
		if _, ok := issues.Unwrap(p).(issues.ScopeLister); !ok {
			continue
		}
		name := p.Name()
		prov := p
		m.loading[name] = true
		cmds = append(cmds, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			scopes, err := issues.ListProviderScopes(ctx, prov)
			return projectScopesLoadedMsg{source: name, scopes: scopes, err: err}
		})
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

func (m *projectSourcesModal) activeProvider() issues.Provider {
	if len(m.providers) == 0 || m.tabIdx < 0 || m.tabIdx >= len(m.providers) {
		return nil
	}
	return m.providers[m.tabIdx]
}

func (m *projectSourcesModal) choicesForActive() []projectSourceChoice {
	prov := m.activeProvider()
	if prov == nil {
		return nil
	}
	name := prov.Name()
	currentScope, hasExplicit := m.project.SourceScope(name)
	choices := make([]projectSourceChoice, 0, 8)

	if name == model.SourceGitHub {
		hasRemote := strings.TrimSpace(m.project.Owner) != "" && strings.TrimSpace(m.project.Repo) != ""
		isDisabled := hasExplicit && (strings.EqualFold(currentScope, "off") || strings.EqualFold(currentScope, "none"))
		if hasRemote {
			slug := m.project.Owner + "/" + m.project.Repo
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

	remote := m.remoteScopes[name]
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

func (m *projectSourcesModal) syncCursorToActive() {
	choices := m.choicesForActive()
	m.cursor = 0
	for i, c := range choices {
		if c.active {
			m.cursor = i
			break
		}
	}
	m.offset = adjustOffset(m.cursor, 0, projectSourcesMaxRows, len(choices))
}

func (m *projectSourcesModal) openCustomInput() tea.Cmd {
	prov := m.activeProvider()
	if prov == nil {
		return nil
	}
	name := prov.Name()
	currentScope, hasExplicit := m.project.SourceScope(name)
	m.editing = true
	m.errText = ""
	m.statusMsg = ""
	switch name {
	case model.SourceGitHub:
		m.input.Placeholder = "owner/repo"
		switch {
		case hasExplicit && !strings.EqualFold(currentScope, "off") && !strings.EqualFold(currentScope, "none"):
			m.input.SetValue(currentScope)
		case m.project.Owner != "" && m.project.Repo != "":
			m.input.SetValue(m.project.Owner + "/" + m.project.Repo)
		default:
			m.input.SetValue("")
		}
	case model.SourceLinear:
		m.input.Placeholder = "TEAM, TEAM/Project, or project:Name"
		m.input.SetValue(currentScope)
	default:
		m.input.Placeholder = "scope value"
		m.input.SetValue(currentScope)
	}
	m.input.Focus()
	return textinput.Blink
}

func (m *projectSourcesModal) switchTab(next int) {
	if len(m.providers) == 0 {
		return
	}
	next = (next%len(m.providers) + len(m.providers)) % len(m.providers)
	if next == m.tabIdx {
		return
	}
	m.tabIdx = next
	m.statusMsg = ""
	m.errText = ""
	m.syncCursorToActive()
}

func (m *projectSourcesModal) update(msg tea.Msg) (closed bool, updated *model.Project, cmd tea.Cmd) {
	switch msg := msg.(type) {
	case projectScopesLoadedMsg:
		m.loading[msg.source] = false
		if msg.err != nil {
			m.loadErr[msg.source] = msg.err.Error()
			return false, nil, nil
		}
		m.loadErr[msg.source] = ""
		m.remoteScopes[msg.source] = msg.scopes
		if prov := m.activeProvider(); prov != nil && prov.Name() == msg.source {
			m.syncCursorToActive()
		}
		return false, nil, nil

	case projectScopeValidatedMsg:
		m.validating = false
		if msg.err != nil {
			m.errText = msg.err.Error()
			return false, nil, nil
		}
		m.editing = false
		m.input.Blur()
		m.project = m.project.WithSource(msg.source, msg.scope)
		m.statusMsg = fmt.Sprintf("saved %s=%s", msg.source, msg.scope)
		m.syncCursorToActive()
		cp := m.project
		return false, &cp, nil
	}

	if m.editing {
		keyMsg, ok := msg.(tea.KeyMsg)
		if !ok {
			if !m.validating {
				var tiCmd tea.Cmd
				m.input, tiCmd = m.input.Update(msg)
				return false, nil, tiCmd
			}
			return false, nil, nil
		}
		if m.validating {
			return false, nil, nil
		}
		m.errText = ""
		switch keyMsg.String() {
		case "esc":
			m.editing = false
			m.input.Blur()
			return false, nil, nil
		case "enter":
			return m.submitCustomScope()
		}
		var tiCmd tea.Cmd
		m.input, tiCmd = m.input.Update(keyMsg)
		return false, nil, tiCmd
	}

	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return false, nil, nil
	}

	m.errText = ""
	switch keyMsg.String() {
	case "esc":
		return true, nil, nil
	case "tab", "right", "l", "e", "]":
		m.switchTab(m.tabIdx + 1)
		return false, nil, nil
	case "shift+tab", "left", "h", "q", "[":
		m.switchTab(m.tabIdx - 1)
		return false, nil, nil
	case "/":
		return false, nil, m.openCustomInput()
	}

	if k := keyMsg.String(); len(k) == 1 && k[0] >= '1' && k[0] <= '9' {
		idx := int(k[0] - '1')
		if idx < len(m.providers) {
			m.switchTab(idx)
			return false, nil, nil
		}
	}

	choices := m.choicesForActive()
	if len(choices) == 0 {
		return false, nil, nil
	}

	switch keyMsg.String() {
	case "j", "down":
		if m.cursor < len(choices)-1 {
			m.cursor++
			m.offset = adjustOffset(m.cursor, m.offset, projectSourcesMaxRows, len(choices))
		}
	case "k", "up":
		if m.cursor > 0 {
			m.cursor--
			m.offset = adjustOffset(m.cursor, m.offset, projectSourcesMaxRows, len(choices))
		}
	case "g":
		m.cursor = 0
		m.offset = adjustOffset(m.cursor, m.offset, projectSourcesMaxRows, len(choices))
	case "G":
		m.cursor = len(choices) - 1
		m.offset = adjustOffset(m.cursor, m.offset, projectSourcesMaxRows, len(choices))
	case "enter", "space", " ":
		return m.applyChoice(choices[m.cursor])
	}
	return false, nil, nil
}

func (m *projectSourcesModal) applyChoice(choice projectSourceChoice) (bool, *model.Project, tea.Cmd) {
	prov := m.activeProvider()
	if prov == nil {
		return false, nil, nil
	}
	name := prov.Name()
	switch choice.kind {
	case sourceChoiceCustom:
		return false, nil, m.openCustomInput()
	case sourceChoiceDefault:
		m.project = m.project.WithoutSource(name)
		m.statusMsg = fmt.Sprintf("%s set to git remote default", name)
	case sourceChoiceDisable:
		if name == model.SourceGitHub {
			m.project = m.project.WithSource(name, "off")
		} else {
			m.project = m.project.WithoutSource(name)
		}
		m.statusMsg = fmt.Sprintf("disabled %s for %s", name, m.project.Name)
	case sourceChoiceScope:
		m.project = m.project.WithSource(name, choice.scope)
		m.statusMsg = fmt.Sprintf("saved %s=%s", name, choice.scope)
	}
	m.syncCursorToActive()
	cp := m.project
	return false, &cp, nil
}

func (m *projectSourcesModal) submitCustomScope() (bool, *model.Project, tea.Cmd) {
	prov := m.activeProvider()
	if prov == nil {
		return false, nil, nil
	}
	raw := strings.TrimSpace(m.input.Value())
	if raw == "" {
		m.errText = "Scope cannot be empty (press Esc to cancel)"
		return false, nil, nil
	}
	if !issues.ValidScope(raw) {
		m.errText = "Invalid scope: use up to 128 printable characters"
		return false, nil, nil
	}
	name := prov.Name()
	if name == model.SourceGitHub || prov.Available() {
		m.validating = true
		p := prov
		return false, nil, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			canonical, err := p.ValidateScope(ctx, raw)
			return projectScopeValidatedMsg{source: name, scope: canonical, err: err}
		}
	}
	m.editing = false
	m.input.Blur()
	m.project = m.project.WithSource(name, raw)
	m.statusMsg = fmt.Sprintf("saved %s=%s (unchecked)", name, raw)
	m.syncCursorToActive()
	cp := m.project
	return false, &cp, nil
}

func (m *projectSourcesModal) renderTabBar(st styles) string {
	parts := make([]string, 0, len(m.providers))
	for i, p := range m.providers {
		lbl := " " + strings.ToLower(p.Name()) + " "
		if i == m.tabIdx {
			parts = append(parts, st.settingsTabAct.Render(lbl))
		} else {
			parts = append(parts, st.settingsTabInact.Render(lbl))
		}
	}
	return strings.Join(parts, " ")
}

func (m *projectSourcesModal) view(st styles, maxWidth int, spinnerFrame string) string {
	boxWidth := settingsModalWidth
	if maxWidth > 0 && maxWidth-4 < boxWidth {
		boxWidth = maxWidth - 4
	}
	if boxWidth < 44 {
		boxWidth = 44
	}
	innerWidth := boxWidth - 2
	m.input.SetWidth(maxInt(20, innerWidth-6))

	prov := m.activeProvider()
	if m.editing {
		return m.viewCustomForm(st, boxWidth, innerWidth, prov, spinnerFrame)
	}

	var body []string
	if prov == nil {
		body = []string{st.rowMuted.Render("   no issue sources registered")}
	} else {
		name := prov.Name()
		subtitle := fmt.Sprintf(" choose a %s scope for %s", name, m.project.Name)
		switch name {
		case model.SourceGitHub:
			subtitle = fmt.Sprintf(" choose the github repository for %s", m.project.Name)
		case model.SourceLinear:
			subtitle = fmt.Sprintf(" choose a linear project or team for %s", m.project.Name)
		}
		body = append(body,
			st.settingsSection.Render(" "+name+" scope"),
			st.modalSubtitle.Render(truncateText(subtitle, innerWidth)),
			"",
		)
		if name == model.SourceLinear && !prov.Available() {
			body = append(body, st.rowMuted.Render(truncateText(" set a linear api key in settings (s → connectors) to browse projects", innerWidth)), "")
		} else if m.loading[name] {
			body = append(body, " "+renderStatusIcon(model.RunWorking, spinnerFrame)+" "+st.modalSubtitle.Render("loading "+name+" scopes..."), "")
		} else if loadErr := m.loadErr[name]; loadErr != "" {
			body = append(body, " "+st.modalErr.Render(truncateText("could not load scopes: "+loadErr, maxInt(10, innerWidth-2))), "")
		}

		choices := m.choicesForActive()
		end := minInt(len(choices), m.offset+projectSourcesMaxRows)
		for i := m.offset; i < end; i++ {
			c := choices[i]
			if i == m.cursor {
				text := c.label
				if c.active {
					text += " ✓"
				}
				body = append(body, renderSettingsChoiceRow(st, innerWidth, text, true))
			} else {
				line := "   " + st.rowNormal.Render(truncateText(c.label, maxInt(10, innerWidth-6)))
				if c.active {
					line += " " + st.checkEnabled.Render("✓")
				}
				body = append(body, line)
			}
		}
	}

	var statusLines []string
	if m.statusMsg != "" {
		statusLines = append(statusLines, " "+st.stepDone.Render(truncateText(m.statusMsg, maxInt(10, innerWidth-2))))
	}
	if m.errText != "" {
		statusLines = append(statusLines, " "+st.modalErr.Render(truncateText(m.errText, maxInt(10, innerWidth-2))))
	}
	return m.renderShell(st, boxWidth, innerWidth, body, statusLines, "↑↓ select  tab source  / custom", " ↵ apply ", " esc close ")
}

func (m *projectSourcesModal) viewCustomForm(st styles, boxWidth, innerWidth int, prov issues.Provider, spinnerFrame string) string {
	name := ""
	if prov != nil {
		name = prov.Name()
	}
	subtitle := fmt.Sprintf(" enter a custom %s scope for %s", name, m.project.Name)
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
		st.settingsSection.Render(" custom " + name + " scope"),
		st.modalSubtitle.Render(truncateText(subtitle, innerWidth)),
		"",
		st.settingsSection.Render(" ▸" + label),
		"   " + m.input.View(),
	}
	var statusLines []string
	if m.validating {
		statusLines = append(statusLines, " "+renderStatusIcon(model.RunWorking, spinnerFrame)+" "+st.modalSubtitle.Render("validating scope..."))
	}
	if m.errText != "" {
		statusLines = append(statusLines, " "+st.modalErr.Render(truncateText(m.errText, maxInt(10, innerWidth-2))))
	}
	return m.renderShell(st, boxWidth, innerWidth, body, statusLines, "paste or type  enter save", " ↵ save ", " esc back ")
}

func (m *projectSourcesModal) renderShell(
	st styles,
	boxWidth int,
	innerWidth int,
	body []string,
	statusLines []string,
	hint string,
	primaryLabel string,
	cancelLabel string,
) string {
	lines := make([]string, 0, settingsMinBodyLines+8)
	lines = append(lines,
		st.settingsTitle.Render(truncateText(" project sources · "+m.project.Name, innerWidth)),
		m.renderTabBar(st),
		st.settingsRule.Render(strings.Repeat("─", innerWidth)),
		"",
	)

	content := make([]string, 0, maxInt(settingsMinBodyLines, len(body)+len(statusLines)))
	content = append(content, body...)
	minBody := settingsMinBodyLines - len(statusLines)
	for len(content) < minBody {
		content = append(content, "")
	}
	content = append(content, statusLines...)
	lines = append(lines, content...)

	lines = append(lines,
		st.modalHint.Render(truncateText(" "+hint, innerWidth)),
		renderSettingsButtonRow(st, innerWidth, primaryLabel, cancelLabel),
	)
	return st.settingsBox.Width(boxWidth).Render(lipgloss.JoinVertical(lipgloss.Left, lines...))
}

func (m *Model) openProjectSources() tea.Cmd {
	var target model.Project
	var found bool
	switch {
	case m.projectInfo != nil:
		target, found = m.projectInfo.project, true
	case m.activePane == paneProjects && m.projectCursor >= 1 && m.projectCursor <= len(m.projects):
		target, found = m.projects[m.projectCursor-1], true
	default:
		target, found = m.selectedProject()
	}
	if !found {
		m.setToast("Select a project to configure its issue sources", true)
		return nil
	}
	m.sourcesModal = newProjectSourcesModal(target, m.issueProviders)
	return m.sourcesModal.initCmd()
}

func (m *Model) updateSourcesModal(msg tea.Msg) (tea.Model, tea.Cmd) {
	closed, updated, cmd := m.sourcesModal.update(msg)
	if closed {
		m.sourcesModal = nil
	}
	if updated != nil {
		reloadCmd := m.applyProjectSourcesUpdate(*updated)
		return m, tea.Batch(cmd, reloadCmd)
	}
	return m, cmd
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
	prefix := updated.Name + "\x00"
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
