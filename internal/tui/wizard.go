package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

type wizardStep int

const (
	stepIssue wizardStep = iota
	stepTask
	stepDesignHook
	stepContext
	stepHarness
	stepModel
	stepEffort
	stepSubagents
	stepTargetHost
	stepPriority
	stepReview
	stepMerge
	stepConfirm
)

const (
	customModelOption   = "__custom_model__"
	harnessDefaultLabel = "harness default"
)

type wizardOption struct {
	Value       string
	Label       string
	Description string
}

type wizardModelsLoadedMsg struct {
	harness string
	models  []string
	err     error
	empty   bool
}

type dispatchWizard struct {
	cfg        *config.Config
	harnesses  []harness.HarnessInfo
	hosts      []model.HostMetrics
	harnessReg *harness.Registry

	steps   []wizardStep
	stepIdx int
	cursor  int

	lastEnterAt time.Time
	now         func() time.Time

	modelOptions    []string
	loadingModel    bool
	modelRefreshErr bool
	modelEmpty      bool

	editingCustomModel bool
	customModelInput   textinput.Model
	customModelErr     string

	contextInput textarea.Model

	submitting    bool
	submitErr     string
	cancelArmed   bool
	draftStore    *store.Store
	draftRestored bool

	req               model.DispatchRequest
	issue             model.Issue
	issues            []model.Issue
	issueDetail       *model.IssueDetail
	issueDetails      map[string]*model.IssueDetail
	issueDetailStates map[string]issueDetailFetchState
	issueScroll       int

	newIssue   bool
	titleInput textinput.Model
	bodyInput  textarea.Model
	bodyFocus  bool
	issueErr   string
}

func newDispatchWizard(
	cfg *config.Config,
	project model.Project,
	issue model.Issue,
	harnesses []harness.HarnessInfo,
	hosts []model.HostMetrics,
	harnessReg *harness.Registry,
) *dispatchWizard {
	return newMultiDispatchWizard(cfg, project, []model.Issue{issue}, harnesses, hosts, harnessReg)
}

func newMultiDispatchWizard(
	cfg *config.Config,
	project model.Project,
	selected []model.Issue,
	harnesses []harness.HarnessInfo,
	hosts []model.HostMetrics,
	harnessReg *harness.Registry,
) *dispatchWizard {
	customIn := newFormInput("enter model id...", 128, 36)

	var primary model.Issue
	if len(selected) > 0 {
		primary = selected[0]
	}
	req := model.DispatchRequest{
		Project:    project.Name,
		Source:     primary.Source,
		IssueID:    primary.ID,
		IssueTitle: primary.Title,
		TargetHost: "auto",
		Priority:   model.PriorityNormal,
		Subagents:  model.SubagentsNone,
	}
	if len(selected) > 1 {
		runIssues := make([]model.RunIssue, 0, len(selected))
		for _, it := range selected {
			runIssues = append(runIssues, model.RunIssue{
				Source: it.Source,
				ID:     it.ID,
				Title:  it.Title,
				URL:    it.URL,
			})
		}
		req.Issues = runIssues
	}

	w := &dispatchWizard{
		cfg:               cfg,
		harnesses:         harnesses,
		hosts:             hosts,
		harnessReg:        harnessReg,
		steps:             stepsForTask(model.TaskDesignImplement),
		stepIdx:           0,
		cursor:            0,
		customModelInput:  customIn,
		contextInput:      newContextInput(),
		issue:             primary,
		issues:            cloneIssues(selected),
		issueDetails:      make(map[string]*model.IssueDetail),
		issueDetailStates: make(map[string]issueDetailFetchState),
		req:               req,
	}
	w.syncCursorForCurrentStep()
	return w
}

func (w *dispatchWizard) setIssueDetail(key string, detail *model.IssueDetail) {
	if detail == nil {
		return
	}
	if w.issueDetails == nil {
		w.issueDetails = make(map[string]*model.IssueDetail)
	}
	w.issueDetails[key] = detail
	delete(w.issueDetailStates, key)
	if issueDetailKey(w.req.Project, w.issue.Source, w.issue.ID) == key {
		w.issueDetail = detail
	}
}

