package tui

import (
	"context"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/model"
)

type wizardStep int

const (
	stepIssue wizardStep = iota
	stepTask
	stepDesignHook
	stepHarness
	stepModel
	stepEffort
	stepSubagents
	stepTargetHost
	stepPriority
	stepDelivery
)

const customModelOption = "__custom_model__"

type wizardOption struct {
	Value       string
	Label       string
	Description string
}

type wizardModelsLoadedMsg struct {
	harness string
	models  []string
}

type dispatchWizard struct {
	cfg        *config.Config
	harnesses  []harness.HarnessInfo
	hosts      []model.HostMetrics
	harnessReg *harness.Registry

	steps   []wizardStep
	stepIdx int
	cursor  int

	modelOptions []string
	loadingModel bool

	editingCustomModel bool
	customModelInput   textinput.Model
	customModelErr     string

	editingSubagentNote bool
	noteInput           textinput.Model

	req          model.DispatchRequest
	issue        model.Issue
	issues       []model.Issue
	issueDetail  *model.IssueDetail
	issueDetails map[string]*model.IssueDetail
	issueScroll  int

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
	noteIn := newFormInput("optional note (enter to skip/continue)", 300, 36)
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
		cfg:              cfg,
		harnesses:        harnesses,
		hosts:            hosts,
		harnessReg:       harnessReg,
		steps:            stepsForTask(model.TaskDesignImplement),
		stepIdx:          0,
		cursor:           0,
		customModelInput: customIn,
		noteInput:        noteIn,
		issue:            primary,
		issues:           cloneIssues(selected),
		issueDetails:     make(map[string]*model.IssueDetail),
		req:              req,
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
		stepHarness,
		stepModel,
		stepEffort,
		stepSubagents,
		stepTargetHost,
		stepPriority,
	)
	if task == model.TaskImplement || task == model.TaskDesignImplement {
		steps = append(steps, stepDelivery)
	}
	return steps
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
		return "design/plan"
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
	case stepDelivery:
		return "delivery"
	default:
		return "dispatch"
	}
}

func (w *dispatchWizard) chosenValue(step wizardStep) string {
	switch step {
	case stepIssue:
		return w.issueDraft().Title
	case stepTask:
		return string(w.req.Task)
	case stepDesignHook:
		return w.req.DesignHook
	case stepHarness:
		return w.req.Harness
	case stepModel:
		if strings.TrimSpace(w.req.Model) == "" {
			return "default"
		}
		return w.req.Model
	case stepEffort:
		return w.req.Effort
	case stepSubagents:
		if w.req.Subagents == "" {
			return string(model.SubagentsNone)
		}
		if strings.TrimSpace(w.req.SubagentsNote) != "" {
			return string(w.req.Subagents) + " · " + w.req.SubagentsNote
		}
		return string(w.req.Subagents)
	case stepTargetHost:
		if w.req.TargetHost == "" {
			return "auto"
		}
		return w.req.TargetHost
	case stepPriority:
		if w.req.Priority == "" {
			return model.PriorityNormal.Badge()
		}
		return w.req.Priority.Badge() + " " + string(w.req.Priority)
	case stepDelivery:
		return w.req.DeliveryMethod
	default:
		return ""
	}
}

