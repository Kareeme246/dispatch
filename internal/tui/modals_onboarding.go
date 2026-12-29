package tui

import (
	"context"
	"fmt"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/tools"
)

type onboardingStep int

const (
	onboardStepTools onboardingStep = iota
	onboardStepHarnesses
	onboardStepSandboxes
	onboardStepServers
	onboardStepProject
)

type onboardingOutcome int

const (
	onboardNone onboardingOutcome = iota
	onboardFinished
	onboardOpenAddProject
	onboardOpenAddHost
)

type onboardingModal struct {
	cfg               *config.Config
	toolMgr           *tools.Manager
	harnessReg        *harness.Registry
	copyText          func(string) tea.Cmd
	req               requestTracker
	step              onboardingStep
	tools             []tools.ToolStatus
	toolCursor        int
	harnesses         []harness.HarnessInfo
	harnessCursor     int
	harnessOffset     int
	addingHarness     bool
	harnessField      int
	harnessAdapterIdx int
	harnessNameInput  textinput.Model
	harnessEnvInput   textinput.Model
	sandboxForm       *sandboxForm
	serverCursor      int
	servers           *serverActions
	projectCount      int
	busy              bool
	busyText          string
	statusMsg         string
	errText           string
}

func (m *onboardingModal) reloadTools() {
	if m.toolMgr == nil {
		m.tools = nil
		m.toolCursor = 0
		return
	}
	m.tools = m.toolMgr.CheckAll()
	if m.toolCursor >= len(m.tools) {
		m.toolCursor = maxInt(0, len(m.tools)-1)
	}
}

func (m *onboardingModal) reloadHarnesses(focusName string) {
	if m.harnessReg == nil {
		m.harnesses = nil
		m.harnessCursor = 0
		m.harnessOffset = 0
		return
	}
	m.harnesses = m.harnessReg.DetectLocal(context.Background())
	if focusName != "" {
		for i, item := range m.harnesses {
			if item.Name == focusName {
				m.harnessCursor = i
				break
			}
		}
	}
	if m.harnessCursor >= len(m.harnesses) {
		m.harnessCursor = maxInt(0, len(m.harnesses)-1)
	}
	m.harnessOffset = clampScrollWindow(m.harnessCursor, m.harnessOffset, len(m.harnesses), settingsMaxRows)
}

