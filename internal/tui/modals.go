package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/gitinfo"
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

func installToolCmd(ctx context.Context, source string, seq int, mgr *tools.Manager, name string) tea.Cmd {
	return func() tea.Msg {
		if mgr == nil {
			return toolActionDoneMsg{source: source, action: "install", err: fmt.Errorf("tool manager unavailable"), seq: seq}
		}
		res := mgr.Install(ctx, name)
		return toolActionDoneMsg{source: source, action: "install", results: []tools.ActionResult{res}, seq: seq}
	}
}

func updateToolCmd(ctx context.Context, source string, seq int, mgr *tools.Manager, name string) tea.Cmd {
	return func() tea.Msg {
		if mgr == nil {
			return toolActionDoneMsg{source: source, action: "update", err: fmt.Errorf("tool manager unavailable"), seq: seq}
		}
		res := mgr.Update(ctx, name)
		return toolActionDoneMsg{source: source, action: "update", results: []tools.ActionResult{res}, seq: seq}
	}
}

func installMissingToolsCmd(ctx context.Context, source string, seq int, mgr *tools.Manager) tea.Cmd {
	return func() tea.Msg {
		if mgr == nil {
			return toolActionDoneMsg{source: source, action: "install-missing", err: fmt.Errorf("tool manager unavailable"), seq: seq}
		}
		results := mgr.InstallMissing(ctx)
		return toolActionDoneMsg{source: source, action: "install-missing", results: results, seq: seq}
	}
}

func updateInstalledToolsCmd(ctx context.Context, source string, seq int, mgr *tools.Manager) tea.Cmd {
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
