package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/gitinfo"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/hosts"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/Kareeme246/dispatch/internal/tools"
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
	ti := newFormInput("~/projects/my-repo", 256, 56)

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
			name:  "+ add current directory",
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
	m.offset = clampScrollWindow(m.cursor, m.offset, len(m.entries), explorerMaxRows)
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
	case tea.KeyPressMsg:
		if m.busy {
			return false, nil, nil
		}
		if m.manualMode {
			switch msg.String() {
			case "esc", "tab":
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
		if handleListNavKey(msg.String(), &m.cursor, len(m.entries)) {
			m.offset = clampScrollWindow(m.cursor, m.offset, len(m.entries), explorerMaxRows)
			return false, nil, nil
		}
		switch msg.String() {
		case "esc":
			return true, nil, nil
		case "t":
			m.manualMode = true
			m.input.Focus()
			return false, nil, textinput.Blink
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
		case "a":
			if m.cursor >= 0 && m.cursor < len(m.entries) {
				entry := m.entries[m.cursor]
				if entry.kind == entryAddCurrent || (entry.kind == entryDir && entry.isGit) {
					return false, nil, m.submitPathCmd(entry.path)
				}
				m.errText = "Not a git repository - highlight a [git] folder or press Enter to browse"
			}
			return false, nil, nil
		}
		return false, nil, nil
	}
	if m.manualMode && !m.busy {
		var tiCmd tea.Cmd
		m.input, tiCmd = m.input.Update(msg)
		return false, nil, tiCmd
	}
	return false, nil, nil
}

func (m *addProjectModal) view(st styles, maxWidth int) string {
	boxWidth, innerWidth := resolveOverlayWidths(overlayWidthStandard, maxWidth)

	var statusLines []string
	if m.busy {
		statusLines = append(statusLines, st.overlaySubtitle.Render(" inspecting git repository..."))
	}
	if m.errText != "" {
		statusLines = append(statusLines, st.overlayErr.Render(" "+truncateText(m.errText, maxInt(10, innerWidth-2))))
	}

	if m.manualMode {
		body := []string{
			st.overlaySection.Render(" manual repository path"),
			st.overlaySubtitle.Render(truncateText(" enter the local path to a git repository (~ is expanded)", innerWidth)),
			"",
			st.overlaySection.Render(" ▸ path"),
			renderOverlayFormField(st, &m.input, innerWidth, true),
		}
		return renderOverlayFrame(st, overlaySpec{
			title:        "add project",
			tabs:         []tabItem{{label: "explorer", active: false}, {label: "manual path", active: true}},
			body:         body,
			statusLines:  statusLines,
			hint:         "paste or type  enter add  tab/esc back",
			primaryLabel: " ↵ add project ",
			cancelLabel:  " esc back ",
			minBodyLines: 9,
			boxWidth:     boxWidth,
		})
	}

	pathDisplay := shortenHome(m.currentDir)
	body := []string{
		st.overlaySection.Render(" " + truncateText(pathDisplay, maxInt(10, innerWidth-2))),
		"",
	}
	if len(m.entries) == 0 {
		body = append(body, st.overlayMuted.Render("   (empty directory)"))
	} else {
		end := minInt(len(m.entries), m.offset+explorerMaxRows)
		for i := m.offset; i < end; i++ {
			e := m.entries[i]
			selected := i == m.cursor
			switch e.kind {
			case entryAddCurrent:
				body = append(body, renderOverlayCheckRow(st, innerWidth, checkEnabledState, e.name, 0, "", "", selected))
			case entryParent:
				if selected {
					body = append(body, renderOverlayChoiceRow(st, innerWidth, e.name, true))
				} else {
					body = append(body, overlayPadLine(st, st.overlayMuted.Render(truncateText("   "+e.name, innerWidth)), innerWidth))
				}
			case entryDir:
				if e.isGit {
					nameBudget := maxInt(8, innerWidth-16)
					body = append(body, renderOverlayCheckRow(
						st,
						innerWidth,
						checkEnabledState,
						truncateText(e.name+"/", nameBudget),
						0,
						"[git]",
						st.overlayDone.Render("[git]"),
						selected,
					))
				} else {
					body = append(body, renderOverlayCheckRow(
						st,
						innerWidth,
						checkNone,
						truncateText(e.name+"/", maxInt(8, innerWidth-8)),
						0,
						"",
						"",
						selected,
					))
				}
			}
		}
	}

	primary := " ↵ open "
	if m.cursor >= 0 && m.cursor < len(m.entries) && m.entries[m.cursor].kind == entryAddCurrent {
		primary = " ↵ add project "
	}
	return renderOverlayFrame(st, overlaySpec{
		title:        "add project",
		tabs:         []tabItem{{label: "explorer", active: true}, {label: "manual path", active: false}},
		body:         body,
		statusLines:  statusLines,
		hint:         "↑↓ move  enter/l open  a add [git]  h/bksp up  t manual path",
		primaryLabel: primary,
		cancelLabel:  " esc close ",
		minBodyLines: explorerMaxRows + 2,
		boxWidth:     boxWidth,
	})
}

