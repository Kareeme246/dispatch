package tui

import (
	"context"
	"fmt"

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
	onboardStepProject
)

type onboardingOutcome int

const (
	onboardNone onboardingOutcome = iota
	onboardFinished
	onboardOpenAddProject
)

type onboardingModal struct {
	cfg           *config.Config
	toolMgr       *tools.Manager
	harnessReg    *harness.Registry
	req           requestTracker
	step          onboardingStep
	tools         []tools.ToolStatus
	toolCursor    int
	harnesses     []harness.HarnessInfo
	harnessCursor int
	harnessOffset int
	busy          bool
	busyText      string
	statusMsg     string
	errText       string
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

func (m *onboardingModal) update(msg tea.Msg) (outcome onboardingOutcome, harnessesChanged bool, cmd tea.Cmd) {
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

	case tea.KeyPressMsg:
		if m.busy {
			if msg.String() == "esc" {
				m.req.cancelNow()
				m.busy = false
				m.busyText = ""
				m.statusMsg = "Canceled"
				m.errText = ""
			}
			return onboardNone, false, nil
		}
		m.errText = ""
		switch m.step {
		case onboardStepTools:
			if handleListNavKey(msg.String(), &m.toolCursor, len(m.tools)) {
				return onboardNone, false, nil
			}
			switch msg.String() {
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
			if handleListNavKey(msg.String(), &m.harnessCursor, len(m.harnesses)) {
				m.harnessOffset = clampScrollWindow(m.harnessCursor, m.harnessOffset, len(m.harnesses), settingsMaxRows)
				return onboardNone, false, nil
			}
			switch msg.String() {
			case "esc":
				m.markCompleted()
				return onboardFinished, false, nil
			case "backspace", "h", "left", "q":
				m.step = onboardStepTools
				m.statusMsg = ""
				m.errText = ""
				m.reloadTools()
				return onboardNone, false, nil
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
				m.step = onboardStepProject
				m.statusMsg = ""
				m.errText = ""
				return onboardNone, false, nil
			}
			return onboardNone, false, nil

		case onboardStepProject:
			switch msg.String() {
			case "enter":
				return onboardOpenAddProject, false, nil
			case "s", "esc":
				m.markCompleted()
				return onboardFinished, false, nil
			case "backspace", "h", "left", "q":
				m.step = onboardStepHarnesses
				m.statusMsg = ""
				m.errText = ""
				m.reloadHarnesses("")
				return onboardNone, false, nil
			}
			return onboardNone, false, nil
		}
	}
	return onboardNone, false, nil
}

func (m *onboardingModal) view(st styles, maxWidth int, maxHeight int, spinnerFrame string) string {
	boxWidth, innerWidth := resolveOverlayWidths(overlayWidthWide, maxWidth)

	stepNames := []string{"tools", "harnesses", "first project"}
	tabs := make([]tabItem, 0, len(stepNames))
	for i, name := range stepNames {
		lbl := fmt.Sprintf("%d %s", i+1, name)
		if i < int(m.step) {
			lbl = "✓ " + name
		}
		tabs = append(tabs, tabItem{label: lbl, active: i == int(m.step)})
	}

	var body []string
	var hint string
	var primary string
	cancel := " esc finish "

	switch m.step {
	case onboardStepTools:
		body = append(body,
			st.overlaySection.Render(" companion tools"),
			st.overlaySubtitle.Render(truncateText(" verify companion cli tools on PATH (install or update inline)", innerWidth)),
			"",
		)
		if len(m.tools) == 0 {
			body = append(body, st.overlayMuted.Render("   no companion tools configured"))
		} else {
			for i, t := range m.tools {
				body = append(body, renderToolCheckRow(st, t, innerWidth, i == m.toolCursor))
			}
		}
		hint = "j/k move  i install  u update  I/U all  e/enter next"
		primary = " ↵ next "

	case onboardStepHarnesses:
		body = append(body,
			st.overlaySection.Render(" harnesses & accounts"),
			st.overlaySubtitle.Render(truncateText(" toggle detected harnesses and profiles (saved to ~/.dispatch/config.yaml)", innerWidth)),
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
		hint = "j/k move  enter toggle  q back  e next"
		primary = " ↵ toggle "

	case onboardStepProject:
		body = append(body,
			st.overlaySection.Render(" add your first project"),
			st.overlaySubtitle.Render(truncateText(" add a local git repository to browse issues and dispatch agents", innerWidth)),
			"",
			renderOverlayChoiceRow(st, innerWidth, "open directory explorer to add a project", true),
			overlayPadLine(st, st.overlayMuted.Render("   press s or esc to skip and go straight to the dashboard"), innerWidth),
		)
		hint = "enter open explorer  q back  s skip"
		primary = " ↵ add project "
		cancel = " esc skip "
	}

	if m.busy {
		primary = ""
		cancel = " esc cancel "
		hint = "working...  esc cancel"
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

	return renderOverlayFrame(st, overlaySpec{
		title:        "dispatch setup",
		tabs:         tabs,
		body:         body,
		statusLines:  statusLines,
		hint:         hint,
		primaryLabel: primary,
		cancelLabel:  cancel,
		minBodyLines: settingsMinBodyLines,
		boxWidth:     boxWidth,
		maxHeight:    maxHeight,
	})
}
