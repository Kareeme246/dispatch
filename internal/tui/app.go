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
	runCloser
	runActor
	machineAPI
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
	stacked          bool
	headRows         int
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

	installedUpdate  string
	updatingDispatch bool

	styles  styles
	spinner spinner.Model
	servers *serverActions
	width   int
	height  int

	activePane paneID

	projects            []model.Project
	projectCursor       int
	projectOffset       int
	selectedProjectName string

	runs        []model.Run
	agentCursor int
	agentOffset int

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
	sendMessage     *sendMessageModal
	pruneModal      *pruneModal
	messagesOverlay *messagesOverlay
	palette         *paletteState
	trace           *traceView
	held            heldKey
	showHelp        bool
	helpScroll      int

	runDetail   *runDetailView
	issueDetail *issueDetailView
	projectInfo *projectInfoView

	toastText        string
	toastErr         bool
	toastCLI         string
	toastExpiresAt   time.Time
	messages         messageLog
	inbox            inboxState
	copyText         func(text string) tea.Cmd
	storeProjectsErr string
	storeRunsErr     string

	runRequests          map[string]*runRequestState
	runPending           map[string]string
	dispatchReq          requestTracker
	onboardingAddProject bool
	onboardingAddHost    bool

	subCh     <-chan ipc.Event
	subCancel context.CancelFunc
	quitting  bool
}

func Run(cfg *config.Config, st *store.Store, runner execx.Runner, client *ipc.Client) error {
	m := NewModel(cfg, st, runner, client)
	defer m.close()
	p := tea.NewProgram(m)
	_, err := p.Run()
	if note := m.servers.unfinished(); note != "" {
		fmt.Fprintln(os.Stderr, note)
	}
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
		cfg:                  cfg,
		store:                st,
		runner:               runner,
		daemon:               api,
		issueReg:             issueReg,
		harnessReg:           harnessReg,
		hostsMgr:             hostsMgr,
		rexClient:            rexClient,
		toolMgr:              toolMgr,
		viewerBlock:          strings.TrimSpace(os.Getenv("REX_BLOCK")),
		version:              strings.TrimSpace(cfg.AppVersion),
		styles:               stylesForConfig(cfg),
		spinner:              sp,
		width:                120,
		height:               36,
		activePane:           paneProjects,
		issueProviders:       issueReg.All(),
		issuesCache:          make(map[string][]model.Issue),
		issueDetailCache:     make(map[string]*model.IssueDetail),
		issueDetailStates:    make(map[string]issueDetailFetchState),
		selectedIssueByKey:   make(map[string]string),
		selectedIssuesByProj: make(map[string][]string),
		issuesPending:        make(map[string]bool),
		issuesErrs:           make(map[string]string),
		runCursors:           make(map[mainTab][2]int),
		harnesses:            harnessReg.DetectLocal(context.Background()),
	}

	m.copyText = copyToClipboardCmd
	m.servers = m.newServerActions()
	m.loadProjectsFromStore()
	m.loadRunsFromStore()
	m.seedHostsFallback()
	var keyWarnings []string
	m.keys, keyWarnings = loadKeyMap(filepath.Join(cfg.BaseDir, "keys.toml"))
	if len(keyWarnings) > 0 {
		m.setToast(strings.Join(keyWarnings, " · "), true)
	}
	if !cfg.OnboardingCompleted && len(m.projects) == 0 {
		m.onboardingModal = m.newOnboarding()
	}
	return m
}

func (m *Model) newOnboarding() *onboardingModal {
	var check sandboxChecker
	if m.daemon != nil {
		check = m.daemon.CheckSandbox
	}
	ob := newOnboardingModalWithDeps(m.cfg, m.toolMgr, m.harnessReg, check, m.copyText, len(m.projects))
	ob.servers = m.servers
	return ob
}

func (m *Model) close() {
	if m.subCancel != nil {
		m.subCancel()
		m.subCancel = nil
	}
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

	case messageSentMsg:
		return m.handleMessageSent(msg)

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
				if m.onboardingAddHost {
					m.onboardingAddHost = false
					ob := m.newOnboarding()
					ob.step = onboardStepServers
					ob.statusMsg = note
					m.onboardingModal = ob
				}
				return m, tea.Batch(cmd, m.pollHostsCmd())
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

	case traceReadMsg:
		return m, m.handleTraceRead(msg)

	case traceTickMsg:
		return m, m.handleTraceTick(msg)

	case sandboxCheckedMsg:
		return m.handleSandboxChecked(msg)

	case sandboxFormCheckedMsg:
		if msg.source == "onboarding" && m.onboardingModal != nil {
			_, changed, cmd := m.onboardingModal.update(msg)
			if changed && m.onboardingModal.statusMsg != "" {
				m.setToast(m.onboardingModal.statusMsg, false)
			}
			return m, cmd
		}
		if msg.source == "settings" && m.settingsModal != nil {
			_, changed, _, cmd := m.settingsModal.update(msg)
			if changed {
				if m.settingsModal.statusMsg != "" {
					m.setToast(m.settingsModal.statusMsg, false)
				}
				return m, tea.Batch(cmd, m.reloadAfterSettings(true))
			}
			return m, cmd
		}
		return m, nil

	case serverEventMsg:
		return m, m.handleServerEvent(msg)

	case toolActionDoneMsg:
		if msg.action == "self-update" {
			m.updatingDispatch = false
		}
		m.noteSelfUpdate(msg.selfUpdate)
		if msg.source == "main" {
			okMsg, errMsg := formatSelfUpdateResult(msg.selfUpdate, msg.err)
			if errMsg != "" {
				m.setToast(errMsg, true)
			} else if okMsg != "" {
				m.setToast(okMsg, false)
			}
			return m, nil
		}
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
		if m.palette != nil {
			return m, m.updatePalette(msg)
		}
		if m.hasOpenModal() && m.modalAllowsHelp() && m.keys.action(ctxMain, msg.String()) == actHelp {
			m.showHelp = true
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
			case onboardOpenAddHost:
				m.onboardingModal = nil
				m.onboardingAddHost = true
				if m.harnessReg != nil {
					m.harnesses = m.harnessReg.DetectLocal(context.Background())
				}
				return m, tea.Batch(cmd, m.openAddHost())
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
