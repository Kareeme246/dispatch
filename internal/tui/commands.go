package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
)

type commandID string

const (
	cmdRunAnswer     commandID = "run.answer"
	cmdRunBoard      commandID = "run.board"
	cmdRunJump       commandID = "run.jump"
	cmdRunApprove    commandID = "run.approve"
	cmdRunDeny       commandID = "run.deny"
	cmdRunSuspend    commandID = "run.suspend"
	cmdRunClose      commandID = "run.close"
	cmdRunDetails    commandID = "run.details"
	cmdRunResume     commandID = "run.resume"
	cmdRunReview     commandID = "run.review"
	cmdRunForward    commandID = "run.forward"
	cmdRunPR         commandID = "run.pr"
	cmdRunCopyError  commandID = "run.copy_error"
	cmdRunDebug      commandID = "run.debug"
	cmdIssueDispatch commandID = "issue.dispatch"
	cmdIssueRead     commandID = "issue.read"
	cmdIssueSelect   commandID = "issue.select"
	cmdIssueLink     commandID = "issue.link"
	cmdIssueClose    commandID = "issue.close"
	cmdProjectOpen   commandID = "project.open"
	cmdProjectInfo   commandID = "project.info"
	cmdNewAgent      commandID = "new_agent"
	cmdNewIssue      commandID = "new_issue"
	cmdNeedsYou      commandID = "needs_you"
	cmdGoAgents      commandID = "go.agents"
	cmdGoIssues      commandID = "go.issues"
	cmdGoHistory     commandID = "go.history"
	cmdFilter        commandID = "filter"
	cmdPrune         commandID = "prune"
	cmdRefresh       commandID = "refresh"
	cmdMessages      commandID = "messages"
	cmdSettings      commandID = "settings"
	cmdAddProject    commandID = "add_project"
	cmdAddHost       commandID = "add_host"
	cmdHelp          commandID = "help"
	cmdPalette       commandID = "palette"
	cmdQuit          commandID = "quit"
	cmdBack          commandID = "back"
	cmdTabs          commandID = "tabs"
	cmdCards         commandID = "cards"
	cmdScroll        commandID = "scroll"
)

type commandSection int

const (
	sectionWorkspace commandSection = iota
	sectionAgents
	sectionNeedsYou
	sectionIssues
	sectionHistory
	sectionDetail
)

type commandPlace struct {
	ctx     keyContext
	section commandSection
}

type commandTarget struct {
	m       *Model
	run     model.Run
	issue   model.Issue
	project model.Project
}

type command struct {
	id     commandID
	label  string
	short  string
	action keyAction
	pair   keyAction
	places []commandPlace
	words  func(t commandTarget) (label, short string)
	refuse func(t commandTarget) string
	cli    func(t commandTarget) string
	run    func(t commandTarget) tea.Cmd
}

var (
	inWorkspace = commandPlace{ctxMain, sectionWorkspace}
	inAgents    = commandPlace{ctxMain, sectionAgents}
	inIssues    = commandPlace{ctxMain, sectionIssues}
	inHistory   = commandPlace{ctxMain, sectionHistory}
	inNeedsYou  = commandPlace{ctxInbox, sectionNeedsYou}
	inDetail    = commandPlace{ctxDetail, sectionDetail}
)

func places(list ...commandPlace) []commandPlace { return list }

var (
	commandTable []command
	commandIndex map[commandID]command
)

func init() {
	commandTable = slices.Concat(moveCommands(), appCommands(), runCommands(), issueCommands())
	commandIndex = make(map[commandID]command, len(commandTable))
	for _, c := range commandTable {
		commandIndex[c.id] = c
	}
}

func commandByID(id commandID) command {
	return commandIndex[id]
}

func (c command) text(t commandTarget) (label, short string) {
	if c.words != nil {
		return c.words(t)
	}
	return c.label, c.short
}

func (c command) refusal(t commandTarget) string {
	if c.refuse == nil {
		return ""
	}
	return c.refuse(t)
}

func (c command) hasAction(action keyAction) bool {
	return action != "" && (c.action == action || c.pair == action)
}

func (c command) inSection(section commandSection) (commandPlace, bool) {
	for _, place := range c.places {
		if place.section == section {
			return place, true
		}
	}
	return commandPlace{}, false
}

func runCLI(verb string) func(t commandTarget) string {
	return func(t commandTarget) string { return "dispatch run " + verb + " " + t.run.ID }
}

