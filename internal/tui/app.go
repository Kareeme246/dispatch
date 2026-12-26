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
	"errors"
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
	"io"
	"net"
	"sync/atomic"
	"syscall"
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
	runCloser
	ResumeRun(ctx context.Context, id string) (model.Run, error)
	StartReview(ctx context.Context, params ipc.StartReviewParams) (ipc.StartReviewResult, error)
	Prune(ctx context.Context, params ipc.PruneParams) (ipc.PruneResult, error)
	RunAction(ctx context.Context, params ipc.RunActionParams) (ipc.RunActionResult, error)
	ForwardRun(ctx context.Context, params ipc.ForwardRunParams) (ipc.ForwardRunResult, error)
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
	seq int
}

type runFocusedMsg struct {
	runID string
	err   error
}

type runActionMsg struct {
	action string
	runID  string
	seq    int
	run    model.Run
	err    error
}

type runProxiedMsg struct {
	runID  string
	host   string
	output string
	err    error
	seq    int
}

type layoutMetrics struct {
	width            int
	height           int
	paneOuterH       int
	paneInnerH       int
	leftOuterW       int
	leftInnerW       int
	mainOuterW       int
	mainInnerW       int
	projectsListRows int
	agentsListRows   int
	hostSectionRows  int
	issuesListRows   int
}

type Model struct {
	cfg          *config.Config
	store        *store.Store
	runner       execx.Runner
	daemon       daemonAPI
	issueReg     *issues.Registry
	harnessReg   *harness.Registry
	hostsMgr     *hosts.Manager
	rexClient    *rex.Client
	toolMgr      *tools.Manager
	viewerBlock  string
	version      string
	updateNotice *tools.UpdateNotice

	installedUpdate string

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
	daemonTried  bool
	resourceErr  string

	issueProviders       []issues.Provider
	mainTab              mainTab
	runCursors           map[mainTab][2]int
	issues               []model.Issue
	issuesPending        map[string]bool
	issuesProject        string
	issuesErrs           map[string]string
	issueCursor          int
	issueOffset          int
	issuesCache          map[string][]model.Issue
	issueDetailCache     map[string]*model.IssueDetail
	issueDetailStates    map[string]issueDetailFetchState
	selectedIssueByKey   map[string]string
	selectedIssuesByProj map[string][]string

	harnesses []harness.HarnessInfo

	keys keyMap

	onboardingModal *onboardingModal
	wizard          *dispatchWizard
	issueEditor     *issueEditorModal
	addProjModal    *addProjectModal
	addHostModal    *registerHostModal
	settingsModal   *harnessSettingsModal
	closeConfirm    *closeConfirmModal
	releaseConfirm  *releaseConfirmModal
	pruneModal      *pruneModal
	messagesOverlay *messagesOverlay
	showHelp        bool
	helpScroll      int

	runDetail   *runDetailView
	issueDetail *issueDetailView
	projectInfo *projectInfoView

	toastText      string
	toastErr       bool
	toastCLI       string
	toastExpiresAt time.Time
	messages       messageLog
	inbox          inboxState
	copyText       func(text string) tea.Cmd

	runRequests          map[string]*runRequestState
	runPending           map[string]string
	dispatchReq          requestTracker
	onboardingAddProject bool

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
	return newModelWithDeps(cfg, st, runner, api, issues.NewDefaultRegistry(runner, cfg, st))
}

