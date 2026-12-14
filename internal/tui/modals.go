package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/gitinfo"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/hosts"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/Kareeme246/dispatch/internal/tools"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type projectAddedMsg struct {
	project model.Project
	err     error
}

type hostRegisteredMsg struct {
	result hosts.RegisterResult
	err    error
}

type toolActionDoneMsg struct {
	source     string
	action     string
	results    []tools.ActionResult
	selfUpdate *tools.SelfUpdateResult
	err        error
}

type explorerEntryKind int

const (
	entryAddCurrent explorerEntryKind = iota
	entryParent
	entryDir
)

const explorerMaxRows = 12

type explorerEntry struct {
	kind  explorerEntryKind
	name  string
	path  string
	isGit bool
}

type addProjectModal struct {
	currentDir string
	entries    []explorerEntry
	cursor     int
	offset     int
	manualMode bool
	input      textinput.Model
	runner     execx.Runner
	store      *store.Store
	busy       bool
	errText    string
}

func newAddProjectModal(runner execx.Runner, st *store.Store) *addProjectModal {
	return newAddProjectModalAt(runner, st, "")
}

func newAddProjectModalAt(runner execx.Runner, st *store.Store, startDir string) *addProjectModal {
	ti := textinput.New()
	ti.Placeholder = "~/projects/my-repo"
	ti.CharLimit = 256
	ti.Width = 56

	dir := strings.TrimSpace(startDir)
	if dir == "" {
		dir = defaultExplorerDir()
	}

	m := &addProjectModal{
		input:  ti,
		runner: runner,
		store:  st,
	}
	m.loadDir(dir, "")
	return m
}

func defaultExplorerDir() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		if wd, werr := os.Getwd(); werr == nil {
			return wd
		}
		return "."
	}
	candidates := []string{
		filepath.Join(home, "projects"),
		filepath.Join(home, "workspace"),
		filepath.Join(home, "src"),
		home,
	}
	for _, c := range candidates {
		if isExistingDir(c) {
			return c
		}
	}
	return home
}

func isExistingDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func isGitDir(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

func isDirEntry(parent string, entry os.DirEntry) bool {
	if entry.IsDir() {
		return true
	}
	if entry.Type()&os.ModeSymlink != 0 {
		info, err := os.Stat(filepath.Join(parent, entry.Name()))
		return err == nil && info.IsDir()
	}
	return false
}

func (m *addProjectModal) loadDir(dir string, focusName string) {
	cleaned := expandTilde(dir)
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}

	dirEntries, err := os.ReadDir(cleaned)
	if err != nil {
		m.errText = fmt.Sprintf("Cannot read %s: %v", cleaned, err)
		if m.currentDir == "" {
			m.currentDir = cleaned
		}
		return
	}

	entries := make([]explorerEntry, 0, len(dirEntries)+2)
	if isGitDir(cleaned) {
		entries = append(entries, explorerEntry{
			kind:  entryAddCurrent,
			name:  "[+ Add current directory]",
			path:  cleaned,
			isGit: true,
		})
	}
	parent := filepath.Dir(cleaned)
	if parent != cleaned {
		entries = append(entries, explorerEntry{
			kind: entryParent,
			name: ".. (parent directory)",
			path: parent,
		})
	}

	subdirs := make([]explorerEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if !isDirEntry(cleaned, de) {
			continue
		}
		full := filepath.Join(cleaned, name)
		subdirs = append(subdirs, explorerEntry{
			kind:  entryDir,
			name:  name,
			path:  full,
			isGit: isGitDir(full),
		})
	}
	sort.Slice(subdirs, func(i, j int) bool {
		li := strings.ToLower(subdirs[i].name)
		lj := strings.ToLower(subdirs[j].name)
		if li != lj {
			return li < lj
		}
		return subdirs[i].name < subdirs[j].name
	})
	entries = append(entries, subdirs...)

	m.currentDir = cleaned
	m.entries = entries
	m.cursor = 0
	m.offset = 0
	m.errText = ""

	if focusName != "" {
		for i, e := range m.entries {
			if e.kind == entryDir && e.name == focusName {
				m.cursor = i
				break
			}
		}
	}
	m.offset = adjustOffset(m.cursor, m.offset, explorerMaxRows, len(m.entries))
}

func (m *addProjectModal) submitPathCmd(rawPath string) tea.Cmd {
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" {
		m.errText = "Please enter a local git repository path"
		return nil
	}
	m.busy = true
	m.errText = ""
	runner := m.runner
	st := m.store
	return func() tea.Msg {
		expanded := expandTilde(rawPath)
		info, err := gitinfo.Inspect(context.Background(), runner, expanded)
		if err != nil {
			return projectAddedMsg{err: err}
		}
		proj := model.Project{
			Name:      info.Name,
			LocalPath: info.RootPath,
			RemoteURL: info.RemoteURL,
			GitHost:   info.Host,
			Owner:     info.Owner,
			Repo:      info.Repo,
		}
		if st != nil {
			saved, saveErr := st.UpsertProject(proj)
			if saveErr != nil {
				return projectAddedMsg{err: saveErr}
			}
			proj = saved
		}
		return projectAddedMsg{project: proj}
	}
}

func (m *addProjectModal) update(msg tea.Msg) (closed bool, added *model.Project, cmd tea.Cmd) {
	switch msg := msg.(type) {
	case projectAddedMsg:
		m.busy = false
		if msg.err != nil {
			m.errText = msg.err.Error()
			return false, nil, nil
		}
		p := msg.project
		return true, &p, nil
	case tea.KeyMsg:
		if m.busy {
			return false, nil, nil
		}
		if m.manualMode {
			switch msg.String() {
			case "esc":
				return true, nil, nil
			case "tab":
				m.manualMode = false
				m.input.Blur()
				m.errText = ""
				return false, nil, nil
			case "enter":
				return false, nil, m.submitPathCmd(m.input.Value())
			default:
				var tiCmd tea.Cmd
				m.input, tiCmd = m.input.Update(msg)
				return false, nil, tiCmd
			}
		}

		m.errText = ""
		switch msg.String() {
		case "esc":
			return true, nil, nil
		case "t":
			m.manualMode = true
			m.input.Focus()
			return false, nil, textinput.Blink
		case "j", "down":
			if m.cursor < len(m.entries)-1 {
				m.cursor++
				m.offset = adjustOffset(m.cursor, m.offset, explorerMaxRows, len(m.entries))
			}
			return false, nil, nil
		case "k", "up":
			if m.cursor > 0 {
				m.cursor--
				m.offset = adjustOffset(m.cursor, m.offset, explorerMaxRows, len(m.entries))
			}
			return false, nil, nil
		case "g":
			m.cursor = 0
			m.offset = adjustOffset(m.cursor, m.offset, explorerMaxRows, len(m.entries))
			return false, nil, nil
		case "G":
			if len(m.entries) > 0 {
				m.cursor = len(m.entries) - 1
				m.offset = adjustOffset(m.cursor, m.offset, explorerMaxRows, len(m.entries))
			}
			return false, nil, nil
		case "backspace", "h", "left":
			parent := filepath.Dir(m.currentDir)
			if parent != m.currentDir {
				prevName := filepath.Base(m.currentDir)
				m.loadDir(parent, prevName)
			}
			return false, nil, nil
		case "enter", "l", "right":
			if m.cursor >= 0 && m.cursor < len(m.entries) {
				entry := m.entries[m.cursor]
				switch entry.kind {
				case entryAddCurrent:
					return false, nil, m.submitPathCmd(entry.path)
				case entryParent:
					prevName := filepath.Base(m.currentDir)
					m.loadDir(entry.path, prevName)
				case entryDir:
					m.loadDir(entry.path, "")
				}
			}
			return false, nil, nil
		case " ":
			if m.cursor >= 0 && m.cursor < len(m.entries) {
				entry := m.entries[m.cursor]
				if entry.kind == entryAddCurrent || (entry.kind == entryDir && entry.isGit) {
					return false, nil, m.submitPathCmd(entry.path)
				}
				m.errText = "Not a git repository - select a [git] folder or press Enter to browse"
			}
			return false, nil, nil
		}
		return false, nil, nil
	}
	if m.manualMode {
		var tiCmd tea.Cmd
		m.input, tiCmd = m.input.Update(msg)
		return false, nil, tiCmd
	}
	return false, nil, nil
}