func stepsForTask(task model.TaskType) []wizardStep {
	steps := []wizardStep{stepTask}
	if task == model.TaskDesign || task == model.TaskDesignImplement {
		steps = append(steps, stepDesignHook)
	}
	steps = append(steps,
		stepContext,
		stepHarness,
		stepModel,
		stepEffort,
		stepSubagents,
		stepTargetHost,
		stepPriority,
	)
	if task.Delivers() {
		steps = append(steps, stepReview, stepMerge)
	}
	return append(steps, stepConfirm)
}

func (w *dispatchWizard) currentStep() wizardStep {
	if w.stepIdx < 0 || w.stepIdx >= len(w.steps) {
		return w.steps[0]
	}
	return w.steps[w.stepIdx]
}

func (w *dispatchWizard) stepTitle(step wizardStep) string {
	switch step {
	case stepIssue:
		return "issue"
	case stepTask:
		return "task"
	case stepDesignHook:
		return "plan"
	case stepContext:
		return "context"
	case stepHarness:
		return "harness"
	case stepModel:
		return "model"
	case stepEffort:
		return "effort"
	case stepSubagents:
		return "sub-agents"
	case stepTargetHost:
		return "host"
	case stepPriority:
		return "priority"
	case stepReview:
		return "review"
	case stepMerge:
		return "merge"
	case stepConfirm:
		return "confirm"
	default:
		return "dispatch"
	}
}

func (w *dispatchWizard) chosenValue(step wizardStep) string {
	switch step {
	case stepIssue:
		return w.issueDraft().Title
	case stepTask:
		return w.optionLabel(step, string(w.req.Task))
	case stepDesignHook:
		return w.optionLabel(step, w.req.DesignHook)
	case stepContext:
		return contextSummary(w.req.Context)
	case stepHarness:
		return w.req.Harness
	case stepModel:
		if strings.TrimSpace(w.req.Model) == "" {
			return harnessDefaultLabel
		}
		return w.req.Model
	case stepEffort:
		return w.req.Effort
	case stepSubagents:
		return w.optionLabel(step, string(w.req.Subagents))
	case stepTargetHost:
		if w.req.TargetHost == "" {
			return "auto"
		}
		return w.req.TargetHost
	case stepPriority:
		return w.optionLabel(step, string(w.req.Priority))
	case stepReview:
		return w.optionLabel(step, w.req.ReviewMethod)
	case stepMerge:
		return w.optionLabel(step, string(w.req.MergePolicy))
	default:
		return ""
	}
}

func (w *dispatchWizard) optionLabel(step wizardStep, value string) string {
	for _, opt := range w.optionsForStep(step) {
		if opt.Value == value {
			return opt.Label
		}
	}
	return value
}

func (w *dispatchWizard) syncEffortStep() {
	current := w.currentStep()
	w.steps = w.stepsForTask(w.req.Task)
	info, ok := w.selectedHarnessInfo()
	if ok && !info.EffortSelectable(w.req.Model, w.modelOptions) {
		w.req.Effort = ""
		w.steps = slices.DeleteFunc(w.steps, func(s wizardStep) bool { return s == stepEffort })
	}
	if idx := slices.Index(w.steps, current); idx >= 0 {
		w.stepIdx = idx
	}
}

