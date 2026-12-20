package tui

import (
	"fmt"
	"sort"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/tools"
)

const (
	settingsModalWidth   = 76
	settingsMinBodyLines = 12
)

func (m *harnessSettingsModal) toolsNeedAttention() bool {
	for _, t := range m.tools {
		if t.Required && !t.Installed {
			return true
		}
	}
	return false
}

func (m *harnessSettingsModal) renderSettingsTabBar(st styles) string {
	toolsBadge := m.toolsNeedAttention()
	labelFor := func(t settingsTab) (string, bool) {
		switch t {
		case settingsTabProject:
			return "project", false
		case settingsTabTools:
			return "tools", toolsBadge
		case settingsTabConnectors:
			return "connectors", false
		default:
			return "harnesses", false
		}
	}
	tabs := m.visibleTabs()
	parts := make([]string, 0, len(tabs))
	for _, tab := range tabs {
		label, badge := labelFor(tab)
		active := m.tab == tab
		if active {
			lbl := " " + label + " "
			if badge {
				lbl = " ● " + label + " "
			}
			parts = append(parts, st.settingsTabAct.Render(lbl))
			continue
		}
		if badge {
			parts = append(parts, " "+st.settingsTabBadge.Render("●")+" "+st.settingsTabInact.Render(label+" "))
		} else {
			parts = append(parts, st.settingsTabInact.Render(" "+label+" "))
		}
	}
	return strings.Join(parts, " ")
}

func (m *harnessSettingsModal) renderSettingsShell(
	st styles,
	boxWidth int,
	innerWidth int,
	body []string,
	statusLines []string,
	hint string,
	primaryLabel string,
	cancelLabel string,
) string {
	lines := make([]string, 0, settingsMinBodyLines+8)
	lines = append(lines,
		st.settingsTitle.Render(" settings"),
		m.renderSettingsTabBar(st),
		st.settingsRule.Render(strings.Repeat("─", innerWidth)),
		"",
	)

	content := make([]string, 0, maxInt(settingsMinBodyLines, len(body)+len(statusLines)))
	content = append(content, body...)
	minBody := settingsMinBodyLines - len(statusLines)
	for len(content) < minBody {
		content = append(content, "")
	}
	if len(statusLines) > 0 {
		content = append(content, statusLines...)
	}
	lines = append(lines, content...)

	lines = append(lines,
		st.modalHint.Render(truncateText(" "+hint, innerWidth)),
		renderSettingsButtonRow(st, innerWidth, primaryLabel, cancelLabel),
	)

	return st.settingsBox.Width(boxWidth).Render(lipgloss.JoinVertical(lipgloss.Left, lines...))
}

func renderSettingsButtonRow(st styles, innerWidth int, primaryLabel string, cancelLabel string) string {
	cancelBtn := st.settingsBtnSec.Render(cancelLabel)
	row := cancelBtn
	if primaryLabel != "" {
		row = st.settingsBtnPrim.Render(primaryLabel) + "  " + cancelBtn
	}
	return lipgloss.PlaceHorizontal(innerWidth, lipgloss.Center, row)
}

func renderSettingsChoiceRow(st styles, innerWidth int, plain string, selected bool) string {
	if selected {
		text := truncateText(" ▸ "+plain, innerWidth)
		return st.settingsRowSel.Width(innerWidth).Render(text)
	}
	return st.rowNormal.Render(truncateText("   "+plain, innerWidth))
}

