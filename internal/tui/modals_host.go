package tui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/hosts"
	"github.com/Kareeme246/dispatch/internal/model"
)

type hostModalStep int

const (
	hostStepPick hostModalStep = iota
	hostStepAlias
	hostStepEndpoint
	hostStepProjectsRoot
)

type hostsDiscoveredMsg struct {
	candidates []hosts.Candidate
	err        error
	seq        int
}

type registerHostModal struct {
	mgr             *hosts.Manager
	req             requestTracker
	discoverReq     requestTracker
	existingAliases []string
	discoverErr     string
	step            hostModalStep
	candidates      []hosts.Candidate
	discovering     bool
	pickCursor      int
	picked          bool
	aliasInput      textinput.Model
	endpointInput   textinput.Model
	rootInput       textinput.Model
	setupRex        bool
	busy            bool
	errText         string
}

func newRegisterHostModal(mgr *hosts.Manager) *registerHostModal {
	aliasIn := newFormInput("e.g. mac-studio", 64, 54)
	endpointIn := newFormInput("e.g. ssh://user@host or https://host-rex.ts.net", 160, 54)
	rootIn := newFormInput("optional projects root (e.g. ~/projects) - enter to skip", 256, 54)

	return &registerHostModal{
		mgr:           mgr,
		step:          hostStepPick,
		discovering:   mgr != nil,
		aliasInput:    aliasIn,
		endpointInput: endpointIn,
		rootInput:     rootIn,
		setupRex:      true,
	}
}

func (m *registerHostModal) focusCurrentInput() tea.Cmd {
	m.aliasInput.Blur()
	m.endpointInput.Blur()
	m.rootInput.Blur()
	switch m.step {
	case hostStepAlias:
		m.aliasInput.Focus()
		return textinput.Blink
	case hostStepEndpoint:
		m.endpointInput.Focus()
		return textinput.Blink
	case hostStepProjectsRoot:
		m.rootInput.Focus()
		return textinput.Blink
	}
	return nil
}

func (m *registerHostModal) discoverCmd(existing []string) tea.Cmd {
	mgr := m.mgr
	if mgr == nil {
		m.discovering = false
		m.discoverErr = "host manager unavailable"
		return nil
	}
	if len(existing) > 0 || m.existingAliases == nil {
		m.existingAliases = append([]string(nil), existing...)
	}
	m.discovering = true
	m.discoverErr = ""
	ctx, seq := m.discoverReq.begin(10 * time.Second)
	existing = append([]string(nil), m.existingAliases...)
	return func() tea.Msg {
		candidates, err := mgr.DiscoverWithError(ctx, existing)
		return hostsDiscoveredMsg{candidates: candidates, err: err, seq: seq}
	}
}

func (m *registerHostModal) updatePick(msg tea.KeyMsg) (closed bool, cmd tea.Cmd) {
	if handleListNavKey(msg.String(), &m.pickCursor, m.pickRows()) {
		return false, nil
	}
	switch msg.String() {
	case "esc":
		m.discoverReq.cancelNow()
		return true, nil
	case "r":
		if !m.discovering {
			return false, m.discoverCmd(m.existingAliases)
		}
		return false, nil
	case "enter":
		if m.pickCursor < len(m.candidates) {
			c := m.candidates[m.pickCursor]
			m.aliasInput.SetValue(c.Alias)
			m.endpointInput.SetValue(c.Endpoint)
			m.setupRex = c.NeedsRexSetup
			m.picked = true
			m.step = hostStepProjectsRoot
			return false, m.focusCurrentInput()
		}
		m.picked = false
		m.step = hostStepAlias
		return false, m.focusCurrentInput()
	}
	return false, nil
}

