package tui

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/tools"
)

const (
	settingsModalWidth   = overlayWidthStandard
	settingsMinBodyLines = 20
)

func (m *harnessSettingsModal) toolsNeedAttention() bool {
	if m.dispatchUpdateAvailable() || m.servers.behind() > 0 {
		return true
	}
	for _, t := range m.tools {
		if t.Required && !t.Installed {
			return true
		}
	}
	return false
}

func (m *harnessSettingsModal) settingsTabItems() []tabItem {
	toolsBadge := m.toolsNeedAttention()
	labelFor := func(t settingsTab) (string, bool) {
		switch t {
		case settingsTabProject:
			return "project", false
		case settingsTabTools:
			return "tools", toolsBadge
		case settingsTabConnectors:
			return "connectors", false
		case settingsTabWorkflow:
			return "workflow", m.servers.behind() > 0
		case settingsTabAbout:
			return "about", false
		default:
			return "harnesses", false
		}
	}
	tabs := m.visibleTabs()
	items := make([]tabItem, 0, len(tabs))
	for _, tab := range tabs {
		label, badge := labelFor(tab)
		items = append(items, tabItem{
			label:  label,
			active: m.tab == tab,
			badge:  badge,
		})
	}
	return items
}

func (m *harnessSettingsModal) renderSettingsOverlay(
	st styles,
	boxWidth int,
	maxHeight int,
	body []string,
	statusLines []string,
	hint string,
	primaryLabel string,
	cancelLabel string,
) string {
	return renderOverlayFrame(st, overlaySpec{
		title:        "settings",
		tabs:         m.settingsTabItems(),
		body:         body,
		statusLines:  statusLines,
		hint:         hint,
		primaryLabel: primaryLabel,
		cancelLabel:  cancelLabel,
		minBodyLines: settingsMinBodyLines,
		fixedBody:    true,
		boxWidth:     boxWidth,
		maxHeight:    maxHeight,
		focusLine:    slices.IndexFunc(body, func(line string) bool { return strings.Contains(line, "▸ ") }),
	})
}

func renderHarnessCheckRow(st styles, item harness.HarnessInfo, innerWidth int, selected bool) string {
	var plainParts []string
	var styledParts []string
	if item.AutoDetected {
		plainParts = append(plainParts, "(auto)")
		styledParts = append(styledParts, st.overlayAuto.Render("(auto)"))
	}
	if !item.Installed {
		plainParts = append(plainParts, "(not installed)")
		styledParts = append(styledParts, st.overlayWarn.Render("(not installed)"))
	}
	if envStr := formatEnvSummary(item.Env); envStr != "" {
		budget := maxInt(10, innerWidth-len(item.Name)-26)
		shortEnv := truncateText(envStr, budget)
		plainParts = append(plainParts, shortEnv)
		styledParts = append(styledParts, st.overlayMuted.Render(shortEnv))
	}
	state := checkDisabledState
	if item.Enabled {
		state = checkEnabledState
	}
	return renderOverlayCheckRow(
		st,
		innerWidth,
		state,
		item.Name,
		14,
		strings.Join(plainParts, " "),
		padMetaGap(st, styledParts...),
		selected,
	)
}

func renderToolCheckRow(st styles, tool tools.ToolStatus, innerWidth int, selected bool) string {
	reqPlain := "(optional)"
	if tool.Required {
		reqPlain = "(required)"
	}
	desc := tool.Description
	if !tool.Installed && !tool.CanInstall && tool.ManualURL != "" {
		desc = "manual: " + tool.ManualURL
	}
	state := checkWarnState
	if tool.Installed {
		state = checkEnabledState
	}
	reqStyled := st.overlayMuted.Render(reqPlain)
	if tool.Required && !tool.Installed {
		reqStyled = st.overlayWarn.Render(reqPlain)
	}
	actualLabelW := maxInt(12, len(tool.Name))
	descBudget := maxInt(8, innerWidth-actualLabelW-len(reqPlain)-12)
	descText := truncateText("· "+desc, descBudget)
	return renderOverlayCheckRow(
		st,
		innerWidth,
		state,
		tool.Name,
		12,
		reqPlain+" "+descText,
		padMetaGap(st, reqStyled, st.overlayMuted.Render(descText)),
		selected,
	)
}