func renderSettingsHarnessRow(st styles, item harness.HarnessInfo, innerWidth int, selected bool) string {
	var badges []string
	if item.AutoDetected {
		badges = append(badges, "(auto)")
	}
	if !item.Installed {
		badges = append(badges, "(not installed)")
	}
	if envStr := formatEnvSummary(item.Env); envStr != "" {
		badges = append(badges, envStr)
	}
	meta := ""
	if len(badges) > 0 {
		meta = "  " + strings.Join(badges, " ")
	}
	markPlain := "○"
	if item.Enabled {
		markPlain = "✓"
	}
	if selected {
		text := truncateText(item.Name+meta, maxInt(8, innerWidth-6)) + " " + markPlain
		return renderSettingsChoiceRow(st, innerWidth, text, true)
	}

	markStyled := st.checkDisabled.Render("○")
	if item.Enabled {
		markStyled = st.checkEnabled.Render("✓")
	}
	extraParts := make([]string, 0, 3)
	if item.AutoDetected {
		extraParts = append(extraParts, st.badgeAuto.Render("(auto)"))
	}
	if !item.Installed {
		extraParts = append(extraParts, st.badgeWarn.Render("(not installed)"))
	}
	if envStr := formatEnvSummary(item.Env); envStr != "" {
		budget := maxInt(10, innerWidth-len(item.Name)-26)
		extraParts = append(extraParts, st.rowMuted.Render(truncateText(envStr, budget)))
	}
	line := "   " + st.rowNormal.Render(item.Name)
	if len(extraParts) > 0 {
		line += "  " + strings.Join(extraParts, " ")
	}
	return line + " " + markStyled
}

func renderSettingsDispatchRow(st styles, innerWidth int, selected bool) string {
	if selected {
		text := truncateText("dispatch (self) - Dispatch CLI & TUI", maxInt(8, innerWidth-6)) + " ✓"
		return renderSettingsChoiceRow(st, innerWidth, text, true)
	}
	descBudget := maxInt(8, innerWidth-26)
	return "   " + st.rowNormal.Render("dispatch") + " " + st.badgeAuto.Render("(self)") + " " + st.rowMuted.Render(truncateText("- Dispatch CLI & TUI", descBudget)) + " " + st.checkEnabled.Render("✓")
}

func renderSettingsToolRow(st styles, tool tools.ToolStatus, innerWidth int, selected bool) string {
	reqPlain := "(optional)"
	if tool.Required {
		reqPlain = "(required)"
	}
	desc := tool.Description
	if !tool.Installed && !tool.CanInstall && tool.ManualURL != "" {
		desc = "manual: " + tool.ManualURL
	}
	if selected {
		mark := "○"
		if tool.Installed {
			mark = "✓"
		}
		text := truncateText(fmt.Sprintf("%s %s - %s", tool.Name, reqPlain, desc), maxInt(8, innerWidth-6)) + " " + mark
		return renderSettingsChoiceRow(st, innerWidth, text, true)
	}
	icon := st.badgeWarn.Render("○")
	if tool.Installed {
		icon = st.checkEnabled.Render("✓")
	}
	reqStyled := st.rowMuted.Render(reqPlain)
	if tool.Required && !tool.Installed {
		reqStyled = st.badgeWarn.Render(reqPlain)
	}
	descBudget := maxInt(8, innerWidth-8-len(tool.Name)-len(reqPlain)-3)
	return "   " + st.rowNormal.Render(tool.Name) + " " + reqStyled + " " + st.rowMuted.Render(truncateText("- "+desc, descBudget)) + " " + icon
}

func renderSettingsConnectorRow(st styles, item connectorSettingsItem, innerWidth int, selected bool) string {
	if selected {
		mark := "○"
		if item.available {
			mark = "✓"
		}
		text := truncateText(fmt.Sprintf("%s (%s) - %s", item.displayName, item.kind, item.note), maxInt(8, innerWidth-6)) + " " + mark
		return renderSettingsChoiceRow(st, innerWidth, text, true)
	}
	icon := st.checkDisabled.Render("○")
	if item.available {
		icon = st.checkEnabled.Render("✓")
	}
	budget := maxInt(8, innerWidth-len(item.displayName)-len(item.kind)-12)
	return "   " + st.rowNormal.Render(item.displayName) + " " + st.badgeAuto.Render("("+item.kind+")") + " " + st.rowMuted.Render(truncateText("- "+item.note, budget)) + " " + icon
}

