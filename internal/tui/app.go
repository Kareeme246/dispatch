package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/hosts"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/rex"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/Kareeme246/dispatch/internal/tools"
)

type paneID int

const (
	paneProjects paneID = iota
	paneMain
)

type daemonAPI interface {
	Snapshot(ctx context.Context) (ipc.StateSnapshot, error)
	StartRun(ctx context.Context, req model.DispatchRequest) (model.Run, error)
	FocusRun(ctx context.Context, id, viewerBlock string) (ipc.FocusRunResult, error)
	CancelRun(ctx context.Context, id string) (model.Run, error)
	CleanupRun(ctx context.Context, id string) (model.Run, error)
	ResumeRun(ctx context.Context, id string) (model.Run, error)
	Subscribe(ctx context.Context) (<-chan ipc.Event, error)
	Tick(ctx context.Context) error
}

type snapshotLoadedMsg struct {
	snapshot ipc.StateSnapshot
	err      error
}

type subConnectedMsg struct {
	ch     <-chan ipc.Event
	cancel context.CancelFunc
	err    error
}

type subEventMsg struct {
	ev     ipc.Event
	closed bool
}

type subReconnectMsg struct{}

type issuesLoadedMsg struct {
	project string
	source  string
	items   []model.Issue
	err     error
}

type issueDetailLoadedMsg struct {
	key    string
	detail *model.IssueDetail
	err    error
}

type runStartedMsg struct {
	req model.DispatchRequest
	run model.Run
	err error
}

type runFocusedMsg struct {
	runID       string
	broughtHere bool
	err         error
}

type runActionMsg struct {
	action string
	run    model.Run
	err    error
}

type runProxiedMsg struct {
	runID  string
	host   string
	output string
	err    error
}

type tabRect struct {
	idx    int
	startX int
	endX   int
}

type layoutMetrics struct {
	width              int
	height             int
	paneTopY           int
	paneOuterH         int
	paneInnerH         int
	leftX              int
	leftOuterW         int
	leftInnerW         int
	mainX              int
	mainOuterW         int
	mainInnerW         int
	projectsListStartY int
	projectsListRows   int
	mainTabY           int
	agentsListStartY   int
	agentsListRows     int
	hostSectionRows    int
	issuesListStartY   int
	issuesListRows     int
	previewRows        int
	tabs               []tabRect
}

type Model struct {
	cfg         *config.Config
	store       *store.Store
	runner      execx.Runner
	daemon      daemonAPI
	issueReg    *issues.Registry
	harnessReg  *harness.Registry
	hostsMgr    *hosts.Manager
	rexClient   *rex.Client
	toolMgr     *tools.Manager
	viewerBlock string

	styles  styles
	spinner spinner.Model
	width   int
	height  int

	activePane paneID

	projects            []model.Project
	projectCursor       int
	projectOffset       int
	selectedProjectName string

	runs                  []model.Run
	agentCursor           int
	agentOffset           int
	filterAgentsByProject bool

	hosts        []model.HostMetrics
	daemonStatus model.DaemonStatus
	daemonOnline bool
	resourceErr  string

	issueProviders     []issues.Provider
	mainTabIdx         int
	issues             []model.Issue
	issuesPending      map[string]bool
	issuesProject      string
	issuesErrs         map[string]string
	issueCursor        int
	issueOffset        int
	issuesCache        map[string][]model.Issue
	issueDetailCache   map[string]*model.IssueDetail
	selectedIssueByKey map[string]string

	harnesses []harness.HarnessInfo

	seenRuns map[string]bool

	keys keyMap

	onboardingModal *onboardingModal
	wizard          *dispatchWizard
	addProjModal    *addProjectModal
	addHostModal    *registerHostModal
	settingsModal   *harnessSettingsModal
	showHelp        bool

	runDetail   *runDetailView
	issueDetail *issueDetailView
	projectInfo *projectInfoView

	toastText string
	toastErr  bool
	toastCLI  string

	subCh     <-chan ipc.Event
	subCancel context.CancelFunc
	quitting  bool
}

func Run(cfg *config.Config, st *store.Store, runner execx.Runner, client *ipc.Client) error {
	m := NewModel(cfg, st, runner, client)
	defer m.close()
	p := tea.NewProgram(m)
	_, err := p.Run()
	return err
}

func NewModel(cfg *config.Config, st *store.Store, runner execx.Runner, client *ipc.Client) *Model {
	if cfg == nil {
		cfg = config.DefaultConfig("")
	}
	if runner == nil {
		runner = execx.NewOSRunner()
	}
	var api daemonAPI
	if client != nil {
		api = client
	}
	return newModelWithDeps(cfg, st, runner, api, issues.NewDefaultRegistry(runner, cfg))
}

func newModelWithDeps(cfg *config.Config, st *store.Store, runner execx.Runner, api daemonAPI, issueReg *issues.Registry) *Model {
	if cfg == nil {
		cfg = config.DefaultConfig("")
	}
	if runner == nil {
		runner = execx.NewOSRunner()
	}
	if issueReg == nil {
		issueReg = issues.NewDefaultRegistry(runner, cfg)
	}
	harnessReg := harness.NewRegistry(cfg, runner)
	rexClient := rex.NewClient(runner)
	hostsMgr := hosts.NewManager(cfg, runner, rexClient, nil, harnessReg)
	toolMgr := tools.NewManager(runner)

	sp := spinner.New()
	sp.Spinner = spinner.Spinner{
		Frames: []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"},
		FPS:    time.Second / 10,
	}

	m := &Model{
		cfg:                   cfg,
		store:                 st,
		runner:                runner,
		daemon:                api,
		issueReg:              issueReg,
		harnessReg:            harnessReg,
		hostsMgr:              hostsMgr,
		rexClient:             rexClient,
		toolMgr:               toolMgr,
		viewerBlock:           strings.TrimSpace(os.Getenv("REX_BLOCK")),
		styles:                defaultStyles(),
		spinner:               sp,
		width:                 120,
		height:                36,
		activePane:            paneProjects,
		filterAgentsByProject: true,
		issueProviders:        issueReg.All(),
		issuesCache:           make(map[string][]model.Issue),
		issueDetailCache:      make(map[string]*model.IssueDetail),
		selectedIssueByKey:    make(map[string]string),
		issuesPending:         make(map[string]bool),
		issuesErrs:            make(map[string]string),
		seenRuns:              make(map[string]bool),
		harnesses:             harnessReg.DetectLocal(context.Background()),
	}

	m.loadProjectsFromStore()
	m.loadRunsFromStore()
	m.loadSeenRuns()
	m.seedHostsFallback()
	var keyWarnings []string
	m.keys, keyWarnings = loadKeyMap(filepath.Join(cfg.BaseDir, "keys.toml"))
	if len(keyWarnings) > 0 {
		m.setToast(strings.Join(keyWarnings, " · "), true)
	}
	if !cfg.OnboardingCompleted && len(m.projects) == 0 {
		m.onboardingModal = newOnboardingModal(cfg, toolMgr, harnessReg)
	}
	return m
}

func (m *Model) close() {
	if m.subCancel != nil {
		m.subCancel()
		m.subCancel = nil
	}
}

func (m *Model) loadProjectsFromStore() {
	if m.store == nil {
		return
	}
	projs, err := m.store.ListProjects()
	if err != nil {
		return
	}
	m.projects = projs
	if len(m.projects) == 0 {
		m.selectedProjectName = ""
		m.projectCursor = 0
		m.clampProjectCursor()
		return
	}
	if m.selectedProjectName == "" {
		if m.projectCursor == 0 {
			m.projectCursor = 1
		}
		m.clampProjectCursor()
		return
	}
	found := false
	for i, p := range m.projects {
		if p.Name == m.selectedProjectName {
			found = true
			if m.projectCursor > len(m.projects) {
				m.projectCursor = i + 1
			}
			break
		}
	}
	if !found {
		m.selectedProjectName = ""
	}
	m.clampProjectCursor()
}

func (m *Model) loadRunsFromStore() {
	if m.store == nil {
		return
	}
	runs, err := m.store.ListRuns(store.RunFilter{Limit: 50})
	if err != nil {
		return
	}
	m.runs = runs
	m.clampAgentCursor()
}

func (m *Model) seedHostsFallback() {
	if len(m.hosts) > 0 {
		return
	}
	out := []model.HostMetrics{
		{
			Host:    "local",
			Alias:   "local",
			IsLocal: true,
			Verdict: "free",
		},
	}
	for _, hc := range m.cfg.Hosts {
		out = append(out, model.HostMetrics{
			Host:    hc.ResourceHost,
			Alias:   hc.Alias,
			Verdict: "unknown",
			RexHost: hc.RexHost,
		})
	}
	m.hosts = out
}