func runCommands() []command {
	return []command{
		{
			id: cmdRunAnswer, label: "Answer in the needs-you pane", short: "answer", action: actOpen, places: places(inAgents, inDetail),
			run: func(t commandTarget) tea.Cmd { return t.m.openInboxCard(t.run) },
		},
		{
			id: cmdRunBoard, label: "Open the board or review", short: "open board", action: actOpen, places: places(inNeedsYou, inDetail),
			words: boardWords, refuse: refuseBoard, cli: boardCLI,
			run: func(t commandTarget) tea.Cmd {
				act, _ := boardAction(t.run)
				return t.m.runActionCmd(t.run, act)
			},
		},
		{
			id: cmdRunJump, label: "Jump to the agent", short: "jump", action: actJumpToBlock, places: places(inAgents, inNeedsYou, inDetail),
			refuse: refuseJump, cli: runCLI("focus"),
			run: func(t commandTarget) tea.Cmd {
				t.m.closeFocusView()
				return t.m.jumpToRun(t.run)
			},
		},
		{
			id: cmdRunApprove, label: "Approve the prompt or design", short: "approve", action: actApprove, places: places(inNeedsYou),
			words: approveWords, refuse: refuseApprove,
			run: func(t commandTarget) tea.Cmd { return t.m.approveFromInbox(t.run) },
		},
		{
			id: cmdRunDeny, label: "Deny the prompt", short: "deny", action: actDeny, places: places(inNeedsYou),
			refuse: refuseDeny,
			run:    func(t commandTarget) tea.Cmd { return t.m.answerFromInbox(t.run, model.ActionDeny) },
		},
		{
			id: cmdRunSuspend, label: "Suspend, keep the worktree", short: "suspend", action: actSuspend, places: places(inAgents, inDetail),
			refuse: refuseSuspend, cli: runCLI("suspend"),
			run: func(t commandTarget) tea.Cmd {
				t.m.closeFocusView()
				return t.m.suspendRun(t.run)
			},
		},
		{
			id: cmdRunClose, label: "Close the run", short: "close", action: actClose, places: places(inAgents, inNeedsYou, inHistory, inDetail),
			words: closeWords, refuse: refuseClose, cli: closeCLI,
			run: func(t commandTarget) tea.Cmd {
				t.m.closeFocusView()
				return t.m.requestClose(t.run)
			},
		},
		{
			id: cmdRunDetails, label: "Show details", short: "details", action: actInfo, places: places(inAgents, inNeedsYou, inHistory),
			cli: runCLI("inspect"),
			run: func(t commandTarget) tea.Cmd {
				t.m.openRunDetail(t.run, "")
				return nil
			},
		},
		{
			id: cmdRunResume, label: "Resume in the kept worktree", short: "resume", action: actResume, places: places(inAgents, inNeedsYou, inHistory, inDetail),
			refuse: refuseResume, cli: runCLI("resume"),
			run: func(t commandTarget) tea.Cmd {
				t.m.closeFocusView()
				return t.m.resumeRun(t.run)
			},
		},
		{
			id: cmdRunReview, label: "Review in a split Rex block", short: "review", action: actStartReview, places: places(inAgents, inDetail),
			refuse: refuseReview, cli: runCLI("review"),
			run: func(t commandTarget) tea.Cmd { return t.m.startReviewRun(t.run) },
		},
		{
			id: cmdRunForward, label: "Open its board or server here", short: "open here", action: actProxy, places: places(inAgents),
			refuse: refuseForward, cli: forwardCLI,
			run: func(t commandTarget) tea.Cmd { return t.m.forwardRun(t.run) },
		},
		{
			id: cmdRunPR, label: "Open the pull request", short: "open", action: actOpenBrowser, places: places(inDetail),
			refuse: refusePR,
			run:    func(t commandTarget) tea.Cmd { return openExternalURLCmd(t.run.PRURL) },
		},
		{id: cmdRunCopyError, label: "Copy the error", short: "copy", action: actCopyError, places: places(inDetail)},
		{id: cmdRunDebug, label: "Show or hide debug details", short: "show", action: actToggleDebug, places: places(inDetail)},
	}
}

