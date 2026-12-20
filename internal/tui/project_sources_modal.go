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
}

type projectScopeValidatedMsg struct {
	source string
	scope  string
	err    error
}

type projectSettingsState struct {
	project        model.Project
	providers      []issues.Provider
	providerCursor int
	picking        bool
	choiceCursor   int
	choiceOffset   int
	remoteScopes   map[string][]issues.ScopeOption
	loading        map[string]bool
	loadErr        map[string]string
	editing        bool
	validating     bool
	input          textinput.Model
	updatedProject *model.Project
}

func newProjectSettingsState(proj model.Project, providers []issues.Provider) *projectSettingsState {
	in := textinput.New()
	in.CharLimit = 128
	in.SetWidth(54)

	return &projectSettingsState{
		project:      proj.Normalized(),
		providers:    append([]issues.Provider(nil), providers...),
		remoteScopes: make(map[string][]issues.ScopeOption),
		loading:      make(map[string]bool),
		loadErr:      make(map[string]string),
		input:        in,
	}
}

func (p *projectSettingsState) inSubView() bool {
	return p != nil && (p.picking || p.editing)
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
		name := prov.Name()
		pr := prov
		p.loading[name] = true
		p.loadErr[name] = ""
		cmds = append(cmds, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			scopes, err := issues.ListProviderScopes(ctx, pr)
			return projectScopesLoadedMsg{source: name, scopes: scopes, err: err}
		})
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
	p.providers = append([]issues.Provider(nil), providers...)
	if p.providerCursor >= len(p.providers) {
		p.providerCursor = maxInt(0, len(p.providers)-1)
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
	p.choiceOffset = adjustOffset(p.choiceCursor, 0, projectSourcesMaxRows, len(choices))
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
	if p.editing {
		keyMsg, ok := msg.(tea.KeyMsg)
		if !ok {
			if !p.validating {
				var tiCmd tea.Cmd
				p.input, tiCmd = p.input.Update(msg)
				return false, false, false, tiCmd
			}
			return false, false, false, nil
		}
		if p.validating {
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
	case "/":
		m.statusMsg = ""
		return false, false, false, p.openCustomInput()
	}

	choices := p.choicesForSelected()
	if len(choices) == 0 {
		return false, false, false, nil
	}
	switch keyMsg.String() {
	case "j", "down":
		if p.choiceCursor < len(choices)-1 {
			p.choiceCursor++
			p.choiceOffset = adjustOffset(p.choiceCursor, p.choiceOffset, projectSourcesMaxRows, len(choices))
		}
	case "k", "up":
		if p.choiceCursor > 0 {
			p.choiceCursor--
			p.choiceOffset = adjustOffset(p.choiceCursor, p.choiceOffset, projectSourcesMaxRows, len(choices))
		}
	case "g":
		p.choiceCursor = 0
		p.choiceOffset = adjustOffset(p.choiceCursor, p.choiceOffset, projectSourcesMaxRows, len(choices))
	case "G":
		p.choiceCursor = len(choices) - 1
		p.choiceOffset = adjustOffset(p.choiceCursor, p.choiceOffset, projectSourcesMaxRows, len(choices))
	case "enter", "space", " ":
		return m.applyProjectChoice(choices[p.choiceCursor])
	}
	return false, false, false, nil
}

func (m *harnessSettingsModal) updateProjectTab(keyMsg tea.KeyMsg) (bool, bool, bool, tea.Cmd) {
	p := m.project
	if p == nil || len(p.providers) == 0 {
		return false, false, false, nil
	}
	switch keyMsg.String() {
	case "j", "down":
		if p.providerCursor < len(p.providers)-1 {
			p.providerCursor++
		}
	case "k", "up":
		if p.providerCursor > 0 {
			p.providerCursor--
		}
	case "g":
		p.providerCursor = 0
	case "G":
		p.providerCursor = len(p.providers) - 1
	case "enter", "space", " ":
		p.picking = true
		p.syncChoiceCursor()
		m.statusMsg = ""
		m.errText = ""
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
		p.validating = true
		pr := prov
		return false, false, false, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			canonical, err := pr.ValidateScope(ctx, raw)
			return projectScopeValidatedMsg{source: name, scope: canonical, err: err}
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
		return []string{st.rowMuted.Render("   select a project to configure its issue sources")}, "tab section", ""
	}
	body := []string{
		st.settingsSection.Render(truncateText(" project · "+p.project.Name, innerWidth)),
		st.modalSubtitle.Render(truncateText(" configure issue sources for this repository", innerWidth)),
		"",
	}
	if len(p.providers) == 0 {
		body = append(body, st.rowMuted.Render("   no issue sources registered"))
		return body, "tab section", ""
	}
	for i, prov := range p.providers {
		summary, enabled := p.providerSummary(prov)
		markPlain := "○"
		markStyled := st.checkDisabled.Render("○")
		if enabled {
			markPlain = "✓"
			markStyled = st.checkEnabled.Render("✓")
		}
		name := fmt.Sprintf("%-10s", prov.Name())
		if i == p.providerCursor {
			text := truncateText(name+" "+summary, maxInt(8, innerWidth-6)) + " " + markPlain
			body = append(body, renderSettingsChoiceRow(st, innerWidth, text, true))
		} else {
			sumBudget := maxInt(8, innerWidth-18)
			body = append(body, "   "+st.rowNormal.Render(name)+" "+st.rowMuted.Render(truncateText(summary, sumBudget))+" "+markStyled)
		}
	}
	return body, "↑↓ select  tab section", " ↵ configure "
}

func (m *harnessSettingsModal) viewProjectSubView(st styles, boxWidth, innerWidth int, spinnerFrame string) string {
	p := m.project
	prov := p.selectedProvider()
	name := ""
	if prov != nil {
		name = prov.Name()
	}
	p.input.SetWidth(maxInt(20, innerWidth-6))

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
			st.settingsSection.Render(truncateText(" "+p.project.Name+" · custom "+name+" scope", innerWidth)),
			st.modalSubtitle.Render(truncateText(subtitle, innerWidth)),
			"",
			st.settingsSection.Render(" ▸" + label),
			"   " + p.input.View(),
		}
		statusLines := m.settingsStatusLines(st, innerWidth, spinnerFrame)
		if p.validating {
			statusLines = append([]string{" " + renderStatusIcon(model.RunWorking, spinnerFrame) + " " + st.modalSubtitle.Render("validating scope...")}, statusLines...)
		}
		return m.renderSettingsShell(st, boxWidth, innerWidth, body, statusLines, "paste or type  enter save", " ↵ save ", " esc back ")
	}

	subtitle := fmt.Sprintf(" choose a %s scope for %s", name, p.project.Name)
	switch name {
	case model.SourceGitHub:
		subtitle = fmt.Sprintf(" choose the github repository for %s", p.project.Name)
	case model.SourceLinear:
		subtitle = fmt.Sprintf(" choose a linear project or team for %s", p.project.Name)
	}
	body := []string{
		st.settingsSection.Render(truncateText(" "+p.project.Name+" · "+name+" scope", innerWidth)),
		st.modalSubtitle.Render(truncateText(subtitle, innerWidth)),
		"",
	}
	if name == model.SourceLinear && prov != nil && !prov.Available() {
		body = append(body, st.rowMuted.Render(truncateText(" set a linear api key in the connectors tab to browse projects", innerWidth)), "")
	} else if p.loading[name] {
		body = append(body, " "+renderStatusIcon(model.RunWorking, spinnerFrame)+" "+st.modalSubtitle.Render("loading "+name+" scopes..."), "")
	} else if loadErr := p.loadErr[name]; loadErr != "" {
		body = append(body, " "+st.modalErr.Render(truncateText("could not load scopes: "+loadErr, maxInt(10, innerWidth-2))), "")
	}

	choices := p.choicesForSelected()
	end := minInt(len(choices), p.choiceOffset+projectSourcesMaxRows)
	for i := p.choiceOffset; i < end; i++ {
		c := choices[i]
		if i == p.choiceCursor {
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
	statusLines := m.settingsStatusLines(st, innerWidth, spinnerFrame)
	return m.renderSettingsShell(st, boxWidth, innerWidth, body, statusLines, "↑↓ select  / custom", " ↵ apply ", " esc back ")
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