func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{
		m.spinner.Tick,
		m.fetchSnapshotCmd(),
		m.connectSubCmd(),
	}
	if cmd := m.refreshIssuesForCurrentProjectCmd(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.clampAllOffsets()
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case snapshotLoadedMsg:
		if msg.err != nil {
			m.daemonOnline = false
			m.resourceErr = msg.err.Error()
			return m, nil
		}
		m.applySnapshot(&msg.snapshot)
		return m, nil

	case subConnectedMsg:
		if msg.err != nil {
			m.daemonOnline = false
			return m, m.scheduleReconnectCmd()
		}
		if m.subCancel != nil {
			m.subCancel()
		}
		m.subCh = msg.ch
		m.subCancel = msg.cancel
		m.daemonOnline = true
		return m, waitSubEventCmd(m.subCh)

	case subEventMsg:
		if msg.closed {
			m.subCh = nil
			m.daemonOnline = false
			return m, m.scheduleReconnectCmd()
		}
		m.daemonOnline = true
		if msg.ev.Snapshot != nil {
			m.applySnapshot(msg.ev.Snapshot)
		}
		if msg.ev.Run != nil {
			m.upsertRun(*msg.ev.Run)
		}
		if m.subCh != nil {
			return m, waitSubEventCmd(m.subCh)
		}
		return m, nil

	case subReconnectMsg:
		if m.quitting || m.subCh != nil || m.daemon == nil {
			return m, nil
		}
		return m, m.connectSubCmd()

	case issuesLoadedMsg:
		msgKey := issuesCacheKey(msg.project, msg.source)
		delete(m.issuesPending, msgKey)
		if msg.err != nil {
			m.issuesErrs[msgKey] = msg.err.Error()
			if sel, ok := m.selectedProject(); ok && sel.Name == msg.project && len(m.issues) > 0 && !m.isAgentsTab() {
				m.setToast(fmt.Sprintf("%s refresh failed: %v", providerDisplayName(msg.source), msg.err), true)
			}
			return m, nil
		}
		delete(m.issuesErrs, msgKey)
		items := cloneIssues(msg.items)
		for i := range items {
			if strings.TrimSpace(items[i].Source) == "" {
				items[i].Source = msg.source
			}
		}
		m.issuesCache[msgKey] = items
		if sel, ok := m.selectedProject(); !ok || sel.Name != msg.project {
			return m, nil
		}
		m.rebuildIssueList()
		return m, m.maybeLoadIssueDetailCmd()

	case issueDetailLoadedMsg:
		if msg.err == nil && msg.detail != nil {
			m.issueDetailCache[msg.key] = msg.detail
		}
		if m.issueDetail != nil && m.issueDetail.cacheKey == msg.key {
			m.issueDetail.loading = false
			if msg.err != nil {
				m.issueDetail.errText = msg.err.Error()
			} else if msg.detail != nil {
				m.issueDetail.detail = msg.detail
				m.issueDetail.errText = ""
			}
		}
		return m, nil

	case runStartedMsg:
		cliCmd := formatDispatchCLI(msg.req)
		m.toastCLI = cliCmd
		if msg.err != nil {
			m.toastText = fmt.Sprintf("Dispatch failed (daemon unavailable?): %v", msg.err)
			m.toastErr = true
			return m, nil
		}
		m.upsertRun(msg.run)
		m.toastText = fmt.Sprintf("Dispatched %s (%s)", formatIssueBadge(msg.run.Source, msg.run.IssueID), msg.run.Status)
		m.toastErr = false
		return m, m.fetchSnapshotCmd()

	case runFocusedMsg:
		if msg.err != nil {
			m.setToast(fmt.Sprintf("Focus failed: %v", msg.err), true)
			if run, ok := m.findRunByID(msg.runID); ok {
				m.openRunDetail(run, msg.err.Error())
			}
		} else {
			text := fmt.Sprintf("Jumped to the agent's Rex block for run %s", msg.runID)
			if msg.broughtHere {
				text = fmt.Sprintf("Showing run %s's tab in this session (Rex.app Remote Control is off)", msg.runID)
			}
			m.setToast(text, false)
			if run, ok := m.findRunByID(msg.runID); ok {
				m.markRunSeen(run)
			}
		}
		return m, nil

	case runActionMsg:
		if msg.err != nil {
			m.setToast(fmt.Sprintf("%s failed: %v", msg.action, msg.err), true)
			return m, nil
		}
		m.upsertRun(msg.run)
		m.markRunSeen(msg.run)
		m.clampAgentCursor()
		m.setToast(fmt.Sprintf("%s run %s (%s)", msg.action, msg.run.ID, msg.run.Status), false)
		return m, m.fetchSnapshotCmd()

	case runProxiedMsg:
		if msg.err != nil {
			m.setToast(fmt.Sprintf("Proxy failed for %s: %v", msg.runID, msg.err), true)
			return m, nil
		}
		note := fmt.Sprintf("Proxied remote run %s on %s", msg.runID, msg.host)
		if strings.TrimSpace(msg.output) != "" {
			note += " - " + strings.TrimSpace(msg.output)
		}
		m.setToast(note, false)
		return m, nil

	case wizardModelsLoadedMsg:
		if m.wizard != nil {
			_, _, _, cmd := m.wizard.update(msg)
			return m, cmd
		}
		return m, nil

	case projectAddedMsg:
		if m.addProjModal != nil {
			closed, added, cmd := m.addProjModal.update(msg)
			if closed {
				m.addProjModal = nil
			}
			if added != nil {
				m.snapshotCurrentIssuesSelection()
				m.loadProjectsFromStore()
				m.selectProjectByName(added.Name)
				m.setToast(fmt.Sprintf("Added project %s (%s)", added.Name, added.RepoSlug()), false)
				return m, tea.Batch(cmd, m.refreshIssuesForCurrentProjectCmd())
			}
			return m, cmd
		}
		return m, nil

	case hostRegisteredMsg:
		if m.addHostModal != nil {
			closed, res, cmd := m.addHostModal.update(msg)
			if closed {
				m.addHostModal = nil
			}
			if res != nil {
				m.hosts = appendHostConfigIfMissing(m.hosts, res.Host)
				note := fmt.Sprintf("Registered host %s (%s)", res.Host.Alias, res.Host.Transport)
				if len(res.Warnings) > 0 {
					note += " - " + res.Warnings[0]
				}
				m.setToast(note, false)
				return m, tea.Batch(cmd, m.fetchSnapshotCmd())
			}
			return m, cmd
		}
		return m, nil

	case hostsDiscoveredMsg:
		if m.addHostModal != nil {
			m.addHostModal.update(msg)
		}
		return m, nil

	case toolActionDoneMsg:
		switch msg.source {
		case "onboarding":
			if m.onboardingModal != nil {
				_, _, cmd := m.onboardingModal.update(msg)
				return m, cmd
			}
		case "settings":
			if m.settingsModal != nil {
				_, _, _, cmd := m.settingsModal.update(msg)
				return m, cmd
			}
		default:
			if m.onboardingModal != nil {
				_, _, cmd := m.onboardingModal.update(msg)
				return m, cmd
			}
			if m.settingsModal != nil {
				_, _, _, cmd := m.settingsModal.update(msg)
				return m, cmd
			}
		}
		return m, nil

	case tea.MouseMsg:
		if m.wizard != nil {
			done, cancelled, req, cmd := m.wizard.update(msg)
			if cancelled {
				m.wizard = nil
				return m, nil
			}
			if done {
				m.wizard = nil
				return m, tea.Batch(cmd, m.startRunCmd(req))
			}
			return m, cmd
		}
		if m.hasOpenModal() {
			return m, nil
		}
		if m.hasFocusView() {
			if _, ok := msg.(tea.MouseWheelMsg); ok {
				switch {
				case m.runDetail != nil:
					m.runDetail.update(msg)
				case m.issueDetail != nil:
					m.issueDetail.update(msg)
				case m.projectInfo != nil:
					m.projectInfo.update(msg)
				}
				return m, nil
			}
			if _, ok := msg.(tea.MouseClickMsg); !ok {
				return m, nil
			}
			m.closeFocusView()
		}
		return m.handleMouse(msg)

	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			m.quitting = true
			m.close()
			return m, tea.Quit
		}
		if m.showHelp {
			key := msg.String()
			switch {
			case key == "esc" || key == "enter" || m.keys.action(ctxMain, key) == actHelp:
				m.showHelp = false
			case m.keys.action(ctxMain, key) == actQuit:
				m.quitting = true
				m.close()
				return m, tea.Quit
			}
			return m, nil
		}
		if m.onboardingModal != nil {
			outcome, changed, cmd := m.onboardingModal.update(msg)
			if changed && m.harnessReg != nil {
				m.harnesses = m.harnessReg.DetectLocal(context.Background())
			}
			switch outcome {
			case onboardFinished:
				m.onboardingModal = nil
				if m.harnessReg != nil {
					m.harnesses = m.harnessReg.DetectLocal(context.Background())
				}
				m.setToast("Onboarding completed", false)
			case onboardOpenAddProject:
				m.onboardingModal = nil
				if m.harnessReg != nil {
					m.harnesses = m.harnessReg.DetectLocal(context.Background())
				}
				m.addProjModal = newAddProjectModal(m.runner, m.store)
			}
			return m, cmd
		}
		if m.hasOpenModal() {
			return m.updateModalKey(msg)
		}
		if m.hasFocusView() {
			return m.handleFocusViewKey(msg)
		}
		return m.handleKey(msg)
	}

	return m, nil
}

func (m *Model) handleFocusViewKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if action := m.keys.action(ctxDetail, key); action != "" {
		return m.runDetailAction(action)
	}
	switch action := m.keys.action(ctxMain, key); action {
	case actHelp, actQuit, actRefresh, actSettings, actAddHost:
		return m.runMainAction(action)
	case actPrevTab, actNextTab:
		m.closeFocusView()
		return m.runMainAction(action)
	}
	return m, nil
}

func (m *Model) scrollFocusView(apply func(scroll int) int) {
	switch {
	case m.runDetail != nil:
		m.runDetail.scroll = maxInt(0, apply(m.runDetail.scroll))
	case m.issueDetail != nil:
		m.issueDetail.scroll = maxInt(0, apply(m.issueDetail.scroll))
	case m.projectInfo != nil:
		m.projectInfo.scroll = maxInt(0, apply(m.projectInfo.scroll))
	}
}

func (m *Model) runDetailAction(action keyAction) (tea.Model, tea.Cmd) {
	switch action {
	case actScrollDown:
		m.scrollFocusView(func(s int) int { return s + 1 })
		return m, nil
	case actScrollUp:
		m.scrollFocusView(func(s int) int { return s - 1 })
		return m, nil
	case actPageDown:
		m.scrollFocusView(func(s int) int { return s + 8 })
		return m, nil
	case actPageUp:
		m.scrollFocusView(func(s int) int { return s - 8 })
		return m, nil
	case actScrollTop:
		m.scrollFocusView(func(int) int { return 0 })
		return m, nil
	case actScrollBottom:
		m.scrollFocusView(func(int) int { return 1 << 20 })
		return m, nil
	}

	switch {
	case m.runDetail != nil:
		run := m.runDetail.run
		switch action {
		case actBack:
			m.runDetail = nil
			m.markRunSeenByID(run.ID)
			m.clampAgentCursor()
		case actResume:
			if m.runDetail.canResume() {
				m.runDetail = nil
				return m, m.resumeRun(run)
			}
		case actCancelOrCleanup:
			m.runDetail = nil
			return m, m.cancelOrCleanupRun(run)
		case actJumpToBlock:
			if m.runDetail.canFocus() {
				m.runDetail = nil
				return m, m.focusRunCmd(run.ID)
			}
		}
	case m.issueDetail != nil:
		issue := m.issueDetail.issue
		switch action {
		case actBack:
			m.issueDetail = nil
		case actDispatch:
			m.issueDetail = nil
			return m, m.openDispatchWizardForIssue(issue)
		}
	case m.projectInfo != nil:
		if action == actBack {
			m.projectInfo = nil
		}
	}
	return m, nil
}