func renderConnectorCheckRow(st styles, item connectorSettingsItem, innerWidth int, selected bool) string {
	state := checkDisabledState
	if item.available {
		state = checkEnabledState
	}
	kindPlain := "(" + item.kind + ")"
	budget := maxInt(8, innerWidth-20-len(kindPlain)-4)
	note := truncateText("· "+item.note, budget)
	return renderOverlayCheckRow(
		st,
		innerWidth,
		state,
		item.displayName,
		10,
		kindPlain+" "+note,
		padMetaGap(st, st.overlayAuto.Render(kindPlain), st.overlayMuted.Render(note)),
		selected,
	)
}

func (m *harnessSettingsModal) settingsStatusLines(st styles, innerWidth int, spinnerFrame string) []string {
	var out []string
	if m.busy && m.busyText != "" {
		out = append(out, st.overlayLine.Render(" ")+renderStatusIconWith(st, model.RunWorking, spinnerFrame)+st.overlayLine.Render(" ")+st.overlaySubtitle.Render(truncateText(m.busyText, maxInt(10, innerWidth-4))))
	}
	if m.statusMsg != "" {
		out = append(out, st.overlayDone.Render(" "+truncateText(m.statusMsg, maxInt(10, innerWidth-2))))
	}
	if m.errText != "" {
		out = append(out, st.overlayErr.Render(" "+truncateText(m.errText, maxInt(10, innerWidth-2))))
	}
	return out
}

func (m *harnessSettingsModal) view(st styles, maxWidth int, maxHeight int, spinnerFrame string) string {
	boxWidth, innerWidth := resolveOverlayWidths(settingsModalWidth, maxWidth)

	if m.adding {
		return m.viewAddHarnessForm(st, boxWidth, innerWidth, maxHeight, spinnerFrame)
	}
	if m.connectors.editing() {
		return m.viewConnectorsForm(st, boxWidth, innerWidth, maxHeight, spinnerFrame)
	}
	if m.project.inSubView() {
		return m.viewProjectSubView(st, boxWidth, innerWidth, maxHeight, spinnerFrame)
	}
	if m.inWorkflowSubView() {
		return m.viewWorkflowSubView(st, boxWidth, innerWidth, maxHeight, spinnerFrame)
	}

	var body []string
	var hint string
	var primaryLabel string

	switch m.tab {
	case settingsTabProject:
		body, hint, primaryLabel = m.renderProjectTab(st, innerWidth)
	case settingsTabConnectors:
		body, hint, primaryLabel = m.renderConnectorsTab(st, innerWidth)
	case settingsTabWorkflow:
		body, hint, primaryLabel = m.renderWorkflowTab(st, innerWidth)
	case settingsTabAbout:
		body, hint, primaryLabel = m.renderAboutTab(st, innerWidth)
	case settingsTabTools:
		body, hint, primaryLabel = m.renderToolsTab(st, innerWidth)
	default:
		body, hint, primaryLabel = m.renderHarnessesTab(st, innerWidth)
	}

	statusLines := m.settingsStatusLines(st, innerWidth, spinnerFrame)
	cancelLabel := " esc close "
	if m.busy {
		primaryLabel = ""
		cancelLabel = " esc cancel "
		hint = ""
	}
	return m.renderSettingsOverlay(st, boxWidth, maxHeight, body, statusLines, hint, primaryLabel, cancelLabel)
}

func (m *harnessSettingsModal) renderHarnessesTab(st styles, innerWidth int) ([]string, string, string) {
	body := []string{
		st.overlaySection.Render(" harnesses"),
		st.overlaySubtitle.Render(truncateText(" enabled harnesses appear in the dispatch wizard", innerWidth)),
		"",
	}
	if len(m.items) == 0 {
		body = append(body, st.overlayMuted.Render("   no harnesses configured"))
		return body, "q/e tab · n add profile · o setup", ""
	}
	end := minInt(len(m.items), m.offset+settingsMaxRows)
	for i := m.offset; i < end; i++ {
		body = append(body, renderHarnessCheckRow(st, m.items[i], innerWidth, i == m.cursor))
	}
	return body, "j/k move · q/e tab · n add profile · o setup", " ↵ toggle "
}

