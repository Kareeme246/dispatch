package tui

import (
	"context"
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type wizardStep int

const (
	stepTask wizardStep = iota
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

type wizardOptionHit struct {
	idx    int
	y      int
	startX int
	endX   int
}

type wizardColHit struct {
	stepIdx int
	startX  int
	endX    int
	topY    int
	bottomY int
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

	req   model.DispatchRequest
	issue model.Issue

	optionHits []wizardOptionHit
	colHits    []wizardColHit
}

func newDispatchWizard(
	cfg *config.Config,
	project model.Project,
	issue model.Issue,
	harnesses []harness.HarnessInfo,
	hosts []model.HostMetrics,
	harnessReg *harness.Registry,
) *dispatchWizard {
	noteIn := textinput.New()
	noteIn.Placeholder = "Optional note (Enter to skip/continue)"
	noteIn.CharLimit = 300
	noteIn.Width = 36

	customIn := textinput.New()
	customIn.Placeholder = "Enter model ID..."
	customIn.CharLimit = 128
	customIn.Width = 36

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
		issue:            issue,
		req: model.DispatchRequest{
			Project:    project.Name,
			Source:     issue.Source,
			IssueID:    issue.ID,
			IssueTitle: issue.Title,
			TargetHost: "auto",
			Priority:   model.PriorityNormal,
			Subagents:  model.SubagentsNone,
		},
	}
	w.syncCursorForCurrentStep()
	return w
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
		return stepTask
	}
	return w.steps[w.stepIdx]
}

func (w *dispatchWizard) stepTitle(step wizardStep) string {
	switch step {
	case stepTask:
		return "Task"
	case stepDesignHook:
		return "Design/Plan"
	case stepHarness:
		return "Harness"
	case stepModel:
		return "Model"
	case stepEffort:
		return "Effort"
	case stepSubagents:
		return "Sub-agents"
	case stepTargetHost:
		return "Host"
	case stepPriority:
		return "Priority"
	case stepDelivery:
		return "Delivery"
	default:
		return "Dispatch"
	}
}