func newModelWithDeps(cfg *config.Config, st *store.Store, runner execx.Runner, api daemonAPI, issueReg *issues.Registry) *Model {
	if cfg == nil {
		cfg = config.DefaultConfig("")
	}
	if runner == nil {
		runner = execx.NewOSRunner()
	}
	if issueReg == nil {
		issueReg = issues.NewDefaultRegistry(runner, cfg, st)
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
		version:               strings.TrimSpace(cfg.AppVersion),
		styles:                stylesForConfig(cfg),
		spinner:               sp,
		width:                 120,
		height:                36,
		activePane:            paneProjects,
		filterAgentsByProject: true,
		issueProviders:        issueReg.All(),
		issuesCache:           make(map[string][]model.Issue),
		issueDetailCache:      make(map[string]*model.IssueDetail),
		issueDetailStates:     make(map[string]issueDetailFetchState),
		selectedIssueByKey:    make(map[string]string),
		selectedIssuesByProj:  make(map[string][]string),
		issuesPending:         make(map[string]bool),
		issuesErrs:            make(map[string]string),
		runCursors:            make(map[mainTab][2]int),
		harnesses:             harnessReg.DetectLocal(context.Background()),
	}

	m.copyText = copyToClipboardCmd
	m.loadProjectsFromStore()
	m.loadRunsFromStore()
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
	runs, err := m.store.ListRuns(store.RunFilter{})
	if err != nil {
		return
	}
	m.runs = runs
	m.syncRunDetail()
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
	if cmd := m.checkUpdateOnInitCmd(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}

func (m *Model) handleMsg(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case externalURLOpenedMsg:
		if msg.err != nil {
			m.setToast(fmt.Sprintf("Failed to open link: %v", msg.err), true)
		} else {
			m.setToast("Opened "+shortDisplayURL(msg.url), false)
		}
		return m, nil

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.clampAllOffsets()
		return m, nil

	case spinner.TickMsg:
		if m.toastText != "" && !m.toastExpiresAt.IsZero() && time.Now().After(m.toastExpiresAt) {
			m.toastText = ""
			m.toastCLI = ""
			m.toastErr = false
			m.toastExpiresAt = time.Time{}
		}
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case snapshotLoadedMsg:
		if msg.err != nil {
			m.daemonTried = true
			m.daemonOnline = false
			m.resourceErr = msg.err.Error()
			m.clampAgentsAndIssues()
			return m, nil
		}
		m.applySnapshot(&msg.snapshot)
		return m, nil

	case subConnectedMsg:
		if msg.err != nil {
			m.daemonTried = true
			m.daemonOnline = false
			return m, m.scheduleReconnectCmd()
		}
		if m.subCancel != nil {
			m.subCancel()
		}
		m.subCh = msg.ch
		m.subCancel = msg.cancel
		m.daemonTried = true
		m.daemonOnline = true
		return m, waitSubEventCmd(m.subCh)

	case subEventMsg:
		if msg.closed {
			m.subCh = nil
			m.daemonTried = true
			m.daemonOnline = false
			return m, m.scheduleReconnectCmd()
		}
		m.daemonTried = true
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
		return m, m.reconnectDaemonCmd()

	case issuesLoadedMsg:
		msgKey := issuesCacheKey(msg.project, msg.source)
		delete(m.issuesPending, msgKey)
		if msg.err != nil {
			m.issuesErrs[msgKey] = msg.err.Error()
			if sel, ok := m.selectedProject(); ok && sel.Name == msg.project && len(m.issues) > 0 && m.isIssuesTab() {
				m.setToast(fmt.Sprintf("%s refresh failed: %v", m.sourceDisplayName(msg.source), msg.err), true)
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
		return m, m.handleIssueDetailLoadedMsg(msg)

	case runStartedMsg:
		if msg.seq != 0 && !m.dispatchReq.accepts(msg.seq) {
			return m, nil
		}
		if msg.seq != 0 {
			m.dispatchReq.cancelNow()
		}
		cliCmd := formatDispatchCLI(msg.req)
		if msg.err != nil {
			cause := dispatchFailureCause(msg.err)
			if m.wizard != nil {
				m.wizard.submitting = false
				m.wizard.submitErr = "Dispatch failed: " + cause
			}
			m.setToast("Dispatch failed: "+cause, true)
			m.setToastCLI(cliCmd)
			return m, nil
		}
		if m.wizard != nil {
			if msg.req.NewIssue != nil {
				m.wizard.clearStoredDraft()
			} else if m.store != nil {
				_ = m.store.DeleteIssueDraft(msg.req.Project, model.SourceDispatch)
			}
			m.wizard.submitting = false
			m.wizard = nil
		}
		m.upsertRun(msg.run)
		m.setToast(fmt.Sprintf("Dispatched %s (%s)", formatRunIssueBadge(msg.run), msg.run.Status), false)
		m.setToastCLI(cliCmd)
		return m, m.afterDispatchCmd(msg.req)

	case runFocusedMsg:
		if msg.err != nil {
			m.setToast(fmt.Sprintf("Focus failed: %v", msg.err), true)
			if run, ok := m.findRunByID(msg.runID); ok {
				m.openRunDetail(run, msg.err.Error())
			}
		} else {
			m.setToast(fmt.Sprintf("Jumped to the agent's Rex block for run %s", msg.runID), false)
		}
		return m, nil

	case runActionMsg:
		runID := msg.runID
		if runID == "" {
			runID = msg.run.ID
		}
		if msg.seq != 0 {
			if !m.finishRunRequest(runID, msg.seq) {
				return m, nil
			}
		} else {
			delete(m.runPending, runID)
		}
		if msg.err != nil {
			m.setToast(fmt.Sprintf("%s failed: %v", msg.action, msg.err), true)
			return m, nil
		}
		m.upsertRun(msg.run)
		m.clampAgentCursor()
		m.setToast(fmt.Sprintf("%s run %s (%s)", msg.action, msg.run.ID, msg.run.Status), false)
		return m, m.fetchSnapshotCmd()

	case runCloseMsg:
		return m.handleRunCloseMsg(msg)

	case pruneResultMsg:
		return m.handlePruneResultMsg(msg)

	case runReviewMsg:
		return m.handleRunReviewMsg(msg)

	case runActedMsg:
		return m.handleRunActedMsg(msg)

	case copiedMsg:
		return m.handleCopiedMsg(msg)

	case runProxiedMsg:
		return m.handleRunProxiedMsg(msg)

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
				if m.onboardingAddProject {
					m.onboardingAddProject = false
					if m.cfg != nil {
						_ = m.cfg.Update(func(c *config.Config) { c.OnboardingCompleted = true })
					}
				}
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

	case updateCheckDoneMsg:
		return m.handleUpdateCheckDone(msg)

	case toolActionDoneMsg:
		m.noteSelfUpdate(msg.selfUpdate)
		if msg.source != "settings" && m.onboardingModal != nil {
			_, _, cmd := m.onboardingModal.update(msg)
			return m, cmd
		}
		if msg.source != "onboarding" && m.settingsModal != nil {
			_, _, _, cmd := m.settingsModal.update(msg)
			return m, cmd
		}
		return m, nil

	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			m.quitting = true
			m.close()
			return m, tea.Quit
		}
		if m.showHelp {
			m.updateHelp(msg.String())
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
				m.onboardingAddProject = true
				if m.harnessReg != nil {
					m.harnesses = m.harnessReg.DetectLocal(context.Background())
				}
				m.addProjModal = newAddProjectModal(m.runner, m.store)
			}
			return m, cmd
		}
		if m.hasOpenModal() {
			return m.updateModalMsg(msg)
		}
		if m.hasFocusView() {
			return m.handleFocusViewKey(msg)
		}
		return m.handleKey(msg)

	default:
		if m.hasOpenModal() {
			return m.updateModalMsg(msg)
		}
		return m, nil
	}
}