func (m *harnessSettingsModal) renderToolsTab(st styles, innerWidth int) ([]string, string, string) {
	info := m.dispatchInstallInfo()
	body := []string{
		st.overlaySection.Render(" tools & updates"),
		st.overlaySubtitle.Render(truncateText(" manage dispatch updates, machines, and companion cli tools", innerWidth)),
		"",
		renderDispatchToolRow(st, innerWidth, m.toolCursor == 0, m.dispatchVersion(), info, m.updateNotice),
	}
	for i, t := range m.tools {
		body = append(body, renderToolCheckRow(st, t, innerWidth, m.toolCursor == i+1))
	}
	body = append(body, "", renderReplayOnboardingRow(st, innerWidth, m.toolCursor == len(m.tools)+1))
	remotes := m.servers.remotes()
	if len(remotes) > 0 {
		body = append(body, m.renderMachinesSummaryRow(st, innerWidth, m.toolCursor == len(m.tools)+2))
		for _, r := range m.servers.rows() {
			ver := r.versionText()
			if ver == "" {
				ver = r.stateText()
			}
			style := st.overlayMuted
			if r.behind() {
				style = st.overlayWarn
			}
			line := fmt.Sprintf("   %s · %s", r.alias, ver)
			body = append(body, style.Render(truncateText(line, maxInt(10, innerWidth-2))))
		}
	}
	primaryLabel := " ↵ update "
	switch {
	case m.toolCursor == len(m.tools)+1:
		primaryLabel = " ↵ replay onboarding "
	case len(remotes) > 0 && m.toolCursor == len(m.tools)+2:
		primaryLabel = " ↵ manage machines "
	case m.toolCursor == 0:
		switch {
		case info.CanSelfUpdate:
			primaryLabel = " ↵ update "
		case strings.TrimSpace(info.UpdateCommand) != "":
			primaryLabel = " ↵ copy command "
		default:
			primaryLabel = " ↵ info "
		}
	case m.toolCursor > 0 && m.toolCursor-1 < len(m.tools):
		sel := m.tools[m.toolCursor-1]
		if !sel.Installed {
			switch {
			case sel.CanInstall:
				primaryLabel = " ↵ install "
			case strings.TrimSpace(sel.ManualURL) != "":
				primaryLabel = " ↵ show manual url "
			default:
				primaryLabel = " ↵ info "
			}
		}
	}
	hint := "j/k move · q/e tab · c check · i install · u update · I/U all · o setup"
	if m.manualURL != "" {
		body = append(body, "", st.overlaySection.Render(" manual install · "+m.manualTool))
		urlWidth := maxInt(10, innerWidth-2)
		for _, line := range wrapVerbatim(m.manualURL, urlWidth) {
			body = append(body, st.overlayAuto.Render(" "+line))
		}
		body = append(body, st.overlayLine.Render(" ")+joinCaps(
			st.capFor(capText("y"), "copy url", st.overlayLine),
			st.capFor(capText("O"), "open url", st.overlayLine)))
	}
	return body, hint, primaryLabel
}

func (m *harnessSettingsModal) renderConnectorsTab(st styles, innerWidth int) ([]string, string, string) {
	c := m.connectors
	body := []string{
		st.overlaySection.Render(" connectors"),
		st.overlaySubtitle.Render(truncateText(" issue source connectors and authentication", innerWidth)),
		"",
	}
	if c == nil || len(c.items) == 0 {
		body = append(body, st.overlayMuted.Render("   no issue source connectors registered"))
		return body, "q/e tab", ""
	}
	for i, item := range c.items {
		body = append(body, renderConnectorCheckRow(st, item, innerWidth, i == c.cursor))
	}
	hint := "j/k move · q/e tab"
	primaryLabel := ""
	if sel, ok := c.selected(); ok && sel.name == model.SourceLinear {
		oauth := issues.NewLinearOAuthClient(c.cfg)
		clientStatus := "not configured"
		if oauth.Configured() {
			clientStatus = fmt.Sprintf("configured (%s)", oauth.ClientIDOrigin)
		}
		body = append(body,
			"",
			st.overlaySection.Render(" linear auth"),
			st.overlayMuted.Render(truncateText(" oauth client id: "+clientStatus+" · callback: "+oauth.RedirectURI, innerWidth)),
		)
		hint = "j/k move · q/e tab · a api key · c client id · o oauth · x clear"
		primaryLabel = " ↵ api key "
		if strings.TrimSpace(c.lastAuthorizeURL) != "" {
			body = append(body, "", st.overlaySection.Render(" authorize url"))
			for _, line := range wrapVerbatim(c.lastAuthorizeURL, maxInt(10, innerWidth-3)) {
				body = append(body, " "+st.overlayAuto.Render(line))
			}
			body = append(body, st.overlayLine.Render(" ")+joinCaps(
				st.capFor(capText("y"), "copy url", st.overlayLine),
				st.capFor(capText("O"), "open url", st.overlayLine)))
		}
		if c.confirmClear {
			hint = strings.TrimSuffix(hint, " · x clear")
		}
	}
	return body, hint, primaryLabel
}