func (m *Model) updateModalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.wizard != nil {
		done, cancelled, req, cmd := m.wizard.update(msg)
		if cancelled {
			m.wizard = nil
			return m, nil
		}
		if done {
			m.wizard = nil
			return m, tea.Batch(cmd, m.startRunCmd(req))
		}
		return m, cmd
	}
	if m.addProjModal != nil {
		closed, added, cmd := m.addProjModal.update(msg)
		if closed {
			m.addProjModal = nil
		}
		if added != nil {
			m.snapshotCurrentIssuesSelection()
			m.loadProjectsFromStore()
			m.selectProjectByName(added.Name)
			return m, tea.Batch(cmd, m.refreshIssuesForCurrentProjectCmd())
		}
		return m, cmd
	}
	if m.settingsModal != nil {
		closed, changed, launchOnboarding, cmd := m.settingsModal.update(msg)
		if changed && m.harnessReg != nil {
			m.harnesses = m.harnessReg.DetectLocal(context.Background())
		}
		if closed {
			m.settingsModal = nil
			if m.harnessReg != nil {
				m.harnesses = m.harnessReg.DetectLocal(context.Background())
			}
		}
		if launchOnboarding {
			m.onboardingModal = newOnboardingModal(m.cfg, m.toolMgr, m.harnessReg)
		}
		return m, cmd
	}
	if m.addHostModal != nil {
		closed, res, cmd := m.addHostModal.update(msg)
		if closed {
			m.addHostModal = nil
		}
		if res != nil {
			m.hosts = appendHostConfigIfMissing(m.hosts, res.Host)
			return m, tea.Batch(cmd, m.fetchSnapshotCmd())
		}
		return m, cmd
	}
	return m, nil
}

func (m *Model) hasOpenModal() bool {
	return m.onboardingModal != nil || m.wizard != nil || m.addProjModal != nil || m.addHostModal != nil || m.settingsModal != nil || m.showHelp
}

func (m *Model) hasFocusView() bool {
	return m.runDetail != nil || m.issueDetail != nil || m.projectInfo != nil
}

func (m *Model) closeFocusView() {
	m.runDetail = nil
	m.issueDetail = nil
	m.projectInfo = nil
}

func (m *Model) openRunDetail(run model.Run, extraErr string) {
	m.closeFocusView()
	m.runDetail = newRunDetailView(run, m.store, extraErr)
	m.runDetail.hosts = m.hosts
	m.activePane = paneMain
	m.markRunSeen(run)
}

func (m *Model) loadSeenRuns() {
	if m.store == nil {
		return
	}
	seen, err := m.store.SeenRuns()
	if err != nil {
		return
	}
	for id := range seen {
		m.seenRuns[id] = true
	}
}

func (m *Model) markRunSeen(run model.Run) {
	if !run.Status.IsTerminal() || m.seenRuns[run.ID] {
		return
	}
	m.seenRuns[run.ID] = true
	if m.store != nil {
		if err := m.store.MarkRunSeen(run.ID); err != nil {
			m.setToast("Could not record that run "+run.ID+" was seen: "+err.Error(), true)
		}
	}
}

func (m *Model) forgetSeenIfReactivated(run model.Run) {
	if run.Status.IsTerminal() || !m.seenRuns[run.ID] {
		return
	}
	delete(m.seenRuns, run.ID)
	if m.store != nil {
		_ = m.store.ForgetRunSeen(run.ID)
	}
}

func (m *Model) markRunSeenByID(id string) {
	if run, ok := m.findRunByID(id); ok {
		m.markRunSeen(run)
	}
}

func (m *Model) jumpToSelectedRunBlock() tea.Cmd {
	runs := m.visibleRuns()
	if m.agentCursor < 0 || m.agentCursor >= len(runs) {
		m.setToast("No agent run selected", true)
		return nil
	}
	run := runs[m.agentCursor]
	if strings.TrimSpace(run.RexSessionID) == "" {
		m.setToast(fmt.Sprintf("Run %s has no Rex block yet", run.ID), true)
		return nil
	}
	return m.focusRunCmd(run.ID)
}

func (m *Model) openProjectInfo(proj model.Project) {
	m.closeFocusView()
	m.projectInfo = newProjectInfoView(proj, m.runs)
	m.activePane = paneMain
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	return m.runMainAction(m.keys.action(ctxMain, msg.String()))
}

func (m *Model) runMainAction(action keyAction) (tea.Model, tea.Cmd) {
	switch action {
	case actQuit:
		m.quitting = true
		m.close()
		return m, tea.Quit

	case actHelp:
		m.showHelp = true
		return m, nil

	case actBack:
		if m.activePane == paneProjects && !m.inOverview() {
			m.clearProjectSelection()
			return m, nil
		}
		if m.activePane == paneMain {
			m.activePane = paneProjects
			if proj, ok := m.selectedProject(); ok {
				m.selectProjectByName(proj.Name)
				m.clampProjectCursor()
			}
		}
		return m, nil

	case actFocusList:
		if m.activePane == paneProjects && m.inOverview() {
			m.activePane = paneMain
			m.clampAgentCursor()
		}
		return m, nil

	case actMoveDown:
		return m, m.moveCursor(m.activePane, 1)

	case actMoveUp:
		return m, m.moveCursor(m.activePane, -1)

	case actTop:
		return m, m.jumpCursor(m.activePane, false)

	case actBottom:
		return m, m.jumpCursor(m.activePane, true)

	case actPrevTab, actNextTab:
		if m.activePane != paneMain {
			return m, nil
		}
		if action == actPrevTab {
			return m, m.cycleMainTab(-1)
		}
		return m, m.cycleMainTab(1)

	case actSettings:
		m.settingsModal = newHarnessSettingsModal(m.harnessReg, m.toolMgr)
		return m, nil

	case actAddHost:
		return m, m.openAddHost()

	case actDispatch:
		if m.activePane == paneMain && !m.isAgentsTab() {
			if m.issueCursor >= 0 && m.issueCursor < len(m.issues) {
				return m, m.openDispatchWizardForIssue(m.issues[m.issueCursor])
			}
			m.setToast("No issue selected to dispatch", true)
			return m, nil
		}
		if m.inOverview() {
			m.setToast("Select a project to browse its issues and dispatch", true)
			return m, nil
		}
		m.setToast("Select an issue on the Issues tab to dispatch", true)
		return m, nil

	case actInfo:
		switch m.activePane {
		case paneProjects:
			if m.projectCursor >= 1 && m.projectCursor <= len(m.projects) {
				m.openProjectInfo(m.projects[m.projectCursor-1])
				return m, nil
			}
			m.setToast("Select a project to inspect", true)
			return m, nil
		case paneMain:
			if m.isAgentsTab() {
				runs := m.visibleRuns()
				if len(runs) > 0 && m.agentCursor >= 0 && m.agentCursor < len(runs) {
					m.openRunDetail(runs[m.agentCursor], "")
					return m, nil
				}
				m.setToast("No agent run selected to inspect", true)
				return m, nil
			}
			return m, m.openSelectedIssueDetail()
		}
		return m, nil

	case actJumpToBlock:
		if m.activePane == paneMain && m.isAgentsTab() {
			return m, m.jumpToSelectedRunBlock()
		}
		m.setToast("Select an agent on the Agents tab to jump to its Rex block", true)
		return m, nil

	case actResume:
		return m, m.resumeSelectedRun()

	case actProxy:
		return m, m.proxySelectedRun()

	case actToggleFilter:
		m.filterAgentsByProject = !m.filterAgentsByProject
		m.agentCursor = 0
		m.agentOffset = 0
		if m.filterAgentsByProject {
			if p, ok := m.selectedProject(); ok {
				m.setToast("Agents filtered to project: "+p.Name, false)
			} else {
				m.setToast("Agents filter: selected project", false)
			}
		} else {
			m.setToast("Agents filter: all projects", false)
		}
		return m, nil

	case actRefresh:
		m.snapshotCurrentIssuesSelection()
		m.setToast("Refreshing issues, hosts, and daemon snapshot...", false)
		m.loadProjectsFromStore()
		cmds := []tea.Cmd{m.fetchSnapshotCmd()}
		if cmd := m.refreshIssuesForCurrentProjectCmd(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		return m, tea.Batch(cmds...)

	case actCancelOrCleanup:
		return m, m.cancelOrCleanupSelectedRun()

	case actOpen:
		return m, m.triggerEnter()
	}

	return m, nil
}

func (m *Model) openAddHost() tea.Cmd {
	m.addHostModal = newRegisterHostModal(m.hostsMgr)
	existing := make([]string, 0, len(m.hosts)+len(m.cfg.Hosts))
	for _, h := range m.hosts {
		existing = append(existing, h.Alias)
	}
	for _, h := range m.cfg.Hosts {
		existing = append(existing, h.Alias)
	}
	return m.addHostModal.discoverCmd(existing)
}

func (m *Model) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	_, isClick := msg.(tea.MouseClickMsg)
	ev := msg.Mouse()
	lay := m.computeLayout()
	pane := lay.paneAtX(ev.X)

	switch {
	case ev.Button == tea.MouseWheelUp:
		return m, m.moveCursor(pane, -1)
	case ev.Button == tea.MouseWheelDown:
		return m, m.moveCursor(pane, 1)
	case isClick && ev.Button == tea.MouseLeft:
		if pane == paneMain && ev.Y == lay.mainTabY {
			for _, tr := range lay.tabs {
				if ev.X >= tr.startX && ev.X <= tr.endX {
					m.activePane = paneMain
					return m, m.selectMainTab(tr.idx)
				}
			}
		}

		wasActive := m.activePane == pane
		m.activePane = pane

		switch pane {
		case paneProjects:
			if ev.Y == lay.paneTopY+lay.paneInnerH-1 {
				m.projectCursor = m.sidebarAddHostIdx()
				return m, m.openAddHost()
			}
			if ev.Y >= lay.projectsListStartY && ev.Y < lay.projectsListStartY+lay.projectsListRows {
				idx := m.projectOffset + (ev.Y - lay.projectsListStartY)
				total := len(m.projects) + 1
				if idx >= 0 && idx < total {
					sameRow := wasActive && idx == m.projectCursor
					m.projectCursor = idx
					m.clampProjectCursor()
					if idx == 0 {
						m.addProjModal = newAddProjectModal(m.runner, m.store)
						return m, nil
					}
					if sameRow {
						return m, m.triggerEnter()
					}
					proj := m.projects[idx-1]
					if proj.Name != m.selectedProjectName {
						m.snapshotCurrentIssuesSelection()
						m.selectedProjectName = proj.Name
						m.clampAgentCursor()
						return m, m.refreshIssuesForCurrentProjectCmd()
					}
				}
			}
		case paneMain:
			if m.isAgentsTab() {
				runs := m.visibleRuns()
				rowH := m.agentRowHeight()
				if ev.Y >= lay.agentsListStartY && ev.Y < lay.agentsListStartY+lay.agentsListRows*rowH {
					idx := m.agentOffset + (ev.Y-lay.agentsListStartY)/rowH
					if idx >= 0 && idx < len(runs) {
						sameRow := wasActive && idx == m.agentCursor
						m.agentCursor = idx
						m.clampAgentCursor()
						if sameRow {
							return m, m.triggerEnter()
						}
					}
				}
			} else if ev.Y >= lay.issuesListStartY && ev.Y < lay.issuesListStartY+lay.issuesListRows {
				idx := m.issueOffset + (ev.Y - lay.issuesListStartY)
				if idx >= 0 && idx < len(m.issues) {
					sameRow := wasActive && idx == m.issueCursor
					m.issueCursor = idx
					m.clampIssueCursor()
					m.recordSelectedIssueID()
					if sameRow {
						return m, m.triggerEnter()
					}
					return m, m.maybeLoadIssueDetailCmd()
				}
			}
		}
	}

	return m, nil
}