var baseAdapterChoices = []string{"claude", "agy", "codex", "pi", "opencode"}

const settingsMaxRows = 12

type settingsTab int

const (
	settingsTabProject settingsTab = iota
	settingsTabHarnesses
	settingsTabTools
	settingsTabConnectors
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
	m.harnessOffset = clampScrollWindow(m.harnessCursor, m.harnessOffset, len(m.harnesses), settingsMaxRows)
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

	case tea.KeyPressMsg:
		if m.busy {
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
			if handleListNavKey(msg.String(), &m.harnessCursor, len(m.harnesses)) {
				m.harnessOffset = clampScrollWindow(m.harnessCursor, m.harnessOffset, len(m.harnesses), settingsMaxRows)
				return onboardNone, false, nil
			}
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
			case "l", "right", "tab":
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
		hint = "↑↓ move  i install  u update  I/U all  tab/enter next"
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
		hint = "↑↓ move  enter toggle  tab/→ next  shift+tab/← back"
		primary = " ↵ toggle "

	case onboardStepProject:
		body = append(body,
			st.overlaySection.Render(" add your first project"),
			st.overlaySubtitle.Render(truncateText(" add a local git repository to browse issues and dispatch agents", innerWidth)),
			"",
			renderOverlayChoiceRow(st, innerWidth, "open directory explorer to add a project", true),
			overlayPadLine(st, st.overlayMuted.Render("   press s or esc to skip and go straight to the dashboard"), innerWidth),
		)
		hint = "enter open explorer  shift+tab/← back  s skip"
		primary = " ↵ add project "
		cancel = " esc skip "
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
	})
}

type harnessSettingsModal struct {
	reg                          *harness.Registry
	toolMgr                      *tools.Manager
	connectors                   *connectorSettingsState
	project                      *projectSettingsState
	tab                          settingsTab
	items                        []harness.HarnessInfo
	cursor                       int
	offset                       int
	tools                        []tools.ToolStatus
	toolCursor                   int
	adding                       bool
	formField                    int
	nameInput                    textinput.Model
	adapterIdx                   int
	envInput                     textinput.Model
	busy                         bool
	busyText, errText, statusMsg string
}