func issueCommands() []command {
	return []command{
		{
			id: cmdIssueDispatch, label: "Dispatch the issue", short: "dispatch", action: actDispatch, pair: actOpen, places: places(inIssues, inDetail),
			run: func(t commandTarget) tea.Cmd { return t.m.openDispatchWizardForIssue(t.issue) },
		},
		{
			id: cmdIssueRead, label: "Read the full issue", short: "read", action: actExploreIssue, pair: actInfo, places: places(inIssues),
			cli: issueCLI("view"),
			run: func(t commandTarget) tea.Cmd { return t.m.openSelectedIssueDetail() },
		},
		{
			id: cmdIssueSelect, label: "Select, to dispatch several together", short: "select", action: actSelectIssue, places: places(inIssues),
			words: selectWords,
			run: func(t commandTarget) tea.Cmd {
				t.m.toggleCurrentIssueSelection()
				return nil
			},
		},
		{
			id: cmdIssueLink, label: "Open the issue in the browser", short: "open", action: actOpenBrowser, places: places(inIssues, inDetail),
			refuse: refuseIssueLink,
			run:    func(t commandTarget) tea.Cmd { return openExternalURLCmd(strings.TrimSpace(t.issue.URL)) },
		},
		{
			id: cmdIssueClose, label: "Close the dispatch issue", short: "close", action: actClose, places: places(inIssues),
			refuse: refuseIssueClose, cli: issueCLI("close"),
			run: func(t commandTarget) tea.Cmd { return t.m.closeSelectedDispatchIssue() },
		},
		{
			id: cmdProjectOpen, label: "Open the selection", short: "open", action: actOpen, places: places(inWorkspace),
			words: func(commandTarget) (string, string) { return "Open the project", "open" },
			run:   func(t commandTarget) tea.Cmd { return t.m.openProject(t.project.Name) },
		},
		{
			id: cmdProjectInfo, label: "Show details of the selection", short: "details", action: actInfo, places: places(inWorkspace),
			words: func(commandTarget) (string, string) { return "Show project details", "details" },
			cli:   func(t commandTarget) string { return "dispatch project inspect " + cliQuote(t.project.Name) },
			run: func(t commandTarget) tea.Cmd {
				t.m.openProjectInfo(t.project)
				return nil
			},
		},
	}
}

func appAction(action keyAction) func(t commandTarget) tea.Cmd {
	return func(t commandTarget) tea.Cmd {
		_, cmd := t.m.runMainAction(action)
		return cmd
	}
}

func goToTab(tab mainTab) func(t commandTarget) tea.Cmd {
	return func(t commandTarget) tea.Cmd {
		t.m.closeFocusView()
		t.m.activePane = paneMain
		t.m.inbox.focused = false
		return t.m.selectMainTab(tab)
	}
}

func literalCLI(text string) func(commandTarget) string {
	return func(commandTarget) string { return text }
}

func appCommands() []command {
	return []command{
		{id: cmdNewAgent, label: "New agent without an issue", short: "+ new agent", action: actNewAgent, places: places(inAgents, inIssues), refuse: refuseWithoutProject, run: appAction(actNewAgent)},
		{id: cmdNewIssue, label: "New issue", short: "+ new issue", action: actCreateIssue, places: places(inIssues), refuse: refuseNewIssue, run: appAction(actCreateIssue)},
		{id: cmdNeedsYou, label: "Go to the agents that need you", short: "answer", action: actFocusInbox, pair: actInbox, places: places(inWorkspace), refuse: refuseNeedsYou, cli: literalCLI("dispatch run actions"), run: appAction(actInbox)},
		{id: cmdGoAgents, label: "Go to agents", cli: literalCLI("dispatch run ls"), run: goToTab(tabAgents)},
		{id: cmdGoIssues, label: "Go to issues", refuse: refuseWithoutProject, cli: projectIssuesCLI, run: goToTab(tabIssues)},
		{id: cmdGoHistory, label: "Go to history", cli: literalCLI("dispatch run ls --history"), run: goToTab(tabHistory)},
		{id: cmdFilter, label: "Show this project or all projects", short: "all projects", action: actToggleFilter, places: places(inAgents, inHistory), words: filterWords, refuse: refuseFilter, run: appAction(actToggleFilter)},
		{id: cmdPrune, label: "Prune old runs and worktrees", short: "prune", action: actPrune, places: places(inWorkspace), cli: literalCLI("dispatch prune"), run: appAction(actPrune)},
		{id: cmdRefresh, label: "Refresh issues, hosts and runs", short: "retry", action: actRefresh, places: places(inWorkspace), run: appAction(actRefresh)},
		{id: cmdMessages, label: "Message log", short: "details", action: actMessages, places: places(inWorkspace, inDetail), run: appAction(actMessages)},
		{id: cmdSettings, label: "Settings", short: "settings", action: actSettings, places: places(inWorkspace, inDetail), run: appAction(actSettings)},
		{id: cmdAddProject, label: "Add a project", short: "+ add project", action: actAddProject, places: places(inWorkspace), run: appAction(actAddProject)},
		{id: cmdAddHost, label: "Add a host", short: "+ add host", action: actAddHost, places: places(inWorkspace), run: appAction(actAddHost)},
		{id: cmdHelp, label: "All keys", short: "keys", action: actHelp, places: places(inWorkspace), run: appAction(actHelp)},
		{id: cmdPalette, label: "Commands", short: "commands", action: actPalette, places: places(inWorkspace, inNeedsYou, inDetail)},
		{id: cmdQuit, label: "Quit", short: "quit", action: actQuit, places: places(inWorkspace), run: appAction(actQuit)},
	}
}