func (m *Model) moveCursor(pane paneID, delta int) tea.Cmd {
	switch pane {
	case paneProjects:
		total := len(m.projects) + 1
		if total <= 0 {
			return nil
		}
		m.projectCursor += delta
		m.clampProjectCursor()
		return nil
	case paneMain:
		if m.isAgentsTab() {
			runs := m.visibleRuns()
			if len(runs) == 0 {
				return nil
			}
			m.agentCursor += delta
			m.clampAgentCursor()
			return nil
		}
		if len(m.issues) == 0 {
			return nil
		}
		prev := m.issueCursor
		m.issueCursor += delta
		m.clampIssueCursor()
		if m.issueCursor != prev {
			m.recordSelectedIssueID()
			return m.maybeLoadIssueDetailCmd()
		}
		return nil
	}
	return nil
}

func (m *Model) jumpCursor(pane paneID, bottom bool) tea.Cmd {
	switch pane {
	case paneProjects:
		if bottom {
			m.projectCursor = m.sidebarAddHostIdx()
		} else {
			m.projectCursor = 0
		}
		m.clampProjectCursor()
		return nil
	case paneMain:
		if m.isAgentsTab() {
			runs := m.visibleRuns()
			if bottom && len(runs) > 0 {
				m.agentCursor = len(runs) - 1
			} else {
				m.agentCursor = 0
			}
			m.clampAgentCursor()
			return nil
		}
		prev := m.issueCursor
		if bottom && len(m.issues) > 0 {
			m.issueCursor = len(m.issues) - 1
		} else {
			m.issueCursor = 0
		}
		m.clampIssueCursor()
		if m.issueCursor != prev {
			m.recordSelectedIssueID()
			return m.maybeLoadIssueDetailCmd()
		}
		return nil
	}
	return nil
}

func (m *Model) mainTabCount() int {
	if m.inOverview() {
		return 1
	}
	return 2
}

func (m *Model) isAgentsTab() bool {
	return m.inOverview() || m.mainTabIdx == 0
}

func (m *Model) agentRowHeight() int {
	if m.inOverview() {
		return 2
	}
	return 1
}

func (m *Model) activeAgentCount() int {
	count := 0
	for _, r := range m.visibleRuns() {
		if r.Status.IsActive() || r.Status == model.RunQueued {
			count++
		}
	}
	return count
}

func (m *Model) agentsTabLabel() string {
	if c := m.activeAgentCount(); c > 0 {
		return fmt.Sprintf("[Agents (%d)]", c)
	}
	return "[Agents]"
}

func (m *Model) cycleMainTab(delta int) tea.Cmd {
	n := m.mainTabCount()
	if n <= 1 {
		return nil
	}
	next := (m.mainTabIdx + delta) % n
	if next < 0 {
		next += n
	}
	return m.selectMainTab(next)
}

func (m *Model) selectMainTab(idx int) tea.Cmd {
	if idx < 0 || idx >= m.mainTabCount() || idx == m.mainTabIdx {
		return nil
	}
	m.snapshotCurrentIssuesSelection()
	m.mainTabIdx = idx
	if idx == 0 {
		m.clampAgentCursor()
		return nil
	}
	return m.loadIssuesCmd()
}

func (m *Model) refreshIssuesForCurrentProjectCmd() tea.Cmd {
	if _, ok := m.selectedProject(); !ok {
		return nil
	}
	return m.loadIssuesCmd()
}

func (m *Model) openDispatchWizardForIssue(issue model.Issue) tea.Cmd {
	proj, ok := m.selectedProject()
	if !ok {
		m.setToast("Select or add a project first", true)
		return nil
	}
	if m.harnessReg != nil {
		m.harnesses = m.harnessReg.DetectLocal(context.Background())
	}
	m.wizard = newDispatchWizard(m.cfg, proj, issue, m.harnesses, m.hosts, m.harnessReg)
	return nil
}

func (m *Model) openSelectedIssueDetail() tea.Cmd {
	if m.issueCursor < 0 || m.issueCursor >= len(m.issues) {
		m.setToast("No issue selected", true)
		return nil
	}
	issue := m.issues[m.issueCursor]
	proj, hasProj := m.selectedProject()
	prov := m.providerFor(issue.Source)
	key := issueDetailKey(proj.Name, issue.Source, issue.ID)
	cached := m.issueDetailCache[key]
	shouldFetch := cached == nil && hasProj && prov != nil && prov.Available()
	m.closeFocusView()
	m.activePane = paneMain
	m.issueDetail = newIssueDetailView(proj.Name, issue.Source, key, issue, cached, shouldFetch)
	if !shouldFetch {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		detail, err := prov.Get(ctx, proj, issue.ID)
		return issueDetailLoadedMsg{key: key, detail: detail, err: err}
	}
}

func (m *Model) triggerEnter() tea.Cmd {
	switch m.activePane {
	case paneProjects:
		if m.projectCursor == 0 {
			m.addProjModal = newAddProjectModal(m.runner, m.store)
			return nil
		}
		if m.projectCursor == m.sidebarAddHostIdx() {
			return m.openAddHost()
		}
		if m.projectCursor >= 1 && m.projectCursor <= len(m.projects) {
			proj := m.projects[m.projectCursor-1]
			m.snapshotCurrentIssuesSelection()
			m.selectedProjectName = proj.Name
			m.activePane = paneMain
			m.clampAgentCursor()
			return m.refreshIssuesForCurrentProjectCmd()
		}
	case paneMain:
		if m.isAgentsTab() {
			runs := m.visibleRuns()
			if m.agentCursor >= 0 && m.agentCursor < len(runs) {
				run := runs[m.agentCursor]
				if run.Status == model.RunFailed || run.Status == model.RunCancelled || strings.TrimSpace(run.RexSessionID) == "" {
					m.openRunDetail(run, "")
					return nil
				}
				return m.focusRunCmd(run.ID)
			}
			return nil
		}
		return m.openSelectedIssueDetail()
	}
	return nil
}

func (m *Model) resumeSelectedRun() tea.Cmd {
	runs := m.visibleRuns()
	if len(runs) == 0 || m.agentCursor < 0 || m.agentCursor >= len(runs) {
		m.setToast("No agent run selected", true)
		return nil
	}
	return m.resumeRun(runs[m.agentCursor])
}

func (m *Model) resumeRun(run model.Run) tea.Cmd {
	if run.Status == model.RunWorking || run.Status == model.RunProvisioning || run.Status == model.RunQueued {
		m.setToast(fmt.Sprintf("Run %s is %s - cannot resume active run", run.ID, run.Status), true)
		return nil
	}
	if strings.TrimSpace(run.WorktreePath) == "" {
		m.setToast(fmt.Sprintf("Run %s has no preserved worktree to resume", run.ID), true)
		return nil
	}
	if m.daemon == nil {
		m.setToast("Daemon client unavailable", true)
		return nil
	}
	api := m.daemon
	runID := run.ID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		updated, err := api.ResumeRun(ctx, runID)
		return runActionMsg{action: "Resumed", run: updated, err: err}
	}
}

func (m *Model) proxySelectedRun() tea.Cmd {
	runs := m.visibleRuns()
	if len(runs) == 0 || m.agentCursor < 0 || m.agentCursor >= len(runs) {
		m.setToast("No agent run selected", true)
		return nil
	}
	run := runs[m.agentCursor]
	rexHost := strings.TrimSpace(run.RexHost)
	if rexHost == "" && strings.TrimSpace(run.AssignedHost) != "" && !strings.EqualFold(run.AssignedHost, "local") && m.hostsMgr != nil {
		_, rexHost = m.hostsMgr.ResolveTarget(run.AssignedHost)
	}
	boardURL := readBoardURL(run.ArtifactDir)
	if rexHost == "" {
		if boardURL != "" && m.rexClient != nil {
			rc := m.rexClient
			runID := run.ID
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				defer cancel()
				out, err := rc.ForwardOpen(ctx, "", boardURL, false)
				return runProxiedMsg{runID: runID, host: "local", output: out, err: err}
			}
		}
		m.setToast(fmt.Sprintf("Run %s is local (no remote Rex host to proxy)", run.ID), true)
		return nil
	}
	target := strings.TrimSpace(run.RexBlockID)
	if target == "" {
		target = boardURL
	}
	if target == "" {
		m.setToast(fmt.Sprintf("Remote run %s has no Rex block or board URL to proxy", run.ID), true)
		return nil
	}
	if m.rexClient == nil {
		m.setToast("Rex client unavailable", true)
		return nil
	}
	rc := m.rexClient
	runID := run.ID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		out, err := rc.ForwardOpen(ctx, rexHost, target, false)
		return runProxiedMsg{runID: runID, host: rexHost, output: out, err: err}
	}
}