func (m *registerHostModal) update(msg tea.Msg) (closed bool, result *hosts.RegisterResult, cmd tea.Cmd) {
	switch msg := msg.(type) {
	case hostsDiscoveredMsg:
		if msg.seq != 0 && !m.discoverReq.finish(msg.seq) {
			return false, nil, nil
		}
		m.discovering = false
		m.candidates = msg.candidates
		if msg.err != nil {
			m.discoverErr = msg.err.Error()
		} else {
			m.discoverErr = ""
		}
		m.pickCursor = minInt(m.pickCursor, m.pickRows()-1)
		return false, nil, nil
	case hostRegisteredMsg:
		if msg.seq != 0 && !m.req.finish(msg.seq) {
			return false, nil, nil
		}
		m.busy = false
		if msg.err != nil {
			m.errText = msg.err.Error()
			return false, nil, nil
		}
		r := msg.result
		return true, &r, nil
	case tea.KeyPressMsg:
		if m.busy {
			if msg.String() == "esc" {
				m.req.cancelNow()
				m.busy = false
				m.errText = "Canceled adding host"
			}
			return false, nil, nil
		}
		m.errText = ""
		switch m.step {
		case hostStepPick:
			closed, cmd := m.updatePick(msg)
			return closed, nil, cmd
		case hostStepAlias:
			switch msg.String() {
			case "esc":
				m.step = hostStepPick
				return false, nil, m.focusCurrentInput()
			case "enter":
				if strings.TrimSpace(m.aliasInput.Value()) == "" {
					m.errText = "Host alias is required"
					return false, nil, nil
				}
				m.step = hostStepEndpoint
				return false, nil, m.focusCurrentInput()
			default:
				return false, nil, m.updateInputMsg(msg)
			}

		case hostStepEndpoint:
			switch msg.String() {
			case "esc":
				m.step = hostStepAlias
				return false, nil, m.focusCurrentInput()
			case "enter":
				if strings.TrimSpace(m.endpointInput.Value()) == "" {
					m.errText = "Rex endpoint is required"
					return false, nil, nil
				}
				m.step = hostStepProjectsRoot
				return false, nil, m.focusCurrentInput()
			default:
				return false, nil, m.updateInputMsg(msg)
			}

		case hostStepProjectsRoot:
			switch msg.String() {
			case "esc":
				m.step = hostStepEndpoint
				if m.picked {
					m.step = hostStepPick
				}
				return false, nil, m.focusCurrentInput()
			case "tab":
				m.setupRex = !m.setupRex
				return false, nil, nil
			case "enter":
				m.busy = true
				mgr := m.mgr
				ctx, seq := m.req.begin(requestTimeoutQuick)
				req := hosts.RegisterRequest{
					Alias:        strings.TrimSpace(m.aliasInput.Value()),
					Transport:    "rex",
					RexEndpoint:  strings.TrimSpace(m.endpointInput.Value()),
					ProjectsRoot: strings.TrimSpace(m.rootInput.Value()),
					SetupRex:     m.setupRex,
					AddMonitor:   true,
				}
				return false, nil, func() tea.Msg {
					if mgr == nil {
						return hostRegisteredMsg{err: fmt.Errorf("host manager unavailable"), seq: seq}
					}
					res, err := mgr.Register(ctx, req)
					return hostRegisteredMsg{result: res, err: err, seq: seq}
				}
			default:
				return false, nil, m.updateInputMsg(msg)
			}
		}
	default:
		return false, nil, m.updateInputMsg(msg)
	}
	return false, nil, nil
}

func (m *registerHostModal) viewPick(st styles, innerWidth int, spinnerFrame string) ([]string, string) {
	body := []string{
		st.overlaySection.Render(" discovered machines"),
		st.overlaySubtitle.Render(truncateText(" choose a machine, or enter its address manually", innerWidth)),
		"",
	}
	for i, c := range m.candidates {
		meta := truncateText(c.Source+" · "+c.Detail+" · "+c.Endpoint, maxInt(8, innerWidth-24))
		body = append(body, renderOverlayCheckRow(
			st,
			innerWidth,
			checkNone,
			truncateText(c.Alias, 14),
			14,
			meta,
			st.overlayMuted.Render(meta),
			i == m.pickCursor,
		))
	}
	if m.discovering {
		body = append(body, st.overlayLine.Render("   ")+renderStatusIconWith(st, model.RunWorking, spinnerFrame)+st.overlayLine.Render(" ")+st.overlayMuted.Render("looking for machines on rex and tailscale..."))
	} else {
		if m.discoverErr != "" {
			for _, line := range wrapText("discovery failed: "+m.discoverErr, maxInt(10, innerWidth-4)) {
				body = append(body, st.overlayErr.Render("   "+line))
			}
			body = append(body, st.overlayMuted.Render("   press r to retry discovery"))
		} else if len(m.candidates) == 0 {
			body = append(body, st.overlayMuted.Render("   no new machines found on rex or tailscale"))
		}
	}
	body = append(body, renderOverlayChoiceRow(st, innerWidth, "+ enter an address manually", m.pickCursor == len(m.candidates)))
	return body, "j/k move  enter choose  r retry"
}