func (m *harnessSettingsModal) settingsStatusLines(st styles, innerWidth int, spinnerFrame string) []string {
	var out []string
	if m.busy && m.busyText != "" {
		out = append(out, " "+renderStatusIcon(model.RunWorking, spinnerFrame)+" "+st.modalSubtitle.Render(truncateText(m.busyText, maxInt(10, innerWidth-4))))
	}
	if m.statusMsg != "" {
		out = append(out, " "+st.stepDone.Render(truncateText(m.statusMsg, maxInt(10, innerWidth-2))))
	}
	if m.errText != "" {
		out = append(out, " "+st.modalErr.Render(truncateText(m.errText, maxInt(10, innerWidth-2))))
	}
	return out
}

func (m *harnessSettingsModal) view(st styles, maxWidth int, spinnerFrame string) string {
	boxWidth := settingsModalWidth
	if maxWidth > 0 && maxWidth-4 < boxWidth {
		boxWidth = maxWidth - 4
	}
	if boxWidth < 44 {
		boxWidth = 44
	}
	innerWidth := boxWidth - 2
	m.nameInput.SetWidth(maxInt(20, innerWidth-6))
	m.envInput.SetWidth(maxInt(20, innerWidth-6))

	if m.adding {
		return m.viewAddHarnessForm(st, boxWidth, innerWidth, spinnerFrame)
	}
	if m.connectors.editing() {
		return m.viewConnectorsForm(st, boxWidth, innerWidth, spinnerFrame)
	}
	if m.project.inSubView() {
		return m.viewProjectSubView(st, boxWidth, innerWidth, spinnerFrame)
	}

	var body []string
	var hint string
	var primaryLabel string

	switch m.tab {
	case settingsTabProject:
		body, hint, primaryLabel = m.renderProjectTab(st, innerWidth)
	case settingsTabConnectors:
		body, hint, primaryLabel = m.renderConnectorsTab(st, innerWidth)
	case settingsTabTools:
		body, hint, primaryLabel = m.renderToolsTab(st, innerWidth)
	default:
		body, hint, primaryLabel = m.renderHarnessesTab(st, innerWidth)
	}

	statusLines := m.settingsStatusLines(st, innerWidth, spinnerFrame)
	return m.renderSettingsShell(st, boxWidth, innerWidth, body, statusLines, hint, primaryLabel, " esc close ")
}

func (m *harnessSettingsModal) renderHarnessesTab(st styles, innerWidth int) ([]string, string, string) {
	body := []string{
		st.settingsSection.Render(" harnesses"),
		st.modalSubtitle.Render(truncateText(" enabled harnesses appear in the dispatch wizard", innerWidth)),
		"",
	}
	if len(m.items) == 0 {
		body = append(body, st.rowMuted.Render("   no harnesses configured"))
		return body, "tab section  n add profile  o setup", ""
	}
	end := minInt(len(m.items), m.offset+settingsMaxRows)
	for i := m.offset; i < end; i++ {
		body = append(body, renderSettingsHarnessRow(st, m.items[i], innerWidth, i == m.cursor))
	}
	return body, "↑↓ select  tab section  n add profile  o setup", " ↵ toggle "
}

func (m *harnessSettingsModal) renderToolsTab(st styles, innerWidth int) ([]string, string, string) {
	body := []string{
		st.settingsSection.Render(" tools & updates"),
		st.modalSubtitle.Render(truncateText(" manage dispatch updates and companion cli tools", innerWidth)),
		"",
		renderSettingsDispatchRow(st, innerWidth, m.toolCursor == 0),
	}
	for i, t := range m.tools {
		body = append(body, renderSettingsToolRow(st, t, innerWidth, m.toolCursor == i+1))
	}
	primaryLabel := " ↵ update "
	if m.toolCursor > 0 && m.toolCursor-1 < len(m.tools) {
		sel := m.tools[m.toolCursor-1]
		if !sel.Installed {
			if sel.CanInstall {
				primaryLabel = " ↵ install "
			} else {
				primaryLabel = ""
			}
		}
	}
	return body, "↑↓ select  tab section  i install  u update  I/U all  o setup", primaryLabel
}