func readBoardURL(artifactDir string) string {
	dir := strings.TrimSpace(artifactDir)
	if dir == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(dir, "board-url.txt"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func (m *Model) cancelOrCleanupSelectedRun() tea.Cmd {
	runs := m.visibleRuns()
	if len(runs) == 0 || m.agentCursor < 0 || m.agentCursor >= len(runs) {
		m.setToast("No agent run selected", true)
		return nil
	}
	return m.cancelOrCleanupRun(runs[m.agentCursor])
}

func (m *Model) cancelOrCleanupRun(run model.Run) tea.Cmd {
	if m.daemon == nil {
		m.setToast("Daemon client unavailable", true)
		return nil
	}
	api := m.daemon
	if run.Status.IsTerminal() {
		return func() tea.Msg {
			updated, err := api.CleanupRun(context.Background(), run.ID)
			return runActionMsg{action: "Cleaned up", run: updated, err: err}
		}
	}
	return func() tea.Msg {
		updated, err := api.CancelRun(context.Background(), run.ID)
		return runActionMsg{action: "Cancelled", run: updated, err: err}
	}
}

func (m *Model) fetchSnapshotCmd() tea.Cmd {
	if m.daemon == nil {
		return nil
	}
	api := m.daemon
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		snap, err := api.Snapshot(ctx)
		return snapshotLoadedMsg{snapshot: snap, err: err}
	}
}

func (m *Model) connectSubCmd() tea.Cmd {
	if m.daemon == nil {
		return nil
	}
	api := m.daemon
	return func() tea.Msg {
		ctx, cancel := context.WithCancel(context.Background())
		ch, err := api.Subscribe(ctx)
		if err != nil {
			cancel()
			return subConnectedMsg{err: err}
		}
		return subConnectedMsg{ch: ch, cancel: cancel}
	}
}

func waitSubEventCmd(ch <-chan ipc.Event) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return subEventMsg{closed: true}
		}
		return subEventMsg{ev: ev}
	}
}

func (m *Model) scheduleReconnectCmd() tea.Cmd {
	return tea.Tick(3*time.Second, func(time.Time) tea.Msg {
		return subReconnectMsg{}
	})
}

func (m *Model) snapshotCurrentIssuesSelection() {
	m.recordSelectedIssueID()
}

func (m *Model) recordSelectedIssueID() {
	if m.issuesProject == "" || m.issueCursor < 0 || m.issueCursor >= len(m.issues) {
		return
	}
	m.selectedIssueByKey[m.issuesProject] = issueUID(m.issues[m.issueCursor])
}

func issueUID(issue model.Issue) string {
	return strings.ToLower(strings.TrimSpace(issue.Source)) + ":" + strings.TrimPrefix(strings.TrimSpace(issue.ID), "#")
}

func (m *Model) availableIssueSources() []issues.Provider {
	out := make([]issues.Provider, 0, len(m.issueProviders))
	for _, p := range m.issueProviders {
		if p.Available() {
			out = append(out, p)
		}
	}
	return out
}

func (m *Model) providerFor(source string) issues.Provider {
	for _, p := range m.issueProviders {
		if strings.EqualFold(p.Name(), source) {
			return p
		}
	}
	return nil
}

func (m *Model) issuesLoading() bool {
	proj, ok := m.selectedProject()
	if !ok {
		return false
	}
	for _, p := range m.availableIssueSources() {
		if m.issuesPending[issuesCacheKey(proj.Name, p.Name())] {
			return true
		}
	}
	return false
}

func (m *Model) issuesErrText() string {
	proj, ok := m.selectedProject()
	if !ok {
		return ""
	}
	parts := make([]string, 0, len(m.issueProviders))
	for _, p := range m.availableIssueSources() {
		if e := m.issuesErrs[issuesCacheKey(proj.Name, p.Name())]; e != "" {
			parts = append(parts, providerDisplayName(p.Name())+": "+e)
		}
	}
	return strings.Join(parts, " · ")
}

func (m *Model) rebuildIssueList() {
	proj, ok := m.selectedProject()
	if !ok {
		m.issues = nil
		m.issuesProject = ""
		m.issueCursor = 0
		m.issueOffset = 0
		return
	}
	uid := m.selectedIssueByKey[proj.Name]
	if m.issuesProject == proj.Name && m.issueCursor >= 0 && m.issueCursor < len(m.issues) {
		uid = issueUID(m.issues[m.issueCursor])
	}
	merged := make([]model.Issue, 0, 32)
	for _, p := range m.availableIssueSources() {
		merged = append(merged, m.issuesCache[issuesCacheKey(proj.Name, p.Name())]...)
	}
	m.issues = merged
	m.issuesProject = proj.Name
	m.restoreIssueCursorByID(uid)
}

func (m *Model) restoreIssueCursorByID(uid string) {
	if uid != "" {
		for i, it := range m.issues {
			if issueUID(it) == uid {
				m.issueCursor = i
				m.clampIssueCursor()
				return
			}
		}
	}
	m.clampIssueCursor()
}

func (m *Model) loadIssuesCmd() tea.Cmd {
	proj, ok := m.selectedProject()
	if !ok {
		m.rebuildIssueList()
		return nil
	}
	if m.issuesProject != proj.Name {
		m.recordSelectedIssueID()
		m.issueCursor = 0
		m.issueOffset = 0
	}
	m.rebuildIssueList()
	cmds := make([]tea.Cmd, 0, len(m.issueProviders)+1)
	for _, p := range m.availableIssueSources() {
		key := issuesCacheKey(proj.Name, p.Name())
		if m.issuesPending[key] {
			continue
		}
		m.issuesPending[key] = true
		cmds = append(cmds, m.fetchIssuesAsyncCmd(proj, p))
	}
	if detailCmd := m.maybeLoadIssueDetailCmd(); detailCmd != nil {
		cmds = append(cmds, detailCmd)
	}
	return tea.Batch(cmds...)
}

func (m *Model) fetchIssuesAsyncCmd(proj model.Project, prov issues.Provider) tea.Cmd {
	srcName := prov.Name()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		items, err := prov.List(ctx, proj, "open", 50)
		return issuesLoadedMsg{
			project: proj.Name,
			source:  srcName,
			items:   items,
			err:     err,
		}
	}
}

func (m *Model) maybeLoadIssueDetailCmd() tea.Cmd {
	proj, ok := m.selectedProject()
	if !ok || m.issueCursor < 0 || m.issueCursor >= len(m.issues) {
		return nil
	}
	issue := m.issues[m.issueCursor]
	prov := m.providerFor(issue.Source)
	if prov == nil || !prov.Available() {
		return nil
	}
	key := issueDetailKey(proj.Name, issue.Source, issue.ID)
	if _, exists := m.issueDetailCache[key]; exists {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		detail, err := prov.Get(ctx, proj, issue.ID)
		return issueDetailLoadedMsg{key: key, detail: detail, err: err}
	}
}

func (m *Model) startRunCmd(req model.DispatchRequest) tea.Cmd {
	cliCmd := formatDispatchCLI(req)
	m.toastCLI = cliCmd
	if m.daemon == nil {
		m.toastText = "Daemon unavailable - start dispatch daemon to run"
		m.toastErr = true
		return nil
	}
	api := m.daemon
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		run, err := api.StartRun(ctx, req)
		return runStartedMsg{req: req, run: run, err: err}
	}
}

func (m *Model) focusRunCmd(runID string) tea.Cmd {
	if m.daemon == nil {
		m.setToast("Daemon unavailable - cannot focus Rex tab", true)
		if run, ok := m.findRunByID(runID); ok {
			m.openRunDetail(run, "Daemon unavailable - cannot focus Rex tab")
		}
		return nil
	}
	api := m.daemon
	viewerBlock := m.viewerBlock
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		res, err := api.FocusRun(ctx, runID, viewerBlock)
		return runFocusedMsg{runID: runID, broughtHere: res.BroughtToViewer, err: err}
	}
}

func (m *Model) findRunByID(runID string) (model.Run, bool) {
	for _, r := range m.runs {
		if r.ID == runID {
			return r, true
		}
	}
	return model.Run{}, false
}

func (m *Model) applySnapshot(snap *ipc.StateSnapshot) {
	if snap == nil {
		return
	}
	m.daemonOnline = true
	m.daemonStatus = snap.Daemon
	m.resourceErr = snap.ResourceErr
	if len(snap.Hosts) > 0 {
		m.hosts = snap.Hosts
	}
	m.runs = snap.Runs
	for _, r := range m.runs {
		m.forgetSeenIfReactivated(r)
	}
	m.clampAgentCursor()
}

func (m *Model) upsertRun(run model.Run) {
	if run.ID == "" {
		return
	}
	m.forgetSeenIfReactivated(run)
	for i := range m.runs {
		if m.runs[i].ID == run.ID {
			m.runs[i] = run
			return
		}
	}
	m.runs = append([]model.Run{run}, m.runs...)
	m.clampAgentCursor()
}

func (m *Model) selectedProject() (model.Project, bool) {
	for _, p := range m.projects {
		if p.Name == m.selectedProjectName {
			return p, true
		}
	}
	return model.Project{}, false
}

func (m *Model) inOverview() bool {
	_, ok := m.selectedProject()
	return !ok
}

func (m *Model) clearProjectSelection() {
	m.snapshotCurrentIssuesSelection()
	m.selectedProjectName = ""
	m.issues = nil
	m.agentCursor = 0
	m.agentOffset = 0
	m.clampAgentCursor()
}

func (m *Model) selectProjectByName(name string) {
	m.selectedProjectName = name
	for i, p := range m.projects {
		if p.Name == name {
			m.projectCursor = i + 1
			break
		}
	}
	m.clampProjectCursor()
}

func (m *Model) visibleRuns() []model.Run {
	proj, hasProj := m.selectedProject()
	out := make([]model.Run, 0, len(m.runs))
	for _, r := range m.runs {
		if r.Status.IsTerminal() && m.seenRuns[r.ID] {
			continue
		}
		if m.filterAgentsByProject && hasProj && r.Project != proj.Name {
			continue
		}
		out = append(out, r)
	}
	return out
}

func (m *Model) setToast(text string, isErr bool) {
	m.toastText = text
	m.toastErr = isErr
	m.toastCLI = ""
}

func (m *Model) clampAllOffsets() {
	m.clampProjectCursor()
	m.clampAgentCursor()
	m.clampIssueCursor()
}

func (m *Model) sidebarAddHostIdx() int {
	return len(m.projects) + 1
}

func (m *Model) clampProjectCursor() {
	if m.projectCursor < 0 {
		m.projectCursor = 0
	}
	if m.projectCursor > m.sidebarAddHostIdx() {
		m.projectCursor = m.sidebarAddHostIdx()
	}
	rows := m.computeLayout().projectsListRows
	listCursor := minInt(m.projectCursor, len(m.projects))
	m.projectOffset = adjustOffset(listCursor, m.projectOffset, rows, len(m.projects)+1)
}

func (m *Model) clampAgentCursor() {
	total := len(m.visibleRuns())
	if total == 0 {
		m.agentCursor = 0
		m.agentOffset = 0
		return
	}
	if m.agentCursor < 0 {
		m.agentCursor = 0
	}
	if m.agentCursor >= total {
		m.agentCursor = total - 1
	}
	rows := m.computeLayout().agentsListRows
	m.agentOffset = adjustOffset(m.agentCursor, m.agentOffset, rows, total)
}

