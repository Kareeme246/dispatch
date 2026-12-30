package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/Kareeme246/dispatch/internal/model"
)

const palettePlaceholder = "type a command, issue, agent or project"

type paletteSubject struct {
	runID    string
	issueUID string
	project  string
	card     bool
}

type paletteState struct {
	input    textinput.Model
	subject  paletteSubject
	selected string
	offset   int
	note     string
}

type paletteEntry struct {
	id         string
	group      string
	title      string
	note       string
	shortNotes []string
	hidden     string
	key        string
	refused    string
	cli        string
	run        func() tea.Cmd
	tier       matchTier
	score      int
	titleHits  []int
	noteHits   []int
}

func (m *Model) openPalette() tea.Cmd {
	if m.hasOpenModal() {
		return nil
	}
	m.palette = &paletteState{input: newFormInput(palettePlaceholder, 120, 0), subject: m.paletteSubject()}
	m.palette.selectFirst(m.paletteEntries())
	return m.palette.input.Focus()
}

func (m *Model) paletteSubject() paletteSubject {
	switch {
	case m.runDetail != nil:
		return paletteSubject{runID: m.runDetail.run.ID}
	case m.issueDetail != nil:
		return paletteSubject{issueUID: issueUID(m.issueDetail.issue)}
	case m.projectInfo != nil:
		return paletteSubject{project: m.projectInfo.project.Name}
	case m.traceOpen():
		return paletteSubject{runID: m.trace.selected}
	case m.activePane == paneProjects:
		if m.projectCursor >= 1 && m.projectCursor <= len(m.projects) {
			return paletteSubject{project: m.projects[m.projectCursor-1].Name}
		}
	case m.inboxFocused():
		return paletteSubject{runID: m.inbox.runID, card: true}
	case m.isIssuesTab():
		if m.issueCursor >= 0 && m.issueCursor < len(m.issues) {
			return paletteSubject{issueUID: issueUID(m.issues[m.issueCursor])}
		}
	default:
		if run, ok := m.selectedRun(); ok {
			return paletteSubject{runID: run.ID}
		}
	}
	return paletteSubject{}
}

func (p *paletteState) selectFirst(entries []paletteEntry) {
	p.selected, p.offset = "", 0
	for _, entry := range entries {
		if entry.refused == "" {
			p.selected = entry.id
			return
		}
	}
}

func (p *paletteState) move(entries []paletteEntry, delta int) {
	at := slices.IndexFunc(entries, func(e paletteEntry) bool { return e.id == p.selected })
	if at < 0 {
		p.selectFirst(entries)
		return
	}
	for i := at + delta; i >= 0 && i < len(entries); i += delta {
		if entries[i].refused == "" {
			p.selected = entries[i].id
			return
		}
	}
}

func (m *Model) updatePalette(msg tea.Msg) tea.Cmd {
	p := m.palette
	press, isKey := msg.(tea.KeyPressMsg)
	if isKey {
		key := press.String()
		p.note = ""
		switch {
		case key == "esc" && p.input.Value() != "":
			p.input.SetValue("")
			p.selectFirst(m.paletteEntries())
			return nil
		case key == "esc", key == "ctrl+p", press.Text == "" && m.keys.action(ctxMain, key) == actPalette:
			m.palette = nil
			return nil
		case key == "up", key == "ctrl+k":
			p.move(m.paletteEntries(), -1)
			return nil
		case key == "down", key == "ctrl+j":
			p.move(m.paletteEntries(), 1)
			return nil
		case key == "enter":
			return m.runPaletteEntry()
		}
	}
	before := p.input.Value()
	var cmd tea.Cmd
	p.input, cmd = p.input.Update(msg)
	if p.input.Value() != before {
		p.selectFirst(m.paletteEntries())
	}
	return cmd
}

func (m *Model) runPaletteEntry() tea.Cmd {
	p := m.palette
	entries := m.paletteEntries()
	at := slices.IndexFunc(entries, func(e paletteEntry) bool { return e.id == p.selected })
	switch {
	case len(entries) == 0:
		return nil
	case at < 0:
		p.note = "That is no longer there. Pick another."
		return nil
	case entries[at].refused != "":
		p.note = entries[at].title + ": " + entries[at].refused
		return nil
	}
	m.palette = nil
	return entries[at].run()
}

func (m *Model) paletteEntries() []paletteEntry {
	query := strings.TrimSpace(m.palette.input.Value())
	entries := m.subjectEntries(m.palette.subject)
	if query == "" {
		return slices.Concat(entries, m.waitingEntries(), m.anywhereEntries())
	}
	return rankEntries(slices.Concat(entries, m.anywhereEntries(), m.runEntries(), m.issueEntries(), m.projectEntries()), query)
}