func (m *addProjectModal) view(st styles, maxWidth int) string {
	boxWidth := 74
	if maxWidth > 0 && maxWidth-6 < boxWidth {
		boxWidth = maxWidth - 6
	}
	if boxWidth < 40 {
		boxWidth = 40
	}
	innerWidth := boxWidth - 6
	m.input.Width = innerWidth - 4

	if m.manualMode {
		lines := []string{
			st.modalTitle.Render("Add Project - Manual Path"),
			st.modalSubtitle.Render("Enter the local path to a Git repository (~ is expanded):"),
			"",
			m.input.View(),
		}
		if m.busy {
			lines = append(lines, "", st.modalSubtitle.Render("Inspecting git repository..."))
		}
		if m.errText != "" {
			lines = append(lines, "", st.modalErr.Render(truncateText(m.errText, innerWidth)))
		}
		lines = append(lines, "", st.modalHint.Render("Enter add project · Tab back to explorer · Esc close"))
		return st.modalBox.Width(boxWidth).Render(lipgloss.JoinVertical(lipgloss.Left, lines...))
	}

	pathDisplay := shortenHome(m.currentDir)
	lines := []string{
		st.modalTitle.Render("Add Project - Directory Explorer"),
		st.sectionLabel.Render(truncateText(pathDisplay, innerWidth)),
		st.rowMuted.Render(strings.Repeat("─", innerWidth)),
	}

	if len(m.entries) == 0 {
		lines = append(lines, st.rowMuted.Render("(empty directory)"))
	} else {
		end := minInt(len(m.entries), m.offset+explorerMaxRows)
		for i := m.offset; i < end; i++ {
			e := m.entries[i]
			selected := i == m.cursor
			switch e.kind {
			case entryAddCurrent:
				label := truncateText(e.name, innerWidth-2)
				if selected {
					lines = append(lines, st.rowAddSelected.Width(innerWidth).Render("▸ "+label))
				} else {
					lines = append(lines, st.rowAdd.Render("  "+label))
				}
			case entryParent:
				label := truncateText(e.name, innerWidth-2)
				if selected {
					lines = append(lines, st.rowSelected.Width(innerWidth).Render("▸ "+label))
				} else {
					lines = append(lines, st.rowMuted.Render("  "+label))
				}
			case entryDir:
				if e.isGit {
					badgePlain := " [git]"
					nameBudget := maxInt(8, innerWidth-2-len(badgePlain))
					namePart := truncateText(e.name+"/", nameBudget)
					if selected {
						lines = append(lines, st.rowSelected.Width(innerWidth-len(badgePlain)).Render("▸ "+namePart)+st.badgeGit.Render(badgePlain))
					} else {
						lines = append(lines, st.rowNormal.Render("  "+namePart)+st.badgeGit.Render(badgePlain))
					}
				} else {
					label := truncateText(e.name+"/", innerWidth-2)
					if selected {
						lines = append(lines, st.rowSelected.Width(innerWidth).Render("▸ "+label))
					} else {
						lines = append(lines, st.rowNormal.Render("  "+label))
					}
				}
			}
		}
	}

	if m.busy {
		lines = append(lines, "", st.modalSubtitle.Render("Inspecting git repository..."))
	}
	if m.errText != "" {
		lines = append(lines, "", st.modalErr.Render(truncateText(m.errText, innerWidth)))
	}
	lines = append(lines, "", st.modalHint.Render("j/k move · Enter/l open · Space add [git] · h/Bksp up · t type path · Esc close"))
	return st.modalBox.Width(boxWidth).Render(lipgloss.JoinVertical(lipgloss.Left, lines...))
}

var baseAdapterChoices = []string{"claude", "agy", "codex", "pi", "opencode"}

const settingsMaxRows = 12

type settingsTab int