func (w *dispatchWizard) optionsForStep(step wizardStep) []wizardOption {
	switch step {
	case stepTask:
		return []wizardOption{
			{Value: string(model.TaskDesign), Label: "Plan"},
			{Value: string(model.TaskImplement), Label: "Implement"},
			{Value: string(model.TaskDesignImplement), Label: "Plan + Implement"},
		}
	case stepDesignHook:
		if w.cfg != nil && len(w.cfg.Hooks.Design) > 0 {
			out := make([]wizardOption, 0, len(w.cfg.Hooks.Design))
			for _, h := range w.cfg.Hooks.Design {
				label := h.Label
				if label == "" {
					label = h.Name
				}
				out = append(out, wizardOption{Value: h.Name, Label: label})
			}
			return out
		}
		return []wizardOption{
			{Value: "lavish-axi", Label: "Lavish Board (lavish-axi)"},
			{Value: "native-plan", Label: "Native Plan"},
		}
	case stepHarness:
		out := make([]wizardOption, 0, len(w.harnesses))
		for _, h := range w.harnesses {
			if h.Enabled && h.Installed {
				out = append(out, wizardOption{Value: h.Name, Label: h.Name})
			}
		}
		return out
	case stepModel:
		out := make([]wizardOption, 0, len(w.modelOptions)+2)
		out = append(out, wizardOption{Value: "", Label: harnessDefaultLabel})
		for _, m := range w.modelOptions {
			out = append(out, wizardOption{Value: m, Label: m})
		}
		out = append(out, wizardOption{Value: customModelOption, Label: "Custom model..."})
		return out
	case stepEffort:
		efforts := []string{"low", "medium", "high"}
		if info, ok := w.selectedHarnessInfo(); ok && len(info.Efforts) > 0 {
			efforts = info.Efforts
		}
		out := make([]wizardOption, 0, len(efforts))
		for _, e := range efforts {
			out = append(out, wizardOption{Value: e, Label: e})
		}
		return out
	case stepSubagents:
		return []wizardOption{
			{Value: string(model.SubagentsNone), Label: "0 (none)"},
			{Value: string(model.SubagentsSmall), Label: "2-5"},
			{Value: string(model.SubagentsMedium), Label: "5-10"},
			{Value: string(model.SubagentsLarge), Label: "10+"},
		}
	case stepTargetHost:
		out := []wizardOption{
			{Value: "auto", Label: "auto (best free host)"},
		}
		for _, h := range w.hosts {
			alias := h.Alias
			if alias == "" {
				alias = h.Host
			}
			detail := fmt.Sprintf("%s · %s", h.State(), h.RunsLabel())
			switch {
			case h.Link == model.LinkNotSetUp:
				detail = "not set up · dispatch server setup " + alias
			case h.CPUPct != 0 || h.MemPct != 0:
				detail += fmt.Sprintf(" · CPU %.0f%% MEM %.0f%%", h.CPUPct, h.MemPct)
			}
			out = append(out, wizardOption{
				Value: alias,
				Label: fmt.Sprintf("%s (%s)", alias, detail),
			})
		}
		return out
	case stepPriority:
		return []wizardOption{
			{Value: string(model.PriorityCritical), Label: "P0 Critical", Description: "Dispatch immediately"},
			{Value: string(model.PriorityHigh), Label: "P1 High", Description: "Ahead of normal queue"},
			{Value: string(model.PriorityNormal), Label: "P2 Normal", Description: "Default priority"},
			{Value: string(model.PriorityLow), Label: "P3 Low", Description: "Runs when hosts free"},
		}
	case stepReview:
		return w.reviewOptions()
	case stepMerge:
		return mergeOptions()
	default:
		return nil
	}
}

func (w *dispatchWizard) selectedHarnessInfo() (harness.HarnessInfo, bool) {
	for _, h := range w.harnesses {
		if h.Name == w.req.Harness {
			return h, true
		}
	}
	return harness.HarnessInfo{}, false
}

func filterModelList(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" || strings.EqualFold(trimmed, "default") || trimmed == customModelOption {
			continue
		}
		if seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	return out
}

func (w *dispatchWizard) syncCursorForCurrentStep() {
	w.editingCustomModel = false
	w.customModelErr = ""
	w.customModelInput.Blur()
	w.contextInput.Blur()

	step := w.currentStep()
	if step == stepIssue {
		w.cursor = 0
		w.focusIssueField(w.bodyFocus)
		return
	}
	if w.newIssue {
		w.titleInput.Blur()
		w.bodyInput.Blur()
	}
	if step == stepContext {
		w.contextInput.Focus()
	}
	opts := w.optionsForStep(step)
	if len(opts) == 0 {
		w.cursor = 0
		return
	}
	var desired string
	switch step {
	case stepTask:
		desired = string(w.req.Task)
	case stepDesignHook:
		desired = w.req.DesignHook
		if desired == "" && w.cfg != nil {
			desired = w.cfg.Hooks.DefaultDesign
		}
	case stepHarness:
		desired = w.req.Harness
		if desired == "" {
			for _, h := range w.harnesses {
				if h.Enabled && h.Installed {
					desired = h.Name
					break
				}
			}
		}
	case stepModel:
		desired = strings.TrimSpace(w.req.Model)
		if desired == "" {
			w.cursor = 0
			return
		}
		for i, opt := range opts {
			if opt.Value == desired {
				w.cursor = i
				return
			}
		}
		w.customModelInput.SetValue(desired)
		w.cursor = len(opts) - 1
		return
	case stepEffort:
		desired = w.req.Effort
		if desired == "" {
			desired = "high"
		}
	case stepSubagents:
		desired = string(w.req.Subagents)
	case stepTargetHost:
		desired = w.req.TargetHost
	case stepPriority:
		desired = string(w.req.Priority)
	case stepReview, stepMerge:
		desired = w.desiredDelivery(step)
	}
	for i, opt := range opts {
		if opt.Value == desired {
			w.cursor = i
			return
		}
	}
	w.cursor = 0
}

