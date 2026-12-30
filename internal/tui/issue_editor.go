package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

type issueEditorSchemaMsg struct {
	source string
	schema issues.CreateSchema
	err    error
	seq    int
}

type issueCreatedMsg struct {
	project       string
	source        string
	detail        *model.IssueDetail
	dispatchAfter bool
	err           error
	seq           int
}

type editorFocusKind int

const (
	editorFocusSource editorFocusKind = iota
	editorFocusTitle
	editorFocusBody
	editorFocusField
)

type editorFocusTarget struct {
	kind       editorFocusKind
	fieldIndex int
}

type editorDynamicField struct {
	spec      issues.CreateFieldSpec
	input     textinput.Model
	area      textarea.Model
	optionIdx int
}

type issueEditorModal struct {
	project       model.Project
	sources       []issues.Provider
	sourceIdx     int
	schemas       map[string]issues.CreateSchema
	schemaLoading map[string]bool
	schemaErr     map[string]string
	schemaReady   map[string]bool
	schemaSeq     map[string]int
	schemaCancel  map[string]context.CancelFunc
	fieldDrafts   map[string]map[string]string

	titleInput textinput.Model
	bodyInput  textarea.Model
	fields     []editorDynamicField

	focusIdx      int
	submitting    bool
	submitReq     requestTracker
	errText       string
	draftStore    *store.Store
	draftRestored bool
}

func (m *Model) openIssueEditor() tea.Cmd {
	proj, ok := m.newIssueProject()
	if !ok {
		m.setToast("Select a project first to create an issue", true)
		return nil
	}

	sources := m.creatableIssueSources(proj)
	if len(sources) == 0 {
		m.setToast(fmt.Sprintf("No issue source ready to create issues for %s", proj.Name), true)
		return nil
	}

	preferredSource := ""
	if m.issueCursor >= 0 && m.issueCursor < len(m.issues) {
		preferredSource = m.issues[m.issueCursor].Source
	}

	m.closeFocusView()
	m.issueEditor = newIssueEditorModal(proj, sources, preferredSource)
	m.issueEditor.draftStore = m.store
	m.issueEditor.restoreDraftFromStore()
	return m.issueEditor.initCmd()
}

func (m *Model) newIssueProject() (model.Project, bool) {
	if proj, ok := m.selectedProject(); ok {
		return proj, true
	}
	if m.activePane == paneProjects {
		return m.sidebarProjectAt(m.projectCursor)
	}
	return model.Project{}, false
}

func (m *Model) creatableIssueSources(proj model.Project) []issues.Provider {
	out := make([]issues.Provider, 0, len(m.issueProviders))
	for _, p := range issues.InternalLast(m.issueProviders) {
		if !p.Available() || !p.Enabled(proj) {
			continue
		}
		if _, ok := issues.Unwrap(p).(issues.IssueCreator); !ok {
			continue
		}
		out = append(out, p)
	}
	return out
}

func newIssueEditorModal(proj model.Project, sources []issues.Provider, preferredSource string) *issueEditorModal {
	titleIn := newFormInput("Short, descriptive issue title", 512, 64)
	bodyIn := newFormTextarea("Describe the task, context, or reproduction steps…", 32768, 64, 5)

	sourceIdx := 0
	if preferredSource != "" {
		for i, p := range sources {
			if strings.EqualFold(p.Name(), preferredSource) {
				sourceIdx = i
				break
			}
		}
	}

	m := &issueEditorModal{
		project:       proj,
		sources:       append([]issues.Provider(nil), sources...),
		sourceIdx:     sourceIdx,
		schemas:       make(map[string]issues.CreateSchema, len(sources)),
		schemaLoading: make(map[string]bool, len(sources)),
		schemaErr:     make(map[string]string, len(sources)),
		schemaReady:   make(map[string]bool, len(sources)),
		schemaSeq:     make(map[string]int, len(sources)),
		schemaCancel:  make(map[string]context.CancelFunc, len(sources)),
		fieldDrafts:   make(map[string]map[string]string, len(sources)),
		titleInput:    titleIn,
		bodyInput:     bodyIn,
	}

	for _, p := range sources {
		switch p.Name() {
		case model.SourceGitHub:
			m.schemas[p.Name()] = issues.DefaultGitHubCreateSchema()
			m.schemaReady[p.Name()] = true
		case model.SourceLinear:
			m.schemas[p.Name()] = issues.DefaultLinearCreateSchema()
			m.schemaReady[p.Name()] = true
		case model.SourceDispatch:
			m.schemas[p.Name()] = issues.DispatchCreateSchema()
			m.schemaReady[p.Name()] = true
		}
	}

	m.rebuildActiveFields()
	if len(m.sources) > 1 {
		m.focusIdx = 1
	} else {
		m.focusIdx = 0
	}
	m.syncFocus()
	return m
}