const (
	settingsTabHarnesses settingsTab = iota
	settingsTabTools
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

func installToolCmd(source string, mgr *tools.Manager, name string) tea.Cmd {
	return func() tea.Msg {
		if mgr == nil {
			return toolActionDoneMsg{source: source, action: "install", err: fmt.Errorf("tool manager unavailable")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		res := mgr.Install(ctx, name)
		return toolActionDoneMsg{source: source, action: "install", results: []tools.ActionResult{res}}
	}
}

func updateToolCmd(source string, mgr *tools.Manager, name string) tea.Cmd {
	return func() tea.Msg {
		if mgr == nil {
			return toolActionDoneMsg{source: source, action: "update", err: fmt.Errorf("tool manager unavailable")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		res := mgr.Update(ctx, name)
		return toolActionDoneMsg{source: source, action: "update", results: []tools.ActionResult{res}}
	}
}

func installMissingToolsCmd(source string, mgr *tools.Manager) tea.Cmd {
	return func() tea.Msg {
		if mgr == nil {
			return toolActionDoneMsg{source: source, action: "install-missing", err: fmt.Errorf("tool manager unavailable")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		results := mgr.InstallMissing(ctx)
		return toolActionDoneMsg{source: source, action: "install-missing", results: results}
	}
}

func updateInstalledToolsCmd(source string, mgr *tools.Manager) tea.Cmd {
	return func() tea.Msg {
		if mgr == nil {
			return toolActionDoneMsg{source: source, action: "update-installed", err: fmt.Errorf("tool manager unavailable")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		results := mgr.UpdateInstalled(ctx)
		return toolActionDoneMsg{source: source, action: "update-installed", results: results}
	}
}

func selfUpdateCmd(source string, mgr *tools.Manager) tea.Cmd {
	return func() tea.Msg {
		if mgr == nil {
			return toolActionDoneMsg{source: source, action: "self-update", err: fmt.Errorf("tool manager unavailable")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		res, err := mgr.SelfUpdate(ctx, "dev", false)
		return toolActionDoneMsg{source: source, action: "self-update", selfUpdate: &res, err: err}
	}
}

func formatToolActionResult(msg toolActionDoneMsg) (string, string) {
	if msg.selfUpdate != nil {
		if msg.err != nil {
			return "", fmt.Sprintf("dispatch update failed: %v", msg.err)
		}
		if msg.selfUpdate.Updated {
			if msg.selfUpdate.LatestVersion != "" {
				return fmt.Sprintf("Updated dispatch to %s (%s)", msg.selfUpdate.LatestVersion, msg.selfUpdate.Method), ""
			}
			return fmt.Sprintf("Updated dispatch (%s)", msg.selfUpdate.Method), ""
		}
		return "dispatch is up to date", ""
	}
	if msg.err != nil {
		return "", msg.err.Error()
	}
	if len(msg.results) == 0 {
		switch msg.action {
		case "install-missing":
			return "All auto-installable tools are already installed", ""
		case "update-installed":
			return "No auto-updatable installed tools found", ""
		default:
			return "No changes made", ""
		}
	}
	if len(msg.results) == 1 {
		r := msg.results[0]
		if r.OK {
			verb := "Updated"
			if r.Action == "install" {
				verb = "Installed"
			}
			return fmt.Sprintf("%s %s", verb, r.Name), ""
		}
		return "", fmt.Sprintf("%s %s failed: %s", r.Name, r.Action, r.Error)
	}
	okNames := make([]string, 0, len(msg.results))
	failParts := make([]string, 0)
	for _, r := range msg.results {
		if r.OK {
			okNames = append(okNames, r.Name)
		} else {
			failParts = append(failParts, fmt.Sprintf("%s: %s", r.Name, r.Error))
		}
	}
	if len(failParts) == 0 {
		verb := "Updated"
		if msg.action == "install-missing" {
			verb = "Installed"
		}
		return fmt.Sprintf("%s %d tools (%s)", verb, len(okNames), strings.Join(okNames, ", ")), ""
	}
	if len(okNames) > 0 {
		return fmt.Sprintf("%d succeeded (%s)", len(okNames), strings.Join(okNames, ", ")), fmt.Sprintf("%d failed: %s", len(failParts), strings.Join(failParts, "; "))
	}
	return "", fmt.Sprintf("%d failed: %s", len(failParts), strings.Join(failParts, "; "))
}

func renderToolStatusRow(st styles, tool tools.ToolStatus, innerWidth int, selected bool) string {
	icon := st.badgeWarn.Render("○")
	if tool.Installed {
		icon = st.checkEnabled.Render("✓")
	}
	reqPlain := "(optional)"
	if tool.Required {
		reqPlain = "(required)"
	}
	desc := tool.Description
	if !tool.Installed && !tool.CanInstall && tool.ManualURL != "" {
		desc = "manual install: " + tool.ManualURL
	}
	if selected {
		rowPlain := fmt.Sprintf("%s %s - %s", tool.Name, reqPlain, desc)
		return icon + " " + st.rowSelected.Width(maxInt(1, innerWidth-2)).Render("▸ "+truncateText(rowPlain, maxInt(10, innerWidth-4)))
	}
	reqStyled := st.rowMuted.Render(reqPlain)
	if tool.Required && !tool.Installed {
		reqStyled = st.badgeWarn.Render(reqPlain)
	}
	namePart := st.rowNormal.Render("  " + tool.Name)
	descBudget := maxInt(8, innerWidth-4-len(tool.Name)-1-len(reqPlain)-3)
	return icon + " " + namePart + " " + reqStyled + " " + st.rowMuted.Render(truncateText("- "+desc, descBudget))
}

func renderHarnessRow(st styles, item harness.HarnessInfo, innerWidth int, selected bool) string {
	check := st.checkDisabled.Render("○")
	if item.Enabled {
		check = st.checkEnabled.Render("✓")
	}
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
	rowPlain := truncateText(item.Name+meta, maxInt(10, innerWidth-4))
	if selected {
		return check + " " + st.rowSelected.Width(maxInt(1, innerWidth-2)).Render("▸ "+rowPlain)
	}
	namePart := st.rowNormal.Render("  " + item.Name)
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
	if len(extraParts) > 0 {
		return check + " " + namePart + " " + strings.Join(extraParts, " ")
	}
	return check + " " + namePart
}

type onboardingModal struct {
	cfg           *config.Config
	toolMgr       *tools.Manager
	harnessReg    *harness.Registry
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

func newOnboardingModal(cfg *config.Config, toolMgr *tools.Manager, harnessReg *harness.Registry) *onboardingModal {
	m := &onboardingModal{
		cfg:        cfg,
		toolMgr:    toolMgr,
		harnessReg: harnessReg,
		step:       onboardStepTools,
	}
	m.reloadTools()
	m.reloadHarnesses("")
	return m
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
	m.harnessOffset = adjustOffset(m.harnessCursor, m.harnessOffset, settingsMaxRows, len(m.harnesses))
}

func (m *onboardingModal) markCompleted() {
	if m.cfg != nil {
		m.cfg.OnboardingCompleted = true
		_ = m.cfg.Save()
	}
}

func (m *onboardingModal) update(msg tea.Msg) (outcome onboardingOutcome, harnessesChanged bool, cmd tea.Cmd) {
	switch msg := msg.(type) {
	case toolActionDoneMsg:
		m.busy = false
		m.busyText = ""
		m.reloadTools()
		m.statusMsg, m.errText = formatToolActionResult(msg)
		return onboardNone, false, nil

	case tea.KeyMsg:
		if m.busy {
			return onboardNone, false, nil
		}
		m.errText = ""
		switch m.step {
		case onboardStepTools:
			switch msg.String() {
			case "esc":
				m.markCompleted()
				return onboardFinished, false, nil
			case "j", "down":
				if m.toolCursor < len(m.tools)-1 {
					m.toolCursor++
				}
				return onboardNone, false, nil
			case "k", "up":
				if m.toolCursor > 0 {
					m.toolCursor--
				}
				return onboardNone, false, nil
			case "g":
				m.toolCursor = 0
				return onboardNone, false, nil
			case "G":
				if len(m.tools) > 0 {
					m.toolCursor = len(m.tools) - 1
				}
				return onboardNone, false, nil
			case "i":
				if m.toolCursor < 0 || m.toolCursor >= len(m.tools) {
					return onboardNone, false, nil
				}
				t := m.tools[m.toolCursor]
				if t.Installed {
					m.statusMsg = fmt.Sprintf("%s is already installed", t.Name)
					return onboardNone, false, nil
				}
				m.busy = true
				m.busyText = fmt.Sprintf("Installing %s...", t.Name)
				m.statusMsg = ""
				return onboardNone, false, installToolCmd("onboarding", m.toolMgr, t.Name)
			case "u":
				if m.toolCursor < 0 || m.toolCursor >= len(m.tools) {
					return onboardNone, false, nil
				}
				t := m.tools[m.toolCursor]
				m.busy = true
				m.busyText = fmt.Sprintf("Updating %s...", t.Name)
				m.statusMsg = ""
				return onboardNone, false, updateToolCmd("onboarding", m.toolMgr, t.Name)
			case "I":
				m.busy = true
				m.busyText = "Installing missing tools..."
				m.statusMsg = ""
				return onboardNone, false, installMissingToolsCmd("onboarding", m.toolMgr)
			case "U":
				m.busy = true
				m.busyText = "Updating installed tools..."
				m.statusMsg = ""
				return onboardNone, false, updateInstalledToolsCmd("onboarding", m.toolMgr)
			case "enter", "l", "right", "tab":
				m.step = onboardStepHarnesses
				m.statusMsg = ""
				m.errText = ""
				m.reloadHarnesses("")
				return onboardNone, false, nil
			}
			return onboardNone, false, nil

		case onboardStepHarnesses:
			switch msg.String() {
			case "esc":
				m.markCompleted()
				return onboardFinished, false, nil
			case "backspace", "h", "left", "shift+tab":
				m.step = onboardStepTools
				m.statusMsg = ""
				m.errText = ""
				m.reloadTools()
				return onboardNone, false, nil
			case "j", "down":
				if m.harnessCursor < len(m.harnesses)-1 {
					m.harnessCursor++
					m.harnessOffset = adjustOffset(m.harnessCursor, m.harnessOffset, settingsMaxRows, len(m.harnesses))
				}
				return onboardNone, false, nil
			case "k", "up":
				if m.harnessCursor > 0 {
					m.harnessCursor--
					m.harnessOffset = adjustOffset(m.harnessCursor, m.harnessOffset, settingsMaxRows, len(m.harnesses))
				}
				return onboardNone, false, nil
			case "g":
				m.harnessCursor = 0
				m.harnessOffset = adjustOffset(m.harnessCursor, m.harnessOffset, settingsMaxRows, len(m.harnesses))
				return onboardNone, false, nil
			case "G":
				if len(m.harnesses) > 0 {
					m.harnessCursor = len(m.harnesses) - 1
					m.harnessOffset = adjustOffset(m.harnessCursor, m.harnessOffset, settingsMaxRows, len(m.harnesses))
				}
				return onboardNone, false, nil
			case " ":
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
			case "enter", "l", "right", "tab":
				m.step = onboardStepProject
				m.statusMsg = ""
				m.errText = ""
				return onboardNone, false, nil
			}
			return onboardNone, false, nil

		case onboardStepProject:
			switch msg.String() {
			case "enter":
				m.markCompleted()
				return onboardOpenAddProject, false, nil
			case "s", "esc":
				m.markCompleted()
				return onboardFinished, false, nil
			case "backspace", "h", "left", "shift+tab":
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

func (m *onboardingModal) view(st styles, maxWidth int, spinnerFrame string) string {
	boxWidth := 88
	if maxWidth > 0 && maxWidth-6 < boxWidth {
		boxWidth = maxWidth - 6
	}
	if boxWidth < 46 {
		boxWidth = 46
	}
	innerWidth := boxWidth - 6

	stepLabels := []string{
		"1/3 Companion Tools",
		"2/3 Harnesses & Accounts",
		"3/3 Add Your First Project",
	}
	crumbParts := make([]string, 0, len(stepLabels))
	for i, lbl := range stepLabels {
		switch {
		case i < int(m.step):
			crumbParts = append(crumbParts, st.stepDone.Render("✓ "+lbl))
		case i == int(m.step):
			crumbParts = append(crumbParts, st.stepCurrent.Render("▸ "+lbl))
		default:
			crumbParts = append(crumbParts, st.stepPending.Render(lbl))
		}
	}

	lines := []string{
		st.modalTitle.Render("Welcome to Dispatch - Setup Wizard"),
		strings.Join(crumbParts, st.rowMuted.Render(" → ")),
		st.rowMuted.Render(strings.Repeat("─", innerWidth)),
	}

	var hint string
	switch m.step {
	case onboardStepTools:
		lines = append(lines, st.modalSubtitle.Render("Verify companion tools on PATH (install or update inline):"), "")
		if len(m.tools) == 0 {
			lines = append(lines, st.rowMuted.Render("No companion tools configured."))
		} else {
			for i, t := range m.tools {
				lines = append(lines, renderToolStatusRow(st, t, innerWidth, i == m.toolCursor))
			}
		}
		hint = "j/k move · i install · u update · I install missing · U update all · Enter/l/Tab next · Esc finish"

	case onboardStepHarnesses:
		lines = append(lines, st.modalSubtitle.Render("Toggle detected harnesses & $HOME account profiles (saved to ~/.dispatch/config.yaml):"), "")
		if len(m.harnesses) == 0 {
			lines = append(lines, st.rowMuted.Render("No harnesses detected."))
		} else {
			end := minInt(len(m.harnesses), m.harnessOffset+settingsMaxRows)
			for i := m.harnessOffset; i < end; i++ {
				lines = append(lines, renderHarnessRow(st, m.harnesses[i], innerWidth, i == m.harnessCursor))
			}
		}
		hint = "Space toggle · j/k move · Enter/Tab next · Backspace back · Esc finish"

	case onboardStepProject:
		lines = append(lines,
			st.modalSubtitle.Render("Add a local Git repository to start browsing issues and dispatching agents:"),
			"",
			st.rowAddSelected.Width(innerWidth).Render("▸ [Enter] Add Your First Project - open Directory Explorer"),
			st.rowMuted.Render("  [s / Esc] Skip for now - go straight to the Dispatch dashboard"),
		)
		hint = "Enter open Directory Explorer · s/Esc finish · Backspace back"
	}

	if m.busy && m.busyText != "" {
		busyLine := renderStatusIcon(model.RunWorking, spinnerFrame) + " " + st.modalSubtitle.Render(truncateText(m.busyText, innerWidth-2))
		lines = append(lines, "", busyLine)
	}
	if m.statusMsg != "" {
		lines = append(lines, "", st.stepDone.Render(truncateText(m.statusMsg, innerWidth)))
	}
	if m.errText != "" {
		lines = append(lines, "", st.modalErr.Render(truncateText(m.errText, innerWidth)))
	}
	lines = append(lines, "", st.modalHint.Render(hint))
	return st.modalBox.Width(boxWidth).Render(lipgloss.JoinVertical(lipgloss.Left, lines...))
}

type harnessSettingsModal struct {
	reg        *harness.Registry
	toolMgr    *tools.Manager
	tab        settingsTab
	items      []harness.HarnessInfo
	cursor     int
	offset     int
	tools      []tools.ToolStatus
	toolCursor int
	adding     bool
	formField  int
	nameInput  textinput.Model
	adapterIdx int
	envInput   textinput.Model
	busy       bool
	busyText   string
	errText    string
	statusMsg  string
}

func newHarnessSettingsModal(reg *harness.Registry, toolMgr *tools.Manager) *harnessSettingsModal {
	nameIn := textinput.New()
	nameIn.Placeholder = "e.g. claude-work"
	nameIn.CharLimit = 64
	nameIn.Width = 48

	envIn := textinput.New()
	envIn.Placeholder = "e.g. CLAUDE_CONFIG_DIR=~/.claude-work"
	envIn.CharLimit = 256
	envIn.Width = 48

	m := &harnessSettingsModal{
		reg:       reg,
		toolMgr:   toolMgr,
		tab:       settingsTabHarnesses,
		nameInput: nameIn,
		envInput:  envIn,
	}
	m.reload("")
	m.reloadTools()
	return m
}

func (m *harnessSettingsModal) reload(focusName string) {
	if m.reg == nil {
		m.items = nil
		return
	}
	m.items = m.reg.DetectLocal(context.Background())
	if focusName != "" {
		for i, item := range m.items {
			if item.Name == focusName {
				m.cursor = i
				break
			}
		}
	}
	if m.cursor >= len(m.items) {
		m.cursor = maxInt(0, len(m.items)-1)
	}
	m.offset = adjustOffset(m.cursor, m.offset, settingsMaxRows, len(m.items))
}

func (m *harnessSettingsModal) reloadTools() {
	if m.toolMgr == nil {
		m.tools = nil
		m.toolCursor = 0
		return
	}
	m.tools = m.toolMgr.CheckAll()
	if m.toolCursor > len(m.tools) {
		m.toolCursor = len(m.tools)
	}
}

func (m *harnessSettingsModal) focusFormField() tea.Cmd {
	m.nameInput.Blur()
	m.envInput.Blur()
	switch m.formField {
	case 0:
		m.nameInput.Focus()
		return textinput.Blink
	case 2:
		m.envInput.Focus()
		return textinput.Blink
	}
	return nil
}

func (m *harnessSettingsModal) update(msg tea.Msg) (closed bool, changed bool, launchOnboarding bool, cmd tea.Cmd) {
	if doneMsg, ok := msg.(toolActionDoneMsg); ok {
		m.busy = false
		m.busyText = ""
		m.reloadTools()
		m.statusMsg, m.errText = formatToolActionResult(doneMsg)
		return false, false, false, nil
	}

	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		if m.adding {
			if m.formField == 0 {
				var tiCmd tea.Cmd
				m.nameInput, tiCmd = m.nameInput.Update(msg)
				return false, false, false, tiCmd
			}
			if m.formField == 2 {
				var tiCmd tea.Cmd
				m.envInput, tiCmd = m.envInput.Update(msg)
				return false, false, false, tiCmd
			}
		}
		return false, false, false, nil
	}

	if m.busy {
		return false, false, false, nil
	}

	if m.adding {
		m.errText = ""
		switch keyMsg.String() {
		case "esc":
			m.adding = false
			m.nameInput.Blur()
			m.envInput.Blur()
			return false, false, false, nil
		case "tab", "down":
			m.formField = (m.formField + 1) % 3
			return false, false, false, m.focusFormField()
		case "shift+tab", "up":
			m.formField = (m.formField + 2) % 3
			return false, false, false, m.focusFormField()
		}

		switch m.formField {
		case 0:
			if keyMsg.String() == "enter" {
				if strings.TrimSpace(m.nameInput.Value()) == "" {
					m.errText = "Profile name is required"
					return false, false, false, nil
				}
				m.formField = 1
				return false, false, false, m.focusFormField()
			}
			var tiCmd tea.Cmd
			m.nameInput, tiCmd = m.nameInput.Update(keyMsg)
			return false, false, false, tiCmd

		case 1:
			switch keyMsg.String() {
			case "left", "h":
				m.adapterIdx = (m.adapterIdx + len(baseAdapterChoices) - 1) % len(baseAdapterChoices)
				return false, false, false, nil
			case "right", "l", " ":
				m.adapterIdx = (m.adapterIdx + 1) % len(baseAdapterChoices)
				return false, false, false, nil
			case "1", "2", "3", "4", "5":
				m.adapterIdx = int(keyMsg.String()[0] - '1')
				return false, false, false, nil
			case "enter":
				m.formField = 2
				return false, false, false, m.focusFormField()
			}
			return false, false, false, nil

		case 2:
			if keyMsg.String() == "enter" {
				c, ch, scmd := m.submitNewProfile()
				return c, ch, false, scmd
			}
			var tiCmd tea.Cmd
			m.envInput, tiCmd = m.envInput.Update(keyMsg)
			return false, false, false, tiCmd
		}
		return false, false, false, nil
	}

	m.errText = ""
	switch keyMsg.String() {
	case "esc", "s":
		return true, false, false, nil
	case "q", "[", "e", "]", "tab", "shift+tab":
		if m.tab == settingsTabHarnesses {
			m.tab = settingsTabTools
			m.reloadTools()
		} else {
			m.tab = settingsTabHarnesses
			m.reload("")
		}
		m.statusMsg = ""
		m.errText = ""
		return false, false, false, nil
	case "1":
		if m.tab != settingsTabHarnesses {
			m.tab = settingsTabHarnesses
			m.reload("")
			m.statusMsg = ""
			m.errText = ""
		}
		return false, false, false, nil
	case "2":
		if m.tab != settingsTabTools {
			m.tab = settingsTabTools
			m.reloadTools()
			m.statusMsg = ""
			m.errText = ""
		}
		return false, false, false, nil
	}

	if m.tab == settingsTabTools {
		switch keyMsg.String() {
		case "j", "down":
			if m.toolCursor < len(m.tools) {
				m.toolCursor++
			}
			return false, false, false, nil
		case "k", "up":
			if m.toolCursor > 0 {
				m.toolCursor--
			}
			return false, false, false, nil
		case "g":
			m.toolCursor = 0
			return false, false, false, nil
		case "G":
			m.toolCursor = len(m.tools)
			return false, false, false, nil
		case "i":
			if m.toolCursor == 0 {
				m.statusMsg = "dispatch is already installed - press u to self-update"
				return false, false, false, nil
			}
			idx := m.toolCursor - 1
			if idx < 0 || idx >= len(m.tools) {
				return false, false, false, nil
			}
			t := m.tools[idx]
			if t.Installed {
				m.statusMsg = fmt.Sprintf("%s is already installed", t.Name)
				return false, false, false, nil
			}
			m.busy = true
			m.busyText = fmt.Sprintf("Installing %s...", t.Name)
			m.statusMsg = ""
			return false, false, false, installToolCmd("settings", m.toolMgr, t.Name)
		case "u":
			if m.toolCursor == 0 {
				m.busy = true
				m.busyText = "Updating dispatch..."
				m.statusMsg = ""
				return false, false, false, selfUpdateCmd("settings", m.toolMgr)
			}
			idx := m.toolCursor - 1
			if idx < 0 || idx >= len(m.tools) {
				return false, false, false, nil
			}
			t := m.tools[idx]
			m.busy = true
			m.busyText = fmt.Sprintf("Updating %s...", t.Name)
			m.statusMsg = ""
			return false, false, false, updateToolCmd("settings", m.toolMgr, t.Name)
		case "I":
			m.busy = true
			m.busyText = "Installing missing tools..."
			m.statusMsg = ""
			return false, false, false, installMissingToolsCmd("settings", m.toolMgr)
		case "U":
			m.busy = true
			m.busyText = "Updating installed tools..."
			m.statusMsg = ""
			return false, false, false, updateInstalledToolsCmd("settings", m.toolMgr)
		case "o":
			return true, false, true, nil
		}
		return false, false, false, nil
	}

	switch keyMsg.String() {
	case "j", "down":
		if m.cursor < len(m.items)-1 {
			m.cursor++
			m.offset = adjustOffset(m.cursor, m.offset, settingsMaxRows, len(m.items))
		}
		return false, false, false, nil
	case "k", "up":
		if m.cursor > 0 {
			m.cursor--
			m.offset = adjustOffset(m.cursor, m.offset, settingsMaxRows, len(m.items))
		}
		return false, false, false, nil
	case "g":
		m.cursor = 0
		m.offset = adjustOffset(m.cursor, m.offset, settingsMaxRows, len(m.items))
		return false, false, false, nil
	case "G":
		if len(m.items) > 0 {
			m.cursor = len(m.items) - 1
			m.offset = adjustOffset(m.cursor, m.offset, settingsMaxRows, len(m.items))
		}
		return false, false, false, nil
	case " ", "enter":
		if m.reg == nil || m.cursor < 0 || m.cursor >= len(m.items) {
			return false, false, false, nil
		}
		item := m.items[m.cursor]
		nextEnabled := !item.Enabled
		if err := m.reg.SetEnabled(item.Name, nextEnabled); err != nil {
			m.errText = err.Error()
			return false, false, false, nil
		}
		m.reload(item.Name)
		state := "disabled"
		if nextEnabled {
			state = "enabled"
		}
		m.statusMsg = fmt.Sprintf("%s %s (saved)", item.Name, state)
		return false, true, false, nil
	case "n":
		m.adding = true
		m.formField = 0
		m.adapterIdx = 0
		m.nameInput.SetValue("")
		m.envInput.SetValue("")
		m.statusMsg = ""
		m.errText = ""
		return false, false, false, m.focusFormField()
	case "o":
		return true, false, true, nil
	}
	return false, false, false, nil
}

func (m *harnessSettingsModal) submitNewProfile() (closed bool, changed bool, cmd tea.Cmd) {
	if m.reg == nil {
		m.errText = "Harness registry unavailable"
		return false, false, nil
	}
	name := strings.TrimSpace(m.nameInput.Value())
	if name == "" {
		m.errText = "Profile name is required"
		m.formField = 0
		return false, false, m.focusFormField()
	}
	envMap, err := parseEnvOverrides(m.envInput.Value())
	if err != nil {
		m.errText = err.Error()
		return false, false, nil
	}
	adapter := baseAdapterChoices[m.adapterIdx]
	hc := config.HarnessConfig{
		Adapter: adapter,
		Env:     envMap,
	}
	if err := m.reg.UpsertProfile(name, hc); err != nil {
		m.errText = err.Error()
		return false, false, nil
	}
	m.adding = false
	m.nameInput.Blur()
	m.envInput.Blur()
	m.reload(name)
	m.statusMsg = fmt.Sprintf("Added profile %s (adapter: %s)", name, adapter)
	return false, true, nil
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

func (m *harnessSettingsModal) view(st styles, maxWidth int, spinnerFrame string) string {
	boxWidth := 78
	if maxWidth > 0 && maxWidth-6 < boxWidth {
		boxWidth = maxWidth - 6
	}
	if boxWidth < 42 {
		boxWidth = 42
	}
	innerWidth := boxWidth - 6
	m.nameInput.Width = innerWidth - 4
	m.envInput.Width = innerWidth - 4

	if m.adding {
		adapterParts := make([]string, 0, len(baseAdapterChoices))
		for i, a := range baseAdapterChoices {
			if i == m.adapterIdx {
				adapterParts = append(adapterParts, st.tabActive.Render(a))
			} else {
				adapterParts = append(adapterParts, st.tabInactive.Render(a))
			}
		}
		nameLbl := "Profile Name:"
		adapterLbl := "Base Adapter (Left/Right or 1-5):"
		envLbl := "Env Override (optional, e.g. CLAUDE_CONFIG_DIR=~/.claude-work):"
		if m.formField == 0 {
			nameLbl = st.stepCurrent.Render("▸ " + nameLbl)
		} else {
			nameLbl = st.modalSubtitle.Render("  " + nameLbl)
		}
		if m.formField == 1 {
			adapterLbl = st.stepCurrent.Render("▸ " + adapterLbl)
		} else {
			adapterLbl = st.modalSubtitle.Render("  " + adapterLbl)
		}
		if m.formField == 2 {
			envLbl = st.stepCurrent.Render("▸ " + envLbl)
		} else {
			envLbl = st.modalSubtitle.Render("  " + envLbl)
		}

		lines := []string{
			st.modalTitle.Render("Add Harness Profile"),
			"",
			nameLbl,
			m.nameInput.View(),
			"",
			adapterLbl,
			strings.Join(adapterParts, " "),
			"",
			envLbl,
			m.envInput.View(),
		}
		if m.errText != "" {
			lines = append(lines, "", st.modalErr.Render(truncateText(m.errText, innerWidth)))
		}
		lines = append(lines, "", st.modalHint.Render("Tab/Shift+Tab switch field · Enter next/save · Esc back"))
		return st.modalBox.Width(boxWidth).Render(lipgloss.JoinVertical(lipgloss.Left, lines...))
	}

	tab1 := st.tabInactive.Render("[1 Harnesses]")
	tab2 := st.tabInactive.Render("[2 Tools & Updates]")
	if m.tab == settingsTabHarnesses {
		tab1 = st.tabActive.Render("[1 Harnesses]")
	} else {
		tab2 = st.tabActive.Render("[2 Tools & Updates]")
	}
	tabBar := tab1 + " " + tab2

	lines := []string{
		st.modalTitle.Render("Settings") + "  " + tabBar,
	}

	var hint string
	if m.tab == settingsTabTools {
		lines = append(lines,
			st.modalSubtitle.Render("Manage Dispatch updates and companion CLI tools:"),
			st.rowMuted.Render(strings.Repeat("─", innerWidth)),
		)
		dispatchIcon := st.checkEnabled.Render("✓")
		if m.toolCursor == 0 {
			rowPlain := "dispatch (self) - Dispatch CLI & TUI (press u to self-update)"
			lines = append(lines, dispatchIcon+" "+st.rowSelected.Width(maxInt(1, innerWidth-2)).Render("▸ "+truncateText(rowPlain, maxInt(10, innerWidth-4))))
		} else {
			descBudget := maxInt(8, innerWidth-24)
			lines = append(lines, dispatchIcon+" "+st.rowNormal.Render("  dispatch")+" "+st.badgeAuto.Render("(self)")+" "+st.rowMuted.Render(truncateText("- Dispatch CLI & TUI (press u to self-update)", descBudget)))
		}
		for i, t := range m.tools {
			lines = append(lines, renderToolStatusRow(st, t, innerWidth, m.toolCursor == i+1))
		}
		hint = "i install · u update · I install missing · U update all · o onboarding · q/e/Tab tab · Esc close"
	} else {
		lines = append(lines,
			st.modalSubtitle.Render("Enabled harnesses appear in the Dispatch Wizard (saved to ~/.dispatch/config.yaml):"),
			st.rowMuted.Render(strings.Repeat("─", innerWidth)),
		)
		if len(m.items) == 0 {
			lines = append(lines, st.rowMuted.Render("No harnesses configured."))
		} else {
			end := minInt(len(m.items), m.offset+settingsMaxRows)
			for i := m.offset; i < end; i++ {
				lines = append(lines, renderHarnessRow(st, m.items[i], innerWidth, i == m.cursor))
			}
		}
		hint = "Space/Enter toggle · n add profile · q/e/Tab switch tab · j/k move · Esc close"
	}

	if m.busy && m.busyText != "" {
		busyLine := renderStatusIcon(model.RunWorking, spinnerFrame) + " " + st.modalSubtitle.Render(truncateText(m.busyText, innerWidth-2))
		lines = append(lines, "", busyLine)
	}
	if m.statusMsg != "" {
		lines = append(lines, "", st.stepDone.Render(truncateText(m.statusMsg, innerWidth)))
	}
	if m.errText != "" {
		lines = append(lines, "", st.modalErr.Render(truncateText(m.errText, innerWidth)))
	}
	lines = append(lines, "", st.modalHint.Render(hint))
	return st.modalBox.Width(boxWidth).Render(lipgloss.JoinVertical(lipgloss.Left, lines...))
}

type hostModalStep int

const (
	hostStepPick hostModalStep = iota
	hostStepAlias
	hostStepEndpoint
	hostStepProjectsRoot
)

type hostsDiscoveredMsg struct {
	candidates []hosts.Candidate
}

type registerHostModal struct {
	mgr           *hosts.Manager
	step          hostModalStep
	candidates    []hosts.Candidate
	discovering   bool
	pickCursor    int
	picked        bool
	aliasInput    textinput.Model
	endpointInput textinput.Model
	rootInput     textinput.Model
	setupRex      bool
	busy          bool
	errText       string
}

func newRegisterHostModal(mgr *hosts.Manager) *registerHostModal {
	aliasIn := textinput.New()
	aliasIn.Placeholder = "e.g. mac-studio"
	aliasIn.CharLimit = 64
	aliasIn.Width = 54

	endpointIn := textinput.New()
	endpointIn.Placeholder = "e.g. ssh://user@host or https://host-rex.ts.net"
	endpointIn.CharLimit = 160
	endpointIn.Width = 54

	rootIn := textinput.New()
	rootIn.Placeholder = "Optional projects root (e.g. ~/projects) - Enter to skip"
	rootIn.CharLimit = 256
	rootIn.Width = 54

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
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		return hostsDiscoveredMsg{candidates: mgr.Discover(ctx, existing)}
	}
}

func (m *registerHostModal) pickRows() int {
	return len(m.candidates) + 1
}

func (m *registerHostModal) updatePick(msg tea.KeyMsg) (closed bool, cmd tea.Cmd) {
	switch msg.String() {
	case "esc":
		return true, nil
	case "j", "down":
		m.pickCursor = minInt(m.pickCursor+1, m.pickRows()-1)
	case "k", "up":
		m.pickCursor = maxInt(m.pickCursor-1, 0)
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
		m.discovering = false
		m.candidates = msg.candidates
		m.pickCursor = minInt(m.pickCursor, m.pickRows()-1)
		return false, nil, nil
	case hostRegisteredMsg:
		m.busy = false
		if msg.err != nil {
			m.errText = msg.err.Error()
			return false, nil, nil
		}
		r := msg.result
		return true, &r, nil
	case tea.KeyMsg:
		if m.busy {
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
				var tiCmd tea.Cmd
				m.aliasInput, tiCmd = m.aliasInput.Update(msg)
				return false, nil, tiCmd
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
				var tiCmd tea.Cmd
				m.endpointInput, tiCmd = m.endpointInput.Update(msg)
				return false, nil, tiCmd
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
						return hostRegisteredMsg{err: fmt.Errorf("host manager unavailable")}
					}
					res, err := mgr.Register(context.Background(), req)
					return hostRegisteredMsg{result: res, err: err}
				}
			default:
				var tiCmd tea.Cmd
				m.rootInput, tiCmd = m.rootInput.Update(msg)
				return false, nil, tiCmd
			}
		}
	}
	return false, nil, nil
}

func (m *registerHostModal) viewPick(st styles, innerWidth int, spinnerFrame string) ([]string, string) {
	body := []string{st.modalSubtitle.Render("Choose a machine, or enter its address yourself:"), ""}
	for i, c := range m.candidates {
		name := fmt.Sprintf("%-14s", truncateText(c.Alias, 14))
		meta := c.Source + " · " + c.Detail + " · " + c.Endpoint
		line := name + " " + truncateText(meta, maxInt(8, innerWidth-19))
		if i == m.pickCursor {
			body = append(body, st.rowSelected.Width(innerWidth).Render("▸ "+line))
		} else {
			body = append(body, "  "+st.rowNormal.Render(name)+" "+st.rowMuted.Render(truncateText(meta, maxInt(8, innerWidth-19))))
		}
	}
	if m.discovering {
		body = append(body, "  "+st.rowMuted.Render(spinnerFrame+" Looking for machines on Rex and Tailscale..."))
	} else if len(m.candidates) == 0 {
		body = append(body, "  "+st.rowMuted.Render("No new machines found on Rex or Tailscale."))
	}
	manual := "Enter an address manually"
	if m.pickCursor == len(m.candidates) {
		body = append(body, st.rowAddSelected.Width(innerWidth).Render("▸ "+manual))
	} else {
		body = append(body, "  "+st.rowAdd.Render(manual))
	}
	return body, "Enter choose · j/k move · Esc cancel"
}

func (m *registerHostModal) view(st styles, maxWidth int, spinnerFrame string) string {
	boxWidth := 72
	if maxWidth > 0 && maxWidth-6 < boxWidth {
		boxWidth = maxWidth - 6
	}
	if boxWidth < 40 {
		boxWidth = 40
	}
	innerWidth := boxWidth - 6
	m.aliasInput.Width = innerWidth - 4
	m.endpointInput.Width = innerWidth - 4
	m.rootInput.Width = innerWidth - 4

	titles := map[hostModalStep]string{
		hostStepPick:         "Add Host",
		hostStepAlias:        "Add Host - Name",
		hostStepEndpoint:     "Add Host - Address",
		hostStepProjectsRoot: "Add Host - Confirm",
	}
	header := st.modalTitle.Render(titles[m.step])

	var body []string
	var hint string

	switch m.step {
	case hostStepPick:
		body, hint = m.viewPick(st, innerWidth, spinnerFrame)
	case hostStepAlias:
		body = append(body,
			st.stepDone.Render("transport:rex"),
			st.modalSubtitle.Render("Name for this machine (used everywhere in dispatch and Rex):"),
			"",
			m.aliasInput.View(),
		)
		hint = "Enter continue · Esc cancel"

	case hostStepEndpoint:
		body = append(body,
			st.stepDone.Render(fmt.Sprintf("transport:rex · alias:%s", strings.TrimSpace(m.aliasInput.Value()))),
			st.modalSubtitle.Render("Address (ssh://user@host, or a Rex endpoint like https://host-rex.ts.net):"),
			"",
			m.endpointInput.View(),
		)
		hint = "Enter continue · Esc back"

	case hostStepProjectsRoot:
		setupBadge := st.checkDisabled.Render("○") + " Run rex server install (Tab to toggle)"
		if m.setupRex {
			setupBadge = st.checkEnabled.Render("✓") + " Run rex server install (Tab to toggle)"
		}
		body = append(body,
			st.stepDone.Render(fmt.Sprintf("transport:rex · alias:%s · endpoint:%s",
				strings.TrimSpace(m.aliasInput.Value()),
				strings.TrimSpace(m.endpointInput.Value()),
			)),
			st.modalSubtitle.Render("Optional projects root on remote host (Enter to skip & register):"),
			"",
			m.rootInput.View(),
			"",
			setupBadge,
		)
		if m.busy {
			body = append(body, "", st.modalSubtitle.Render(spinnerFrame+" Adding host..."))
		}
		hint = "Enter add host · Tab toggle Rex install · Esc back"
	}

	if m.errText != "" {
		body = append(body, "", st.modalErr.Render(truncateText(m.errText, innerWidth)))
	}

	sections := []string{header, "", strings.Join(body, "\n"), "", st.modalHint.Render(hint)}
	return st.modalBox.Width(boxWidth).Render(lipgloss.JoinVertical(lipgloss.Left, sections...))
}

type runDetailView struct {
	hosts      []model.HostMetrics
	run        model.Run
	events     []model.RunEvent
	extraErr   string
	scroll     int
	showEvents bool
}

func newRunDetailView(run model.Run, st *store.Store, extraErr string) *runDetailView {
	var events []model.RunEvent
	if strings.TrimSpace(run.RunDir) != "" {
		if st != nil {
			if evs, err := st.ReadEvents(run.RunDir); err == nil {
				events = evs
			}
		} else {
			if evs, err := (&store.Store{}).ReadEvents(run.RunDir); err == nil {
				events = evs
			}
		}
	}
	return &runDetailView{
		run:      run,
		events:   events,
		extraErr: strings.TrimSpace(extraErr),
	}
}

func (m *runDetailView) canResume() bool {
	return strings.TrimSpace(m.run.WorktreePath) != "" && m.run.Status.IsTerminal()
}

func (m *runDetailView) canFocus() bool {
	return strings.TrimSpace(m.run.RexSessionID) != ""
}

func (m *runDetailView) update(msg tea.Msg) {
	if mouse, ok := msg.(tea.MouseMsg); ok {
		switch mouse.Button {
		case tea.MouseButtonWheelUp:
			m.scroll = maxInt(0, m.scroll-1)
		case tea.MouseButtonWheelDown:
			m.scroll++
		}
	}
}

func (m *runDetailView) render(st styles, km keyMap, innerWidth int, height int, spinnerFrame string) []string {

	titleText := formatIssueBadge(m.run.Source, m.run.IssueID)
	if m.run.Project != "" {
		titleText += " · " + m.run.Project
	}
	statusBadge := renderStatusIcon(m.run.Status, spinnerFrame) + " " + statusStyle(m.run.Status).Bold(true).Render(string(m.run.Status))
	headerLine := st.modalTitle.Render(truncateText(titleText, maxInt(16, innerWidth-16))) + "   " + statusBadge

	headerLines := []string{headerLine}
	if strings.TrimSpace(m.run.IssueTitle) != "" {
		headerLines = append(headerLines, st.modalSubtitle.Render(truncateText(m.run.IssueTitle, innerWidth)))
	}
	headerLines = append(headerLines, st.dividerMuted.Render(strings.Repeat("─", innerWidth)))

	body := make([]string, 0, 32)
	addField := func(label string, val string) {
		val = strings.TrimSpace(val)
		if val == "" {
			return
		}
		prefix := fmt.Sprintf("%-11s", label+":")
		valBudget := maxInt(10, innerWidth-len(prefix)-1)
		wrapped := wrapText(val, valBudget)
		for i, line := range wrapped {
			if i == 0 {
				body = append(body, st.detailLabel.Render(prefix)+" "+st.detailValue.Render(line))
			} else {
				body = append(body, strings.Repeat(" ", len(prefix)+1)+st.detailValue.Render(line))
			}
		}
	}

	addField("Run ID", m.run.ID)

	taskStr := string(m.run.Task)
	if m.run.DesignHook != "" {
		taskStr += " · design:" + m.run.DesignHook
	}
	if m.run.DeliveryMethod != "" {
		taskStr += " · delivery:" + m.run.DeliveryMethod
	}
	addField("Task", taskStr)

	modelName := strings.TrimSpace(m.run.Model)
	if modelName == "" {
		modelName = "default"
	}
	harnessParts := []string{m.run.Harness, modelName}
	if m.run.Effort != "" {
		harnessParts = append(harnessParts, "effort:"+m.run.Effort)
	}
	addField("Harness", strings.Join(harnessParts, " / "))

	hostParts := make([]string, 0, 2)
	if m.run.RequestedHost != "" {
		hostParts = append(hostParts, "requested:"+model.HostDisplayName(m.run.RequestedHost, m.hosts))
	}
	if m.run.AssignedHost != "" {
		hostParts = append(hostParts, "assigned:"+model.HostDisplayName(m.run.AssignedHost, m.hosts))
	}
	if len(hostParts) > 0 {
		addField("Host", strings.Join(hostParts, " · "))
	}

	if m.run.Branch != "" {
		addField("Branch", m.run.Branch)
	}
	if m.run.WorktreePath != "" {
		addField("Worktree", shortenHome(m.run.WorktreePath))
	}
	if strings.TrimSpace(m.run.RunDir) != "" {
		addField("Debug Log", shortenHome(debuglog.RunLogPath(m.run.RunDir)))
	}

	rexParts := make([]string, 0, 3)
	if m.run.RexSessionID != "" {
		rexParts = append(rexParts, m.run.RexSessionID)
	}
	if m.run.RexBlockID != "" {
		rexParts = append(rexParts, m.run.RexBlockID)
	}
	if m.run.RexHost != "" {
		rexParts = append(rexParts, "host:"+m.run.RexHost)
	}
	if len(rexParts) > 0 {
		addField("Rex", strings.Join(rexParts, " · "))
	} else {
		addField("Rex", "(no active Rex session)")
	}

	hasErrSection := m.extraErr != "" || strings.TrimSpace(m.run.ErrorMsg) != "" || ((m.run.Status == model.RunFailed || m.run.Status == model.RunCancelled) && strings.TrimSpace(m.run.StatusMsg) != "")
	if hasErrSection {
		body = append(body, "", st.modalErr.Render("ERROR"))
		if m.extraErr != "" {
			for _, line := range wrapText("Focus failed: "+m.extraErr, innerWidth) {
				body = append(body, st.errorLine.Render(line))
			}
		}
		if errMsg := strings.TrimSpace(m.run.ErrorMsg); errMsg != "" {
			for _, line := range wrapText(errMsg, innerWidth) {
				body = append(body, st.errorLine.Render(line))
			}
		}
		if statusMsg := strings.TrimSpace(m.run.StatusMsg); statusMsg != "" && statusMsg != strings.TrimSpace(m.run.ErrorMsg) {
			for _, line := range wrapText("Status: "+statusMsg, innerWidth) {
				body = append(body, st.errorLine.Render(line))
			}
		}
	} else if statusMsg := strings.TrimSpace(m.run.StatusMsg); statusMsg != "" {
		addField("Status", statusMsg)
	}

	if m.showEvents {
		body = append(body, m.renderEvents(st, innerWidth)...)
	}

	hints := make([]string, 0, 3)
	if m.canFocus() {
		hints = append(hints, km.hint(ctxDetail, actJumpToBlock, "jump to block"))
	}
	if m.canResume() {
		hints = append(hints, km.hint(ctxDetail, actResume, "resume"))
	}
	if m.run.Status.IsTerminal() {
		hints = append(hints, km.hint(ctxDetail, actCancelOrCleanup, "cleanup"))
	} else {
		hints = append(hints, km.hint(ctxDetail, actCancelOrCleanup, "cancel"))
	}
	return layoutDetailPane(st, km, innerWidth, height, headerLines, body, &m.scroll, hints)
}

func (m *runDetailView) renderEvents(st styles, innerWidth int) []string {
	body := []string{"", st.dividerMuted.Render(strings.Repeat("─", innerWidth)), st.sectionLabel.Render("EVENTS (events.jsonl)")}
	if len(m.events) == 0 {
		body = append(body, st.rowMuted.Render("No events recorded."))
	} else {
		startIdx := 0
		if len(m.events) > 50 {
			startIdx = len(m.events) - 50
		}
		for _, ev := range m.events[startIdx:] {
			ts := "--:--:--"
			if !ev.Timestamp.IsZero() {
				ts = ev.Timestamp.Local().Format("15:04:05")
			}
			prefixParts := []string{ts}
			styledPrefix := st.rowMuted.Render(ts)
			if ev.Type != "" {
				prefixParts = append(prefixParts, ev.Type)
				styledPrefix += "  " + st.badgeAuto.Render(ev.Type)
			}
			if ev.Status != "" {
				prefixParts = append(prefixParts, string(ev.Status))
				styledPrefix += "  " + statusStyle(ev.Status).Render(string(ev.Status))
			}
			prefixLen := len([]rune(strings.Join(prefixParts, "  ")))
			msgText := strings.TrimSpace(ev.Message)
			if msgText == "" {
				body = append(body, styledPrefix)
				continue
			}
			msgBudget := innerWidth - prefixLen - 2
			if msgBudget < 16 {
				body = append(body, styledPrefix)
				for _, line := range wrapText(msgText, maxInt(10, innerWidth-4)) {
					body = append(body, "    "+st.detailValue.Render(line))
				}
				continue
			}
			wrapped := wrapText(msgText, msgBudget)
			for i, line := range wrapped {
				if i == 0 {
					body = append(body, styledPrefix+"  "+st.detailValue.Render(line))
				} else {
					body = append(body, strings.Repeat(" ", prefixLen+2)+st.detailValue.Render(line))
				}
			}
		}
	}

	return body
}

type issueDetailView struct {
	project  string
	source   string
	cacheKey string
	issue    model.Issue
	detail   *model.IssueDetail
	loading  bool
	errText  string
	scroll   int
}

func newIssueDetailView(project, source, cacheKey string, issue model.Issue, detail *model.IssueDetail, loading bool) *issueDetailView {
	return &issueDetailView{
		project:  project,
		source:   source,
		cacheKey: cacheKey,
		issue:    issue,
		detail:   detail,
		loading:  loading,
	}
}

func (m *issueDetailView) update(msg tea.Msg) {
	if mouse, ok := msg.(tea.MouseMsg); ok {
		switch mouse.Button {
		case tea.MouseButtonWheelUp:
			m.scroll = maxInt(0, m.scroll-1)
		case tea.MouseButtonWheelDown:
			m.scroll++
		}
	}
}

func (m *issueDetailView) render(st styles, km keyMap, innerWidth int, height int, spinnerFrame string) []string {

	issue := m.issue
	title := issue.Title
	state := issue.State
	author := issue.Author
	created := issue.Created
	url := issue.URL
	labels := issue.Labels
	if m.detail != nil {
		if strings.TrimSpace(m.detail.Title) != "" {
			title = m.detail.Title
		}
		if strings.TrimSpace(m.detail.State) != "" {
			state = m.detail.State
		}
		if strings.TrimSpace(m.detail.Author) != "" {
			author = m.detail.Author
		}
		if strings.TrimSpace(m.detail.Created) != "" {
			created = m.detail.Created
		}
		if strings.TrimSpace(m.detail.URL) != "" {
			url = m.detail.URL
		}
		if len(m.detail.Labels) > 0 {
			labels = m.detail.Labels
		}
	}

	idStr := "#" + strings.TrimPrefix(strings.TrimSpace(issue.ID), "#")
	srcName := providerDisplayName(m.source)
	headerTitle := fmt.Sprintf("%s · %s", idStr, srcName)
	if m.project != "" {
		headerTitle += " · " + m.project
	}
	headerLine := st.modalTitle.Render(truncateText(headerTitle, maxInt(16, innerWidth-14)))
	if state != "" {
		stateStyle := st.badgeAuto
		if strings.EqualFold(state, "open") {
			stateStyle = st.hostFree
		} else if strings.EqualFold(state, "closed") {
			stateStyle = st.rowMuted
		}
		headerLine += "   " + stateStyle.Render("["+state+"]")
	}

	headerLines := []string{headerLine}
	for _, tl := range wrapText(title, innerWidth) {
		headerLines = append(headerLines, st.previewTitle.Render(tl))
	}
	headerLines = append(headerLines, st.dividerMuted.Render(strings.Repeat("─", innerWidth)))

	body := make([]string, 0, 40)
	addField := func(label string, val string) {
		val = strings.TrimSpace(val)
		if val == "" {
			return
		}
		prefix := fmt.Sprintf("%-10s", label+":")
		valBudget := maxInt(10, innerWidth-len(prefix)-1)
		wrapped := wrapText(val, valBudget)
		for i, line := range wrapped {
			if i == 0 {
				body = append(body, st.detailLabel.Render(prefix)+" "+st.detailValue.Render(line))
			} else {
				body = append(body, strings.Repeat(" ", len(prefix)+1)+st.detailValue.Render(line))
			}
		}
	}

	if author != "" {
		addField("Author", "@"+strings.TrimPrefix(author, "@"))
	}
	addField("Created", created)
	if len(labels) > 0 {
		addField("Labels", strings.Join(labels, ", "))
	}
	addField("URL", url)

	if m.errText != "" {
		body = append(body, "", st.modalErr.Render(truncateText("Detail fetch failed: "+m.errText, innerWidth)))
	}

	body = append(body, "", st.dividerMuted.Render(strings.Repeat("─", innerWidth)), st.sectionLabel.Render("DESCRIPTION"))
	switch {
	case m.detail == nil && m.loading:
		body = append(body, renderStatusIcon(model.RunWorking, spinnerFrame)+" "+st.rowMuted.Render("Loading full issue details..."))
	case m.detail != nil && strings.TrimSpace(m.detail.Body) != "":
		for _, line := range wrapText(m.detail.Body, innerWidth) {
			body = append(body, st.detailValue.Render(line))
		}
	case m.detail != nil:
		body = append(body, st.rowMuted.Render("(No description)"))
	default:
		body = append(body, st.rowMuted.Render("(Full description unavailable)"))
	}

	if m.detail != nil {
		body = append(body, "", st.dividerMuted.Render(strings.Repeat("─", innerWidth)), st.sectionLabel.Render(fmt.Sprintf("COMMENTS (%d)", len(m.detail.Comments))))
		if len(m.detail.Comments) == 0 {
			body = append(body, st.rowMuted.Render("No comments."))
		} else {
			for idx, c := range m.detail.Comments {
				if idx > 0 {
					body = append(body, "")
				}
				cAuthor := strings.TrimSpace(c.Author)
				if cAuthor == "" {
					cAuthor = "unknown"
				} else {
					cAuthor = "@" + strings.TrimPrefix(cAuthor, "@")
				}
				cHeader := st.badgeAuto.Render(cAuthor)
				if strings.TrimSpace(c.Created) != "" {
					cHeader += " " + st.rowMuted.Render("· "+strings.TrimSpace(c.Created))
				}
				body = append(body, cHeader)
				cBody := strings.TrimSpace(c.Body)
				if cBody == "" {
					body = append(body, "  "+st.rowMuted.Render("(empty comment)"))
				} else {
					for _, line := range wrapText(cBody, maxInt(10, innerWidth-2)) {
						body = append(body, "  "+st.detailValue.Render(line))
					}
				}
			}
		}
	}

	return layoutDetailPane(st, km, innerWidth, height, headerLines, body, &m.scroll, []string{km.hint(ctxDetail, actDispatch, "dispatch")})
}

type projectInfoView struct {
	project    model.Project
	activeRuns int
	queuedRuns int
	totalRuns  int
	scroll     int
}

func newProjectInfoView(proj model.Project, runs []model.Run) *projectInfoView {
	active := 0
	queued := 0
	total := 0
	for _, r := range runs {
		if r.Project != proj.Name {
			continue
		}
		total++
		if r.Status.IsActive() {
			active++
		} else if r.Status == model.RunQueued {
			queued++
		}
	}
	return &projectInfoView{
		project:    proj,
		activeRuns: active,
		queuedRuns: queued,
		totalRuns:  total,
	}
}

func (m *projectInfoView) update(msg tea.Msg) {
	if mouse, ok := msg.(tea.MouseMsg); ok {
		switch mouse.Button {
		case tea.MouseButtonWheelUp:
			m.scroll = maxInt(0, m.scroll-1)
		case tea.MouseButtonWheelDown:
			m.scroll++
		}
	}
}

func (m *projectInfoView) render(st styles, km keyMap, innerWidth int, height int) []string {

	headerLines := []string{
		st.modalTitle.Render(truncateText("Project Info · "+m.project.Name, innerWidth)),
		st.dividerMuted.Render(strings.Repeat("─", innerWidth)),
	}

	body := make([]string, 0, 20)
	addField := func(label string, val string) {
		val = strings.TrimSpace(val)
		if val == "" {
			val = "(none)"
		}
		prefix := fmt.Sprintf("%-13s", label+":")
		valBudget := maxInt(10, innerWidth-len(prefix)-1)
		wrapped := wrapText(val, valBudget)
		for i, line := range wrapped {
			if i == 0 {
				body = append(body, st.detailLabel.Render(prefix)+" "+st.detailValue.Render(line))
			} else {
				body = append(body, strings.Repeat(" ", len(prefix)+1)+st.detailValue.Render(line))
			}
		}
	}

	addField("Name", m.project.Name)
	addField("Local Path", shortenHome(m.project.LocalPath))
	addField("Repo Slug", m.project.RepoSlug())
	addField("Git Host", m.project.GitHost)
	addField("Remote URL", m.project.RemoteURL)
	if strings.TrimSpace(m.project.LinearTeam) != "" {
		addField("Linear Team", m.project.LinearTeam)
	}
	addField("Runs", fmt.Sprintf("%d active · %d queued · %d total", m.activeRuns, m.queuedRuns, m.totalRuns))

	body = append(body, "", st.dividerMuted.Render(strings.Repeat("─", innerWidth)), st.sectionLabel.Render("REMOTE HOST PATHS"))
	if len(m.project.HostPaths) == 0 {
		body = append(body, st.rowMuted.Render("No remote host paths configured."))
	} else {
		aliases := make([]string, 0, len(m.project.HostPaths))
		for k := range m.project.HostPaths {
			aliases = append(aliases, k)
		}
		sort.Strings(aliases)
		for _, alias := range aliases {
			addField(alias, m.project.HostPaths[alias])
		}
	}

	return layoutDetailPane(st, km, innerWidth, height, headerLines, body, &m.scroll, nil)
}

func layoutDetailPane(st styles, km keyMap, width int, height int, header []string, body []string, scroll *int, hints []string) []string {
	bodyRows := maxInt(1, height-len(header)-2)
	maxScroll := maxInt(0, len(body)-bodyRows)
	*scroll = maxInt(0, minInt(*scroll, maxScroll))
	end := minInt(len(body), *scroll+bodyRows)

	allHints := append([]string{}, hints...)
	if maxScroll > 0 {
		down, up := km.keysFor(ctxDetail, actScrollDown), km.keysFor(ctxDetail, actScrollUp)
		if len(down) > 0 && len(up) > 0 {
			allHints = append(allHints, fmt.Sprintf("%s/%s scroll (%d-%d/%d)", down[0], up[0], *scroll+1, end, len(body)))
		}
	}
	allHints = append(allHints, km.hint(ctxDetail, actBack, "back"))

	clamp := lipgloss.NewStyle().MaxWidth(width).MaxHeight(1)
	lines := make([]string, 0, height)
	for _, l := range header {
		lines = append(lines, clamp.Render(l))
	}
	for _, l := range body[*scroll:end] {
		lines = append(lines, clamp.Render(l))
	}
	for len(lines) < height-1 {
		lines = append(lines, "")
	}
	lines = append(lines[:height-1], clamp.Render(st.modalHint.Render(truncateText(joinHints(allHints...), width))))
	return lines
}

func renderHelpOverlay(st styles, km keyMap, maxWidth int, maxHeight int) string {
	keyCol := 18
	section := func(title string, ctx keyContext, width int) []string {
		rows := []string{st.sectionLabel.Render(title)}
		for _, doc := range keyBindingDocs[ctx] {
			keys := km.keysFor(ctx, doc.action)
			if len(keys) == 0 {
				continue
			}
			shown := make([]string, len(keys))
			for i, k := range keys {
				shown[i] = displayKey(k)
			}
			label := truncateText(strings.Join(shown, " / "), keyCol-1)
			rows = append(rows, st.badgeAuto.Render(fmt.Sprintf("%-*s", keyCol, label))+st.rowNormal.Render(truncateText(doc.about, maxInt(10, width-keyCol))))
		}
		return rows
	}
	notes := []string{
		"Add projects and hosts from the sidebar.",
		"Detail views release the mouse so you",
		"can select text.",
		"",
		"Override keys in ~/.dispatch/keys.toml:",
		"[keys.main] or [keys.detail], key = action;",
		"\"no_op\" unbinds a key.",
	}

	colWidth := 58
	twoCol := maxWidth >= 2*colWidth+12
	var body string
	if twoCol {
		left := section("Lists", ctxMain, colWidth)
		right := section("Detail views", ctxDetail, colWidth)
		right = append(right, "")
		for _, n := range notes {
			right = append(right, st.rowMuted.Render(n))
		}
		body = lipgloss.JoinHorizontal(lipgloss.Top,
			lipgloss.NewStyle().Width(colWidth).Render(strings.Join(left, "\n")),
			"    ",
			lipgloss.NewStyle().Width(colWidth).Render(strings.Join(right, "\n")),
		)
	} else {
		colWidth = maxInt(30, maxWidth-12)
		rows := append(section("Lists", ctxMain, colWidth), "")
		rows = append(rows, section("Detail views", ctxDetail, colWidth)...)
		rows = append(rows, "", st.rowMuted.Render(strings.Join(notes, " ")))
		if maxHeight > 8 && len(rows) > maxHeight-8 {
			rows = append(rows[:maxHeight-9], st.rowMuted.Render("... widen the window to see every binding"))
		}
		body = strings.Join(rows, "\n")
	}
	content := lipgloss.JoinVertical(lipgloss.Left, st.modalTitle.Render("Key bindings"), "", body, "", st.modalHint.Render("Esc or Enter to close"))
	return st.modalBox.Render(content)
}

func expandTilde(p string) string {
	p = strings.TrimSpace(p)
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return p
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func shortenHome(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	prefix := home + string(filepath.Separator)
	if strings.HasPrefix(p, prefix) {
		return "~/" + strings.TrimPrefix(p, prefix)
	}
	return p
}