func (m *Model) handleFocusViewKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if action := m.keys.action(ctxDetail, key); action != "" && m.detailHandles(action) {
		return m.runDetailAction(action)
	}
	switch action := m.keys.action(ctxMain, key); action {
	case actHelp, actQuit, actRefresh, actSettings, actAddHost, actMessages, actInbox:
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
		return m.handleRunDetailAction(action)
	case m.issueDetail != nil:
		issue := m.issueDetail.issue
		switch action {
		case actBack:
			m.issueDetail = nil
		case actDispatch:
			m.issueDetail = nil
			return m, m.openDispatchWizardForIssue(issue)
		case actOpenBrowser:
			if u := m.issueDetail.resolvedURL(); u != "" {
				return m, openExternalURLCmd(u)
			}
			m.setToast("This issue has no external URL", true)
		}
	case m.projectInfo != nil:
		switch action {
		case actBack:
			m.projectInfo = nil
		case actSettings:
			return m, m.openSettings()
		}
	}
	if action == actSettings {
		return m, m.openSettings()
	}
	return m, nil
}

func (m *Model) hasOpenModal() bool {
	return m.onboardingModal != nil || m.wizard != nil || m.issueEditor != nil || m.addProjModal != nil || m.addHostModal != nil || m.settingsModal != nil || m.closeConfirm != nil || m.releaseConfirm != nil || m.pruneModal != nil || m.messagesOverlay != nil || m.showHelp
}