func (m *onboardingModal) update(msg tea.Msg) (outcome onboardingOutcome, changed bool, cmd tea.Cmd) {
	switch msg := msg.(type) {
	case toolActionDoneMsg:
		if msg.seq != 0 && !m.req.finish(msg.seq) {
			return onboardNone, false, nil
		}
		m.busy = false
		m.busyText = ""
		m.reloadTools()
		m.statusMsg, m.errText = formatToolActionResult(msg)
		return onboardNone, false, nil

	case sandboxFormCheckedMsg:
		return m.updateSandboxStep(msg)
	}

	if m.busy {
		if km, ok := msg.(tea.KeyPressMsg); ok && km.String() == "esc" {
			m.req.cancelNow()
			m.busy = false
			m.busyText = ""
			m.statusMsg = "Canceled"
			m.errText = ""
		}
		return onboardNone, false, nil
	}

	if m.step == onboardStepHarnesses && m.addingHarness {
		return m.updateAddHarnessForm(msg)
	}
	if m.step == onboardStepSandboxes {
		return m.updateSandboxStep(msg)
	}
	if m.step == onboardStepServers {
		return m.updateServersStep(msg)
	}

	keyMsg, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return onboardNone, false, nil
	}

	m.errText = ""
	switch m.step {
	case onboardStepTools:
		if handleListNavKey(keyMsg.String(), &m.toolCursor, len(m.tools)) {
			return onboardNone, false, nil
		}
		switch keyMsg.String() {
		case "esc":
			m.markCompleted()
			return onboardFinished, false, nil
		case "i":
			if m.toolCursor < 0 || m.toolCursor >= len(m.tools) {
				return onboardNone, false, nil
			}
			t := m.tools[m.toolCursor]
			if t.Installed {
				m.statusMsg = fmt.Sprintf("%s is already installed", t.Name)
				return onboardNone, false, nil
			}
			ctx, seq := m.req.begin(requestTimeoutTool)
			m.busy = true
			m.busyText = fmt.Sprintf("Installing %s...", t.Name)
			m.statusMsg = ""
			return onboardNone, false, installToolCmd(ctx, "onboarding", seq, m.toolMgr, t.Name)
		case "u":
			if m.toolCursor < 0 || m.toolCursor >= len(m.tools) {
				return onboardNone, false, nil
			}
			t := m.tools[m.toolCursor]
			ctx, seq := m.req.begin(requestTimeoutTool)
			m.busy = true
			m.busyText = fmt.Sprintf("Updating %s...", t.Name)
			m.statusMsg = ""
			return onboardNone, false, updateToolCmd(ctx, "onboarding", seq, m.toolMgr, t.Name)
		case "I":
			ctx, seq := m.req.begin(requestTimeoutTool)
			m.busy = true
			m.busyText = "Installing missing tools..."
			m.statusMsg = ""
			return onboardNone, false, installMissingToolsCmd(ctx, "onboarding", seq, m.toolMgr)
		case "U":
			ctx, seq := m.req.begin(requestTimeoutTool)
			m.busy = true
			m.busyText = "Updating installed tools..."
			m.statusMsg = ""
			return onboardNone, false, updateInstalledToolsCmd(ctx, "onboarding", seq, m.toolMgr)
		case "enter", "l", "right", "e":
			m.step = onboardStepHarnesses
			m.statusMsg = ""
			m.errText = ""
			m.reloadHarnesses("")
			return onboardNone, false, nil
		}
		return onboardNone, false, nil

	case onboardStepHarnesses:
		if handleListNavKey(keyMsg.String(), &m.harnessCursor, len(m.harnesses)) {
			m.harnessOffset = clampScrollWindow(m.harnessCursor, m.harnessOffset, len(m.harnesses), settingsMaxRows)
			return onboardNone, false, nil
		}
		switch keyMsg.String() {
		case "esc":
			m.markCompleted()
			return onboardFinished, false, nil
		case "backspace", "h", "left", "q":
			m.step = onboardStepTools
			m.statusMsg = ""
			m.errText = ""
			m.reloadTools()
			return onboardNone, false, nil
		case "n":
			m.addingHarness = true
			m.harnessField = 0
			m.harnessAdapterIdx = 0
			m.harnessNameInput.SetValue("")
			m.harnessEnvInput.SetValue("")
			m.statusMsg = ""
			m.errText = ""
			return onboardNone, false, m.focusHarnessFormField()
		case "enter":
			if m.harnessReg == nil || m.harnessCursor < 0 || m.harnessCursor >= len(m.harnesses) {
				return onboardNone, false, nil
			}
			item := m.harnesses[m.harnessCursor]
			nextEnabled := !item.Enabled
			if err := m.harnessReg.SetEnabled(item.Name, nextEnabled); err != nil {
				m.errText = err.Error()
				return onboardNone, false, nil
			}
			m.reloadHarnesses(item.Name)
			state := "disabled"
			if nextEnabled {
				state = "enabled"
			}
			m.statusMsg = fmt.Sprintf("%s %s (saved)", item.Name, state)
			return onboardNone, true, nil
		case "l", "right", "e":
			m.step = onboardStepSandboxes
			m.statusMsg = ""
			m.errText = ""
			if m.sandboxForm != nil {
				m.sandboxForm.loadFromConfig()
				return onboardNone, false, m.sandboxForm.focusField()
			}
			return onboardNone, false, nil
		}
		return onboardNone, false, nil

	case onboardStepProject:
		switch keyMsg.String() {
		case "enter":
			return onboardOpenAddProject, false, nil
		case "s", "esc":
			m.markCompleted()
			return onboardFinished, false, nil
		case "backspace", "h", "left", "q":
			m.step = onboardStepServers
			m.statusMsg = ""
			m.errText = ""
			return onboardNone, false, nil
		}
		return onboardNone, false, nil
	}
	return onboardNone, false, nil
}