func (m *Model) commandEntryFor(id commandID, t commandTarget, bound, group string) paletteEntry {
	c := commandByID(id)
	title, _ := c.text(t)
	entry := paletteEntry{
		id: strings.TrimSuffix(string(id)+"/"+bound, "/"), group: group, title: title,
		refused: c.refusal(t),
		run:     func() tea.Cmd { return c.run(t) },
	}
	if entry.refused == "" {
		entry.key = m.commandKey(c)
		if c.cli != nil {
			entry.cli = c.cli(t)
		}
	}
	return entry
}

func (m *Model) commandKey(c command) string {
	for _, ctx := range []keyContext{ctxTrace, ctxDetail, ctxInbox, ctxMain} {
		if !m.commandWorksIn(c, ctx) {
			continue
		}
		for _, key := range m.keys.keysFor(ctx, c.action) {
			if gotCtx, got := m.resolveKey(key); gotCtx == ctx && got == c.action {
				return key
			}
		}
	}
	return ""
}

func (m *Model) commandWorksIn(c command, ctx keyContext) bool {
	section := sectionAgents
	switch {
	case m.activePane == paneProjects:
		section = sectionWorkspace
	case m.isIssuesTab():
		section = sectionIssues
	case m.isHistoryTab():
		section = sectionHistory
	}
	selection := strings.Contains(string(c.id), ".")
	return slices.ContainsFunc(c.places, func(place commandPlace) bool {
		return place.ctx == ctx && (ctx != ctxMain || !selection || place.section == section)
	})
}

func (m *Model) subjectEntries(subject paletteSubject) []paletteEntry {
	switch {
	case subject.runID != "":
		return m.runSubjectEntries(subject)
	case subject.issueUID != "":
		return m.issueSubjectEntries(subject.issueUID)
	case subject.project != "":
		proj, ok := m.projectNamed(subject.project)
		if !ok {
			return nil
		}
		t := commandTarget{m: m, project: proj}
		entries := []paletteEntry{m.commandEntryFor(cmdProjectOpen, t, proj.Name, proj.Name)}
		if m.projectInfo == nil {
			entries = append(entries, m.commandEntryFor(cmdProjectInfo, t, proj.Name, proj.Name))
		}
		return entries
	default:
		return nil
	}
}

func (m *Model) runSubjectEntries(subject paletteSubject) []paletteEntry {
	run, ok := m.findRunByID(subject.runID)
	if !ok {
		return nil
	}
	group := strings.TrimSuffix(formatRunIssueBadge(run)+hintSeparator+runTitle(run), hintSeparator)
	first := m.enterCommand(run)
	ids := []commandID{first}
	if subject.card {
		ids = append(ids, cmdRunApprove, cmdRunDeny)
	}
	for _, id := range []commandID{cmdRunJump, cmdRunSuspend, cmdRunClose, cmdRunDetails, cmdRunResume, cmdRunReview, cmdRunForward, cmdRunPR} {
		if id != first && (id != cmdRunDetails || m.runDetail == nil) {
			ids = append(ids, id)
		}
	}
	entries := make([]paletteEntry, 0, len(ids))
	for i, id := range ids {
		entry := m.commandEntryFor(id, m.forRun(run), run.ID, group)
		if i == 0 && entry.refused == "" {
			entry.key = m.liveKey(actOpen)
		}
		entries = append(entries, entry)
	}
	return entries
}

func (m *Model) issueSubjectEntries(uid string) []paletteEntry {
	issue, ok := m.issueByUID(uid)
	if !ok {
		return nil
	}
	group := formatIssueBadge(issue.Source, issue.ID) + hintSeparator + issue.Title
	t := m.forIssue(issue)
	ids := []commandID{cmdIssueDispatch, cmdIssueRead, cmdIssueSelect, cmdIssueLink, cmdIssueClose}
	if m.issueDetail != nil {
		ids = []commandID{cmdIssueDispatch, cmdIssueLink}
	}
	var entries []paletteEntry
	together := m.issueDetail == nil && m.selectedIssueCount() > 0
	if together {
		entries = append(entries, paletteEntry{
			id: "issue.dispatch_selected", group: group, title: fmt.Sprintf("Dispatch the %d selected issues", m.selectedIssueCount()),
			key: m.liveKey(actDispatch), run: m.openDispatchWizardForSelection,
		})
	}
	for _, id := range ids {
		entry := m.commandEntryFor(id, t, uid, group)
		if together && id == cmdIssueDispatch {
			entry.title, entry.key = "Dispatch only this issue", ""
		}
		run := entry.run
		entry.run = func() tea.Cmd {
			m.restoreIssueCursorByID(uid)
			return run()
		}
		entries = append(entries, entry)
	}
	return entries
}

func (m *Model) issueByUID(uid string) (model.Issue, bool) {
	if m.issueDetail != nil && issueUID(m.issueDetail.issue) == uid {
		issue := m.issueDetail.issue
		issue.URL = m.issueDetail.resolvedURL()
		return issue, true
	}
	for _, issue := range m.issues {
		if issueUID(issue) == uid {
			return issue, true
		}
	}
	return model.Issue{}, false
}