func moveCommands() []command {
	return []command{
		{id: cmdBack, label: "Go back", short: "back", action: actBack, places: places(inWorkspace, inNeedsYou, inDetail)},
		{id: "move", label: "Move down / up", short: "move", action: actMoveDown, pair: actMoveUp, places: places(inWorkspace)},
		{id: "ends", label: "Jump to the top / bottom", action: actTop, pair: actBottom, places: places(inWorkspace)},
		{id: "focus", label: "Move focus into the main pane", action: actFocusList, places: places(inWorkspace)},
		{id: cmdTabs, label: "Previous / next tab", action: actPrevTab, pair: actNextTab, places: places(inWorkspace)},
		{id: cmdCards, label: "Next / previous card", short: "cards", action: actMoveDown, pair: actMoveUp, places: places(inNeedsYou)},
		{id: cmdScroll, label: "Scroll down / up", short: "scroll", action: actScrollDown, pair: actScrollUp, places: places(inNeedsYou, inDetail)},
		{id: "page", label: "Page down / up", action: actPageDown, pair: actPageUp, places: places(inNeedsYou, inDetail)},
		{id: "scroll_ends", label: "Scroll to the top / bottom", action: actScrollTop, pair: actScrollBottom, places: places(inDetail)},
	}
}

func refuseWithoutProject(t commandTarget) string {
	if t.m.inOverview() {
		return "open a project first"
	}
	return ""
}

func refuseNewIssue(t commandTarget) string {
	proj, ok := t.m.newIssueProject()
	if !ok {
		return "open a project first"
	}
	if len(t.m.creatableIssueSources(proj)) == 0 {
		return "no issue source is ready"
	}
	return ""
}

func refuseNeedsYou(t commandTarget) string {
	if len(t.m.inboxRuns()) == 0 {
		return "no agent is waiting"
	}
	return ""
}

func refuseFilter(t commandTarget) string {
	switch {
	case t.m.inOverview():
		return "all projects are shown"
	case t.m.isIssuesTab(), t.m.hasFocusView():
		return "only in agents and history"
	default:
		return ""
	}
}

func filterWords(t commandTarget) (string, string) {
	if t.m.filterAgentsByProject {
		return "Show all projects", "all projects"
	}
	return "Show this project only", "this project"
}

func projectIssuesCLI(t commandTarget) string {
	proj, ok := t.m.selectedProject()
	if !ok {
		return ""
	}
	return "dispatch issue ls --project " + cliQuote(proj.Name)
}

func issueCLI(verb string) func(t commandTarget) string {
	return func(t commandTarget) string {
		parts := []string{"dispatch issue", verb, cliQuote(t.issue.ID), "--project", cliQuote(t.project.Name)}
		if verb == "view" && t.issue.Source != "" {
			parts = append(parts, "--source", cliQuote(t.issue.Source))
		}
		return strings.Join(parts, " ")
	}
}

func selectWords(t commandTarget) (string, string) {
	if t.m != nil && t.m.isIssueSelected(t.issue) {
		return "Take out of the selection", "unselect"
	}
	return "Select, to dispatch several together", "select"
}

func refuseIssueLink(t commandTarget) string {
	if strings.TrimSpace(t.issue.URL) == "" {
		return "it has no link"
	}
	return ""
}

func refuseIssueClose(t commandTarget) string {
	if issues.IsInternal(t.issue.Source) {
		return ""
	}
	return "close it in " + t.m.sourceDisplayName(t.issue.Source)
}

func boardAction(run model.Run) (model.RunAction, bool) {
	act, ok := run.PendingAction()
	return act, ok && (act.Kind == model.ActionOpenBoard || act.Kind == model.ActionOpenReview)
}