func (m *Model) clampIssueCursor() {
	total := len(m.issues)
	if total == 0 {
		m.issueCursor = 0
		m.issueOffset = 0
		return
	}
	if m.issueCursor < 0 {
		m.issueCursor = 0
	}
	if m.issueCursor >= total {
		m.issueCursor = total - 1
	}
	rows := m.computeLayout().issuesListRows
	m.issueOffset = adjustOffset(m.issueCursor, m.issueOffset, rows, total)
}

func adjustOffset(cursor, offset, visible, total int) int {
	if visible <= 0 || total <= visible {
		return 0
	}
	if cursor < offset {
		offset = cursor
	}
	if cursor >= offset+visible {
		offset = cursor - visible + 1
	}
	maxOff := total - visible
	if offset > maxOff {
		offset = maxOff
	}
	if offset < 0 {
		offset = 0
	}
	return offset
}

func (m *Model) computeLayout() layoutMetrics {
	w := m.width
	if w < 60 {
		w = 120
	}
	h := m.height
	if h < 14 {
		h = 36
	}

	usableW := w - 1
	leftOuterW := usableW * 24 / 100
	if leftOuterW < 22 {
		leftOuterW = 22
	}
	if leftOuterW > 34 {
		leftOuterW = 34
	}
	if usableW-leftOuterW < 30 {
		leftOuterW = maxInt(16, usableW-30)
	}
	mainOuterW := usableW - leftOuterW

	paneTopY := 0
	bodyH := h - 1
	if bodyH < 10 {
		bodyH = 10
	}
	paneOuterH := bodyH
	paneInnerH := bodyH

	hostSectionRows := m.sidebarHostSectionRows(paneInnerH)
	projectsListRows := maxInt(1, paneInnerH-2-hostSectionRows)
	agentsListRows := maxInt(2, paneInnerH-2)
	if m.inOverview() {
		agentsListRows = maxInt(1, (paneInnerH-2)/2)
	}

	previewRows := maxInt(5, paneInnerH/3)
	issuesListRows := maxInt(2, paneInnerH-2-previewRows)

	mainX := leftOuterW + 1
	mainContentX := mainX + 1
	var tabs []tabRect
	if !m.inOverview() {
		curX := mainContentX
		agentsTabW := lipgloss.Width(m.agentsTabLabel()) + 2
		tabs = append(tabs, tabRect{
			idx:    0,
			startX: curX,
			endX:   curX + agentsTabW - 1,
		})
		curX += agentsTabW + 1

		issuesTabW := lipgloss.Width(issuesTabLabel) + 2
		tabs = append(tabs, tabRect{
			idx:    1,
			startX: curX,
			endX:   curX + issuesTabW - 1,
		})
	}

	return layoutMetrics{
		width:              w,
		height:             h,
		paneTopY:           paneTopY,
		paneOuterH:         paneOuterH,
		paneInnerH:         paneInnerH,
		leftX:              0,
		leftOuterW:         leftOuterW,
		leftInnerW:         maxInt(1, leftOuterW-2),
		mainX:              mainX,
		mainOuterW:         mainOuterW,
		mainInnerW:         maxInt(1, mainOuterW-2),
		projectsListStartY: paneTopY + 2,
		projectsListRows:   projectsListRows,
		mainTabY:           paneTopY,
		agentsListStartY:   paneTopY + 2,
		agentsListRows:     agentsListRows,
		hostSectionRows:    hostSectionRows,
		issuesListStartY:   paneTopY + 2,
		issuesListRows:     issuesListRows,
		previewRows:        previewRows,
		tabs:               tabs,
	}
}

const overviewListMaxWidth = 72

const issuesTabLabel = "[Issues]"

const sidebarHostRowsPerHost = 2

func (m *Model) sidebarHostSectionRows(paneInnerH int) int {
	hostRows := maxInt(1, len(m.hosts)*sidebarHostRowsPerHost)
	maxHostRows := maxInt(sidebarHostRowsPerHost, (paneInnerH-5)/2)
	if hostRows > maxHostRows {
		hostRows = maxHostRows - maxHostRows%sidebarHostRowsPerHost
	}
	return hostRows + 3
}

func (l layoutMetrics) paneAtX(x int) paneID {
	if x < l.mainX {
		return paneProjects
	}
	return paneMain
}

func (m *Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	if m.hasFocusView() {
		v.MouseMode = tea.MouseModeNone
	}
	return v
}

func (m *Model) render() string {
	lay := m.computeLayout()

	if m.onboardingModal != nil {
		modal := m.onboardingModal.view(m.styles, lay.width, m.spinner.View())
		return lipgloss.Place(lay.width, lay.height, lipgloss.Center, lipgloss.Center, modal)
	}
	if m.wizard != nil {
		return m.wizard.view(m.styles, lay.width, lay.height, m.spinner.View())
	}
	if m.addProjModal != nil {
		modal := m.addProjModal.view(m.styles, lay.width)
		return lipgloss.Place(lay.width, lay.height, lipgloss.Center, lipgloss.Center, modal)
	}
	if m.settingsModal != nil {
		modal := m.settingsModal.view(m.styles, lay.width, m.spinner.View())
		return lipgloss.Place(lay.width, lay.height, lipgloss.Center, lipgloss.Center, modal)
	}
	if m.addHostModal != nil {
		modal := m.addHostModal.view(m.styles, lay.width, m.spinner.View())
		return lipgloss.Place(lay.width, lay.height, lipgloss.Center, lipgloss.Center, modal)
	}
	if m.showHelp {
		modal := renderHelpOverlay(m.styles, m.keys, lay.width, lay.height)
		return lipgloss.Place(lay.width, lay.height, lipgloss.Center, lipgloss.Center, modal)
	}

	leftPane := m.renderProjectsPane(lay)
	mainPane := m.renderMainPane(lay)
	sep := m.renderColumnSeparator(lay.paneOuterH)
	body := lipgloss.JoinHorizontal(lipgloss.Top, leftPane, sep, mainPane)
	footer := m.renderFooter(lay.width)

	return lipgloss.JoinVertical(lipgloss.Left, body, footer)
}

func (m *Model) renderColumnSeparator(height int) string {
	lines := make([]string, height)
	bar := m.styles.dividerMuted.Render("│")
	for i := 0; i < height; i++ {
		lines[i] = bar
	}
	return strings.Join(lines, "\n")
}

func (m *Model) renderProjectsPane(lay layoutMetrics) string {
	focused := m.activePane == paneProjects
	titleStyle := m.styles.paneTitleInact
	divStyle := m.styles.dividerMuted
	if focused {
		titleStyle = m.styles.paneTitleAct
		divStyle = m.styles.dividerActive
	}

	activeCounts := make(map[string]int)
	for _, r := range m.runs {
		if r.Status.IsActive() || r.Status == model.RunQueued {
			activeCounts[r.Project]++
		}
	}

	lines := make([]string, 0, lay.paneInnerH)
	lines = append(lines, titleStyle.MaxWidth(lay.leftInnerW).MaxHeight(1).Render(truncateText("PROJECTS", lay.leftInnerW)))
	lines = append(lines, divStyle.Render(strings.Repeat("─", lay.leftInnerW)))

	total := len(m.projects) + 1
	end := minInt(total, m.projectOffset+lay.projectsListRows)
	for i := m.projectOffset; i < end; i++ {
		if i == 0 {
			label := truncateText("[+ Add Project]", lay.leftInnerW-2)
			if focused && i == m.projectCursor {
				lines = append(lines, m.styles.rowAddSelected.Width(lay.leftInnerW).MaxWidth(lay.leftInnerW).MaxHeight(1).Render("▸ "+label))
			} else {
				lines = append(lines, m.styles.rowAdd.MaxWidth(lay.leftInnerW).MaxHeight(1).Render("  "+label))
			}
			continue
		}
		p := m.projects[i-1]
		marker := "  "
		if p.Name == m.selectedProjectName {
			marker = "• "
		}
		label := p.Name
		if c := activeCounts[p.Name]; c > 0 {
			label = fmt.Sprintf("%s (%d)", label, c)
		}
		text := truncateText(marker+label, lay.leftInnerW)
		if focused && i == m.projectCursor {
			lines = append(lines, m.styles.rowSelected.Width(lay.leftInnerW).MaxWidth(lay.leftInnerW).MaxHeight(1).Render(text))
		} else {
			lines = append(lines, m.styles.rowNormal.MaxWidth(lay.leftInnerW).MaxHeight(1).Render(text))
		}
	}

	hostSection := m.renderSidebarHosts(lay.leftInnerW, lay.hostSectionRows)
	for len(lines) < lay.paneInnerH-len(hostSection) {
		lines = append(lines, "")
	}
	lines = append(lines[:lay.paneInnerH-len(hostSection)], hostSection...)
	content := strings.Join(lines[:lay.paneInnerH], "\n")
	return lipgloss.NewStyle().Padding(0, 1).Width(lay.leftOuterW).MaxWidth(lay.leftOuterW).Height(lay.paneOuterH).MaxHeight(lay.paneOuterH).Render(content)
}