func newHarnessSettingsModal(reg *harness.Registry, toolMgr *tools.Manager) *harnessSettingsModal {
	nameIn := newFormInput("e.g. claude-work", 64, 48)
	envIn := newFormInput("e.g. CLAUDE_CONFIG_DIR=~/.claude-work", 256, 48)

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
	m.offset = clampScrollWindow(m.cursor, m.offset, len(m.items), settingsMaxRows)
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

	if handled, changed, cmd := m.handleProjectAsyncMsg(msg); handled {
		return false, changed, false, cmd
	}

	if m.connectors.editing() {
		return m.updateConnectorsForm(msg)
	}

	if m.project.inSubView() {
		return m.updateProjectSubView(msg)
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
			case "right", "l":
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
	case "esc", ",":
		return true, false, false, nil
	}
	if m.switchSettingsTab(keyMsg.String()) {
		return false, false, false, nil
	}

	if m.tab == settingsTabProject {
		return m.updateProjectTab(keyMsg)
	}

	if m.tab == settingsTabConnectors {
		return m.updateConnectorsTab(keyMsg)
	}

	if m.tab == settingsTabTools {
		if handleListNavKey(keyMsg.String(), &m.toolCursor, len(m.tools)+1) {
			return false, false, false, nil
		}
		switch keyMsg.String() {
		case "enter":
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
			if !t.Installed {
				if !t.CanInstall {
					return false, false, false, nil
				}
				m.busy = true
				m.busyText = fmt.Sprintf("Installing %s...", t.Name)
				m.statusMsg = ""
				return false, false, false, installToolCmd("settings", m.toolMgr, t.Name)
			}
			m.busy = true
			m.busyText = fmt.Sprintf("Updating %s...", t.Name)
			m.statusMsg = ""
			return false, false, false, updateToolCmd("settings", m.toolMgr, t.Name)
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

	if handleListNavKey(keyMsg.String(), &m.cursor, len(m.items)) {
		m.offset = clampScrollWindow(m.cursor, m.offset, len(m.items), settingsMaxRows)
		return false, false, false, nil
	}
	switch keyMsg.String() {
	case "enter":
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
	if handleListNavKey(msg.String(), &m.pickCursor, m.pickRows()) {
		return false, nil
	}
	switch msg.String() {
	case "esc":
		return true, nil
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
	case tea.KeyPressMsg:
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
	} else if len(m.candidates) == 0 {
		body = append(body, st.overlayMuted.Render("   no new machines found on rex or tailscale"))
	}
	body = append(body, renderOverlayChoiceRow(st, innerWidth, "+ enter an address manually", m.pickCursor == len(m.candidates)))
	return body, "↑↓ move  enter choose"
}

func (m *registerHostModal) view(st styles, maxWidth int, spinnerFrame string) string {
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
	})
}

func appendDetailField(body *[]string, st styles, width int, label string, val string, showEmpty bool) {
	val = strings.TrimSpace(val)
	if val == "" {
		if !showEmpty {
			return
		}
		val = "(none)"
	}
	prefix := fmt.Sprintf("%-*s", detailLabelWidth, label)
	valBudget := maxInt(10, width-detailLabelWidth-1)
	wrapped := wrapText(val, valBudget)
	for i, line := range wrapped {
		if i == 0 {
			*body = append(*body, st.detailLabel.Render(prefix)+" "+st.detailValue.Render(line))
		} else {
			*body = append(*body, strings.Repeat(" ", detailLabelWidth+1)+st.detailValue.Render(line))
		}
	}
}

type runDetailView struct {
	hosts    []model.HostMetrics
	run      model.Run
	extraErr string
	scroll   int
}

func newRunDetailView(run model.Run, _ *store.Store, extraErr string) *runDetailView {
	return &runDetailView{
		run:      run,
		extraErr: strings.TrimSpace(extraErr),
	}
}

func (m *runDetailView) canResume() bool {
	return strings.TrimSpace(m.run.WorktreePath) != "" && !m.run.Status.IsActive() && m.run.Status != model.RunQueued
}

func (m *runDetailView) canFocus() bool {
	return strings.TrimSpace(m.run.RexSessionID) != "" && m.run.Status.IsActive()
}

func (m *runDetailView) render(st styles, _ keyMap, innerWidth int, height int, spinnerFrame string) []string {
	titleText := formatIssueBadge(m.run.Source, m.run.IssueID)
	if m.run.Project != "" {
		titleText += " · " + m.run.Project
	}
	statusBadge := renderStatusIconWith(st, m.run.Status, spinnerFrame) + " " + st.statusStyle(m.run.Status).Bold(true).Render(string(m.run.Status))
	headerLine := st.paneTitleAct.Render(truncateText(titleText, maxInt(16, innerWidth-16))) + "   " + statusBadge

	headerLines := []string{headerLine}
	if strings.TrimSpace(m.run.IssueTitle) != "" {
		headerLines = append(headerLines, st.previewMeta.Render(truncateText(m.run.IssueTitle, innerWidth)))
	}
	headerLines = append(headerLines, st.dividerMuted.Render(strings.Repeat("─", innerWidth)))

	body := make([]string, 0, 24)
	appendDetailField(&body, st, innerWidth, "Run ID", m.run.ID, false)

	taskStr := string(m.run.Task)
	if m.run.DesignHook != "" {
		taskStr += " · design:" + m.run.DesignHook
	}
	if m.run.DeliveryMethod != "" {
		taskStr += " · delivery:" + m.run.DeliveryMethod
	}
	appendDetailField(&body, st, innerWidth, "Task", taskStr, false)

	modelName := strings.TrimSpace(m.run.Model)
	if modelName == "" {
		modelName = "default"
	}
	harnessParts := []string{m.run.Harness, modelName}
	if m.run.Effort != "" {
		harnessParts = append(harnessParts, "effort:"+m.run.Effort)
	}
	appendDetailField(&body, st, innerWidth, "Harness", strings.Join(harnessParts, " / "), false)

	hostParts := make([]string, 0, 2)
	if m.run.RequestedHost != "" {
		hostParts = append(hostParts, "requested:"+model.HostDisplayName(m.run.RequestedHost, m.hosts))
	}
	if m.run.AssignedHost != "" {
		hostParts = append(hostParts, "assigned:"+model.HostDisplayName(m.run.AssignedHost, m.hosts))
	}
	if len(hostParts) > 0 {
		appendDetailField(&body, st, innerWidth, "Host", strings.Join(hostParts, " · "), false)
	}

	appendDetailField(&body, st, innerWidth, "Branch", m.run.Branch, false)
	appendDetailField(&body, st, innerWidth, "PR", prSummary(m.run), false)
	if m.run.WorktreePath != "" {
		appendDetailField(&body, st, innerWidth, "Worktree", shortenHome(m.run.WorktreePath), false)
	}
	if strings.TrimSpace(m.run.RunDir) != "" {
		appendDetailField(&body, st, innerWidth, "Debug Log", shortenHome(debuglog.RunLogPath(m.run.RunDir)), false)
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
		appendDetailField(&body, st, innerWidth, "Rex", strings.Join(rexParts, " · "), false)
	} else {
		appendDetailField(&body, st, innerWidth, "Rex", "(no active Rex session)", false)
	}

	hasErrSection := m.extraErr != "" || strings.TrimSpace(m.run.ErrorMsg) != "" || ((m.run.Status == model.RunFailed || m.run.Status == model.RunCancelled) && strings.TrimSpace(m.run.StatusMsg) != "")
	if hasErrSection {
		body = append(body, "", st.errorLine.Bold(true).Render("ERROR"))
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
		appendDetailField(&body, st, innerWidth, "Status", statusMsg, false)
	}

	return layoutDetailPane(st, innerWidth, height, headerLines, body, &m.scroll)
}

type issueDetailView struct {
	project, source, sourceName, cacheKey string
	issue                                 model.Issue
	detail                                *model.IssueDetail
	loading                               bool
	errText                               string
	scroll                                int
}

func newIssueDetailView(project, source, sourceName, cacheKey string, issue model.Issue, detail *model.IssueDetail, loading bool) *issueDetailView {
	return &issueDetailView{
		project:    project,
		source:     source,
		sourceName: sourceName,
		cacheKey:   cacheKey,
		issue:      issue,
		detail:     detail,
		loading:    loading,
	}
}

func (m *issueDetailView) resolvedURL() string {
	if m.detail != nil && strings.TrimSpace(m.detail.URL) != "" {
		return strings.TrimSpace(m.detail.URL)
	}
	return strings.TrimSpace(m.issue.URL)
}

func (m *issueDetailView) render(st styles, _ keyMap, innerWidth int, height int, spinnerFrame string) []string {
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

	idStr := model.IssueRef(m.source, issue.ID)
	srcName := issueDetailSourceName(m.source, m.sourceName)
	headerTitle := fmt.Sprintf("%s · %s", idStr, srcName)
	if m.project != "" {
		headerTitle += " · " + m.project
	}
	headerLine := st.paneTitleAct.Render(truncateText(headerTitle, maxInt(16, innerWidth-14)))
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
	if strings.TrimSpace(url) != "" {
		linkLabel := "↗ " + truncateText(shortDisplayURL(url), maxInt(12, innerWidth-2))
		headerLines = append(headerLines, renderHyperlink(st, url, linkLabel))
	}
	headerLines = append(headerLines, st.dividerMuted.Render(strings.Repeat("─", innerWidth)))

	body := make([]string, 0, 40)
	if author != "" {
		appendDetailField(&body, st, innerWidth, "Author", "@"+strings.TrimPrefix(author, "@"), false)
	}
	appendDetailField(&body, st, innerWidth, "Created", created, false)
	if len(labels) > 0 {
		appendDetailField(&body, st, innerWidth, "Labels", strings.Join(labels, ", "), false)
	}
	if strings.TrimSpace(url) != "" {
		prefix := st.detailLabel.Render(fmt.Sprintf("%-*s", detailLabelWidth, "Link"))
		valBudget := maxInt(10, innerWidth-detailLabelWidth-1)
		body = append(body, prefix+" "+renderHyperlink(st, url, truncateText(url, valBudget)))
	}

	if m.errText != "" {
		body = append(body, "", st.errorLine.Render(truncateText("Detail fetch failed: "+m.errText, innerWidth)))
	}

	body = append(body, "", st.dividerMuted.Render(strings.Repeat("─", innerWidth)), st.sectionLabel.Render("description"))
	switch {
	case m.detail == nil && m.loading:
		body = append(body, renderStatusIconWith(st, model.RunWorking, spinnerFrame)+" "+st.rowMuted.Render("Loading full issue details..."))
	case m.detail != nil && strings.TrimSpace(m.detail.Body) != "":
		body = append(body, renderMarkdownWith(st, m.detail.Body, innerWidth)...)
	case m.detail != nil:
		body = append(body, st.rowMuted.Render("(No description)"))
	default:
		body = append(body, st.rowMuted.Render("(Full description unavailable)"))
	}

	if m.detail != nil {
		body = append(body, "", st.dividerMuted.Render(strings.Repeat("─", innerWidth)), st.sectionLabel.Render(fmt.Sprintf("comments (%d)", len(m.detail.Comments))))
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
					for _, line := range renderMarkdownWith(st, cBody, maxInt(10, innerWidth-2)) {
						body = append(body, "  "+line)
					}
				}
			}
		}
	}

	return layoutDetailPane(st, innerWidth, height, headerLines, body, &m.scroll)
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

