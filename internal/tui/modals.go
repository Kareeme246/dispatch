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
	"github.com/Kareeme246/dispatch/internal/config"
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
	seq     int
}

type hostRegisteredMsg struct {
	result hosts.RegisterResult
	err    error
	seq    int
}

type toolActionDoneMsg struct {
	source     string
	action     string
	results    []tools.ActionResult
	selfUpdate *tools.SelfUpdateResult
	err        error
	seq        int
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
	req        requestTracker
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
		m.currentDir = cleaned
		m.entries = nil
		m.cursor = 0
		m.offset = 0
		m.errText = fmt.Sprintf("Cannot read %s: %v", cleaned, err)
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
	ctx, seq := m.req.begin(requestTimeoutQuick)
	return func() tea.Msg {
		expanded := expandTilde(rawPath)
		info, err := gitinfo.Inspect(ctx, runner, expanded)
		if err != nil {
			return projectAddedMsg{err: err, seq: seq}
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
				return projectAddedMsg{err: saveErr, seq: seq}
			}
			proj = saved
		}
		return projectAddedMsg{project: proj, seq: seq}
	}
}

func (m *addProjectModal) update(msg tea.Msg) (closed bool, added *model.Project, cmd tea.Cmd) {
	switch msg := msg.(type) {
	case projectAddedMsg:
		if msg.seq != 0 && !m.req.finish(msg.seq) {
			return false, nil, nil
		}
		m.busy = false
		if msg.err != nil {
			m.errText = msg.err.Error()
			return false, nil, nil
		}
		p := msg.project
		return true, &p, nil
	case tea.KeyPressMsg:
		if m.busy {
			if msg.String() == "esc" {
				m.req.cancelNow()
				m.busy = false
				m.errText = ""
			}
			return false, nil, nil
		}
		if m.manualMode {
			switch msg.String() {
			case "esc":
				m.manualMode = false
				m.input.Blur()
				m.errText = ""
				return false, nil, nil
			case "enter":
				return false, nil, m.submitPathCmd(m.input.Value())
			default:
				m.errText = ""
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
		case "t", "q", "e":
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
		m.errText = ""
		var tiCmd tea.Cmd
		m.input, tiCmd = m.input.Update(msg)
		return false, nil, tiCmd
	}
	return false, nil, nil
}

func (m *addProjectModal) view(st styles, maxWidth int, maxHeight int) string {
	boxWidth, innerWidth := resolveOverlayWidths(overlayWidthStandard, maxWidth)

	var statusLines []string
	if m.busy {
		statusLines = append(statusLines, st.overlaySubtitle.Render(" ⠋ inspecting git repository..."))
	}
	if m.errText != "" {
		statusLines = append(statusLines, st.overlayErr.Render(" "+truncateText(m.errText, maxInt(10, innerWidth-2))))
	}
	primaryLabel := " ↵ add project "
	cancelLabel := " esc back "
	hint := "paste or type  enter add  esc back"
	if m.busy {
		primaryLabel = ""
		cancelLabel = " esc cancel "
		hint = "inspecting repository...  esc cancel"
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
			hint:         hint,
			primaryLabel: primaryLabel,
			cancelLabel:  cancelLabel,
			minBodyLines: 9,
			boxWidth:     boxWidth,
			maxHeight:    maxHeight,
		})
	}

	pathDisplay := shortenHome(m.currentDir)
	body := []string{
		st.overlaySection.Render(" " + truncateText(pathDisplay, maxInt(10, innerWidth-2))),
		"",
	}
	hasContent := false
	for _, e := range m.entries {
		if e.kind != entryParent {
			hasContent = true
			break
		}
	}
	if !hasContent {
		body = append(body, st.overlayMuted.Render("   (empty directory - no git repositories here)"))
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
	explorerHint := "j/k move  enter/l open  a add [git]  h/bksp up  q/e manual path"
	explorerCancel := " esc close "
	if m.busy {
		primary = ""
		explorerCancel = " esc cancel "
		explorerHint = "inspecting repository...  esc cancel"
	}
	return renderOverlayFrame(st, overlaySpec{
		title:        "add project",
		tabs:         []tabItem{{label: "explorer", active: true}, {label: "manual path", active: false}},
		body:         body,
		statusLines:  statusLines,
		hint:         explorerHint,
		primaryLabel: primary,
		cancelLabel:  explorerCancel,
		minBodyLines: explorerMaxRows + 2,
		boxWidth:     boxWidth,
		maxHeight:    maxHeight,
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

func installToolCmd(source string, seq int, mgr *tools.Manager, name string, ctx context.Context) tea.Cmd {
	return func() tea.Msg {
		if mgr == nil {
			return toolActionDoneMsg{source: source, action: "install", err: fmt.Errorf("tool manager unavailable"), seq: seq}
		}
		res := mgr.Install(ctx, name)
		return toolActionDoneMsg{source: source, action: "install", results: []tools.ActionResult{res}, seq: seq}
	}
}

func updateToolCmd(source string, seq int, mgr *tools.Manager, name string, ctx context.Context) tea.Cmd {
	return func() tea.Msg {
		if mgr == nil {
			return toolActionDoneMsg{source: source, action: "update", err: fmt.Errorf("tool manager unavailable"), seq: seq}
		}
		res := mgr.Update(ctx, name)
		return toolActionDoneMsg{source: source, action: "update", results: []tools.ActionResult{res}, seq: seq}
	}
}

func installMissingToolsCmd(source string, seq int, mgr *tools.Manager, ctx context.Context) tea.Cmd {
	return func() tea.Msg {
		if mgr == nil {
			return toolActionDoneMsg{source: source, action: "install-missing", err: fmt.Errorf("tool manager unavailable"), seq: seq}
		}
		results := mgr.InstallMissing(ctx)
		return toolActionDoneMsg{source: source, action: "install-missing", results: results, seq: seq}
	}
}

func updateInstalledToolsCmd(source string, seq int, mgr *tools.Manager, ctx context.Context) tea.Cmd {
	return func() tea.Msg {
		if mgr == nil {
			return toolActionDoneMsg{source: source, action: "update-installed", err: fmt.Errorf("tool manager unavailable"), seq: seq}
		}
		results := mgr.UpdateInstalled(ctx)
		return toolActionDoneMsg{source: source, action: "update-installed", results: results, seq: seq}
	}
}

func formatToolActionResult(msg toolActionDoneMsg) (string, string) {
	if msg.selfUpdate != nil {
		return formatSelfUpdateResult(msg.selfUpdate, msg.err)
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
		_ = m.cfg.Update(func(c *config.Config) { c.OnboardingCompleted = true })
	}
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
				return onboardNone, false, installToolCmd("onboarding", seq, m.toolMgr, t.Name, ctx)
			case "u":
				if m.toolCursor < 0 || m.toolCursor >= len(m.tools) {
					return onboardNone, false, nil
				}
				t := m.tools[m.toolCursor]
				ctx, seq := m.req.begin(requestTimeoutTool)
				m.busy = true
				m.busyText = fmt.Sprintf("Updating %s...", t.Name)
				m.statusMsg = ""
				return onboardNone, false, updateToolCmd("onboarding", seq, m.toolMgr, t.Name, ctx)
			case "I":
				ctx, seq := m.req.begin(requestTimeoutTool)
				m.busy = true
				m.busyText = "Installing missing tools..."
				m.statusMsg = ""
				return onboardNone, false, installMissingToolsCmd("onboarding", seq, m.toolMgr, ctx)
			case "U":
				ctx, seq := m.req.begin(requestTimeoutTool)
				m.busy = true
				m.busyText = "Updating installed tools..."
				m.statusMsg = ""
				return onboardNone, false, updateInstalledToolsCmd("onboarding", seq, m.toolMgr, ctx)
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

type harnessSettingsModal struct {
	cfg                          *config.Config
	reg                          *harness.Registry
	toolMgr                      *tools.Manager
	req                          requestTracker
	copyText                     func(string) tea.Cmd
	manualURL                    string
	manualTool                   string
	version                      string
	installInfo                  tools.InstallInfo
	updateNotice                 *tools.UpdateNotice
	connectors                   *connectorSettingsState
	project                      *projectSettingsState
	workflow                     *workflowSettingsState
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
	m.installInfo = m.toolMgr.DetectInstall(m.dispatchVersion())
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
		if doneMsg.seq != 0 && !m.req.finish(doneMsg.seq) {
			return false, false, false, nil
		}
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

	if m.connectors != nil && m.connectors.confirmClear {
		if km, ok := msg.(tea.KeyPressMsg); ok && km.String() != "x" {
			m.connectors.confirmClear = false
			m.statusMsg = "Canceled clearing Linear credentials"
			return false, false, false, nil
		}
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
		if keyMsg.String() == "esc" {
			m.req.cancelNow()
			m.busy = false
			m.busyText = ""
			m.statusMsg = "Canceled"
			m.errText = ""
		}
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

	if closed, changed, launch, cmd, handled := m.dispatchSettingsTab(keyMsg); handled {
		return closed, changed, launch, cmd
	}

	if m.tab == settingsTabTools {
		prevCursor := m.toolCursor
		if handleListNavKey(keyMsg.String(), &m.toolCursor, len(m.tools)+1) {
			if m.toolCursor != prevCursor {
				m.manualURL = ""
				m.manualTool = ""
			}
			return false, false, false, nil
		}
		if cmd, handled := m.handleDispatchUpdateKey(keyMsg.String()); handled {
			return false, false, false, cmd
		}
		switch keyMsg.String() {
		case "enter":
			idx := m.toolCursor - 1
			if idx < 0 || idx >= len(m.tools) {
				return false, false, false, nil
			}
			t := m.tools[idx]
			if !t.Installed {
				if !t.CanInstall {
					if url := strings.TrimSpace(t.ManualURL); url != "" {
						m.manualURL = url
						m.manualTool = t.Name
						m.statusMsg = ""
						m.errText = ""
					} else {
						m.errText = fmt.Sprintf("%s needs a manual install but no manual URL is configured", t.Name)
					}
					return false, false, false, nil
				}
				ctx, seq := m.req.begin(requestTimeoutTool)
				m.busy = true
				m.busyText = fmt.Sprintf("Installing %s...", t.Name)
				m.statusMsg = ""
				return false, false, false, installToolCmd("settings", seq, m.toolMgr, t.Name, ctx)
			}
			ctx, seq := m.req.begin(requestTimeoutTool)
			m.busy = true
			m.busyText = fmt.Sprintf("Updating %s...", t.Name)
			m.statusMsg = ""
			return false, false, false, updateToolCmd("settings", seq, m.toolMgr, t.Name, ctx)
		case "i":
			if m.toolCursor == 0 {
				m.statusMsg = "dispatch is already installed - press u to update or c to check"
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
			ctx, seq := m.req.begin(requestTimeoutTool)
			m.busy = true
			m.busyText = fmt.Sprintf("Installing %s...", t.Name)
			m.statusMsg = ""
			return false, false, false, installToolCmd("settings", seq, m.toolMgr, t.Name, ctx)
		case "u":
			idx := m.toolCursor - 1
			if idx < 0 || idx >= len(m.tools) {
				return false, false, false, nil
			}
			t := m.tools[idx]
			ctx, seq := m.req.begin(requestTimeoutTool)
			m.busy = true
			m.busyText = fmt.Sprintf("Updating %s...", t.Name)
			m.statusMsg = ""
			return false, false, false, updateToolCmd("settings", seq, m.toolMgr, t.Name, ctx)
		case "I":
			ctx, seq := m.req.begin(requestTimeoutTool)
			m.busy = true
			m.busyText = "Installing missing tools..."
			m.statusMsg = ""
			return false, false, false, installMissingToolsCmd("settings", seq, m.toolMgr, ctx)
		case "U":
			ctx, seq := m.req.begin(requestTimeoutTool)
			m.busy = true
			m.busyText = "Updating installed tools..."
			m.statusMsg = ""
			return false, false, false, updateInstalledToolsCmd("settings", seq, m.toolMgr, ctx)
		case "y":
			if m.manualURL == "" {
				m.statusMsg = "Highlight a manual-only tool and press Enter to show its URL first"
				return false, false, false, nil
			}
			return false, false, false, m.copyCommand(m.manualURL)
		case "O":
			if m.manualURL == "" {
				m.statusMsg = "Highlight a manual-only tool and press Enter to show its URL first"
				return false, false, false, nil
			}
			return false, false, false, openExternalURLCmd(m.manualURL)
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
	if _, exists := m.reg.Get(name); exists {
		m.errText = fmt.Sprintf("Harness profile %q already exists - choose another name", name)
		m.formField = 0
		return false, false, m.focusFormField()
	}
	for _, item := range m.items {
		if strings.EqualFold(item.Name, name) {
			m.errText = fmt.Sprintf("Harness profile %q already exists - choose another name", name)
			m.formField = 0
			return false, false, m.focusFormField()
		}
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

func (m *registerHostModal) pickRows() int {
	return len(m.candidates) + 1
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

type issueDetailView struct {
	project, source, sourceName, cacheKey string
	issue                                 model.Issue
	detail                                *model.IssueDetail
	loading                               bool
	errText                               string
	unavailableReason                     string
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

type projectInfoView struct {
	project    model.Project
	activeRuns int
	queuedRuns int
	totalRuns  int
	scroll     int
}

func newProjectInfoView(proj model.Project, runs []model.Run) *projectInfoView {
	v := &projectInfoView{project: proj}
	v.updateCounts(runs)
	return v
}

func (m *projectInfoView) updateCounts(runs []model.Run) {
	active, queued, total := 0, 0, 0
	for _, r := range runs {
		if r.Project != m.project.Name {
			continue
		}
		total++
		if r.Status.IsActive() {
			active++
		} else if r.Status == model.RunQueued {
			queued++
		}
	}
	m.activeRuns, m.queuedRuns, m.totalRuns = active, queued, total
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

func (m *harnessSettingsModal) copyCommand(text string) tea.Cmd {
	copy := m.copyText
	if copy == nil {
		copy = copyToClipboardCmd
	}
	return copy(text)
}