func (m *Model) renderMainPane(lay layoutMetrics) string {
	focused := m.activePane == paneMain
	divStyle := m.styles.dividerMuted
	if focused {
		divStyle = m.styles.dividerActive
	}
	if m.inOverview() && !m.hasFocusView() {
		return m.renderOverviewPane(lay, focused, divStyle)
	}

	_, hasProj := m.selectedProject()
	sources := m.availableIssueSources()

	tabParts := make([]string, 0, m.mainTabCount())
	for idx, lbl := range []string{m.agentsTabLabel(), issuesTabLabel} {
		if focused && m.mainTabIdx == idx {
			tabParts = append(tabParts, m.styles.tabActive.Render(lbl))
		} else {
			tabParts = append(tabParts, m.styles.tabInactive.Render(lbl))
		}
	}

	tabLine := strings.Join(tabParts, " ")
	switch {
	case m.isAgentsTab() && !m.filterAgentsByProject:
		tabLine += " " + m.styles.syncTag.Render("· all projects")
	case !m.isAgentsTab() && len(sources) > 0 && m.issuesLoading() && len(m.issues) > 0:
		tabLine += " " + m.styles.syncTag.Render("· syncing")
	}

	if crumb := m.focusViewCrumb(); crumb != "" {
		tabLine = strings.Join(tabParts, " ") + " " + m.styles.syncTag.Render("›") + " " + m.styles.paneTitleAct.Render(crumb)
	}

	lines := make([]string, 0, lay.paneInnerH)
	lines = append(lines, lipgloss.NewStyle().MaxWidth(lay.mainInnerW).MaxHeight(1).Render(tabLine))
	lines = append(lines, divStyle.Render(strings.Repeat("─", lay.mainInnerW)))

	if view := m.renderFocusView(lay.mainInnerW, lay.paneInnerH-len(lines)); view != nil {
		lines = append(lines, view...)
	} else if m.isAgentsTab() {
		runs := m.visibleRuns()
		if len(runs) == 0 {
			lines = append(lines, m.styles.rowMuted.MaxWidth(lay.mainInnerW).MaxHeight(1).Render(truncateText("No agent runs yet. Switch to an issue tab and press d to dispatch.", lay.mainInnerW)))
		} else {
			end := minInt(len(runs), m.agentOffset+lay.agentsListRows)
			for i := m.agentOffset; i < end; i++ {
				isCursor := i == m.agentCursor
				lines = append(lines, m.renderAgentRow(runs[i], lay.mainInnerW, focused && isCursor, !focused && isCursor))
			}
		}
	} else {
		switch {
		case !hasProj:
			lines = append(lines, m.styles.rowMuted.MaxWidth(lay.mainInnerW).MaxHeight(1).Render(truncateText("Add a project (press a) to browse issues.", lay.mainInnerW)))
		case len(sources) == 0:
			lines = append(lines, m.styles.rowMuted.MaxWidth(lay.mainInnerW).MaxHeight(1).Render(truncateText(m.noIssueSourcesNote(), lay.mainInnerW)))
		case m.issuesLoading() && len(m.issues) == 0:
			lines = append(lines, m.styles.rowMuted.MaxWidth(lay.mainInnerW).MaxHeight(1).Render(m.spinner.View()+" Loading issues..."))
		case m.issuesErrText() != "" && len(m.issues) == 0:
			lines = append(lines, m.styles.modalErr.MaxWidth(lay.mainInnerW).MaxHeight(1).Render(truncateText(m.issuesErrText(), lay.mainInnerW)))
		case len(m.issues) == 0:
			lines = append(lines, m.styles.rowMuted.MaxWidth(lay.mainInnerW).MaxHeight(1).Render("No open issues found."))
		default:
			end := minInt(len(m.issues), m.issueOffset+lay.issuesListRows)
			for i := m.issueOffset; i < end; i++ {
				isCursor := i == m.issueCursor
				lines = append(lines, m.renderIssueRow(m.issues[i], lay.mainInnerW, focused && isCursor, !focused && isCursor))
			}
		}

		for len(lines) < 2+lay.issuesListRows {
			lines = append(lines, "")
		}

		lines = append(lines, m.styles.dividerMuted.Render(strings.Repeat("─", lay.mainInnerW)))
		previewLines := m.renderIssuePreview(lay.mainInnerW, lay.paneInnerH-len(lines))
		lines = append(lines, previewLines...)
	}

	for len(lines) < lay.paneInnerH {
		lines = append(lines, "")
	}
	content := strings.Join(lines[:lay.paneInnerH], "\n")
	return lipgloss.NewStyle().Padding(0, 1).Width(lay.mainOuterW).MaxWidth(lay.mainOuterW).Height(lay.paneOuterH).MaxHeight(lay.paneOuterH).Render(content)
}

func (m *Model) renderOverviewPane(lay layoutMetrics, focused bool, divStyle lipgloss.Style) string {
	titleStyle := m.styles.paneTitleInact
	if focused {
		titleStyle = m.styles.paneTitleAct
	}
	runs := m.visibleRuns()
	header := titleStyle.Render("AGENTS")
	if summary := overviewSummary(runs); summary != "" {
		header += "  " + m.styles.syncTag.Render(summary)
	}

	lines := make([]string, 0, lay.paneInnerH)
	lines = append(lines, lipgloss.NewStyle().MaxWidth(lay.mainInnerW).MaxHeight(1).Render(header))
	lines = append(lines, divStyle.Render(strings.Repeat("─", lay.mainInnerW)))

	listW := minInt(lay.mainInnerW, overviewListMaxWidth)
	if len(runs) == 0 {
		lines = append(lines, m.styles.rowMuted.MaxWidth(lay.mainInnerW).MaxHeight(1).Render(truncateText("No agents running. Select a project to browse its issues and dispatch one.", lay.mainInnerW)))
	} else {
		end := minInt(len(runs), m.agentOffset+lay.agentsListRows)
		for i := m.agentOffset; i < end; i++ {
			isCursor := i == m.agentCursor
			lines = append(lines, m.renderOverviewAgent(runs[i], listW, focused && isCursor, !focused && isCursor)...)
		}
	}

	for len(lines) < lay.paneInnerH {
		lines = append(lines, "")
	}
	content := strings.Join(lines[:lay.paneInnerH], "\n")
	return lipgloss.NewStyle().Padding(0, 1).Width(lay.mainOuterW).MaxWidth(lay.mainOuterW).Height(lay.paneOuterH).MaxHeight(lay.paneOuterH).Render(content)
}