func (m *harnessSettingsModal) renderConnectorsTab(st styles, innerWidth int) ([]string, string, string) {
	c := m.connectors
	body := []string{
		st.settingsSection.Render(" connectors"),
		st.modalSubtitle.Render(truncateText(" issue source connectors and authentication", innerWidth)),
		"",
	}
	if c == nil || len(c.items) == 0 {
		body = append(body, st.rowMuted.Render("   no issue source connectors registered"))
		return body, "tab section", ""
	}
	for i, item := range c.items {
		body = append(body, renderSettingsConnectorRow(st, item, innerWidth, i == c.cursor))
	}
	hint := "↑↓ select  tab section"
	primaryLabel := ""
	if sel, ok := c.selected(); ok && sel.name == model.SourceLinear {
		oauth := issues.NewLinearOAuthClient(c.cfg)
		clientStatus := "not configured"
		if oauth.Configured() {
			clientStatus = fmt.Sprintf("configured (%s)", oauth.ClientIDOrigin)
		}
		body = append(body,
			"",
			st.settingsSection.Render(" linear auth"),
			st.rowMuted.Render(truncateText(" oauth client id: "+clientStatus+" · callback: "+oauth.RedirectURI, innerWidth)),
		)
		hint = "↑↓ select  tab section  a api key  c client id  o oauth  x clear"
		primaryLabel = " ↵ api key "
	}
	return body, hint, primaryLabel
}

func (m *harnessSettingsModal) viewAddHarnessForm(st styles, boxWidth, innerWidth int, spinnerFrame string) string {
	adapterParts := make([]string, 0, len(baseAdapterChoices))
	for i, a := range baseAdapterChoices {
		if i == m.adapterIdx {
			adapterParts = append(adapterParts, st.settingsTabAct.Render(" "+a+" "))
		} else {
			adapterParts = append(adapterParts, st.settingsTabInact.Render(" "+a+" "))
		}
	}
	nameLbl := "profile name"
	adapterLbl := "base adapter (←/→ or 1-5)"
	envLbl := "env override (optional, e.g. CLAUDE_CONFIG_DIR=~/.claude-work)"
	if m.formField == 0 {
		nameLbl = st.settingsSection.Render(" ▸ " + nameLbl)
	} else {
		nameLbl = st.modalSubtitle.Render("   " + nameLbl)
	}
	if m.formField == 1 {
		adapterLbl = st.settingsSection.Render(" ▸ " + adapterLbl)
	} else {
		adapterLbl = st.modalSubtitle.Render("   " + adapterLbl)
	}
	if m.formField == 2 {
		envLbl = st.settingsSection.Render(" ▸ " + envLbl)
	} else {
		envLbl = st.modalSubtitle.Render("   " + envLbl)
	}

	body := []string{
		st.settingsSection.Render(" add harness profile"),
		st.modalSubtitle.Render(truncateText(" create a named profile saved to ~/.dispatch/config.yaml", innerWidth)),
		"",
		nameLbl,
		"   " + m.nameInput.View(),
		"",
		adapterLbl,
		"   " + strings.Join(adapterParts, " "),
		"",
		envLbl,
		"   " + m.envInput.View(),
	}
	statusLines := m.settingsStatusLines(st, innerWidth, spinnerFrame)
	return m.renderSettingsShell(st, boxWidth, innerWidth, body, statusLines, "tab field  enter next/save", " ↵ save ", " esc back ")
}

func (m *harnessSettingsModal) viewConnectorsForm(st styles, boxWidth, innerWidth int, spinnerFrame string) string {
	c := m.connectors
	c.input.SetWidth(maxInt(20, innerWidth-6))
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
		st.settingsSection.Render(title),
		st.modalSubtitle.Render(truncateText(subtitle, innerWidth)),
		"",
		st.settingsSection.Render(" ▸" + label),
		"   " + c.input.View(),
	}
	statusLines := m.settingsStatusLines(st, innerWidth, spinnerFrame)
	return m.renderSettingsShell(st, boxWidth, innerWidth, body, statusLines, "paste or type  enter save", " ↵ save ", " esc back ")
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