func (w *dispatchWizard) optionsForStep(step wizardStep) []wizardOption {
	switch step {
	case stepTask:
		return []wizardOption{
			{Value: string(model.TaskDesign), Label: "Design", Description: "Design or plan first"},
			{Value: string(model.TaskImplement), Label: "Implement", Description: "Implement in worktree"},
			{Value: string(model.TaskDesignImplement), Label: "Design + Implement", Description: "Design, implement, deliver"},
		}
	case stepDesignHook:
		if w.cfg != nil && len(w.cfg.Hooks.Design) > 0 {
			out := make([]wizardOption, 0, len(w.cfg.Hooks.Design))
			for _, h := range w.cfg.Hooks.Design {
				label := h.Label
				if label == "" {
					label = h.Name
				}
				out = append(out, wizardOption{
					Value:       h.Name,
					Label:       label,
					Description: h.Description,
				})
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
			if !h.Enabled {
				continue
			}
			badge := "not installed"
			if h.Installed {
				badge = "installed"
			}
			desc := ""
			if h.Adapter != "" && h.Adapter != h.Name {
				desc = h.Adapter
			}
			out = append(out, wizardOption{
				Value:       h.Name,
				Label:       fmt.Sprintf("%s [%s]", h.Name, badge),
				Description: desc,
			})
		}
		if len(out) == 0 {
			for _, h := range w.harnesses {
				badge := "not installed"
				if h.Installed {
					badge = "installed"
				}
				out = append(out, wizardOption{
					Value: h.Name,
					Label: fmt.Sprintf("%s [%s]", h.Name, badge),
				})
			}
		}
		if len(out) == 0 {
			out = append(out, wizardOption{Value: "claude", Label: "claude"})
		}
		return out
	case stepModel:
		out := make([]wizardOption, 0, len(w.modelOptions)+2)
		out = append(out, wizardOption{
			Value:       "",
			Label:       "default",
			Description: "use harness default - omits --model",
		})
		for _, m := range w.modelOptions {
			out = append(out, wizardOption{Value: m, Label: m})
		}
		out = append(out, wizardOption{
			Value:       customModelOption,
			Label:       "Custom model...",
			Description: "enter any model ID",
		})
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
			{Value: string(model.SubagentsNone), Label: "0 (none)", Description: "Single agent"},
			{Value: string(model.SubagentsSmall), Label: "2-5", Description: "Small team"},
			{Value: string(model.SubagentsMedium), Label: "5-10", Description: "Medium fan-out"},
			{Value: string(model.SubagentsLarge), Label: "10+", Description: "Large workflow"},
		}
	case stepTargetHost:
		out := []wizardOption{
			{Value: "auto", Label: "auto (best free host)", Description: "Scheduler selects best host"},
		}
		for _, h := range w.hosts {
			alias := h.Alias
			if alias == "" {
				alias = h.Host
			}
			verdict := h.Verdict
			if verdict == "" {
				verdict = "unknown"
			}
			detail := fmt.Sprintf("%s CPU %.0f%% MEM %.0f%% %dr", verdict, h.CPUPct, h.MemPct, h.ActiveRuns)
			out = append(out, wizardOption{
				Value:       alias,
				Label:       fmt.Sprintf("%s (%s)", alias, detail),
				Description: h.Reason,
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
	case stepDelivery:
		if w.cfg != nil && len(w.cfg.Hooks.Delivery) > 0 {
			out := make([]wizardOption, 0, len(w.cfg.Hooks.Delivery))
			for _, h := range w.cfg.Hooks.Delivery {
				label := h.Label
				if label == "" {
					label = h.Name
				}
				out = append(out, wizardOption{
					Value:       h.Name,
					Label:       label,
					Description: h.Description,
				})
			}
			return out
		}
		return []wizardOption{
			{Value: "adversarial", Label: "Adversarial Review (no-mistakes)"},
			{Value: "human-review", Label: "Human Review (Open PR)"},
			{Value: "direct-pr", Label: "Direct PR (merge when CI passes)"},
		}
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
	w.editingSubagentNote = false
	w.noteInput.Blur()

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
	case stepDelivery:
		desired = w.req.DeliveryMethod
		if desired == "" && w.cfg != nil {
			desired = w.cfg.Hooks.DefaultDelivery
		}
	}
	for i, opt := range opts {
		if opt.Value == desired {
			w.cursor = i
			return
		}
	}
	w.cursor = 0
}

func (w *dispatchWizard) handleModelsLoaded(msg wizardModelsLoadedMsg) {
	if msg.harness != w.req.Harness {
		return
	}
	prevVal := ""
	wasCustom := false
	if w.currentStep() == stepModel {
		opts := w.optionsForStep(stepModel)
		if w.cursor >= 0 && w.cursor < len(opts) {
			prevVal = opts[w.cursor].Value
			wasCustom = prevVal == customModelOption
		}
	}
	w.modelOptions = filterModelList(msg.models)
	w.loadingModel = false
	if w.currentStep() == stepModel && !w.editingCustomModel {
		opts := w.optionsForStep(stepModel)
		if wasCustom {
			w.cursor = len(opts) - 1
			return
		}
		for i, opt := range opts {
			if opt.Value == prevVal {
				w.cursor = i
				return
			}
		}
		w.syncCursorForCurrentStep()
	}
}

func (w *dispatchWizard) resolvedURL() string {
	if w.issueDetail != nil && strings.TrimSpace(w.issueDetail.URL) != "" {
		return strings.TrimSpace(w.issueDetail.URL)
	}
	return strings.TrimSpace(w.issue.URL)
}

func (w *dispatchWizard) update(msg tea.Msg) (done bool, cancelled bool, req model.DispatchRequest, cmd tea.Cmd) {
	if loaded, ok := msg.(wizardModelsLoadedMsg); ok {
		w.handleModelsLoaded(loaded)
		return false, false, model.DispatchRequest{}, nil
	}
	if w.currentStep() == stepIssue {
		return w.updateIssueStep(msg)
	}

	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		if w.editingCustomModel {
			var tiCmd tea.Cmd
			w.customModelInput, tiCmd = w.customModelInput.Update(msg)
			return false, false, model.DispatchRequest{}, tiCmd
		}
		if w.editingSubagentNote {
			var tiCmd tea.Cmd
			w.noteInput, tiCmd = w.noteInput.Update(msg)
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

	if w.editingSubagentNote {
		switch keyMsg.String() {
		case "esc":
			w.editingSubagentNote = false
			w.noteInput.Blur()
			return false, false, model.DispatchRequest{}, nil
		case "enter":
			w.req.SubagentsNote = strings.TrimSpace(w.noteInput.Value())
			w.editingSubagentNote = false
			w.noteInput.Blur()
			return w.advance()
		default:
			var tiCmd tea.Cmd
			w.noteInput, tiCmd = w.noteInput.Update(keyMsg)
			return false, false, model.DispatchRequest{}, tiCmd
		}
	}

	step := w.currentStep()
	opts := w.optionsForStep(step)
	if handleListNavKey(keyMsg.String(), &w.cursor, len(opts)) {
		return false, false, model.DispatchRequest{}, nil
	}

	switch keyMsg.String() {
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
		w.steps = w.stepsForTask(w.req.Task)
		if w.req.Task == model.TaskImplement {
			w.req.DesignHook = ""
		}
		if w.req.Task == model.TaskDesign {
			w.req.DeliveryMethod = ""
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
		w.modelOptions = nil
		if info, ok := w.selectedHarnessInfo(); ok {
			w.modelOptions = filterModelList(info.Models)
		}
		if w.harnessReg != nil {
			w.loadingModel = true
			reg := w.harnessReg
			hName := opt.Value
			nextCmd = func() tea.Msg {
				discovered := reg.DiscoverModels(context.Background(), hName)
				return wizardModelsLoadedMsg{harness: hName, models: discovered}
			}
		}
	case stepModel:
		if opt.Value == customModelOption {
			w.editingCustomModel = true
			w.customModelErr = ""
			w.customModelInput.Focus()
			return false, false, model.DispatchRequest{}, textinput.Blink
		}
		w.req.Model = opt.Value
	case stepEffort:
		w.req.Effort = opt.Value
	case stepSubagents:
		w.req.Subagents = model.SubagentTier(opt.Value)
		if w.req.Subagents == model.SubagentsNone {
			w.req.SubagentsNote = ""
		} else {
			w.editingSubagentNote = true
			w.noteInput.SetValue(w.req.SubagentsNote)
			w.noteInput.Focus()
			return false, false, model.DispatchRequest{}, textinput.Blink
		}
	case stepTargetHost:
		w.req.TargetHost = opt.Value
	case stepPriority:
		w.req.Priority = model.Priority(opt.Value)
	case stepDelivery:
		w.req.DeliveryMethod = opt.Value
	}

	done, cancelled, req, advCmd := w.advance()
	return done, cancelled, req, tea.Batch(nextCmd, advCmd)
}

func (w *dispatchWizard) advance() (done bool, cancelled bool, req model.DispatchRequest, cmd tea.Cmd) {
	if w.stepIdx+1 >= len(w.steps) {
		return true, false, w.req, nil
	}
	w.stepIdx++
	w.syncCursorForCurrentStep()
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
		case stepHarness:
			req.Harness = w.req.Harness
		case stepModel:
			req.Model = w.req.Model
		case stepEffort:
			req.Effort = w.req.Effort
		case stepSubagents:
			req.Subagents = w.req.Subagents
			req.SubagentsNote = w.req.SubagentsNote
		case stepTargetHost:
			req.TargetHost = w.req.TargetHost
		case stepPriority:
			req.Priority = w.req.Priority
		case stepDelivery:
			req.DeliveryMethod = w.req.DeliveryMethod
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
		if w.editingSubagentNote {
			req.Subagents = w.req.Subagents
			req.SubagentsNote = strings.TrimSpace(w.noteInput.Value())
		} else {
			req.Subagents = model.SubagentTier(curOpt.Value)
		}
	case stepTargetHost:
		req.TargetHost = curOpt.Value
	case stepPriority:
		req.Priority = model.Priority(curOpt.Value)
	case stepDelivery:
		req.DeliveryMethod = curOpt.Value
	}
	return req
}

func (w *dispatchWizard) footerHint() string {
	switch {
	case w.currentStep() == stepIssue && w.bodyFocus:
		return "Enter continue · Shift+Enter/Ctrl+J newline · Tab title · Esc cancel"
	case w.currentStep() == stepIssue:
		return "type a title · Enter/Tab description · Esc cancel"
	case w.editingCustomModel:
		return "type model id · Enter confirm · Esc back"
	case w.editingSubagentNote:
		return "type optional note · Enter skip/continue · Esc back"
	}
	hint := "j/k move · Enter/e/1-9 confirm · q/Esc prev step · J/K scroll issue"
	if w.stepIdx == 0 {
		hint = "j/k move · Enter/e/1-9 confirm · J/K scroll issue"
	}
	if w.resolvedURL() != "" {
		hint += " · o open link"
	}
	if w.stepIdx == 0 {
		hint += " · Esc cancel"
	}
	return hint
}

func (w *dispatchWizard) renderMainWorkspace(st styles, mainWidth int, mainHeight int, spinnerFrame string) []string {
	if mainWidth < 36 {
		mainWidth = 36
	}
	if mainHeight < 10 {
		mainHeight = 10
	}

	showContext := mainWidth >= 72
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
	issueLines := w.contextLines(st, contextW)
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
	headerPlain := formatWizardHeader(w)

	header := []string{
		st.paneTitleAct.Render(truncateText(headerPlain, width)),
		st.dividerActive.Render(strings.Repeat("─", width)),
	}

	cliStr := formatDispatchCLI(w.previewRequest())
	cliWrapped := wrapText("cli: "+cliStr, width)
	if len(cliWrapped) > 3 {
		cliWrapped = cliWrapped[:3]
		cliWrapped[2] = truncateText(cliWrapped[2], width)
	}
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
	body := make([]string, 0, bodyH+8)

	for i := 0; i < w.stepIdx && i < len(w.steps); i++ {
		step := w.steps[i]
		lbl := fmt.Sprintf("%-11s", w.stepTitle(step))
		val := truncateText(w.chosenValue(step), maxInt(8, width-16))
		body = append(body, " "+st.stepDone.Render("✓")+"  "+st.rowMuted.Render(lbl)+" "+st.detailValue.Render(val))
	}

	curStep := w.currentStep()
	curTitle := " ▾  " + w.stepTitle(curStep)
	if curStep == stepModel && w.loadingModel {
		frame := strings.TrimSpace(spinnerFrame)
		if frame == "" {
			frame = "⠋"
		}
		curTitle += "  " + frame + " discovering"
	}
	body = append(body, st.stepCurrent.Render(truncateText(curTitle, width)))

	upcomingCount := maxInt(0, len(w.steps)-w.stepIdx-1)
	if curStep == stepIssue {
		body = append(body, w.renderIssueStep(st, width, maxInt(6, bodyH-len(body)-upcomingCount))...)
	}
	opts := w.optionsForStep(curStep)
	inlineReserve := 0
	if (curStep == stepModel && w.editingCustomModel) || (curStep == stepSubagents && w.editingSubagentNote) {
		inlineReserve = 4
	}
	listBudget := maxInt(2, bodyH-len(body)-upcomingCount-inlineReserve)
	offset := clampScrollWindow(w.cursor, 0, len(opts), listBudget)
	end := minInt(len(opts), offset+listBudget)

	for i := offset; i < end; i++ {
		opt := opts[i]
		num := " "
		if i < 9 {
			num = fmt.Sprintf("%d", i+1)
		}
		line := fmt.Sprintf("[%s] %s", num, opt.Label)
		if opt.Description != "" && curStep != stepTargetHost {
			candidate := line + " · " + opt.Description
			if len([]rune(candidate)) <= width-6 {
				line = candidate
			} else if width >= 40 {
				line = truncateText(candidate, width-6)
			}
		}
		if i == w.cursor {
			body = append(body, "   "+st.rowSelected.Width(maxInt(10, width-3)).MaxHeight(1).Render(truncateText("▸ "+line, maxInt(10, width-3))))
		} else {
			body = append(body, "   "+st.rowNormal.MaxHeight(1).Render(truncateText("  "+line, maxInt(10, width-3))))
		}
	}

	if curStep == stepModel && w.editingCustomModel {
		body = append(body,
			"",
			"   "+st.stepCurrent.Render("custom model id"),
			"   "+renderPaneFormField(st, &w.customModelInput, maxInt(16, width-4), true),
		)
		if w.customModelErr != "" {
			body = append(body, "   "+st.errorLine.Render(truncateText(w.customModelErr, maxInt(10, width-3))))
		}
	}

	if curStep == stepSubagents && w.editingSubagentNote {
		body = append(body,
			"",
			"   "+st.stepCurrent.Render("sub-agent note (optional)"),
			"   "+renderPaneFormField(st, &w.noteInput, maxInt(16, width-4), true),
		)
	}

	for i := w.stepIdx + 1; i < len(w.steps); i++ {
		body = append(body, " "+st.stepPending.Render("·  "+w.stepTitle(w.steps[i])))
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
	if req.SubagentsNote != "" {
		parts = append(parts, "--subagents-note", cliQuote(req.SubagentsNote))
	}
	if req.TargetHost != "" {
		parts = append(parts, "--host", cliQuote(req.TargetHost))
	}
	if req.Priority != "" {
		parts = append(parts, "--priority", cliQuote(string(req.Priority)))
	}
	if req.DeliveryMethod != "" {
		parts = append(parts, "--delivery", cliQuote(req.DeliveryMethod))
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