func (w *dispatchWizard) resolvedURL() string {
	if w.issueDetail != nil && strings.TrimSpace(w.issueDetail.URL) != "" {
		return strings.TrimSpace(w.issueDetail.URL)
	}
	return strings.TrimSpace(w.issue.URL)
}

func (w *dispatchWizard) update(msg tea.Msg) (done bool, cancelled bool, req model.DispatchRequest, cmd tea.Cmd) {
	if keyMsg, ok := msg.(tea.KeyPressMsg); ok && keyMsg.String() == "enter" && w.currentStep() != stepConfirm {
		w.enterRested()
	}
	if loaded, ok := msg.(wizardModelsLoadedMsg); ok {
		w.handleModelsLoaded(loaded)
		return false, false, model.DispatchRequest{}, nil
	}
	if w.submitting {
		return false, false, model.DispatchRequest{}, nil
	}
	if w.currentStep() == stepIssue {
		return w.updateIssueStep(msg)
	}

	if w.currentStep() == stepContext {
		return w.updateContextStep(msg)
	}

	if w.currentStep() == stepConfirm {
		return w.updateConfirmStep(msg)
	}

	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		if w.editingCustomModel {
			var tiCmd tea.Cmd
			w.customModelInput, tiCmd = w.customModelInput.Update(msg)
			return false, false, model.DispatchRequest{}, tiCmd
		}
		return false, false, model.DispatchRequest{}, nil
	}

	if w.editingCustomModel {
		switch keyMsg.String() {
		case "esc":
			w.editingCustomModel = false
			w.customModelErr = ""
			w.customModelInput.Blur()
			return false, false, model.DispatchRequest{}, nil
		case "enter":
			val := strings.TrimSpace(w.customModelInput.Value())
			if val == "" {
				w.customModelErr = "Enter a model ID or press Esc"
				return false, false, model.DispatchRequest{}, nil
			}
			w.req.Model = val
			w.syncEffortStep()
			w.editingCustomModel = false
			w.customModelErr = ""
			w.customModelInput.Blur()
			return w.advance()
		default:
			w.customModelErr = ""
			var tiCmd tea.Cmd
			w.customModelInput, tiCmd = w.customModelInput.Update(keyMsg)
			return false, false, model.DispatchRequest{}, tiCmd
		}
	}

	key := keyMsg.String()
	if w.cancelArmed && key != "x" {
		w.cancelArmed = false
	}
	step := w.currentStep()
	opts := w.optionsForStep(step)
	if handleListNavKey(key, &w.cursor, len(opts)) {
		return false, false, model.DispatchRequest{}, nil
	}

	switch key {
	case "x":
		if w.cancelRequested() {
			return false, true, model.DispatchRequest{}, nil
		}
		return false, false, model.DispatchRequest{}, nil
	case "esc":
		if w.stepIdx > 0 {
			w.stepIdx--
			w.syncCursorForCurrentStep()
			return false, false, model.DispatchRequest{}, nil
		}
		return false, true, model.DispatchRequest{}, nil
	case "q", "h", "left", "backspace":
		if w.stepIdx > 0 {
			w.stepIdx--
			w.syncCursorForCurrentStep()
		}
		return false, false, model.DispatchRequest{}, nil
	case "J", "pgdown", "ctrl+d":
		w.issueScroll += 4
		return false, false, model.DispatchRequest{}, nil
	case "K", "pgup", "ctrl+u":
		w.issueScroll = maxInt(0, w.issueScroll-4)
		return false, false, model.DispatchRequest{}, nil
	case "o":
		if u := w.resolvedURL(); u != "" {
			return false, false, model.DispatchRequest{}, openExternalURLCmd(u)
		}
		return false, false, model.DispatchRequest{}, nil
	case "enter", "e", "l", "right":
		if w.cursor >= 0 && w.cursor < len(opts) {
			return w.selectOption(opts[w.cursor])
		}
		return false, false, model.DispatchRequest{}, nil
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		idx := int(keyMsg.String()[0] - '1')
		if idx >= 0 && idx < len(opts) {
			w.cursor = idx
			return w.selectOption(opts[idx])
		}
		return false, false, model.DispatchRequest{}, nil
	}
	return false, false, model.DispatchRequest{}, nil
}