func (m *harnessSettingsModal) viewAddHarnessForm(st styles, boxWidth, innerWidth int, maxHeight int, spinnerFrame string) string {
	adapterItems := make([]tabItem, 0, len(baseAdapterChoices))
	for i, a := range baseAdapterChoices {
		adapterItems = append(adapterItems, tabItem{label: a, active: i == m.adapterIdx})
	}
	nameLbl := st.overlaySubtitle.Render("   profile name")
	if m.formField == 0 {
		nameLbl = st.overlaySection.Render(" ▸ profile name")
	}
	adapterLbl := st.overlaySubtitle.Render("   base adapter")
	if m.formField == 1 {
		adapterLbl = st.overlaySection.Render(" ▸ base adapter")
	}
	envLbl := st.overlaySubtitle.Render("   env override (optional, e.g. CLAUDE_CONFIG_DIR=~/.claude-work)")
	if m.formField == 2 {
		envLbl = st.overlaySection.Render(" ▸ env override (optional, e.g. CLAUDE_CONFIG_DIR=~/.claude-work)")
	}

	body := []string{
		st.overlaySection.Render(" add harness profile"),
		st.overlaySubtitle.Render(truncateText(" create a named profile saved to ~/.dispatch/config.yaml", innerWidth)),
		"",
		nameLbl,
		renderOverlayFormField(st, &m.nameInput, innerWidth, m.formField == 0),
		"",
		adapterLbl,
		st.overlayLine.Render("   ") + renderOverlayTabBar(st, adapterItems, maxInt(8, innerWidth-3)),
		"",
		envLbl,
		renderOverlayFormField(st, &m.envInput, innerWidth, m.formField == 2),
	}
	statusLines := m.settingsStatusLines(st, innerWidth, spinnerFrame)
	hint := "tab next field"
	if m.formField == 1 {
		hint = "tab next field · h/l choose"
	}
	return m.renderSettingsOverlay(st, boxWidth, maxHeight, body, statusLines, hint, " ↵ save ", " esc back ")
}

func (m *harnessSettingsModal) viewConnectorsForm(st styles, boxWidth, innerWidth int, maxHeight int, spinnerFrame string) string {
	c := m.connectors
	var title, subtitle, label string
	switch c.editMode {
	case connectorEditLinearAPIKey:
		title = " linear personal api key"
		subtitle = " linear → settings → account → security & access → personal api keys"
		label = " api key (saved to ~/.dispatch/config.yaml at mode 0600)"
	case connectorEditLinearOAuthClientID:
		title = " linear oauth client id"
		redirect := config.DefaultLinearOAuthRedirect
		if c.cfg != nil {
			redirect = c.cfg.LinearOAuthRedirectURI()
		}
		subtitle = fmt.Sprintf(" public (pkce) oauth app with callback %s", redirect)
		label = " client id (saved to linear.oauth_client_id)"
	}
	body := []string{
		st.overlaySection.Render(title),
		st.overlaySubtitle.Render(truncateText(subtitle, innerWidth)),
		"",
		st.overlaySection.Render(" ▸" + label),
		renderOverlayFormField(st, &c.input, innerWidth, true),
	}
	statusLines := m.settingsStatusLines(st, innerWidth, spinnerFrame)
	return m.renderSettingsOverlay(st, boxWidth, maxHeight, body, statusLines, "paste or type", " ↵ save ", " esc back ")
}

func parseEnvOverrides(raw string) (map[string]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	parts := strings.Fields(raw)
	out := make(map[string]string, len(parts))
	for _, p := range parts {
		k, v, ok := strings.Cut(p, "=")
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if !ok || k == "" || v == "" {
			return nil, fmt.Errorf("env override must be KEY=VALUE (got %q)", p)
		}
		out[k] = v
	}
	return out, nil
}

func formatEnvSummary(env map[string]string) string {
	if len(env) == 0 {
		return ""
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%s", k, shortenHome(env[k])))
	}
	return strings.Join(parts, " ")
}