func (w *dispatchWizard) chosenValue(step wizardStep) string {
	switch step {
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

func (w *dispatchWizard) update(msg tea.Msg) (done bool, cancelled bool, req model.DispatchRequest, cmd tea.Cmd) {
	if loaded, ok := msg.(wizardModelsLoadedMsg); ok {
		w.handleModelsLoaded(loaded)
		return false, false, model.DispatchRequest{}, nil
	}

	if mouseMsg, ok := msg.(tea.MouseMsg); ok {
		return w.handleMouse(mouseMsg)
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
	switch keyMsg.String() {
	case "esc":
		return false, true, model.DispatchRequest{}, nil
	case "h", "left", "backspace":
		if w.stepIdx > 0 {
			w.stepIdx--
			w.syncCursorForCurrentStep()
		}
		return false, false, model.DispatchRequest{}, nil
	case "j", "down":
		if w.cursor < len(opts)-1 {
			w.cursor++
		}
		return false, false, model.DispatchRequest{}, nil
	case "k", "up":
		if w.cursor > 0 {
			w.cursor--
		}
		return false, false, model.DispatchRequest{}, nil
	case "g":
		w.cursor = 0
		return false, false, model.DispatchRequest{}, nil
	case "G":
		if len(opts) > 0 {
			w.cursor = len(opts) - 1
		}
		return false, false, model.DispatchRequest{}, nil
	case "enter", "l", "right":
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

func (w *dispatchWizard) handleMouse(msg tea.MouseMsg) (done bool, cancelled bool, req model.DispatchRequest, cmd tea.Cmd) {
	if w.editingCustomModel || w.editingSubagentNote {
		return false, false, model.DispatchRequest{}, nil
	}
	opts := w.optionsForStep(w.currentStep())
	switch {
	case msg.Button == tea.MouseButtonWheelUp:
		if w.cursor > 0 {
			w.cursor--
		}
		return false, false, model.DispatchRequest{}, nil
	case msg.Button == tea.MouseButtonWheelDown:
		if w.cursor < len(opts)-1 {
			w.cursor++
		}
		return false, false, model.DispatchRequest{}, nil
	case msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft:
		for _, hit := range w.optionHits {
			if msg.Y == hit.y && msg.X >= hit.startX && msg.X <= hit.endX {
				if hit.idx >= 0 && hit.idx < len(opts) {
					w.cursor = hit.idx
					return w.selectOption(opts[hit.idx])
				}
			}
		}
		for _, ch := range w.colHits {
			if ch.stepIdx < w.stepIdx && msg.X >= ch.startX && msg.X <= ch.endX && msg.Y >= ch.topY && msg.Y <= ch.bottomY {
				w.stepIdx = ch.stepIdx
				w.syncCursorForCurrentStep()
				return false, false, model.DispatchRequest{}, nil
			}
		}
	}
	return false, false, model.DispatchRequest{}, nil
}

func (w *dispatchWizard) selectOption(opt wizardOption) (done bool, cancelled bool, req model.DispatchRequest, cmd tea.Cmd) {
	step := w.currentStep()
	var nextCmd tea.Cmd
	switch step {
	case stepTask:
		w.req.Task = model.TaskType(opt.Value)
		w.steps = stepsForTask(w.req.Task)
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

func (w *dispatchWizard) view(st styles, width int, height int, spinnerFrame string) string {
	if width < 60 {
		width = 120
	}
	if height < 14 {
		height = 36
	}
	padX := 2
	innerW := maxInt(44, width-padX*2)

	badge := formatIssueBadge(w.issue.Source, w.issue.ID)
	projSuffix := ""
	if w.req.Project != "" {
		projSuffix = "  (" + w.req.Project + ")"
	}
	headerPlain := fmt.Sprintf("Dispatch %s · %s", badge, w.issue.Title)
	titleBudget := maxInt(16, innerW-len([]rune(projSuffix)))
	headerLine := st.modalTitle.Render(truncateText(headerPlain, titleBudget)) + st.modalSubtitle.Render(projSuffix)

	summaryLines := w.renderTopChainSummary(st, innerW)
	topDivider := st.dividerMuted.Render(strings.Repeat("─", innerW))

	cliStr := formatDispatchCLI(w.previewRequest())
	cliWrapped := wrapText("CLI: "+cliStr, innerW)
	if len(cliWrapped) > 2 {
		cliWrapped = cliWrapped[:2]
		cliWrapped[1] = truncateText(cliWrapped[1], innerW)
	}
	cliLines := make([]string, 0, len(cliWrapped))
	for i, cl := range cliWrapped {
		if i == 0 && strings.HasPrefix(cl, "CLI: ") {
			cliLines = append(cliLines, st.detailLabel.Render("CLI: ")+st.toastCLI.Render(strings.TrimPrefix(cl, "CLI: ")))
		} else {
			cliLines = append(cliLines, st.toastCLI.Render(cl))
		}
	}

	var hintText string
	switch {
	case w.editingCustomModel:
		hintText = "Type model ID · Enter confirm · Esc back to model list"
	case w.editingSubagentNote:
		hintText = "Type optional sub-agent note · Enter skip/continue · Esc back to tier list"
	case w.stepIdx == 0:
		hintText = "j/k move · Enter/1-9/l confirm · Esc cancel"
	default:
		hintText = "j/k move · Enter/1-9/l confirm · h/Bksp back · Esc cancel"
	}
	hintLine := st.modalHint.Render(truncateText(hintText, innerW))
	bottomDivider := st.dividerMuted.Render(strings.Repeat("─", innerW))

	topHeight := 1 + len(summaryLines) + 1
	bottomHeight := 1 + len(cliLines) + 1
	bodyH := maxInt(6, height-topHeight-bottomHeight-1)

	chainStartY := topHeight + 1
	chainBlock := w.renderHorizontalChain(st, innerW, bodyH, padX, chainStartY, spinnerFrame)

	allSections := make([]string, 0, topHeight+bottomHeight+4)
	allSections = append(allSections, indentLine(headerLine, padX))
	for _, sl := range summaryLines {
		allSections = append(allSections, indentLine(sl, padX))
	}
	allSections = append(allSections, indentLine(topDivider, padX), "")
	for _, cl := range strings.Split(chainBlock, "\n") {
		allSections = append(allSections, indentLine(cl, padX))
	}
	allSections = append(allSections, indentLine(bottomDivider, padX))
	for _, cl := range cliLines {
		allSections = append(allSections, indentLine(cl, padX))
	}
	allSections = append(allSections, indentLine(hintLine, padX))

	return strings.Join(allSections, "\n")
}

func (w *dispatchWizard) renderTopChainSummary(st styles, maxWidth int) []string {
	type chip struct {
		plain  string
		styled string
		done   bool
	}
	chips := make([]chip, 0, len(w.steps))
	for i, step := range w.steps {
		title := w.stepTitle(step)
		switch {
		case i < w.stepIdx:
			val := w.chosenValue(step)
			p := fmt.Sprintf("[✓ %s: %s]", title, val)
			chips = append(chips, chip{plain: p, styled: st.stepDone.Render(p), done: true})
		case i == w.stepIdx:
			p := fmt.Sprintf("[▸ %s]", title)
			chips = append(chips, chip{plain: p, styled: st.stepCurrent.Render(p), done: false})
		default:
			p := fmt.Sprintf("[%s]", title)
			chips = append(chips, chip{plain: p, styled: st.stepPending.Render(p), done: false})
		}
	}

	var lines []string
	curStyled := ""
	curLen := 0
	for i, c := range chips {
		sepPlain := ""
		sepStyled := ""
		if curLen > 0 {
			sepPlain = " → "
			if i > 0 && chips[i-1].done {
				sepStyled = st.chainArrowDone.Render(" → ")
			} else {
				sepStyled = st.chainArrowMuted.Render(" → ")
			}
		}
		cLen := len([]rune(c.plain))
		if curLen > 0 && curLen+len([]rune(sepPlain))+cLen > maxWidth {
			lines = append(lines, curStyled)
			curStyled = c.styled
			curLen = cLen
			continue
		}
		curStyled += sepStyled + c.styled
		curLen += len([]rune(sepPlain)) + cLen
	}
	if curStyled != "" {
		lines = append(lines, curStyled)
	}
	if len(lines) == 0 {
		return []string{""}
	}
	return lines
}

func (w *dispatchWizard) computeVisibleColumns(availW int) (startCol int, endCol int, widths map[int]int) {
	n := len(w.steps)
	if n == 0 {
		return 0, -1, nil
	}
	const arrowW = 3
	doneMinW := 18
	nextMinW := 15
	activeMinW := minInt(44, maxInt(28, availW/2))
	if availW < activeMinW {
		activeMinW = availW
	}

	startCol = w.stepIdx
	endCol = w.stepIdx
	used := activeMinW

	if endCol+1 < n && used+arrowW+nextMinW <= availW {
		endCol++
		used += arrowW + nextMinW
	}
	for startCol > 0 && used+arrowW+doneMinW <= availW {
		startCol--
		used += arrowW + doneMinW
	}
	for endCol+1 < n && used+arrowW+nextMinW <= availW {
		endCol++
		used += arrowW + nextMinW
	}

	widths = make(map[int]int, endCol-startCol+1)
	for i := startCol; i <= endCol; i++ {
		switch {
		case i == w.stepIdx:
			widths[i] = activeMinW
		case i < w.stepIdx:
			widths[i] = doneMinW
		default:
			widths[i] = nextMinW
		}
	}

	extra := availW - used
	if extra > 0 {
		activeBoost := minInt(extra, maxInt(0, 56-widths[w.stepIdx]))
		widths[w.stepIdx] += activeBoost
		extra -= activeBoost
	}
	if extra > 0 {
		for i := startCol; i <= endCol && extra > 0; i++ {
			if i == w.stepIdx {
				continue
			}
			capW := 24
			if i > w.stepIdx {
				capW = 20
			}
			add := minInt(extra, maxInt(0, capW-widths[i]))
			widths[i] += add
			extra -= add
		}
	}
	return startCol, endCol, widths
}

func (w *dispatchWizard) renderHorizontalChain(st styles, availW int, bodyH int, baseX int, startY int, spinnerFrame string) string {
	w.optionHits = nil
	w.colHits = nil

	startCol, endCol, colWidths := w.computeVisibleColumns(availW)
	if endCol < startCol {
		return ""
	}

	blocks := make([]string, 0, (endCol-startCol+1)*2)
	curX := baseX

	for i := startCol; i <= endCol; i++ {
		colW := colWidths[i]
		step := w.steps[i]
		w.colHits = append(w.colHits, wizardColHit{
			stepIdx: i,
			startX:  curX,
			endX:    curX + colW - 1,
			topY:    startY,
			bottomY: startY + bodyH - 1,
		})

		var colBlock string
		switch {
		case i < w.stepIdx:
			colBlock = w.renderCompletedColumn(st, step, colW, bodyH)
		case i == w.stepIdx:
			colBlock = w.renderActiveColumn(st, step, colW, bodyH, curX, startY, spinnerFrame)
		default:
			colBlock = w.renderUpcomingColumn(st, step, colW, bodyH)
		}
		blocks = append(blocks, colBlock)
		curX += colW

		if i < endCol {
			arrowStyle := st.chainArrowMuted
			if i < w.stepIdx {
				arrowStyle = st.chainArrowDone
			}
			arrowLines := make([]string, bodyH)
			arrowLines[0] = arrowStyle.Render(" → ")
			for r := 1; r < bodyH; r++ {
				arrowLines[r] = "   "
			}
			blocks = append(blocks, strings.Join(arrowLines, "\n"))
			curX += 3
		}
	}

	return lipgloss.JoinHorizontal(lipgloss.Top, blocks...)
}

func (w *dispatchWizard) renderCompletedColumn(st styles, step wizardStep, colW int, bodyH int) string {
	lines := make([]string, 0, bodyH)
	title := truncateText("✓ "+w.stepTitle(step), colW)
	lines = append(lines, st.stepDone.Bold(true).Render(padRightPlain(title, colW)))
	lines = append(lines, st.dividerMuted.Render(strings.Repeat("─", colW)))

	val := w.chosenValue(step)
	for idx, wl := range wrapText(val, maxInt(4, colW-2)) {
		prefix := "✓ "
		if idx > 0 {
			prefix = "  "
		}
		lines = append(lines, st.stepDone.Render(padRightPlain(prefix+wl, colW)))
	}
	if step == stepSubagents && strings.TrimSpace(w.req.SubagentsNote) != "" {
		lines = append(lines, "")
		for _, nl := range wrapText(w.req.SubagentsNote, colW) {
			lines = append(lines, st.rowMuted.Render(padRightPlain(nl, colW)))
		}
	}

	for len(lines) < bodyH {
		lines = append(lines, strings.Repeat(" ", colW))
	}
	return lipgloss.NewStyle().Width(colW).Render(strings.Join(lines[:bodyH], "\n"))
}

func (w *dispatchWizard) renderActiveColumn(st styles, step wizardStep, colW int, bodyH int, colX int, startY int, spinnerFrame string) string {
	lines := make([]string, 0, bodyH)
	headerText := "▸ " + w.stepTitle(step)
	if step == stepModel && w.loadingModel {
		frame := strings.TrimSpace(spinnerFrame)
		if frame == "" {
			frame = "⠋"
		}
		headerText += "  " + frame + " discovering"
	}
	lines = append(lines, st.stepCurrent.Render(truncateText(headerText, colW)))
	lines = append(lines, st.dividerActive.Render(strings.Repeat("─", colW)))

	opts := w.optionsForStep(step)
	inlineReserve := 0
	if (step == stepModel && w.editingCustomModel) || (step == stepSubagents && w.editingSubagentNote) {
		inlineReserve = 5
	}
	listBudget := maxInt(1, bodyH-2-inlineReserve)
	offset := adjustOffset(w.cursor, 0, listBudget, len(opts))
	end := minInt(len(opts), offset+listBudget)

	for i := offset; i < end; i++ {
		opt := opts[i]
		num := " "
		if i < 9 {
			num = fmt.Sprintf("%d", i+1)
		}
		line := fmt.Sprintf("[%s] %s", num, opt.Label)
		if opt.Description != "" && step != stepTargetHost {
			candidate := line + "  - " + opt.Description
			if len([]rune(candidate)) <= colW-2 {
				line = candidate
			} else if colW >= 34 {
				line = truncateText(candidate, colW-2)
			}
		}
		line = truncateText(line, maxInt(4, colW-2))

		rowY := startY + len(lines)
		w.optionHits = append(w.optionHits, wizardOptionHit{
			idx:    i,
			y:      rowY,
			startX: colX,
			endX:   colX + colW - 1,
		})

		if i == w.cursor {
			lines = append(lines, st.rowSelected.Width(colW).Render("▸ "+line))
		} else {
			lines = append(lines, st.rowNormal.Render(padRightPlain("  "+line, colW)))
		}
	}

	if step == stepModel && w.editingCustomModel {
		w.customModelInput.Width = maxInt(12, colW-4)
		lines = append(lines,
			"",
			st.stepCurrent.Render(truncateText("Custom model ID:", colW)),
			w.customModelInput.View(),
		)
		if w.customModelErr != "" {
			lines = append(lines, st.modalErr.Render(truncateText(w.customModelErr, colW)))
		} else {
			lines = append(lines, st.modalHint.Render(truncateText("Enter confirm · Esc back", colW)))
		}
	}

	if step == stepSubagents && w.editingSubagentNote {
		w.noteInput.Width = maxInt(12, colW-4)
		lines = append(lines,
			"",
			st.stepCurrent.Render(truncateText("Sub-agent note (optional):", colW)),
			w.noteInput.View(),
			st.modalHint.Render(truncateText("Enter skip/continue · Esc back", colW)),
		)
	}

	for len(lines) < bodyH {
		lines = append(lines, strings.Repeat(" ", colW))
	}
	return lipgloss.NewStyle().Width(colW).Render(strings.Join(lines[:bodyH], "\n"))
}

func (w *dispatchWizard) renderUpcomingColumn(st styles, step wizardStep, colW int, bodyH int) string {
	lines := make([]string, 0, bodyH)
	title := truncateText(w.stepTitle(step), colW)
	lines = append(lines, st.stepPending.Render(padRightPlain(title, colW)))
	lines = append(lines, st.dividerMuted.Render(strings.Repeat("─", colW)))

	opts := w.optionsForStep(step)
	limit := minInt(len(opts), maxInt(0, bodyH-2))
	if limit > 5 {
		limit = 5
	}
	for i := 0; i < limit; i++ {
		lbl := truncateText("· "+opts[i].Label, colW)
		lines = append(lines, st.stepPending.Render(padRightPlain(lbl, colW)))
	}

	for len(lines) < bodyH {
		lines = append(lines, strings.Repeat(" ", colW))
	}
	return lipgloss.NewStyle().Width(colW).Render(strings.Join(lines[:bodyH], "\n"))
}

func indentLine(line string, spaces int) string {
	if spaces <= 0 {
		return line
	}
	return strings.Repeat(" ", spaces) + line
}

func padRightPlain(s string, width int) string {
	runes := []rune(s)
	if len(runes) >= width {
		return string(runes[:width])
	}
	return s + strings.Repeat(" ", width-len(runes))
}

func formatDispatchCLI(req model.DispatchRequest) string {
	parts := []string{"dispatch", "run", "start"}
	if req.Project != "" {
		parts = append(parts, "--project", cliQuote(req.Project))
	}
	if req.Source != "" {
		parts = append(parts, "--source", cliQuote(req.Source))
	}
	if req.IssueID != "" {
		parts = append(parts, "--issue", cliQuote(req.IssueID))
	}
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
	if !strings.ContainsAny(s, " \t\n\"'\\") {
		return s
	}
	return fmt.Sprintf("%q", s)
}