func (m *registerHostModal) view(st styles, maxWidth int, maxHeight int, spinnerFrame string) string {
	boxWidth, innerWidth := resolveOverlayWidths(overlayWidthStandard, maxWidth)

	stepNames := []string{"pick", "name", "address", "confirm"}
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
	primary := " ↵ continue "
	cancel := " esc back "

	switch m.step {
	case hostStepPick:
		body, hint = m.viewPick(st, innerWidth, spinnerFrame)
		primary = " ↵ choose "
		cancel = " esc close "

	case hostStepAlias:
		body = append(body,
			st.overlaySection.Render(" host alias"),
			st.overlaySubtitle.Render(truncateText(" name for this machine (used everywhere in dispatch and rex)", innerWidth)),
			"",
			st.overlaySection.Render(" ▸ alias"),
			renderOverlayFormField(st, &m.aliasInput, innerWidth, true),
		)
		hint = "type alias  enter continue"

	case hostStepEndpoint:
		body = append(body,
			st.overlayDone.Render(" ✓ "+truncateText(strings.TrimSpace(m.aliasInput.Value()), innerWidth-4)),
			st.overlaySubtitle.Render(truncateText(" address (ssh://user@host or https://host-rex.ts.net)", innerWidth)),
			"",
			st.overlaySection.Render(" ▸ address"),
			renderOverlayFormField(st, &m.endpointInput, innerWidth, true),
		)
		hint = "paste or type address  enter continue"

	case hostStepProjectsRoot:
		toggleState := checkDisabledState
		if m.setupRex {
			toggleState = checkEnabledState
		}
		body = append(body,
			st.overlayDone.Render(" ✓ "+truncateText(fmt.Sprintf("%s · %s",
				strings.TrimSpace(m.aliasInput.Value()),
				strings.TrimSpace(m.endpointInput.Value()),
			), innerWidth-4)),
			st.overlaySubtitle.Render(truncateText(" optional projects root on remote host (enter to skip & register)", innerWidth)),
			"",
			st.overlaySection.Render(" ▸ projects root (optional)"),
			renderOverlayFormField(st, &m.rootInput, innerWidth, true),
			"",
			renderOverlayCheckRow(st, innerWidth, toggleState, "run rex server install", 0, "(tab to toggle)", st.overlayMuted.Render("(tab to toggle)"), false),
		)
		hint = "tab toggle rex install  enter add host"
		primary = " ↵ add host "
	}

	if m.busy {
		primary = ""
		cancel = " esc cancel "
		hint = "adding host...  esc cancel"
	}
	var statusLines []string
	if m.busy {
		statusLines = append(statusLines, st.overlayLine.Render(" ")+renderStatusIconWith(st, model.RunWorking, spinnerFrame)+st.overlayLine.Render(" ")+st.overlaySubtitle.Render("adding host..."))
	}
	if m.errText != "" {
		statusLines = append(statusLines, st.overlayErr.Render(" "+truncateText(m.errText, maxInt(10, innerWidth-2))))
	}

	return renderOverlayFrame(st, overlaySpec{
		title:        "add host",
		tabs:         tabs,
		body:         body,
		statusLines:  statusLines,
		hint:         hint,
		primaryLabel: primary,
		cancelLabel:  cancel,
		minBodyLines: 10,
		boxWidth:     boxWidth,
		maxHeight:    maxHeight,
	})
}