func boardWords(t commandTarget) (string, string) {
	act, ok := boardAction(t.run)
	if !ok || strings.TrimSpace(act.Label) == "" {
		return "Open the board or review", "open board"
	}
	if act.Kind == model.ActionOpenReview {
		return "Open the review", act.Label
	}
	return "Open the board", act.Label
}

func refuseBoard(t commandTarget) string {
	if _, ok := boardAction(t.run); !ok {
		return "it is not waiting on one"
	}
	return ""
}

func boardCLI(t commandTarget) string {
	act, ok := boardAction(t.run)
	if !ok {
		return ""
	}
	return fmt.Sprintf("dispatch run act %s %s", t.run.ID, act.Kind)
}

func approveAction(run model.Run) (model.RunAction, bool) {
	if act, ok := run.Action(model.ActionApprove); ok {
		return act, true
	}
	return run.Action(model.ActionApproveDesign)
}

func approveWords(t commandTarget) (string, string) {
	act, ok := approveAction(t.run)
	switch {
	case !ok:
		return "Approve the prompt or design", "approve"
	case act.Kind == model.ActionApproveDesign:
		return "Approve the design", act.Label
	default:
		return "Approve the prompt", act.Label
	}
}

func refuseApprove(t commandTarget) string {
	if _, ok := approveAction(t.run); !ok {
		return "nothing to approve"
	}
	return ""
}

func refuseDeny(t commandTarget) string {
	if _, ok := t.run.Action(model.ActionDeny); !ok {
		return "nothing to deny"
	}
	return ""
}

func stoppedReason(run model.Run) string {
	switch {
	case run.Status == model.RunQueued:
		return "it has not started yet"
	case run.Status == model.RunProvisioning:
		return "it is still starting"
	case run.Status == model.RunDisconnected:
		return "its host is not answering"
	case run.Status == model.RunParked:
		return "it is suspended"
	case run.Status == model.RunAwaitingMerge:
		return "its agent is closed"
	case run.Status.IsTerminal():
		return "it has ended"
	default:
		return "it has no Rex block"
	}
}

func refuseJump(t commandTarget) string {
	if canFocusRun(t.run) {
		return ""
	}
	return stoppedReason(t.run)
}

func refuseSuspend(t commandTarget) string {
	if runCanSuspend(t.run) {
		return ""
	}
	return stoppedReason(t.run)
}

func refuseResume(t commandTarget) string {
	switch {
	case t.run.Status == model.RunQueued:
		return stoppedReason(t.run)
	case t.run.Status.IsActive():
		return "it is still " + t.run.Status.Label()
	case !t.run.HasWorkspace():
		return "its " + t.run.WorkspaceKind() + " is gone"
	default:
		return ""
	}
}

func closeWords(t commandTarget) (string, string) {
	if t.run.Status.IsTerminal() {
		return "Clean up the " + t.run.WorkspaceKind(), "clean up " + t.run.WorkspaceKind()
	}
	return "Close the run", "close"
}

func refuseClose(t commandTarget) string {
	if t.run.Status.IsTerminal() && !t.run.HasWorkspace() {
		return "nothing is left to clean up"
	}
	return ""
}

func closeCLI(t commandTarget) string {
	if t.run.HasWorkspace() || t.run.Status == model.RunProvisioning {
		return ""
	}
	return "dispatch run close " + t.run.ID
}

func refuseReview(t commandTarget) string {
	switch {
	case !t.run.Status.IsActive(), t.run.Status == model.RunDisconnected:
		return stoppedReason(t.run)
	case t.run.Sandboxed():
		return "its review runs in the sandbox"
	case strings.TrimSpace(t.run.RexBlockID) == "":
		return "it has no Rex block"
	case strings.TrimSpace(t.run.WorktreePath) == "":
		return "it has no worktree"
	default:
		return ""
	}
}

func refuseForward(t commandTarget) string {
	if _, ok := t.run.Action(model.ActionOpenBoard); ok {
		return ""
	}
	if strings.TrimSpace(t.run.RexBlockID) == "" || t.run.Sandboxed() {
		return "nothing to open"
	}
	return ""
}

func forwardCLI(t commandTarget) string {
	if _, ok := t.run.Action(model.ActionOpenBoard); ok || t.run.Sandboxed() || strings.TrimSpace(t.run.RexBlockID) == "" {
		return ""
	}
	return "dispatch run proxy " + t.run.ID
}

func refusePR(t commandTarget) string {
	if strings.TrimSpace(t.run.PRURL) == "" {
		return "it has no pull request"
	}
	return ""
}
