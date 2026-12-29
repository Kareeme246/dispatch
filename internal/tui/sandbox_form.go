package tui

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	sandboxFieldProvider = iota
	sandboxFieldMemory
	sandboxFieldCPUs
	sandboxFieldMaxVMs
	sandboxFieldTartBase
	sandboxFieldAllowHosts
	sandboxFieldCount
)

var tartMaxVMChoices = []struct {
	label string
	value int
}{
	{label: "auto (1 local / 2 server)", value: 0},
	{label: "1 vm", value: 1},
	{label: "2 vms", value: 2},
}

type sandboxFormCheckedMsg struct {
	source   string
	provider model.SandboxProvider
	seq      int
	save     bool
	problem  error
}

type sandboxForm struct {
	cfg           *config.Config
	check         sandboxChecker
	source        string
	field         int
	providerIdx   int
	maxVMsIdx     int
	memoryInput   textinput.Model
	cpusInput     textinput.Model
	tartBaseInput textinput.Model
	allowInput    textinput.Model
	pendingSave   *config.SandboxConfig
	problem       string
	readyNote     string
}

func newSandboxForm(cfg *config.Config, check sandboxChecker, source string) *sandboxForm {
	memIn := newFormInput("8g (default, e.g. 8g or 4096m)", 32, 48)
	cpuIn := newFormInput("4 (default)", 8, 48)
	baseIn := newFormInput(config.SandboxConfig{}.TartBase(), 200, 56)
	allowIn := newFormInput("optional, e.g. api.github.com, registry.npmjs.org", 256, 56)

	f := &sandboxForm{
		cfg:           cfg,
		check:         check,
		source:        source,
		memoryInput:   memIn,
		cpusInput:     cpuIn,
		tartBaseInput: baseIn,
		allowInput:    allowIn,
	}
	f.loadFromConfig()
	return f
}

func (f *sandboxForm) loadFromConfig() {
	if f == nil || f.cfg == nil {
		return
	}
	s := f.cfg.Sandbox
	if idx := slices.Index(model.SandboxProviders, s.Provider); idx >= 0 {
		f.providerIdx = idx
	} else {
		f.providerIdx = 0
	}
	f.memoryInput.SetValue(s.Memory)
	if s.CPUs > 0 {
		f.cpusInput.SetValue(strconv.Itoa(s.CPUs))
	} else {
		f.cpusInput.SetValue("")
	}
	f.maxVMsIdx = 0
	for i, opt := range tartMaxVMChoices {
		if opt.value == s.MaxVMs {
			f.maxVMsIdx = i
			break
		}
	}
	f.tartBaseInput.SetValue(s.TartBaseImage)
	f.allowInput.SetValue(strings.Join(s.AllowHosts, ", "))
	f.problem = ""
	f.readyNote = ""
	f.pendingSave = nil
}

func (f *sandboxForm) selectedProvider() model.SandboxProvider {
	if f.providerIdx < 0 || f.providerIdx >= len(model.SandboxProviders) {
		return model.SandboxNone
	}
	return model.SandboxProviders[f.providerIdx]
}

func (f *sandboxForm) inTextInput() bool {
	if f == nil {
		return false
	}
	switch f.field {
	case sandboxFieldMemory, sandboxFieldCPUs, sandboxFieldTartBase, sandboxFieldAllowHosts:
		return true
	default:
		return false
	}
}

func (f *sandboxForm) blurAll() {
	f.memoryInput.Blur()
	f.cpusInput.Blur()
	f.tartBaseInput.Blur()
	f.allowInput.Blur()
}

func (f *sandboxForm) focusField() tea.Cmd {
	f.blurAll()
	switch f.field {
	case sandboxFieldMemory:
		f.memoryInput.Focus()
		return textinput.Blink
	case sandboxFieldCPUs:
		f.cpusInput.Focus()
		return textinput.Blink
	case sandboxFieldTartBase:
		f.tartBaseInput.Focus()
		return textinput.Blink
	case sandboxFieldAllowHosts:
		f.allowInput.Focus()
		return textinput.Blink
	}
	return nil
}

func (f *sandboxForm) setupCommand() string {
	p := f.selectedProvider()
	if p == model.SandboxNone {
		return ""
	}
	return "dispatch sandbox setup " + string(p)
}

func parseAllowHostsInput(raw string) []string {
	cleaned := strings.ReplaceAll(raw, ",", " ")
	fields := strings.Fields(cleaned)
	if len(fields) == 0 {
		return nil
	}
	out := make([]string, 0, len(fields))
	for _, item := range fields {
		item = strings.ToLower(strings.TrimSpace(item))
		if item == "" || slices.Contains(out, item) {
			continue
		}
		out = append(out, item)
	}
	return out
}