func overviewSummary(runs []model.Run) string {
	active := 0
	projects := make(map[string]bool)
	for _, r := range runs {
		if r.Status.IsActive() || r.Status == model.RunQueued {
			active++
			projects[r.Project] = true
		}
	}
	if active == 0 {
		return ""
	}
	return fmt.Sprintf("%s running on %s", plural(active, "agent", "agents"), plural(len(projects), "project", "projects"))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func (m *Model) renderOverviewAgent(run model.Run, width int, highlighted bool, cursorMark bool) []string {
	statusBadge := renderRunStatusBadge(run, m.spinner.View(), m.styles)
	badgeW := lipgloss.Width(statusBadge)
	restW := maxInt(1, width-badgeW-1)

	title := strings.TrimSpace(run.IssueTitle)
	if title == "" {
		title = string(run.Task)
	}
	head := formatIssueBadge(run.Source, run.IssueID)
	if title != "" {
		head += "  " + title
	}

	msg := strings.TrimSpace(run.StatusMsg)
	if run.Status == model.RunFailed && strings.TrimSpace(run.ErrorMsg) != "" {
		msg = strings.TrimSpace(run.ErrorMsg)
	}
	if msg == "" {
		msg = string(run.Status)
	}
	sub := run.Project + " · " + msg

	indent := strings.Repeat(" ", badgeW+1)
	clamp := lipgloss.NewStyle().MaxWidth(width).MaxHeight(1)
	switch {
	case highlighted:
		return []string{
			statusBadge + " " + m.styles.rowSelected.Width(restW).MaxWidth(restW).MaxHeight(1).Render(truncateText(head, restW)),
			indent + m.styles.rowSelected.Width(restW).MaxWidth(restW).MaxHeight(1).Render(truncateText(sub, restW)),
		}
	case cursorMark && restW > 2:
		return []string{
			clamp.Render(statusBadge + " " + m.styles.rowMuted.Render("› ") + m.styles.rowNormal.Render(truncateText(head, restW-2))),
			clamp.Render(indent + "  " + m.styles.rowMuted.Render(truncateText(sub, restW-2))),
		}
	}
	return []string{
		clamp.Render(statusBadge + " " + m.styles.rowNormal.Render(truncateText(head, restW))),
		clamp.Render(indent + m.styles.rowMuted.Render(truncateText(sub, restW))),
	}
}

func (m *Model) focusViewCrumb() string {
	switch {
	case m.runDetail != nil:
		return "Run " + formatIssueBadge(m.runDetail.run.Source, m.runDetail.run.IssueID)
	case m.issueDetail != nil:
		return "Issue #" + strings.TrimPrefix(strings.TrimSpace(m.issueDetail.issue.ID), "#")
	case m.projectInfo != nil:
		return "Project " + m.projectInfo.project.Name
	}
	return ""
}

func (m *Model) renderFocusView(width, height int) []string {
	switch {
	case m.runDetail != nil:
		return m.runDetail.render(m.styles, m.keys, width, height, m.spinner.View())
	case m.issueDetail != nil:
		return m.issueDetail.render(m.styles, m.keys, width, height, m.spinner.View())
	case m.projectInfo != nil:
		return m.projectInfo.render(m.styles, m.keys, width, height)
	}
	return nil
}

func (m *Model) renderAgentRow(run model.Run, width int, highlighted bool, cursorMark bool) string {
	statusBadge := renderRunStatusBadge(run, m.spinner.View(), m.styles)
	issueBadge := formatIssueBadge(run.Source, run.IssueID)

	msg := strings.TrimSpace(run.StatusMsg)
	if run.Status == model.RunFailed && strings.TrimSpace(run.ErrorMsg) != "" {
		msg = strings.TrimSpace(run.ErrorMsg)
	}
	if msg == "" {
		msg = string(run.Status)
	}

	rest := issueBadge + "  " + msg
	badgeW := lipgloss.Width(statusBadge)
	restW := maxInt(1, width-badgeW-1)
	trimmedRest := truncateText(rest, restW)

	if highlighted {
		return statusBadge + " " + m.styles.rowSelected.Width(restW).MaxWidth(restW).MaxHeight(1).Render(trimmedRest)
	}
	if cursorMark && restW > 2 {
		return statusBadge + " " + m.styles.rowMuted.Render("› ") + m.styles.rowNormal.MaxWidth(restW-2).MaxHeight(1).Render(truncateText(rest, restW-2))
	}
	return statusBadge + " " + m.styles.rowNormal.MaxWidth(restW).MaxHeight(1).Render(trimmedRest)
}

func (m *Model) noIssueSourcesNote() string {
	notes := make([]string, 0, len(m.issueProviders))
	for _, p := range m.issueProviders {
		if note := strings.TrimSpace(p.StatusNote()); note != "" {
			notes = append(notes, providerDisplayName(p.Name())+": "+note)
		}
	}
	if len(notes) == 0 {
		return "No issue sources are available."
	}
	return strings.Join(notes, " · ")
}

func (m *Model) renderSidebarHosts(width int, rows int) []string {
	lines := []string{
		m.styles.dividerMuted.Render(strings.Repeat("─", width)),
		m.styles.sectionLabel.MaxWidth(width).MaxHeight(1).Render(truncateText("ADDED HOSTS", width)),
	}
	if len(m.hosts) == 0 {
		lines = append(lines, m.styles.rowMuted.MaxWidth(width).MaxHeight(1).Render(truncateText("No hosts added yet", width)))
	}
	limit := minInt(len(m.hosts), maxInt(0, rows-3)/sidebarHostRowsPerHost)
	for i := 0; i < limit; i++ {
		lines = append(lines, m.renderSidebarHost(m.hosts[i], width)...)
	}
	label := truncateText("[+ Add Host]", width-2)
	if m.activePane == paneProjects && m.projectCursor == m.sidebarAddHostIdx() {
		lines = append(lines, m.styles.rowAddSelected.Width(width).MaxWidth(width).MaxHeight(1).Render("▸ "+label))
	} else {
		lines = append(lines, m.styles.rowAdd.MaxWidth(width).MaxHeight(1).Render("  "+label))
	}
	return lines
}

func (m *Model) renderSidebarHost(h model.HostMetrics, width int) []string {
	alias := h.Alias
	if alias == "" {
		alias = h.Host
	}
	verdict := h.Verdict
	if verdict == "" {
		verdict = "unknown"
	}
	vStyle := verdictStyle(verdict, m.styles)
	nameBudget := maxInt(4, width-lipgloss.Width(verdict)-3)
	head := vStyle.Render("●") + " " + m.styles.rowNormal.Render(fmt.Sprintf("%-*s", nameBudget, truncateText(alias, nameBudget))) + " " + vStyle.Render(verdict)
	runsLabel := fmt.Sprintf("%d runs", h.ActiveRuns)
	if h.ActiveRuns == 1 {
		runsLabel = "1 run"
	}
	stats := runsLabel
	if !strings.EqualFold(verdict, "unknown") || h.CPUPct != 0 || h.MemPct != 0 {
		for _, candidate := range []string{
			fmt.Sprintf("CPU %.0f%% · MEM %.0f%% · %s", h.CPUPct, h.MemPct, runsLabel),
			fmt.Sprintf("CPU %.0f%% MEM %.0f%% · %s", h.CPUPct, h.MemPct, runsLabel),
			fmt.Sprintf("%.0f%% cpu %.0f%% mem · %dr", h.CPUPct, h.MemPct, h.ActiveRuns),
		} {
			stats = candidate
			if lipgloss.Width(candidate) <= width-2 {
				break
			}
		}
	}
	clamp := lipgloss.NewStyle().MaxWidth(width).MaxHeight(1)
	return []string{
		clamp.Render(head),
		clamp.Render(m.styles.rowMuted.Render("  " + truncateText(stats, maxInt(1, width-2)))),
	}
}

func (m *Model) renderIssueRow(issue model.Issue, width int, highlighted bool, cursorMark bool) string {
	idPart := formatIssueBadge(issue.Source, issue.ID)
	meta := ""
	switch {
	case issue.Author != "" && issue.Created != "":
		meta = fmt.Sprintf("  @%s · %s", issue.Author, issue.Created)
	case issue.Author != "":
		meta = "  @" + issue.Author
	case issue.Created != "":
		meta = "  " + issue.Created
	}

	prefix := ""
	prefixW := 0
	if cursorMark {
		prefix = "› "
		prefixW = 2
	}

	metaW := lipgloss.Width(meta)
	if metaW > width/3 {
		meta = truncateText(meta, width/3)
		metaW = lipgloss.Width(meta)
	}
	titleBudget := maxInt(6, width-prefixW-lipgloss.Width(idPart)-2-metaW)
	title := truncateText(issue.Title, titleBudget)
	rowText := fmt.Sprintf("%s  %s%s", idPart, title, meta)
	rowText = truncateText(rowText, width)

	if highlighted {
		return m.styles.rowSelected.Width(width).MaxWidth(width).MaxHeight(1).Render(rowText)
	}
	if cursorMark {
		return lipgloss.NewStyle().MaxWidth(width).MaxHeight(1).Render(m.styles.rowMuted.Render(prefix) + m.styles.badgeIssue.Render(idPart) + "  " + m.styles.rowNormal.Render(title) + m.styles.rowMuted.Render(meta))
	}
	return lipgloss.NewStyle().MaxWidth(width).MaxHeight(1).Render(m.styles.badgeIssue.Render(idPart) + "  " + m.styles.rowNormal.Render(title) + m.styles.rowMuted.Render(meta))
}

func (m *Model) renderIssuePreview(width int, maxLines int) []string {
	if maxLines <= 0 {
		return nil
	}
	if len(m.availableIssueSources()) == 0 {
		return nil
	}
	if len(m.issues) == 0 || m.issueCursor < 0 || m.issueCursor >= len(m.issues) {
		return []string{m.styles.rowMuted.MaxWidth(width).MaxHeight(1).Render(truncateText("Select an issue to preview, press Enter to expand, or d to dispatch.", width))}
	}
	issue := m.issues[m.issueCursor]
	proj, _ := m.selectedProject()
	detail := m.issueDetailCache[issueDetailKey(proj.Name, issue.Source, issue.ID)]

	out := make([]string, 0, maxLines)
	out = append(out, m.styles.previewTitle.MaxWidth(width).MaxHeight(1).Render(truncateText(formatIssueBadge(issue.Source, issue.ID)+" "+issue.Title, width)))

	metaParts := make([]string, 0, 4)
	if issue.State != "" {
		metaParts = append(metaParts, "state:"+issue.State)
	}
	if issue.Author != "" {
		metaParts = append(metaParts, "@"+issue.Author)
	}
	if issue.Created != "" {
		metaParts = append(metaParts, issue.Created)
	}
	labels := issue.Labels
	if detail != nil && len(detail.Labels) > 0 {
		labels = detail.Labels
	}
	if len(labels) > 0 {
		metaParts = append(metaParts, "["+strings.Join(labels, ", ")+"]")
	}
	if len(metaParts) > 0 && len(out) < maxLines {
		out = append(out, m.styles.previewMeta.MaxWidth(width).MaxHeight(1).Render(truncateText(strings.Join(metaParts, " · "), width)))
	}

	if detail != nil && strings.TrimSpace(detail.Body) != "" {
		for _, bl := range renderMarkdown(detail.Body, width) {
			if len(out) >= maxLines {
				break
			}
			out = append(out, bl)
		}
	} else if issue.URL != "" && len(out) < maxLines {
		out = append(out, m.styles.previewMeta.MaxWidth(width).MaxHeight(1).Render(truncateText(issue.URL, width)))
	}

	return out[:minInt(len(out), maxLines)]
}

func (m *Model) renderFooter(width int) string {
	avail := maxInt(16, width-2)
	var line string
	switch {
	case m.toastText != "" && m.toastCLI != "":
		if m.toastErr {
			msg := m.toastText + "  |  CLI: " + m.toastCLI
			line = " " + m.styles.toastErr.Render(truncateText(msg, avail))
		} else {
			prefix := truncateText(m.toastText, avail/2)
			cliBudget := maxInt(10, avail-lipgloss.Width(prefix)-3)
			line = " " + m.styles.toastInfo.Render(prefix) + " · " + m.styles.toastCLI.Render(truncateText(m.toastCLI, cliBudget))
		}
	case m.toastText != "":
		if m.toastErr {
			line = " " + m.styles.toastErr.Render(truncateText(m.toastText, avail))
		} else {
			line = " " + m.styles.toastInfo.Render(truncateText(m.toastText, avail))
		}
	case m.toastCLI != "":
		line = " " + m.styles.toastCLI.Render(truncateText("CLI: "+m.toastCLI, avail))
	case m.hasFocusView():
		keys := joinHints(
			"Mouse released: drag to select text",
			m.keys.hint(ctxDetail, actBack, "back"),
			m.keys.hint(ctxMain, actNextTab, "next tab"),
			m.keys.hint(ctxMain, actHelp, "keys"),
		)
		line = " " + m.styles.footerKeys.Render(truncateText(keys, avail))
	case m.activePane == paneProjects:
		overview := m.keys.hint(ctxMain, actBack, "all agents")
		if m.inOverview() {
			overview = m.keys.hint(ctxMain, actFocusList, "agents")
		}
		keys := joinHints(
			m.keys.hint(ctxMain, actOpen, "open"),
			overview,
			m.keys.hint(ctxMain, actInfo, "info"),
			m.keys.hint(ctxMain, actRefresh, "refresh"),
			m.keys.hint(ctxMain, actSettings, "settings"),
			m.keys.hint(ctxMain, actHelp, "all keys"),
			m.keys.hint(ctxMain, actQuit, "quit"),
		)
		line = " " + m.styles.footerKeys.Render(truncateText(keys, avail))
	default:
		action := m.keys.hint(ctxMain, actDispatch, "dispatch")
		if m.isAgentsTab() {
			action = m.keys.hint(ctxMain, actJumpToBlock, "jump to block")
		}
		nextTab := ""
		if !m.inOverview() {
			nextTab = m.keys.hint(ctxMain, actNextTab, "next tab")
		}
		keys := joinHints(
			m.keys.hint(ctxMain, actOpen, "open"),
			action,
			m.keys.hint(ctxMain, actInfo, "info"),
			nextTab,
			m.keys.hint(ctxMain, actBack, "projects"),
			m.keys.hint(ctxMain, actRefresh, "refresh"),
			m.keys.hint(ctxMain, actSettings, "settings"),
			m.keys.hint(ctxMain, actHelp, "all keys"),
			m.keys.hint(ctxMain, actQuit, "quit"),
		)
		line = " " + m.styles.footerKeys.Render(truncateText(keys, avail))
	}
	return lipgloss.NewStyle().MaxWidth(width).MaxHeight(1).Render(line)
}

func issuesCacheKey(project, source string) string {
	return project + "|" + strings.ToLower(strings.TrimSpace(source))
}

func issueDetailKey(project, source, id string) string {
	return project + ":" + strings.ToLower(source) + ":" + id
}

func cloneIssues(src []model.Issue) []model.Issue {
	if src == nil {
		return nil
	}
	out := make([]model.Issue, len(src))
	copy(out, src)
	return out
}

func appendHostConfigIfMissing(hostsList []model.HostMetrics, hc config.HostConfig) []model.HostMetrics {
	for i := range hostsList {
		if strings.EqualFold(hostsList[i].Alias, hc.Alias) {
			hostsList[i].Host = hc.ResourceHost
			hostsList[i].RexHost = hc.RexHost
			return hostsList
		}
	}
	return append(hostsList, model.HostMetrics{
		Host:    hc.ResourceHost,
		Alias:   hc.Alias,
		Verdict: "unknown",
		RexHost: hc.RexHost,
		Reason:  "configured (" + hc.Transport + ")",
	})
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