func (m *Model) waitingEntries() []paletteEntry {
	now := time.Now()
	proj, inProject := m.selectedProject()
	var entries []paletteEntry
	for _, run := range groupRuns(m.runs, now)[groupNeedsYou] {
		if run.ID == m.palette.subject.runID || inProject && run.Project != proj.Name {
			continue
		}
		reason := waitingLabel(run)
		if reason == "" {
			reason = run.Status.Label()
		}
		entry := m.runEntry(run)
		entry.id, entry.group = "waiting/"+run.ID, agentGroupTitles[groupNeedsYou]
		entry.title = "Answer " + formatRunIssueBadge(run) + ", " + reason
		entry.note, entry.shortNotes = sinceText(run.WaitingSince(), now), nil
		entries = append(entries, entry)
	}
	return entries
}

func (m *Model) anywhereEntries() []paletteEntry {
	const group = "ANYWHERE"
	ids := []commandID{cmdNewAgent, cmdNewIssue}
	tabKeys := make(map[commandID]string)
	tabs := map[mainTab]commandID{tabAgents: cmdGoAgents, tabIssues: cmdGoIssues, tabHistory: cmdGoHistory}
	order := m.mainTabs()
	at := slices.Index(order, m.currentTab())
	if m.activePane == paneMain && at >= 0 {
		tabKeys[tabs[order[(at+len(order)-1)%len(order)]]] = m.liveKey(actPrevTab)
		tabKeys[tabs[order[(at+1)%len(order)]]] = m.liveKey(actNextTab)
	}
	for _, tab := range []mainTab{tabAgents, tabIssues, tabHistory} {
		if tab != m.currentTab() || m.activePane != paneMain || m.hasFocusView() {
			ids = append(ids, tabs[tab])
		}
	}
	if m.activePane == paneMain && m.isHistoryTab() && m.trace == nil {
		ids = append(ids, cmdTrace)
	}
	if !m.inboxFocused() {
		ids = append(ids, cmdNeedsYou)
	}
	ids = append(ids, cmdAddProject, cmdAddHost, cmdPrune, cmdRefresh, cmdMessages, cmdSettings, cmdHelp, cmdQuit)
	entries := make([]paletteEntry, 0, len(ids))
	for _, id := range ids {
		entry := m.commandEntryFor(id, m.app(), "", group)
		if key := tabKeys[id]; key != "" && entry.refused == "" {
			entry.key = key
		}
		entries = append(entries, entry)
	}
	return entries
}

func (m *Model) runEntry(run model.Run) paletteEntry {
	status, host := run.Status.Label(), model.HostDisplayName(run.AssignedHost, m.hosts)
	return paletteEntry{
		id:         "run/" + run.ID,
		title:      formatRunIssueBadge(run) + ", " + runTitle(run),
		note:       joinHints(status, strings.TrimSpace(run.Harness+" "+run.Model), host),
		shortNotes: []string{joinHints(status, run.Harness, host), joinHints(status, host)},
		hidden:     strings.Join([]string{run.ID, run.AssignedHost, run.Project}, " "),
		cli:        "dispatch run inspect " + run.ID,
		run:        func() tea.Cmd { return m.goToRun(run) },
	}
}

func (m *Model) goToRun(run model.Run) tea.Cmd {
	var cmd tea.Cmd
	if !m.runInScope(run) {
		m.closeFocusView()
		cmd = m.openProject(run.Project)
	}
	if group, ok := agentGroupOf(run, time.Now()); ok && group == groupNeedsYou {
		return tea.Batch(cmd, m.openInboxCard(run))
	}
	return tea.Batch(cmd, commandByID(cmdRunDetails).run(m.forRun(run)))
}

func (m *Model) runEntries() []paletteEntry {
	entries := make([]paletteEntry, 0, len(m.runs))
	for _, run := range m.runs {
		entries = append(entries, m.runEntry(run))
	}
	return entries
}

func (m *Model) issueEntries() []paletteEntry {
	if m.inOverview() || m.issuesProject != m.selectedProjectName {
		return nil
	}
	entries := make([]paletteEntry, 0, len(m.issues))
	for _, issue := range m.issues {
		entry := m.commandEntryFor(cmdIssueDispatch, m.forIssue(issue), "found/"+issueUID(issue), "")
		entry.title = "Dispatch " + formatIssueBadge(issue.Source, issue.ID) + ", " + issue.Title
		entry.key, entry.note = "", "issue"
		entries = append(entries, entry)
	}
	return entries
}

func (m *Model) projectEntries() []paletteEntry {
	entries := make([]paletteEntry, 0, len(m.projects))
	for _, proj := range m.projects {
		t := commandTarget{m: m, project: proj}
		entry := m.commandEntryFor(cmdProjectOpen, t, "found/"+proj.Name, "")
		entry.title, entry.key, entry.note = "Open "+proj.Name, "", "project"
		entries = append(entries, entry)
	}
	return entries
}