func (f *sandboxForm) buildConfig() (config.SandboxConfig, error) {
	var existing map[string]string
	if f.cfg != nil && len(f.cfg.Sandbox.Image) > 0 {
		existing = make(map[string]string, len(f.cfg.Sandbox.Image))
		for k, v := range f.cfg.Sandbox.Image {
			existing[k] = v
		}
	}
	cpus := 0
	if rawCPU := strings.TrimSpace(f.cpusInput.Value()); rawCPU != "" {
		n, err := strconv.Atoi(rawCPU)
		if err != nil || n < 1 {
			return config.SandboxConfig{}, fmt.Errorf("sandbox.cpus must be a positive integer (got %q)", rawCPU)
		}
		cpus = n
	}
	maxVMs := 0
	if f.maxVMsIdx >= 0 && f.maxVMsIdx < len(tartMaxVMChoices) {
		maxVMs = tartMaxVMChoices[f.maxVMsIdx].value
	}
	next := config.SandboxConfig{
		Provider:      f.selectedProvider(),
		Memory:        strings.TrimSpace(f.memoryInput.Value()),
		CPUs:          cpus,
		MaxVMs:        maxVMs,
		TartBaseImage: strings.TrimSpace(f.tartBaseInput.Value()),
		AllowHosts:    parseAllowHostsInput(f.allowInput.Value()),
		Image:         existing,
	}
	if err := next.Validate(); err != nil {
		return config.SandboxConfig{}, err
	}
	return next, nil
}

func (f *sandboxForm) saveConfig(next config.SandboxConfig) (string, error) {
	if f.cfg == nil {
		return "", errors.New("no dispatch config loaded")
	}
	if err := f.cfg.Update(func(c *config.Config) { c.Sandbox = next }); err != nil {
		return "", fmt.Errorf("failed to save config: %w", err)
	}
	f.problem = ""
	if next.Provider == model.SandboxNone {
		return "Saved sandbox settings (provider: none)", nil
	}
	return fmt.Sprintf("Saved %s sandbox settings (%s, %d cpu)", next.Provider, next.MemoryLimit(), next.CPULimit()), nil
}

func (f *sandboxForm) checkCmd(req *requestTracker, save bool) (tea.Cmd, string, error) {
	p := f.selectedProvider()
	if p == model.SandboxNone {
		return nil, "Provider is none; no sandbox check needed", nil
	}
	if f.check == nil {
		return nil, "", fmt.Errorf("daemon is not running; start it or run: %s", f.setupCommand())
	}
	ctx, seq := req.begin(requestTimeoutTool)
	check := f.check
	source := f.source
	cmd := func() tea.Msg {
		report, err := check(ctx, ipc.SandboxParams{Provider: p})
		if err == nil && !report.Ready {
			err = errors.New(report.Problem())
		}
		return sandboxFormCheckedMsg{
			source:   source,
			provider: p,
			seq:      seq,
			save:     save,
			problem:  err,
		}
	}
	return cmd, fmt.Sprintf("Checking %s...", p), nil
}

func (f *sandboxForm) updateFieldKey(keyMsg tea.KeyMsg) (handled bool, cmd tea.Cmd) {
	switch keyMsg.String() {
	case "tab", "down":
		f.field = (f.field + 1) % sandboxFieldCount
		return true, f.focusField()
	case "shift+tab", "up":
		f.field = (f.field + sandboxFieldCount - 1) % sandboxFieldCount
		return true, f.focusField()
	}

	switch f.field {
	case sandboxFieldProvider:
		switch keyMsg.String() {
		case "left", "h":
			f.providerIdx = (f.providerIdx + len(model.SandboxProviders) - 1) % len(model.SandboxProviders)
			f.problem = ""
			f.readyNote = ""
			return true, nil
		case "right", "l":
			f.providerIdx = (f.providerIdx + 1) % len(model.SandboxProviders)
			f.problem = ""
			f.readyNote = ""
			return true, nil
		case "1", "2", "3", "4":
			idx := int(keyMsg.String()[0] - '1')
			if idx >= 0 && idx < len(model.SandboxProviders) {
				f.providerIdx = idx
				f.problem = ""
				f.readyNote = ""
			}
			return true, nil
		}
		return false, nil

	case sandboxFieldMaxVMs:
		switch keyMsg.String() {
		case "left", "h":
			f.maxVMsIdx = (f.maxVMsIdx + len(tartMaxVMChoices) - 1) % len(tartMaxVMChoices)
			return true, nil
		case "right", "l":
			f.maxVMsIdx = (f.maxVMsIdx + 1) % len(tartMaxVMChoices)
			return true, nil
		case "1", "2", "3":
			idx := int(keyMsg.String()[0] - '1')
			if idx >= 0 && idx < len(tartMaxVMChoices) {
				f.maxVMsIdx = idx
			}
			return true, nil
		}
		return false, nil

	case sandboxFieldMemory:
		var tiCmd tea.Cmd
		f.memoryInput, tiCmd = f.memoryInput.Update(keyMsg)
		return true, tiCmd

	case sandboxFieldCPUs:
		var tiCmd tea.Cmd
		f.cpusInput, tiCmd = f.cpusInput.Update(keyMsg)
		return true, tiCmd

	case sandboxFieldTartBase:
		var tiCmd tea.Cmd
		f.tartBaseInput, tiCmd = f.tartBaseInput.Update(keyMsg)
		return true, tiCmd

	case sandboxFieldAllowHosts:
		var tiCmd tea.Cmd
		f.allowInput, tiCmd = f.allowInput.Update(keyMsg)
		return true, tiCmd
	}
	return false, nil
}