func (m *projectInfoView) render(st styles, _ keyMap, innerWidth int, height int) []string {
	headerLines := []string{
		st.paneTitleAct.Render(truncateText("project · "+m.project.Name, innerWidth)),
		st.dividerMuted.Render(strings.Repeat("─", innerWidth)),
	}

	body := make([]string, 0, 20)
	appendDetailField(&body, st, innerWidth, "Name", m.project.Name, true)
	appendDetailField(&body, st, innerWidth, "Local Path", shortenHome(m.project.LocalPath), true)
	appendDetailField(&body, st, innerWidth, "Repo Slug", m.project.RepoSlug(), true)
	appendDetailField(&body, st, innerWidth, "Git Host", m.project.GitHost, true)
	appendDetailField(&body, st, innerWidth, "Remote URL", m.project.RemoteURL, true)
	if sources := projectSourcesLabel(m.project); sources != "" {
		appendDetailField(&body, st, innerWidth, "Sources", sources, false)
	}
	appendDetailField(&body, st, innerWidth, "Runs", fmt.Sprintf("%d active · %d queued · %d total", m.activeRuns, m.queuedRuns, m.totalRuns), true)

	body = append(body, "", st.dividerMuted.Render(strings.Repeat("─", innerWidth)), st.sectionLabel.Render("remote host paths"))
	if len(m.project.HostPaths) == 0 {
		body = append(body, st.rowMuted.Render("No remote host paths configured."))
	} else {
		aliases := make([]string, 0, len(m.project.HostPaths))
		for k := range m.project.HostPaths {
			aliases = append(aliases, k)
		}
		sort.Strings(aliases)
		for _, alias := range aliases {
			appendDetailField(&body, st, innerWidth, alias, m.project.HostPaths[alias], true)
		}
	}

	return layoutDetailPane(st, innerWidth, height, headerLines, body, &m.scroll)
}