func (w *dispatchWizard) selectOption(opt wizardOption) (done bool, cancelled bool, req model.DispatchRequest, cmd tea.Cmd) {
	step := w.currentStep()
	var nextCmd tea.Cmd
	switch step {
	case stepTask:
		w.req.Task = model.TaskType(opt.Value)
		w.syncEffortStep()
		if w.req.Task == model.TaskImplement {
			w.req.DesignHook = ""
		}
		if w.req.Task == model.TaskDesign {
			w.req.ReviewMethod, w.req.MergePolicy = "", ""
		}
	case stepDesignHook:
		w.req.DesignHook = opt.Value
	case stepHarness:
		if w.req.Harness != opt.Value {
			w.req.Model = ""
			w.req.Effort = ""
			w.customModelInput.SetValue("")
		}
		w.req.Harness = opt.Value
		nextCmd = w.loadModels()
		w.syncEffortStep()
	case stepModel:
		if opt.Value == customModelOption {
			w.editingCustomModel = true
			w.customModelErr = ""
			w.customModelInput.Focus()
			return false, false, model.DispatchRequest{}, textinput.Blink
		}
		w.req.Model = opt.Value
		w.syncEffortStep()
	case stepEffort:
		w.req.Effort = opt.Value
	case stepSubagents:
		w.req.Subagents = model.SubagentTier(opt.Value)
	case stepTargetHost:
		w.req.TargetHost = opt.Value
	case stepPriority:
		w.req.Priority = model.Priority(opt.Value)
	case stepReview:
		w.req.ReviewMethod = opt.Value
	case stepMerge:
		w.req.MergePolicy = model.MergePolicy(opt.Value)
	}

	done, cancelled, req, advCmd := w.advance()
	return done, cancelled, req, tea.Batch(nextCmd, advCmd)
}

func (w *dispatchWizard) advance() (done bool, cancelled bool, req model.DispatchRequest, cmd tea.Cmd) {
	w.stepIdx = minInt(w.stepIdx+1, len(w.steps)-1)
	w.syncCursorForCurrentStep()
	if w.currentStep() == stepContext {
		return false, false, model.DispatchRequest{}, textarea.Blink
	}
	return false, false, model.DispatchRequest{}, nil
}

func (w *dispatchWizard) previewRequest() model.DispatchRequest {
	req := model.DispatchRequest{
		Project:    w.req.Project,
		Source:     w.req.Source,
		IssueID:    w.req.IssueID,
		IssueTitle: w.req.IssueTitle,
		Issues:     w.req.Issues,
	}
	if w.newIssue {
		draft := w.issueDraft()
		req.NewIssue = &draft
	}

	for i := 0; i < w.stepIdx && i < len(w.steps); i++ {
		switch w.steps[i] {
		case stepTask:
			req.Task = w.req.Task
		case stepDesignHook:
			req.DesignHook = w.req.DesignHook
		case stepContext:
			req.Context = w.req.Context
		case stepHarness:
			req.Harness = w.req.Harness
		case stepModel:
			req.Model = w.req.Model
		case stepEffort:
			req.Effort = w.req.Effort
		case stepSubagents:
			req.Subagents = w.req.Subagents
		case stepTargetHost:
			req.TargetHost = w.req.TargetHost
		case stepPriority:
			req.Priority = w.req.Priority
		case stepReview:
			req.ReviewMethod = w.req.ReviewMethod
		case stepMerge:
			req.MergePolicy = w.req.MergePolicy
		}
	}

	curStep := w.currentStep()
	opts := w.optionsForStep(curStep)
	var curOpt wizardOption
	if w.cursor >= 0 && w.cursor < len(opts) {
		curOpt = opts[w.cursor]
	}

	switch curStep {
	case stepIssue:
	case stepTask:
		req.Task = model.TaskType(curOpt.Value)
	case stepDesignHook:
		req.DesignHook = curOpt.Value
	case stepContext:
		req.Context = w.typedContext()
	case stepHarness:
		req.Harness = curOpt.Value
	case stepModel:
		if w.editingCustomModel || curOpt.Value == customModelOption {
			req.Model = strings.TrimSpace(w.customModelInput.Value())
		} else {
			req.Model = curOpt.Value
		}
	case stepEffort:
		req.Effort = curOpt.Value
	case stepSubagents:
		req.Subagents = model.SubagentTier(curOpt.Value)
	case stepTargetHost:
		req.TargetHost = curOpt.Value
	case stepPriority:
		req.Priority = model.Priority(curOpt.Value)
	case stepReview:
		req.ReviewMethod = curOpt.Value
	case stepMerge:
		req.MergePolicy = model.MergePolicy(curOpt.Value)
	}
	return req
}