func (f *sandboxForm) updateNonKey(msg tea.Msg) tea.Cmd {
	switch f.field {
	case sandboxFieldMemory:
		var tiCmd tea.Cmd
		f.memoryInput, tiCmd = f.memoryInput.Update(msg)
		return tiCmd
	case sandboxFieldCPUs:
		var tiCmd tea.Cmd
		f.cpusInput, tiCmd = f.cpusInput.Update(msg)
		return tiCmd
	case sandboxFieldTartBase:
		var tiCmd tea.Cmd
		f.tartBaseInput, tiCmd = f.tartBaseInput.Update(msg)
		return tiCmd
	case sandboxFieldAllowHosts:
		var tiCmd tea.Cmd
		f.allowInput, tiCmd = f.allowInput.Update(msg)
		return tiCmd
	}
	return nil
}

func (f *sandboxForm) renderLines(st styles, innerWidth int, subtitle string) []string {
	labelFor := func(field int, text string) string {
		if f.field == field {
			return st.overlaySection.Render(" ▸ " + text)
		}
		return st.overlaySubtitle.Render("   " + text)
	}

	providerTabs := make([]tabItem, 0, len(model.SandboxProviders))
	for i, p := range model.SandboxProviders {
		providerTabs = append(providerTabs, tabItem{label: string(p), active: i == f.providerIdx})
	}
	maxVMTabs := make([]tabItem, 0, len(tartMaxVMChoices))
	for i, opt := range tartMaxVMChoices {
		maxVMTabs = append(maxVMTabs, tabItem{label: opt.label, active: i == f.maxVMsIdx})
	}

	body := []string{
		st.overlaySection.Render(" sandbox setup"),
		st.overlaySubtitle.Render(truncateText(" "+subtitle, innerWidth)),
		"",
		labelFor(sandboxFieldProvider, "provider (h/l or 1-4)"),
		st.overlayLine.Render("   ") + renderOverlayTabBar(st, providerTabs, maxInt(8, innerWidth-3)),
		"",
		labelFor(sandboxFieldMemory, "memory limit (e.g. 8g or 4096m)"),
		renderOverlayFormField(st, &f.memoryInput, innerWidth, f.field == sandboxFieldMemory),
		"",
		labelFor(sandboxFieldCPUs, "cpu cores (e.g. 4)"),
		renderOverlayFormField(st, &f.cpusInput, innerWidth, f.field == sandboxFieldCPUs),
		"",
		labelFor(sandboxFieldMaxVMs, "tart max macos vms per host (h/l or 1-3)"),
		st.overlayLine.Render("   ") + renderOverlayTabBar(st, maxVMTabs, maxInt(8, innerWidth-3)),
		"",
		labelFor(sandboxFieldTartBase, "tart base macos image"),
		renderOverlayFormField(st, &f.tartBaseInput, innerWidth, f.field == sandboxFieldTartBase),
		"",
		labelFor(sandboxFieldAllowHosts, "extra allowed hosts (comma or space separated)"),
		renderOverlayFormField(st, &f.allowInput, innerWidth, f.field == sandboxFieldAllowHosts),
	}
	return body
}

func (f *sandboxForm) statusLines(st styles, innerWidth int) []string {
	if f == nil {
		return nil
	}
	var out []string
	if f.readyNote != "" {
		out = append(out, st.overlayDone.Render(" ✓ "+truncateText(f.readyNote, maxInt(10, innerWidth-4))))
	}
	if f.problem != "" {
		wrapped := wrapText(f.problem, maxInt(10, innerWidth-2))
		if len(wrapped) > sandboxProblemLines {
			wrapped = wrapped[:sandboxProblemLines]
			wrapped[sandboxProblemLines-1] = truncateText(wrapped[sandboxProblemLines-1]+"...", maxInt(10, innerWidth-2))
		}
		for _, line := range wrapped {
			out = append(out, st.overlayWarn.Render(" "+line))
		}
	}
	if cmdStr := f.setupCommand(); cmdStr != "" {
		out = append(out, st.overlayMuted.Render(truncateText(" interactive setup: "+cmdStr+"  (ctrl+y copy)", innerWidth)))
	}
	return out
}