func layoutDetailPane(st styles, width int, height int, header []string, body []string, scroll *int) []string {
	bodyRows := maxInt(1, height-len(header))
	maxScroll := maxInt(0, len(body)-bodyRows)
	*scroll = maxInt(0, minInt(*scroll, maxScroll))
	end := minInt(len(body), *scroll+bodyRows)

	clamp := lipgloss.NewStyle().MaxWidth(width).MaxHeight(1)
	lines := make([]string, 0, height)
	for _, l := range header {
		lines = append(lines, clamp.Render(l))
	}
	for _, l := range body[*scroll:end] {
		lines = append(lines, clamp.Render(l))
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	if maxScroll > 0 && height > len(header) {
		lines[height-1] = clamp.Render(st.syncTag.Render(fmt.Sprintf("↕ lines %d-%d of %d", *scroll+1, end, len(body))))
	}
	return lines[:height]
}

func renderHelpOverlay(st styles, km keyMap, maxWidth int, maxHeight int) string {
	keyCol := 18
	section := func(title string, ctx keyContext, width int) []string {
		rows := []string{st.overlaySection.Render(" " + title)}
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
			rows = append(rows,
				st.overlayLine.Render(" ")+
					st.overlayAuto.Render(fmt.Sprintf("%-*s", keyCol, label))+
					st.overlayLine.Render(truncateText(doc.about, maxInt(10, width-keyCol-2))),
			)
		}
		return rows
	}

	modalRows := []string{
		st.overlaySection.Render(" modals & dispatch"),
		st.overlayLine.Render(" ") + st.overlayAuto.Render(fmt.Sprintf("%-*s", keyCol, "Enter")) + st.overlayLine.Render("Confirm, toggle, or dispatch issue"),
		st.overlayLine.Render(" ") + st.overlayAuto.Render(fmt.Sprintf("%-*s", keyCol, "Esc")) + st.overlayLine.Render("Step back one level or close overlay"),
		st.overlayLine.Render(" ") + st.overlayAuto.Render(fmt.Sprintf("%-*s", keyCol, "Tab / Shift+Tab")) + st.overlayLine.Render("Switch section tabs"),
		st.overlayLine.Render(" ") + st.overlayAuto.Render(fmt.Sprintf("%-*s", keyCol, "J / K (dispatch)")) + st.overlayLine.Render("Scroll issue context pane"),
		st.overlayLine.Render(" ") + st.overlayAuto.Render(fmt.Sprintf("%-*s", keyCol, "o (issues/dispatch)")) + st.overlayLine.Render("Open original GitHub or Linear URL"),
	}

	notes := []string{
		st.overlayMuted.Render(" override keys in ~/.dispatch/keys.toml ([keys.main] or [keys.detail])"),
		st.overlayMuted.Render(" set key = \"no_op\" to unbind; space is never used as an action"),
	}

	boxWidth := overlayWidthWide
	if maxWidth >= 120 {
		boxWidth = 114
	}
	boxWidth, innerWidth := resolveOverlayWidths(boxWidth, maxWidth)

	var body []string
	if innerWidth >= 96 {
		colWidth := (innerWidth - 3) / 2
		left := section("lists & workspace", ctxMain, colWidth)
		right := section("detail views", ctxDetail, colWidth)
		right = append(right, "")
		right = append(right, modalRows...)
		right = append(right, "")
		right = append(right, notes...)
		rowsCount := maxInt(len(left), len(right))
		for i := 0; i < rowsCount; i++ {
			l := ""
			if i < len(left) {
				l = left[i]
			}
			r := ""
			if i < len(right) {
				r = right[i]
			}
			body = append(body, overlayPadLine(st, l, colWidth)+st.overlayLine.Render(" │ ")+overlayPadLine(st, r, innerWidth-colWidth-3))
		}
	} else {
		body = append(body, section("lists & workspace", ctxMain, innerWidth)...)
		body = append(body, "")
		body = append(body, section("detail views", ctxDetail, innerWidth)...)
		body = append(body, "")
		body = append(body, modalRows...)
		body = append(body, "")
		body = append(body, notes...)
	}

	maxBody := maxHeight - 8
	if maxBody > 6 && len(body) > maxBody {
		body = append(body[:maxBody-1], st.overlayMuted.Render(" ... widen or heighten terminal to see all bindings"))
	}

	return renderOverlayFrame(st, overlaySpec{
		title:        "key bindings",
		body:         body,
		hint:         "esc or ? to close",
		cancelLabel:  " esc close ",
		minBodyLines: 10,
		boxWidth:     boxWidth,
	})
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