const wizardContextMinWidth = 72

func wizardShowsContext(mainWidth int) bool {
	return mainWidth >= wizardContextMinWidth
}

func (w *dispatchWizard) wizardDirty() bool {
	if w.stepIdx > 0 {
		return true
	}
	return strings.TrimSpace(w.contextInput.Value()) != "" || strings.TrimSpace(w.customModelInput.Value()) != ""
}

func (w *dispatchWizard) cancelRequested() bool {
	if w.newIssue || !w.wizardDirty() || w.cancelArmed {
		w.cancelArmed = false
		return true
	}
	w.cancelArmed = true
	return false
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

func (w *dispatchWizard) footerHintFor(mainWidth int) string {
	if w.submitting {
		return "Starting run... · Esc cancel"
	}
	if w.cancelArmed {
		return "Press x again to discard draft · Esc keep editing"
	}
	showContext := wizardShowsContext(mainWidth)
	switch {
	case w.currentStep() == stepIssue && w.bodyFocus:
		return "Enter continue · Shift+Enter/Ctrl+J newline · Tab title · Esc cancel"
	case w.currentStep() == stepIssue:
		return "type a title · Enter/Tab description · Esc cancel"
	case w.editingCustomModel:
		return "type model id · Enter confirm · Esc back"
	case w.currentStep() == stepContext:
		hint := "Enter continue · Shift+Enter/Ctrl+J newline"
		if showContext {
			hint += " · PgUp/PgDn issue"
		}
		return hint + " · Esc back"
	}
	hint := "j/k move · Enter/e/1-9 select · q/Esc prev step · x cancel"
	switch {
	case w.stepIdx == 0:
		hint = "j/k move · Enter/e/1-9 select · x cancel"
	case w.currentStep() == stepConfirm:
		hint = "Enter/y dispatch · q/Esc prev step · x cancel"
	}
	if showContext {
		hint += " · J/K scroll issue"
		if w.resolvedURL() != "" {
			hint += " · o open link"
		}
	}
	if w.stepIdx == 0 {
		hint += " · Esc cancel"
	}
	return hint
}

func (w *dispatchWizard) renderMainWorkspace(st styles, mainWidth int, mainHeight int, spinnerFrame, retryHint string) []string {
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
	issueLines := w.contextLines(st, contextW, spinnerFrame, retryHint)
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

	cliWrapped := w.cliPreview(width, height-len(header))
	footer := make([]string, 0, len(cliWrapped)+1)
	footer = append(footer, st.dividerMuted.Render(strings.Repeat("─", width)))
	for i, cl := range cliWrapped {
		if i == 0 && strings.HasPrefix(cl, "cli: ") {
			footer = append(footer, st.detailLabel.Render("cli: ")+st.toastCLI.Render(strings.TrimPrefix(cl, "cli: ")))
		} else {
			footer = append(footer, st.toastCLI.Render(cl))
		}
	}

	bodyH := maxInt(4, height-len(header)-len(footer))

	completed := make([]string, 0, w.stepIdx)
	for i := 0; i < w.stepIdx && i < len(w.steps); i++ {
		step := w.steps[i]
		lbl := fmt.Sprintf("%-11s", w.stepTitle(step))
		val := truncateText(w.chosenValue(step), maxInt(8, width-16))
		completed = append(completed, " "+st.stepDone.Render("✓")+"  "+st.rowMuted.Render(lbl)+" "+st.detailValue.Render(val))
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

	upcomingCount := maxInt(0, len(w.steps)-w.stepIdx-1)
	if curStep == stepIssue {
		active = append(active, w.renderIssueStep(st, width, maxInt(6, bodyH-len(completed)-len(active)-upcomingCount))...)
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
			num := " "
			if i < 9 {
				num = fmt.Sprintf("%d", i+1)
			}
			line := fmt.Sprintf("[%s] %s", num, opt.Label)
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
		active = append(active, "   "+st.errorLine.Render(truncateText("no installed harness - open settings (,) > harnesses", maxInt(10, width-3))))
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