func (e *issueEditorModal) loadSchemaCmd(prov issues.Provider) tea.Cmd {
	if prov == nil {
		return nil
	}
	src := prov.Name()
	if cancel := e.schemaCancel[src]; cancel != nil {
		cancel()
	}
	seq := nextRequestSeq()
	e.schemaSeq[src] = seq
	e.schemaLoading[src] = true
	e.schemaErr[src] = ""
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	e.schemaCancel[src] = cancel
	proj := e.project
	return func() tea.Msg {
		schema, err := issues.ProviderCreateSchema(ctx, prov, proj)
		return issueEditorSchemaMsg{source: src, schema: schema, err: err, seq: seq}
	}
}

func (e *issueEditorModal) initCmd() tea.Cmd {
	cmds := []tea.Cmd{textinput.Blink}
	for _, p := range e.sources {
		if cmd := e.loadSchemaCmd(p); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	return tea.Batch(cmds...)
}

func (e *issueEditorModal) retrySchemaCmd() tea.Cmd {
	prov := e.activeSource()
	if prov == nil {
		return nil
	}
	e.errText = ""
	return e.loadSchemaCmd(prov)
}

func (e *issueEditorModal) cancelSchemaRequests() {
	for src, cancel := range e.schemaCancel {
		cancel()
		delete(e.schemaCancel, src)
	}
}

func (e *issueEditorModal) activeSource() issues.Provider {
	if len(e.sources) == 0 || e.sourceIdx < 0 || e.sourceIdx >= len(e.sources) {
		return nil
	}
	return e.sources[e.sourceIdx]
}

func (e *issueEditorModal) activeSourceName() string {
	if p := e.activeSource(); p != nil {
		return p.Name()
	}
	return ""
}

func (e *issueEditorModal) focusTargets() []editorFocusTarget {
	targets := make([]editorFocusTarget, 0, len(e.fields)+3)
	if len(e.sources) > 1 {
		targets = append(targets, editorFocusTarget{kind: editorFocusSource})
	}
	targets = append(targets,
		editorFocusTarget{kind: editorFocusTitle},
		editorFocusTarget{kind: editorFocusBody},
	)
	for i := range e.fields {
		targets = append(targets, editorFocusTarget{kind: editorFocusField, fieldIndex: i})
	}
	return targets
}

func (e *issueEditorModal) currentTarget() editorFocusTarget {
	targets := e.focusTargets()
	if len(targets) == 0 {
		return editorFocusTarget{kind: editorFocusTitle}
	}
	if e.focusIdx < 0 {
		e.focusIdx = 0
	}
	if e.focusIdx >= len(targets) {
		e.focusIdx = len(targets) - 1
	}
	return targets[e.focusIdx]
}

func (e *issueEditorModal) syncFocus() {
	e.titleInput.Blur()
	e.bodyInput.Blur()
	for i := range e.fields {
		e.fields[i].input.Blur()
		e.fields[i].area.Blur()
	}
	target := e.currentTarget()
	switch target.kind {
	case editorFocusTitle:
		e.titleInput.Focus()
	case editorFocusBody:
		e.bodyInput.Focus()
	case editorFocusField:
		if target.fieldIndex >= 0 && target.fieldIndex < len(e.fields) {
			f := &e.fields[target.fieldIndex]
			switch f.spec.Type {
			case issues.FieldTypeMultiline:
				f.area.Focus()
			case issues.FieldTypeSelect:
			default:
				f.input.Focus()
			}
		}
	}
}

func (e *issueEditorModal) moveFocus(delta int) {
	targets := e.focusTargets()
	if len(targets) == 0 {
		return
	}
	e.focusIdx = (e.focusIdx + delta + len(targets)) % len(targets)
	e.syncFocus()
}

func (e *issueEditorModal) saveCurrentDrafts() {
	src := e.activeSourceName()
	if src == "" {
		return
	}
	draft := e.fieldDrafts[src]
	if draft == nil {
		draft = make(map[string]string, len(e.fields))
		e.fieldDrafts[src] = draft
	}
	for _, f := range e.fields {
		draft[f.spec.Key] = f.value()
	}
}

func (e *issueEditorModal) saveDraftToStore() {
	src := e.activeSourceName()
	if e.draftStore == nil || src == "" {
		return
	}
	e.saveCurrentDrafts()
	meaningful := strings.TrimSpace(e.titleInput.Value()) != "" || strings.TrimSpace(e.bodyInput.Value()) != ""
	for _, f := range e.fields {
		val := f.value()
		if val != "" && !strings.EqualFold(strings.TrimSpace(val), strings.TrimSpace(f.spec.Default)) {
			meaningful = true
			break
		}
	}
	if !meaningful {
		_ = e.draftStore.DeleteIssueDraft(e.project.Name, src)
		return
	}
	rec := store.IssueDraftRecord{
		Title: e.titleInput.Value(),
		Body:  e.bodyInput.Value(),
	}
	if fields := e.fieldDrafts[src]; len(fields) > 0 {
		cp := make(map[string]string, len(fields))
		for k, v := range fields {
			if strings.TrimSpace(v) != "" {
				cp[k] = v
			}
		}
		if len(cp) > 0 {
			rec.Fields = cp
		}
	}
	_ = e.draftStore.SaveIssueDraft(e.project.Name, src, rec)
}

func (e *issueEditorModal) restoreDraftFromStore() {
	src := e.activeSourceName()
	if e.draftStore == nil || src == "" {
		return
	}
	rec, ok, err := e.draftStore.LoadIssueDraft(e.project.Name, src)
	if err != nil || !ok {
		return
	}
	e.titleInput.SetValue(rec.Title)
	e.bodyInput.SetValue(rec.Body)
	if len(rec.Fields) > 0 {
		if e.fieldDrafts[src] == nil {
			e.fieldDrafts[src] = make(map[string]string, len(rec.Fields))
		}
		for k, v := range rec.Fields {
			e.fieldDrafts[src][k] = v
		}
	}
	e.rebuildActiveFields()
	e.draftRestored = true
	e.syncFocus()
}

func (e *issueEditorModal) rebuildActiveFields() {
	src := e.activeSourceName()
	schema := e.schemas[src]
	draft := e.fieldDrafts[src]

	next := make([]editorDynamicField, 0, len(schema.Fields))
	for _, spec := range schema.Fields {
		val := spec.Default
		if draft != nil {
			if saved, exists := draft[spec.Key]; exists {
				val = saved
			}
		}
		field := editorDynamicField{spec: spec}
		switch spec.Type {
		case issues.FieldTypeSelect:
			field.optionIdx = selectOptionIndex(spec.Options, val)
		case issues.FieldTypeMultiline:
			ta := newFormTextarea(spec.Placeholder, 4096, 64, 3)
			ta.SetValue(val)
			field.area = ta
		default:
			in := newFormInput(spec.Placeholder, 512, 64)
			in.SetValue(val)
			field.input = in
		}
		next = append(next, field)
	}
	e.fields = next
}

func selectOptionIndex(opts []issues.CreateFieldOption, val string) int {
	if len(opts) == 0 {
		return 0
	}
	for i, o := range opts {
		if strings.EqualFold(o.Value, strings.TrimSpace(val)) {
			return i
		}
	}
	return 0
}

func (f *editorDynamicField) value() string {
	switch f.spec.Type {
	case issues.FieldTypeSelect:
		if len(f.spec.Options) == 0 || f.optionIdx < 0 || f.optionIdx >= len(f.spec.Options) {
			return ""
		}
		return f.spec.Options[f.optionIdx].Value
	case issues.FieldTypeMultiline:
		return strings.TrimSpace(f.area.Value())
	default:
		return strings.TrimSpace(f.input.Value())
	}
}

func (e *issueEditorModal) switchSource(delta int) {
	if len(e.sources) <= 1 {
		return
	}
	e.saveCurrentDrafts()
	e.saveDraftToStore()
	e.sourceIdx = (e.sourceIdx + delta + len(e.sources)) % len(e.sources)
	e.errText = ""
	e.rebuildActiveFields()
	if e.focusIdx >= len(e.focusTargets()) {
		e.focusIdx = len(e.focusTargets()) - 1
	}
	e.syncFocus()
}

func (e *issueEditorModal) applySchemaMsg(msg issueEditorSchemaMsg) {
	if msg.seq != 0 && msg.seq != e.schemaSeq[msg.source] {
		return
	}
	if cancel := e.schemaCancel[msg.source]; cancel != nil {
		cancel()
		delete(e.schemaCancel, msg.source)
	}
	e.schemaLoading[msg.source] = false
	if msg.err != nil {
		if errors.Is(msg.err, issues.ErrUnsupported) {
			e.pruneUnsupportedSource(msg.source)
			return
		}
		e.schemaErr[msg.source] = msg.err.Error()
		return
	}
	e.schemaErr[msg.source] = ""
	if strings.EqualFold(msg.source, e.activeSourceName()) {
		e.saveCurrentDrafts()
	}
	e.schemas[msg.source] = msg.schema
	e.schemaReady[msg.source] = true
	if strings.EqualFold(msg.source, e.activeSourceName()) {
		e.rebuildActiveFields()
		e.syncFocus()
	}
}

func (e *issueEditorModal) pruneUnsupportedSource(source string) {
	if len(e.sources) <= 1 {
		e.schemaErr[source] = "connector does not support creating issues"
		return
	}
	current := e.activeSourceName()
	kept := make([]issues.Provider, 0, len(e.sources)-1)
	for _, p := range e.sources {
		if !strings.EqualFold(p.Name(), source) {
			kept = append(kept, p)
		}
	}
	e.sources = kept
	e.sourceIdx = 0
	for i, p := range e.sources {
		if strings.EqualFold(p.Name(), current) {
			e.sourceIdx = i
			break
		}
	}
	e.rebuildActiveFields()
	if len(e.sources) == 1 && e.focusIdx > 0 {
		e.focusIdx--
	}
	e.syncFocus()
}

func (e *issueEditorModal) buildRequest() (issues.CreateIssueRequest, int, error) {
	title := strings.TrimSpace(e.titleInput.Value())
	if title == "" {
		titleFocus := 0
		if len(e.sources) > 1 {
			titleFocus = 1
		}
		return issues.CreateIssueRequest{}, titleFocus, errors.New("title is required")
	}

	req := issues.CreateIssueRequest{
		Title:  title,
		Body:   e.bodyInput.Value(),
		Fields: make(map[string]string, len(e.fields)),
	}

	baseFieldFocus := 2
	if len(e.sources) > 1 {
		baseFieldFocus = 3
	}
	for i := range e.fields {
		f := &e.fields[i]
		val := f.value()
		if f.spec.Required && val == "" {
			return issues.CreateIssueRequest{}, baseFieldFocus + i, fmt.Errorf("%s is required", f.spec.Label)
		}
		if val == "" {
			continue
		}
		switch f.spec.Key {
		case "labels":
			req.Labels = issues.ParseCSVField(val)
		case "priority":
			req.Priority = val
		case "assignees", "assignee":
			req.Assignees = issues.ParseCSVField(val)
		default:
			req.Fields[f.spec.Key] = val
		}
	}
	if len(req.Fields) == 0 {
		req.Fields = nil
	}
	return req, -1, nil
}

func (e *issueEditorModal) submit(dispatchAfter bool) tea.Cmd {
	if e.submitting {
		return nil
	}
	prov := e.activeSource()
	if prov == nil {
		e.errText = "No issue source selected"
		return nil
	}
	src := prov.Name()
	if e.schemaErr[src] != "" {
		e.errText = "Source fields failed to load - retry them before creating"
		return nil
	}
	if !e.schemaReady[src] && len(e.fields) == 0 {
		e.errText = "Source fields are still loading - retry them before creating"
		return nil
	}
	req, badFocus, err := e.buildRequest()
	if err != nil {
		e.errText = err.Error()
		if badFocus >= 0 {
			e.focusIdx = badFocus
			e.syncFocus()
		}
		return nil
	}
	e.errText = ""
	e.submitting = true
	proj := e.project
	ctx, seq := e.submitReq.begin(requestTimeoutQuick)
	return func() tea.Msg {
		detail, cerr := issues.CreateProjectIssue(ctx, prov, proj, req)
		return issueCreatedMsg{
			project:       proj.Name,
			source:        src,
			detail:        detail,
			dispatchAfter: dispatchAfter,
			err:           cerr,
			seq:           seq,
		}
	}
}

func (e *issueEditorModal) update(msg tea.Msg) (closed bool, cmd tea.Cmd) {
	switch msg := msg.(type) {
	case issueEditorSchemaMsg:
		e.applySchemaMsg(msg)
		return false, nil

	case tea.KeyPressMsg:
		key := msg.String()
		if e.submitting {
			if key == "esc" {
				e.submitReq.cancelNow()
				e.submitting = false
				e.errText = "Canceled creating issue"
				return false, nil
			}
			return false, nil
		}
		if key == "ctrl+r" || (key == "r" && e.schemaErr[e.activeSourceName()] != "" && e.currentTarget().kind == editorFocusSource) {
			return false, e.retrySchemaCmd()
		}
		switch key {
		case "esc":
			return true, nil
		case "ctrl+s":
			return false, e.submit(false)
		case "ctrl+d":
			return false, e.submit(true)
		case "ctrl+left", "alt+left", "alt+q", "alt+h":
			e.switchSource(-1)
			return false, nil
		case "ctrl+right", "alt+right", "alt+e", "alt+l":
			e.switchSource(1)
			return false, nil
		case "tab":
			e.moveFocus(1)
			return false, nil
		case "shift+tab":
			e.moveFocus(-1)
			return false, nil
		}

		target := e.currentTarget()
		switch target.kind {
		case editorFocusSource:
			switch key {
			case "left", "h", "q":
				e.switchSource(-1)
				return false, nil
			case "right", "l", "e":
				e.switchSource(1)
				return false, nil
			case "down", "j", "enter":
				e.moveFocus(1)
				return false, nil
			case "up", "k":
				e.moveFocus(-1)
				return false, nil
			}
			return false, nil

		case editorFocusTitle:
			switch key {
			case "enter", "down":
				e.moveFocus(1)
				return false, nil
			case "up":
				if len(e.sources) > 1 {
					e.moveFocus(-1)
				}
				return false, nil
			}
			var tiCmd tea.Cmd
			e.titleInput, tiCmd = e.titleInput.Update(msg)
			e.errText = ""
			return false, tiCmd

		case editorFocusBody:
			var taCmd tea.Cmd
			e.bodyInput, taCmd = e.bodyInput.Update(msg)
			e.errText = ""
			return false, taCmd

		case editorFocusField:
			return false, e.updateFocusedField(target.fieldIndex, msg, key)
		}

	default:
		if e.submitting {
			return false, nil
		}
		target := e.currentTarget()
		switch target.kind {
		case editorFocusTitle:
			var tiCmd tea.Cmd
			e.titleInput, tiCmd = e.titleInput.Update(msg)
			return false, tiCmd
		case editorFocusBody:
			var taCmd tea.Cmd
			e.bodyInput, taCmd = e.bodyInput.Update(msg)
			return false, taCmd
		case editorFocusField:
			if target.fieldIndex >= 0 && target.fieldIndex < len(e.fields) {
				f := &e.fields[target.fieldIndex]
				switch f.spec.Type {
				case issues.FieldTypeMultiline:
					var taCmd tea.Cmd
					f.area, taCmd = f.area.Update(msg)
					return false, taCmd
				case issues.FieldTypeSelect:
					return false, nil
				default:
					var tiCmd tea.Cmd
					f.input, tiCmd = f.input.Update(msg)
					return false, tiCmd
				}
			}
		}
	}
	return false, nil
}

func (e *issueEditorModal) updateFocusedField(idx int, msg tea.Msg, key string) tea.Cmd {
	if idx < 0 || idx >= len(e.fields) {
		return nil
	}
	f := &e.fields[idx]
	isLast := idx == len(e.fields)-1

	switch f.spec.Type {
	case issues.FieldTypeSelect:
		switch key {
		case "left", "h", "q":
			if len(f.spec.Options) > 0 {
				f.optionIdx = (f.optionIdx - 1 + len(f.spec.Options)) % len(f.spec.Options)
			}
			return nil
		case "right", "l", "e", "space", " ":
			if len(f.spec.Options) > 0 {
				f.optionIdx = (f.optionIdx + 1) % len(f.spec.Options)
			}
			return nil
		case "up", "k":
			e.moveFocus(-1)
			return nil
		case "down", "j":
			e.moveFocus(1)
			return nil
		case "enter":
			if isLast {
				return e.submit(false)
			}
			e.moveFocus(1)
			return nil
		}
		return nil

	case issues.FieldTypeMultiline:
		var taCmd tea.Cmd
		f.area, taCmd = f.area.Update(msg)
		e.errText = ""
		return taCmd

	default:
		switch key {
		case "up":
			e.moveFocus(-1)
			return nil
		case "down":
			e.moveFocus(1)
			return nil
		case "enter":
			if isLast {
				return e.submit(false)
			}
			e.moveFocus(1)
			return nil
		}
		var tiCmd tea.Cmd
		f.input, tiCmd = f.input.Update(msg)
		e.errText = ""
		return tiCmd
	}
}

func (e *issueEditorModal) subtitle() string {
	prov := e.activeSource()
	if prov == nil {
		return e.project.Name
	}
	name := prov.DisplayName()
	scope, set := e.project.SourceScope(prov.Name())
	switch {
	case set && scope != "":
		return fmt.Sprintf("%s · %s", name, scope)
	case prov.Name() == model.SourceGitHub && e.project.Owner != "" && e.project.Repo != "":
		return fmt.Sprintf("%s · %s/%s", name, e.project.Owner, e.project.Repo)
	default:
		return name
	}
}

func (e *issueEditorModal) view(st styles, maxWidth int, maxHeight int, spinnerView string) string {
	preferredW := overlayWidthStandard
	if maxWidth >= 96 {
		preferredW = 84
	}
	boxWidth, innerWidth := resolveOverlayWidths(preferredW, maxWidth)

	var tabs []tabItem
	if len(e.sources) > 1 {
		tabs = make([]tabItem, 0, len(e.sources))
		for i, p := range e.sources {
			tabs = append(tabs, tabItem{
				label:  p.DisplayName(),
				active: i == e.sourceIdx,
			})
		}
	}

	target := e.currentTarget()
	body := make([]string, 0, 18)
	focusLine, cursorLine := 0, 0

	if len(e.sources) > 1 {
		source := truncateText("Source "+e.activeSource().DisplayName(), innerWidth-4)
		if target.kind == editorFocusSource {
			body = append(body, st.overlayAuto.Render(" ▸ "+source))
		} else {
			body = append(body, st.overlayMuted.Render(" "+source))
		}
	}

	titleLabel := " Title *"
	if target.kind == editorFocusTitle {
		focusLine = len(body)
		body = append(body, st.overlaySection.Render(titleLabel))
	} else {
		body = append(body, st.overlayMuted.Render(titleLabel))
	}
	body = append(body, renderOverlayFormField(st, &e.titleInput, innerWidth, target.kind == editorFocusTitle))

	bodyLabel := " Description (markdown)"
	if target.kind == editorFocusBody {
		focusLine = len(body)
		body = append(body, st.overlaySection.Render(bodyLabel))
	} else {
		body = append(body, st.overlayMuted.Render(bodyLabel))
	}
	bodyHeight := 5
	if maxHeight > 0 && maxHeight < 30 {
		bodyHeight = 3
	}
	if maxHeight > 0 && maxHeight < shortBelowHeight {
		bodyHeight = 2
	}
	e.bodyInput.SetHeight(bodyHeight)
	bodyRows := renderOverlayTextareaField(st, &e.bodyInput, innerWidth, target.kind == editorFocusBody)
	if target.kind == editorFocusBody {
		cursorLine = len(body) + textareaCursorRow(&e.bodyInput)
	}
	body = append(body, bodyRows...)

	for i := range e.fields {
		f := &e.fields[i]
		focused := target.kind == editorFocusField && target.fieldIndex == i
		label := " " + f.spec.Label
		if f.spec.Required {
			label += " *"
		}
		if focused {
			focusLine = len(body)
			body = append(body, st.overlaySection.Render(label))
		} else {
			body = append(body, st.overlayMuted.Render(label))
		}
		switch f.spec.Type {
		case issues.FieldTypeSelect:
			body = append(body, renderSelectFieldRow(st, f, innerWidth, focused))
		case issues.FieldTypeMultiline:
			areaRows := renderOverlayTextareaField(st, &f.area, innerWidth, focused)
			if focused {
				cursorLine = len(body) + textareaCursorRow(&f.area)
			}
			body = append(body, areaRows...)
		default:
			body = append(body, renderOverlayFormField(st, &f.input, innerWidth, focused))
			if len(f.spec.Options) > 0 {
				body = append(body, renderOptionHintsLine(st, f.spec.Options, innerWidth))
			}
		}
	}

	var statusLines []string
	src := e.activeSourceName()
	switch {
	case e.submitting:
		name := src
		if p := e.activeSource(); p != nil {
			name = p.DisplayName()
		}
		statusLines = append(statusLines, st.overlayAuto.Render(" "+spinnerView+" Creating issue in "+name+"..."))
	case e.errText != "":
		statusLines = append(statusLines, st.overlayErr.Render(" ✗ "+truncateText(e.errText, innerWidth-4)))
	case e.schemaErr[src] != "":
		statusLines = append(statusLines, st.overlayWarn.Render(" ! "+truncateText(e.schemaErr[src], innerWidth-4)))
	case e.schemaLoading[src] && len(e.fields) == 0:
		statusLines = append(statusLines, st.overlayMuted.Render(" "+spinnerView+" Loading source fields..."))
	case len(e.fields) == 0 && !e.schemaLoading[src]:
		statusLines = append(statusLines, st.overlayMuted.Render(" no dynamic fields for this source - title and description only"))
	}
	if e.draftRestored && !e.submitting {
		statusLines = append(statusLines, st.overlayAuto.Render(" ↺ draft restored"))
	}

	primaryLabel := " ctrl+s create "
	if e.submitting {
		primaryLabel = ""
	}

	return renderOverlayFrame(st, overlaySpec{
		title:        "new issue · " + e.project.Name,
		subtitle:     e.subtitle(),
		tabs:         tabs,
		body:         body,
		statusLines:  statusLines,
		hint:         e.hint(),
		primaryLabel: primaryLabel,
		cancelLabel:  " esc cancel ",
		minBodyLines: 12,
		boxWidth:     boxWidth,
		maxHeight:    maxHeight,
		focusLine:    focusLine,
		cursorLine:   cursorLine,
	})
}

func (e *issueEditorModal) hint() string {
	if e.submitting {
		return ""
	}
	target := e.currentTarget()
	var hints []string
	switch {
	case target.kind == editorFocusSource:
		hints = append(hints, "q/e switch source")
	case target.kind == editorFocusField && target.fieldIndex < len(e.fields) && e.fields[target.fieldIndex].spec.Type == issues.FieldTypeSelect:
		hints = append(hints, "h/l choose")
	}
	if len(e.sources) > 1 && target.kind != editorFocusSource {
		hints = append(hints, "^←/→ source")
	}
	hints = append(hints, "tab next")
	if e.schemaErr[e.activeSourceName()] != "" {
		hints = append(hints, "^R retry fields")
	}
	return joinHints(append(hints, "^D create and dispatch")...)
}

func renderSelectFieldRow(st styles, f *editorDynamicField, innerWidth int, focused bool) string {
	bar := st.fieldBarInactive.Render("│")
	if focused {
		bar = st.fieldBarActive.Render("┃")
	}
	prefix := st.overlayLine.Render("   ") + bar + st.overlayLine.Render(" ")
	prefixW := lipgloss.Width(prefix)
	if len(f.spec.Options) == 0 {
		return overlayPadLine(st, prefix+st.overlayMuted.Render(" (no options)"), innerWidth)
	}
	maxW := maxInt(4, innerWidth-prefixW)
	selected := maxInt(0, minInt(f.optionIdx, len(f.spec.Options)-1))
	labelFor := func(i int) string { return " " + f.spec.Options[i].Label + " " }
	selectedLabel := truncateText(labelFor(selected), maxW)
	start, end := selected, selected+1
	used := lipgloss.Width(selectedLabel)
	leftMark, rightMark := "", ""
	for {
		expanded := false
		if start > 0 {
			w := lipgloss.Width(labelFor(start - 1))
			need := w + 1
			if start-1 > 0 {
				need += 2
			}
			if used+need <= maxW {
				start--
				used += need
				expanded = true
			}
		}
		if end < len(f.spec.Options) {
			w := lipgloss.Width(labelFor(end))
			need := w + 1
			if end+1 < len(f.spec.Options) {
				need += 2
			}
			if used+need <= maxW {
				end++
				used += need
				expanded = true
			}
		}
		if !expanded {
			break
		}
	}
	if start > 0 {
		leftMark = "…"
	}
	if end < len(f.spec.Options) {
		rightMark = "…"
	}
	parts := make([]string, 0, end-start+2)
	if leftMark != "" {
		parts = append(parts, st.overlayMuted.Render(leftMark))
	}
	for i := start; i < end; i++ {
		label := labelFor(i)
		if i == selected {
			label = selectedLabel
		}
		switch {
		case i == selected && focused:
			parts = append(parts, st.overlayRowSel.Render(label))
		case i == selected:
			parts = append(parts, st.overlayAuto.Render("["+truncateText(f.spec.Options[i].Label, maxInt(1, maxW-2))+"]"))
		default:
			parts = append(parts, st.overlayMuted.Render(label))
		}
	}
	if rightMark != "" {
		parts = append(parts, st.overlayMuted.Render(rightMark))
	}
	row := prefix + strings.Join(parts, st.overlayLine.Render(" "))
	row = lipgloss.NewStyle().MaxWidth(innerWidth).MaxHeight(1).Render(row)
	return overlayPadLine(st, row, innerWidth)
}

func renderOptionHintsLine(st styles, opts []issues.CreateFieldOption, innerWidth int) string {
	names := make([]string, 0, minInt(len(opts), 8))
	for _, o := range opts {
		if len(names) >= 8 {
			break
		}
		names = append(names, o.Label)
	}
	text := "   available: " + strings.Join(names, ", ")
	if len(opts) > len(names) {
		text += fmt.Sprintf(" (+%d more)", len(opts)-len(names))
	}
	return overlayPadLine(st, st.overlayDim.Render(truncateText(text, innerWidth-1)), innerWidth)
}

func (m *Model) updateIssueEditorMsg(msg tea.Msg) (tea.Model, tea.Cmd) {
	if created, ok := msg.(issueCreatedMsg); ok {
		if m.issueEditor == nil {
			return m, nil
		}
		if created.seq != 0 && !m.issueEditor.submitReq.accepts(created.seq) {
			return m, nil
		}
		m.issueEditor.submitReq.cancelNow()
		if created.err != nil {
			m.issueEditor.submitting = false
			m.issueEditor.errText = created.err.Error()
			return m, nil
		}
		if m.issueEditor.draftStore != nil {
			_ = m.issueEditor.draftStore.DeleteIssueDraft(created.project, created.source)
		}
		m.issueEditor.cancelSchemaRequests()
		m.issueEditor = nil
		if created.detail == nil {
			m.setToast("Issue created", false)
			return m, m.refreshIssuesForCurrentProjectCmd()
		}

		ref := formatIssueBadge(created.detail.Source, created.detail.ID)
		m.setToast("Created "+ref, false)

		cacheKey := issuesCacheKey(created.project, created.source)
		existing := m.issuesCache[cacheKey]
		uid := issueUID(created.detail.Issue)
		updated := make([]model.Issue, 0, len(existing)+1)
		updated = append(updated, created.detail.Issue)
		for _, it := range existing {
			if issueUID(it) != uid {
				updated = append(updated, it)
			}
		}
		m.issuesCache[cacheKey] = updated
		m.issueDetailCache[issueDetailKey(created.project, created.source, created.detail.ID)] = created.detail
		m.selectedIssueByKey[created.project] = uid

		if sel, ok := m.selectedProject(); !ok || sel.Name != created.project {
			for _, p := range m.projects {
				if p.Name == created.project {
					m.snapshotCurrentIssuesSelection()
					m.selectProjectByName(created.project)
					break
				}
			}
		}
		if sel, ok := m.selectedProject(); ok && sel.Name == created.project {
			m.mainTab = tabIssues
			m.activePane = paneMain
			m.rebuildIssueList()
			m.restoreIssueCursorByID(uid)
			m.recordSelectedIssueID()
		}

		var cmds []tea.Cmd
		if rcmd := m.refreshIssuesForCurrentProjectCmd(); rcmd != nil {
			cmds = append(cmds, rcmd)
		}
		if created.dispatchAfter {
			if dcmd := m.openDispatchWizardForIssue(created.detail.Issue); dcmd != nil {
				cmds = append(cmds, dcmd)
			}
		}
		return m, tea.Batch(cmds...)
	}

	closed, cmd := m.issueEditor.update(msg)
	if closed {
		m.issueEditor.saveDraftToStore()
		m.issueEditor.cancelSchemaRequests()
		m.issueEditor = nil
		return m, nil
	}
	return m, cmd
}