func (m *onboardingModal) view(st styles, maxWidth int, maxHeight int, spinnerFrame string) string {
	boxWidth, innerWidth := resolveOverlayWidths(overlayWidthWide, maxWidth)

	stepNames := []string{"tools", "harnesses", "sandboxes", "servers", "project"}
	tabs := make([]tabItem, 0, len(stepNames))
	for i, name := range stepNames {
		lbl := name
		if i < int(m.step) {
			lbl = "✓ " + name
		}
		tabs = append(tabs, tabItem{label: lbl, active: i == int(m.step)})
	}

	var body []string
	var hint string
	var primary string
	var servers serverPage
	cancel := " esc finish "

	switch m.step {
	case onboardStepTools:
		body = append(body,
			st.overlaySection.Render(" companion tools & live boards"),
			st.overlaySubtitle.Render(truncateText(" verify companion cli tools on PATH (lavish-axi powers live host and sandbox boards)", innerWidth)),
			"",
		)
		if len(m.tools) == 0 {
			body = append(body, st.overlayMuted.Render("   no companion tools configured"))
		} else {
			for i, t := range m.tools {
				body = append(body, renderToolCheckRow(st, t, innerWidth, i == m.toolCursor))
			}
		}
		hint = "j/k move · i install · u update · I/U all"
		primary = " ↵ next "

	case onboardStepHarnesses:
		if m.addingHarness {
			body, hint, primary = m.renderAddHarnessBody(st, innerWidth)
			cancel = " esc back "
		} else {
			body = append(body,
				st.overlaySection.Render(" harnesses & accounts"),
				st.overlaySubtitle.Render(truncateText(" toggle detected harnesses or add a named profile", innerWidth)),
				"",
			)
			if len(m.harnesses) == 0 {
				body = append(body, st.overlayMuted.Render("   no harnesses detected"))
			} else {
				end := minInt(len(m.harnesses), m.harnessOffset+settingsMaxRows)
				for i := m.harnessOffset; i < end; i++ {
					body = append(body, renderHarnessCheckRow(st, m.harnesses[i], innerWidth, i == m.harnessCursor))
				}
			}
			hint = "j/k move · n add profile · q back · e next"
			primary = " ↵ toggle "
		}

	case onboardStepSandboxes:
		body = m.sandboxForm.renderLines(st, innerWidth, "configure Docker, OpenShell, or Tart macOS VM sandboxes (per-project overrides live in project settings)")
		hint = joinHints(m.sandboxForm.hint(), m.sandboxNavHint())
		primary = " ctrl+s save "

	case onboardStepServers:
		servers = m.serversPage(st, innerWidth, maxHeight, spinnerFrame)
		body, hint, primary, cancel = servers.body, servers.hint, servers.primary, servers.cancel

	case onboardStepProject:
		title := " add your first project"
		sub := " add a local git repository to browse issues and dispatch agents"
		if m.projectCount > 0 {
			title = " add another project"
			sub = fmt.Sprintf(" %d projects already configured · add another repo or finish setup", m.projectCount)
		}
		body = append(body,
			st.overlaySection.Render(title),
			st.overlaySubtitle.Render(truncateText(sub, innerWidth)),
			"",
			renderOverlayChoiceRow(st, innerWidth, "open directory explorer to add a project", true),
			"",
			overlayPadLine(st, st.overlayMuted.Render("   tip: configure per-project sandbox overrides (such as tart) in settings → project"), innerWidth),
		)
		hint = "q back"
		primary = " ↵ add project "
		cancel = " esc skip "
	}

	if m.busy {
		primary = ""
		cancel = " esc cancel "
		hint = ""
	}
	var statusLines []string
	if m.busy && m.busyText != "" {
		statusLines = append(statusLines, st.overlayLine.Render(" ")+renderStatusIconWith(st, model.RunWorking, spinnerFrame)+st.overlayLine.Render(" ")+st.overlaySubtitle.Render(truncateText(m.busyText, maxInt(10, innerWidth-4))))
	}
	if m.statusMsg != "" {
		statusLines = append(statusLines, st.overlayDone.Render(" "+truncateText(m.statusMsg, maxInt(10, innerWidth-2))))
	}
	if m.errText != "" {
		statusLines = append(statusLines, st.overlayErr.Render(" "+truncateText(m.errText, maxInt(10, innerWidth-2))))
	}
	if m.step == onboardStepSandboxes {
		statusLines = append(statusLines, m.sandboxForm.statusLines(st, innerWidth)...)
	}
	statusLines = append(statusLines, servers.status...)

	return renderOverlayFrame(st, overlaySpec{
		title:        "dispatch setup",
		tabs:         tabs,
		body:         body,
		statusLines:  statusLines,
		hint:         hint,
		primaryLabel: primary,
		cancelLabel:  cancel,
		minBodyLines: maxInt(settingsMinBodyLines, servers.minBody),
		scroll:       servers.scroll,
		boxWidth:     boxWidth,
		maxHeight:    maxHeight,
		focusLine:    onboardingFocusLine(body),
	})
}