func (m *Model) hasFocusView() bool {
	return m.runDetail != nil || m.issueDetail != nil || m.projectInfo != nil
}

func (m *Model) closeFocusView() {
	m.runDetail = nil
	m.issueDetail = nil
	m.projectInfo = nil
}

func (m *Model) jumpToSelectedRunBlock() tea.Cmd {
	runs := m.visibleRuns()
	if m.agentCursor < 0 || m.agentCursor >= len(runs) {
		m.setToast("No agent run selected", true)
		return nil
	}
	run := runs[m.agentCursor]
	if !canFocusRun(run) {
		m.setToast(fmt.Sprintf("Run %s has no live Rex block (%s)", run.ID, run.Status), true)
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
	if m.inboxFocused() {
		if handled, cmd := m.handleInboxKey(msg.String()); handled {
			return m, cmd
		}
	}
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
			if m.isIssuesTab() && m.clearCurrentProjectIssueSelection() {
				return m, nil
			}
			m.activePane = paneProjects
			if proj, ok := m.selectedProject(); ok {
				m.selectProjectByName(proj.Name)
				m.clampProjectCursor()
			}
		}
		return m, nil

	case actFocusList:
		if m.activePane == paneProjects {
			if m.inOverview() {
				m.activePane = paneMain
				m.clampAgentCursor()
				return m, nil
			}
			if m.projectCursor >= 1 && m.projectCursor <= len(m.projects) {
				return m, m.triggerEnter()
			}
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
			if action == actNextTab {
				return m.runMainAction(actFocusList)
			}
			return m, nil
		}
		if action == actPrevTab {
			return m, m.cycleMainTab(-1)
		}
		return m, m.cycleMainTab(1)

	case actSettings:
		return m, m.openSettings()

	case actAddHost:
		return m, m.openAddHost()

	case actPrune:
		return m, m.openPruneModal()

	case actMessages:
		m.openMessages()
		return m, nil

	case actInbox:
		return m, m.jumpToInbox()

	case actFocusInbox:
		if len(m.inboxRuns()) > 0 {
			return m, m.jumpToInbox()
		}
		m.setToast("No agent needs you right now", false)
		return m, nil

	case actCreateIssue:
		return m, m.openIssueEditor()

	case actExploreIssue:
		if m.activePane == paneMain && m.isIssuesTab() {
			return m, m.openSelectedIssueDetail()
		}
		m.setToast("Select an issue on the issues tab to explore", true)
		return m, nil

	case actOpenBrowser:
		if m.activePane == paneMain && m.isIssuesTab() {
			if m.issueCursor >= 0 && m.issueCursor < len(m.issues) {
				if u := strings.TrimSpace(m.issues[m.issueCursor].URL); u != "" {
					return m, openExternalURLCmd(u)
				}
				m.setToast("This issue has no external URL", true)
				return m, nil
			}
			m.setToast("No issue selected", true)
			return m, nil
		}
		m.setToast("Select an issue on the issues tab to open its link", true)
		return m, nil

	case actSelectIssue:
		if m.activePane == paneMain && m.isIssuesTab() {
			m.toggleCurrentIssueSelection()
		}
		return m, nil

	case actNewAgent:
		return m, m.openNewAgentWizard()

	case actDispatch:
		if m.activePane == paneMain && m.isIssuesTab() {
			return m, m.openDispatchWizardForSelection()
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
			if m.isRunsTab() {
				runs := m.visibleRuns()
				if len(runs) > 0 && m.agentCursor >= 0 && m.agentCursor < len(runs) {
					m.openRunDetail(runs[m.agentCursor], "")
					return m, nil
				}
				m.setToast("No run selected to inspect", true)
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

	case actSuspend:
		return m, m.suspendSelectedRun()

	case actResume:
		return m, m.resumeSelectedRun()

	case actProxy:
		return m, m.proxySelectedRun()

	case actStartReview:
		return m, m.startReviewSelectedRun()

	case actToggleFilter:
		if !m.isAgentsTab() && !m.isHistoryTab() {
			return m, nil
		}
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
		detailCmd := m.refreshIssueDetailsCmd()
		cmds := []tea.Cmd{m.fetchSnapshotCmd()}
		if cmd := m.refreshIssuesForCurrentProjectCmd(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if detailCmd != nil {
			cmds = append(cmds, detailCmd)
		}
		return m, tea.Batch(cmds...)

	case actClose:
		return m, m.closeSelection()

	case actOpen:
		return m, m.triggerEnter()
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
		if m.isRunsTab() {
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
		if m.isRunsTab() {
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

func (m *Model) refreshIssuesForCurrentProjectCmd() tea.Cmd {
	if _, ok := m.selectedProject(); !ok {
		return nil
	}
	return m.loadIssuesCmd()
}

func (m *Model) openSelectedIssueDetail() tea.Cmd {
	if m.issueCursor < 0 || m.issueCursor >= len(m.issues) {
		m.setToast("No issue selected", true)
		return nil
	}
	issue := m.issues[m.issueCursor]
	proj, hasProj := m.selectedProject()
	key := issueDetailKey(proj.Name, issue.Source, issue.ID)
	cached := m.issueDetailCache[key]
	state := m.issueDetailState(key)
	unavailable := ""
	if hasProj {
		unavailable = m.issueUnavailableReason(issue.Source)
	}
	shouldFetch := cached == nil && state.err == "" && !state.loading && hasProj && unavailable == ""
	m.closeFocusView()
	m.activePane = paneMain
	m.issueDetail = newIssueDetailView(proj.Name, issue.Source, m.sourceDisplayName(issue.Source), key, issue, cached, false)
	m.issueDetail.unavailableReason = unavailable
	if cached == nil {
		m.issueDetail.errText = state.err
		m.issueDetail.loading = state.loading || shouldFetch
	}
	if !shouldFetch {
		return nil
	}
	return m.issueDetailFetchCmd(proj, issue)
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
		if m.isRunsTab() {
			runs := m.visibleRuns()
			if m.agentCursor >= 0 && m.agentCursor < len(runs) {
				run := runs[m.agentCursor]
				if !canFocusRun(run) {
					m.openRunDetail(run, "")
					return nil
				}
				return m.focusRunCmd(run.ID)
			}
			return nil
		}
		if m.isIssuesTab() {
			return m.openDispatchWizardForSelection()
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
	if run.Status.IsActive() || run.Status == model.RunQueued {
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
	ctx, seq := m.beginRunRequest(runID, "resuming...", requestTimeoutRunAction)
	return func() tea.Msg {
		updated, err := api.ResumeRun(ctx, runID)
		return runActionMsg{action: "Resumed", runID: runID, seq: seq, run: updated, err: err}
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

func (m *Model) snapshotCurrentIssuesSelection() {
	m.recordSelectedIssueID()
}

func (m *Model) recordSelectedIssueID() {
	if m.issuesProject == "" || m.issueCursor < 0 || m.issueCursor >= len(m.issues) {
		return
	}
	m.selectedIssueByKey[m.issuesProject] = issueUID(m.issues[m.issueCursor])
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
	m.syncIssueDetailFromList()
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
	state := m.issueDetailState(key)
	if state.loading || state.err != "" || state.unavailable {
		return nil
	}
	return m.issueDetailFetchCmd(proj, issue)
}

func dispatchFailureCause(err error) string {
	if err == nil {
		return "unknown error"
	}
	if isDaemonUnavailableError(err) {
		return "daemon unavailable: " + err.Error()
	}
	return err.Error()
}

func (m *Model) startRunCmd(req model.DispatchRequest) tea.Cmd {
	cliCmd := formatDispatchCLI(req)
	if m.wizard != nil && m.wizard.newIssue {
		m.wizard.saveDraftToStore()
	}
	if m.daemon == nil {
		if m.wizard != nil {
			m.wizard.submitting = false
			m.wizard.submitErr = "Dispatch failed: daemon unavailable"
		}
		m.setToast("Dispatch failed: daemon unavailable - start dispatch daemon to run", true)
		m.setToastCLI(cliCmd)
		return nil
	}
	if m.wizard != nil {
		m.wizard.submitting = true
		m.wizard.submitErr = ""
		m.wizard.cancelArmed = false
	}
	m.toastCLI = cliCmd
	api := m.daemon
	ctx, seq := m.dispatchReq.begin(10 * time.Second)
	return func() tea.Msg {
		run, err := api.StartRun(ctx, req)
		return runStartedMsg{req: req, run: run, err: err, seq: seq}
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
		_, err := api.FocusRun(ctx, runID, viewerBlock)
		return runFocusedMsg{runID: runID, err: err}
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
	m.daemonTried = true
	m.daemonOnline = true
	m.daemonStatus = snap.Daemon
	m.resourceErr = snap.ResourceErr
	m.hosts = snap.Hosts
	m.runs = snap.Runs
	m.syncRunDetail()
	m.clampAgentsAndIssues()
}

func (m *Model) upsertRun(run model.Run) {
	if run.ID == "" {
		return
	}
	m.noteRunTransition(run)
	for i := range m.runs {
		if m.runs[i].ID == run.ID {
			m.runs[i] = run
			m.syncRunDetailRun(run)
			return
		}
	}
	m.runs = append([]model.Run{run}, m.runs...)
	m.syncRunDetailRun(run)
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
	rows := m.issuesViewportRows(m.computeLayout())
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
	h := m.height

	usableW := m.width - 1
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

	bodyH := maxInt(1, h-1)
	paneOuterH := bodyH
	paneInnerH := bodyH

	hostSectionRows := m.sidebarHostSectionRows(paneInnerH)
	projectsListRows := maxInt(1, paneInnerH-2-hostSectionRows)
	agentsListRows := maxInt(2, paneInnerH-2)

	previewRows := maxInt(5, paneInnerH/3)
	issuesListRows := maxInt(2, paneInnerH-2-previewRows)

	return layoutMetrics{
		width:            w,
		height:           h,
		paneOuterH:       paneOuterH,
		paneInnerH:       paneInnerH,
		leftOuterW:       leftOuterW,
		leftInnerW:       maxInt(1, leftOuterW-2),
		mainOuterW:       mainOuterW,
		mainInnerW:       maxInt(1, mainOuterW-2),
		projectsListRows: projectsListRows,
		agentsListRows:   agentsListRows,
		hostSectionRows:  hostSectionRows,
		issuesListRows:   issuesListRows,
	}
}

const issuesTabLabel = "issues"

const sidebarHostRowsPerHost = 2

func (m *Model) sidebarHostSectionRows(paneInnerH int) int {
	hostRows := maxInt(1, len(m.hosts)*sidebarHostRowsPerHost)
	maxHostRows := maxInt(sidebarHostRowsPerHost, (paneInnerH-5)/2)
	if hostRows > maxHostRows {
		hostRows = maxHostRows - maxHostRows%sidebarHostRowsPerHost
	}
	return hostRows + 3
}

func (m *Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

func (m *Model) render() string {
	if m.width < minTerminalWidth || m.height < minTerminalHeight {
		return renderTerminalTooSmall(m.width, m.height)
	}

	lay := m.computeLayout()

	if modal, ok := m.renderActiveModal(lay); ok {
		return modal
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
	attentionCounts := m.projectAttentionCounts(time.Now())

	lines := make([]string, 0, lay.paneInnerH)
	lines = append(lines, titleStyle.MaxWidth(lay.leftInnerW).MaxHeight(1).Render(truncateText("projects", lay.leftInnerW)))
	lines = append(lines, divStyle.Render(strings.Repeat("─", lay.leftInnerW)))

	total := len(m.projects) + 1
	end := minInt(total, m.projectOffset+lay.projectsListRows)
	for i := m.projectOffset; i < end; i++ {
		if i == 0 {
			label := truncateText("+ add project", lay.leftInnerW-2)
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
		if attentionCounts[p.Name] > 0 {
			label += " ●"
		}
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
	return lipgloss.NewStyle().Padding(0, paneGutter).Width(lay.leftOuterW).MaxWidth(lay.leftOuterW).Height(lay.paneOuterH).MaxHeight(lay.paneOuterH).Render(content)
}

func (m *Model) renderMainPane(lay layoutMetrics) string {
	if m.wizard != nil {
		retryHint := ""
		if m.wizard.canRetryIssueDetails() {
			retryHint = m.issueDetailRetryHint()
		}
		lines := m.wizard.renderMainWorkspace(m.styles, lay.mainInnerW, lay.paneInnerH, m.spinner.View(), retryHint)
		for len(lines) < lay.paneInnerH {
			lines = append(lines, "")
		}
		content := strings.Join(lines[:lay.paneInnerH], "\n")
		return lipgloss.NewStyle().Padding(0, paneGutter).Width(lay.mainOuterW).MaxWidth(lay.mainOuterW).Height(lay.paneOuterH).MaxHeight(lay.paneOuterH).Render(content)
	}

	focused := m.activePane == paneMain
	divStyle := m.styles.dividerMuted
	if focused {
		divStyle = m.styles.dividerActive
	}
	if !m.hasFocusView() && (m.inOverview() || m.isAgentsTab()) {
		return m.renderRunsPane(lay, focused, divStyle)
	}

	sources := m.availableIssueSources()

	header := m.renderMainHeader(lay, focused, len(sources))

	lines := make([]string, 0, lay.paneInnerH)
	lines = append(lines, header)
	lines = append(lines, divStyle.Render(strings.Repeat("─", lay.mainInnerW)))
	lines = append(lines, m.resourceErrLines(lay.mainInnerW)...)
	bodyRows := maxInt(1, lay.paneInnerH-len(lines))

	if view := m.renderFocusView(lay.mainInnerW, lay.paneInnerH-len(lines)); view != nil {
		lines = append(lines, view...)
	} else if m.isRunsTab() {
		if m.isHistoryTab() {
			lines = append(lines, m.renderHistoryList(lay.mainInnerW, bodyRows, focused)...)
		} else {
			runs := m.visibleRuns()
			if len(runs) == 0 {
				lines = append(lines, m.renderEmptyRunsState(lay.mainInnerW, lay.paneInnerH-len(lines))...)
			} else {
				end := minInt(len(runs), m.agentOffset+bodyRows)
				cols := m.runColumns(runs, groupDone, time.Now())
				for i := m.agentOffset; i < end; i++ {
					isCursor := i == m.agentCursor
					lines = append(lines, m.renderAgentRow(runs[i], cols, lay.mainInnerW, focused && isCursor, !focused && isCursor))
				}
			}
		}
	} else {
		hasRow := len(sources) > 0 && len(m.issues) > 0 && m.issueCursor >= 0 && m.issueCursor < len(m.issues)
		if !hasRow {
			lines = append(lines, wrapEmptyStateLines(m.issueStateEntries(), lay.mainInnerW, lay.paneInnerH-len(lines))...)
		} else {
			headerCount := len(lines)
			listRows := m.issuesViewportRows(lay)
			end := minInt(len(m.issues), m.issueOffset+listRows)
			for i := m.issueOffset; i < end; i++ {
				isCursor := i == m.issueCursor
				lines = append(lines, m.renderIssueRow(m.issues[i], lay.mainInnerW, focused && isCursor, !focused && isCursor))
			}
			for len(lines) < headerCount+listRows {
				lines = append(lines, "")
			}
			previewLines := m.renderIssuePreview(lay.mainInnerW, lay.paneInnerH-len(lines)-1)
			if len(previewLines) > 0 {
				lines = append(lines, m.styles.dividerMuted.Render(strings.Repeat("─", lay.mainInnerW)))
				lines = append(lines, previewLines...)
			}
		}
	}

	for len(lines) < lay.paneInnerH {
		lines = append(lines, "")
	}
	content := strings.Join(lines[:lay.paneInnerH], "\n")
	return lipgloss.NewStyle().Padding(0, paneGutter).Width(lay.mainOuterW).MaxWidth(lay.mainOuterW).Height(lay.paneOuterH).MaxHeight(lay.paneOuterH).Render(content)
}

func (m *Model) focusViewCrumb() string {
	switch {
	case m.runDetail != nil:
		return "Run " + formatRunIssueBadge(m.runDetail.run)
	case m.issueDetail != nil:
		return "Issue " + model.IssueRef(m.issueDetail.issue.Source, m.issueDetail.issue.ID)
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
		m.projectInfo.updateCounts(m.runs)
		return m.projectInfo.render(m.styles, m.keys, width, height)
	}
	return nil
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

func isDaemonUnavailableError(err error) bool {
	if err == nil {
		return false
	}
	var netErr *net.OpError
	if errors.As(err, &netErr) {
		return true
	}
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT) || errors.Is(err, os.ErrNotExist) || errors.Is(err, io.EOF) {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "connect daemon socket") || strings.Contains(msg, "daemon unavailable") || strings.Contains(msg, "connection refused")
}

const (
	requestTimeoutQuick     = 20 * time.Second
	requestTimeoutTool      = 5 * time.Minute
	requestTimeoutRunAction = 2 * time.Minute
)

var requestSequence atomic.Int64

func nextRequestSeq() int {
	return int(requestSequence.Add(1))
}

type requestTracker struct {
	seq    int
	cancel context.CancelFunc
}

func (r *requestTracker) begin(timeout time.Duration) (context.Context, int) {
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
	r.seq = nextRequestSeq()
	var ctx context.Context
	if timeout > 0 {
		ctx, r.cancel = context.WithTimeout(context.Background(), timeout)
	} else {
		ctx, r.cancel = context.WithCancel(context.Background())
	}
	return ctx, r.seq
}

func (r *requestTracker) cancelNow() {
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
	r.seq = nextRequestSeq()
}

func (r *requestTracker) accepts(seq int) bool {
	return seq != 0 && seq == r.seq
}

func (r *requestTracker) finish(seq int) bool {
	if !r.accepts(seq) {
		return false
	}
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
	r.seq = nextRequestSeq()
	return true
}
