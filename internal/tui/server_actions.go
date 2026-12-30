package tui

import (
	"fmt"
	"os"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/tools"
)

const (
	serverVerbUpdate = "update"
	serverVerbSetup  = "setup"
)

type serverActions struct {
	cfg      *config.Config
	launcher serverLauncher
	hosts    func() []model.HostMetrics
	offline  func() bool
	local    func() string

	run     *serverRun
	outcome []serverLine
	report  bool
	scroll  int
}

type serverRun struct {
	verb     string
	alias    string
	version  string
	step     string
	skipped  string
	stopping bool
	job      serverJob
}

type serverEventMsg struct {
	run   *serverRun
	event serverEvent
}

func waitServerCmd(run *serverRun) tea.Cmd {
	job := run.job
	return func() tea.Msg { return serverEventMsg{run: run, event: job.Next()} }
}

func (s *serverActions) remotes() []config.HostConfig {
	if s == nil || s.cfg == nil {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(s.cfg.Hosts), func(h config.HostConfig) bool {
		return strings.TrimSpace(h.Alias) == "" || strings.EqualFold(h.Alias, "local")
	})
}

func (s *serverActions) reload() {
	if s == nil || s.cfg == nil {
		return
	}
	if _, err := os.Stat(s.cfg.ConfigPath()); err != nil {
		return
	}
	if fresh, err := config.Load(s.cfg.BaseDir); err == nil {
		s.cfg.Hosts = fresh.Hosts
	}
}

func (s *serverActions) localVersion() string {
	if s == nil || s.local == nil {
		return ""
	}
	return s.local()
}

func (s *serverActions) rows() []serverRow {
	remotes := s.remotes()
	if len(remotes) == 0 {
		return nil
	}
	var live []model.HostMetrics
	if s.hosts != nil && (s.offline == nil || !s.offline()) {
		live = s.hosts()
	}
	local := s.localVersion()
	rows := make([]serverRow, 0, len(remotes))
	for _, hc := range remotes {
		var state *model.HostMetrics
		if i := slices.IndexFunc(live, func(h model.HostMetrics) bool { return !h.IsLocal && strings.EqualFold(h.Alias, hc.Alias) }); i >= 0 {
			state = &live[i]
		}
		rows = append(rows, describeServer(hc, state, local))
	}
	return rows
}

func (s *serverActions) behind() int {
	n := 0
	for _, r := range s.rows() {
		if r.behind() {
			n++
		}
	}
	return n
}

func (s *serverActions) behindSummary(servers int) string {
	behind := s.behind()
	if behind == 0 {
		return ""
	}
	noun := "servers"
	if servers == 1 {
		noun = "server"
	}
	text := fmt.Sprintf("%d %s · %d behind", servers, noun, behind)
	if local := s.localVersion(); local != "" {
		text += " " + tools.ShortVersion(local)
	}
	return text
}

func (s *serverActions) working() bool {
	return s != nil && s.run != nil && !s.run.stopping
}

func (s *serverActions) newerText(rows []serverRow) string {
	named := make([]string, 0, len(rows))
	for _, r := range rows {
		named = append(named, r.alias+" runs "+tools.ShortVersion(r.version))
	}
	local := ""
	if v := s.localVersion(); v != "" {
		local = " (" + tools.ShortVersion(v) + ")"
	}
	return joinNames(named) + ", newer than this machine" + local
}

func (s *serverActions) updateRefusal(r serverRow) string {
	switch {
	case r.standing == serverNotSetUp:
		return r.alias + " is not set up; press s to set it up"
	case r.standing == serverUnknown:
		return "No live state for " + r.alias + " yet, so it is not updated from here"
	case r.standing == serverConnecting:
		return r.alias + " is still connecting; try again in a moment"
	case r.ahead:
		return s.newerText([]serverRow{r}) + "; update dispatch on this machine instead"
	case r.standing == serverCurrent:
		return r.alias + " already runs " + tools.ShortVersion(r.version)
	}
	return ""
}

func (s *serverActions) setupRefusal(r serverRow) string {
	switch r.standing {
	case serverNotSetUp:
		return ""
	case serverUnknown:
		return "No live state for " + r.alias + " yet, so it is not set up from here"
	default:
		return r.alias + " is already set up; press u to update it"
	}
}

func (s *serverActions) planUpdateAll(rows []serverRow) (skipped []string, refusal serverLine) {
	var targets, newer []serverRow
	var unknown []string
	for _, r := range rows {
		if !r.setUp {
			skipped = append(skipped, r.alias)
			continue
		}
		targets = append(targets, r)
		switch {
		case r.ahead:
			newer = append(newer, r)
		case r.standing == serverUnknown || r.standing == serverConnecting:
			unknown = append(unknown, r.alias)
		}
	}
	switch {
	case len(targets) == 0:
		return skipped, serverLine{"No server is set up yet", serverToneWarn}
	case len(newer) > 0:
		return skipped, serverLine{s.newerText(newer) + ", so nothing was updated; update dispatch on this machine first", serverToneWarn}
	case len(unknown) > 0:
		return skipped, serverLine{"No live state for " + joinNames(unknown) + " yet, so nothing was updated", serverToneWarn}
	case slices.ContainsFunc(targets, func(r serverRow) bool { return r.standing != serverCurrent }):
		return skipped, serverLine{}
	}
	version := tools.ShortVersion(targets[0].version)
	text := "All servers already run " + version
	if len(targets) == 1 {
		text = targets[0].alias + " already runs " + version
	}
	if len(skipped) > 0 {
		text += "; " + leftOutText(skipped)
	}
	return skipped, serverLine{text, serverToneDone}
}

func leftOutText(aliases []string) string {
	verb := "is"
	if len(aliases) > 1 {
		verb = "are"
	}
	return joinNames(aliases) + " " + verb + " not set up"
}

func joinNames(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

func (s *serverActions) say(lines ...serverLine) {
	s.outcome, s.report, s.scroll = lines, false, 0
}

func (s *serverActions) handleKey(key string, cursor int, copyText func(string) tea.Cmd) (bool, tea.Cmd) {
	if s == nil {
		return false, nil
	}
	if s.report {
		switch key {
		case "j", "down":
			s.scroll++
		case "k", "up":
			s.scroll--
		case "esc", "enter":
			s.say()
		}
		return true, nil
	}
	if s.working() {
		if key == "esc" {
			s.run.stopping = true
			s.run.job.Interrupt()
		}
		return true, nil
	}
	if key == "esc" {
		s.say()
		return false, nil
	}
	rows := s.rows()
	alias := ""
	if cursor >= 0 && cursor < len(rows) {
		alias = rows[cursor].alias
	}
	switch key {
	case "U":
	case "u", "s", "y", "enter":
		if alias == "" {
			return false, nil
		}
	default:
		return false, nil
	}
	s.reload()
	rows = s.rows()
	if key == "U" {
		return true, s.updateAll(rows)
	}
	at := slices.IndexFunc(rows, func(r serverRow) bool { return r.alias == alias })
	if at < 0 {
		s.say(serverLine{alias + " is no longer configured", serverToneWarn})
		return true, nil
	}
	row := rows[at]
	if key == "y" {
		return true, s.copyServerCommand(row, copyText)
	}
	if key == "enter" {
		if key = row.buttonKey(); key == "" {
			return true, nil
		}
	}
	verb, refusal := serverVerbUpdate, s.updateRefusal(row)
	if key == "s" {
		verb, refusal = serverVerbSetup, s.setupRefusal(row)
	}
	switch {
	case s.run != nil:
		s.say(stillStopping)
	case refusal != "":
		tone := serverToneDone
		if row.ahead || row.standing != serverCurrent {
			tone = serverToneWarn
		}
		s.say(serverLine{refusal, tone})
	default:
		return true, s.start(verb, row.alias)
	}
	return true, nil
}

var stillStopping = serverLine{"Still stopping the last server action", serverToneWarn}

func (r serverRow) buttonKey() string {
	switch {
	case r.behind():
		return "u"
	case r.standing == serverNotSetUp:
		return "s"
	}
	return ""
}

func (s *serverActions) updateAll(rows []serverRow) tea.Cmd {
	if s.run != nil {
		s.say(stillStopping)
		return nil
	}
	skipped, refusal := s.planUpdateAll(rows)
	if refusal.text != "" {
		s.say(refusal)
		return nil
	}
	cmd := s.start(serverVerbUpdate, "")
	if cmd != nil && len(skipped) > 0 {
		s.run.skipped = leftOutText(skipped)
	}
	return cmd
}

func (s *serverActions) copyServerCommand(r serverRow, copyText func(string) tea.Cmd) tea.Cmd {
	verb := serverVerbUpdate
	if !r.setUp || r.standing == serverNotSetUp {
		verb = serverVerbSetup
	}
	command := "dispatch server " + verb + " " + r.alias
	s.say(serverLine{"Copied: " + command, serverToneDone})
	if copyText == nil {
		copyText = copyToClipboardCmd
	}
	return copyText(command)
}

func (s *serverActions) start(verb, alias string) tea.Cmd {
	target := alias
	if target == "" {
		target = "--all"
	}
	job, err := s.launcher.Launch([]string{"server", verb, target, "--json", "--base-dir", s.cfg.BaseDir})
	if err != nil {
		s.say(serverLine{fmt.Sprintf("Could not start dispatch server %s: %v", verb, err), serverToneErr})
		return nil
	}
	s.run = &serverRun{verb: verb, alias: alias, version: s.localVersion(), job: job}
	s.say()
	return waitServerCmd(s.run)
}

func (s *serverActions) handleEvent(msg serverEventMsg) (bool, tea.Cmd) {
	if s == nil || msg.run == nil || msg.run != s.run {
		return false, nil
	}
	if !msg.event.done {
		s.run.step = msg.event.step
		return false, waitServerCmd(s.run)
	}
	s.run = nil
	s.say(serverOutcome(msg.run, msg.event)...)
	s.reload()
	return true, nil
}

func (s *serverActions) unfinished() string {
	if s == nil || s.run == nil {
		return ""
	}
	target := s.run.alias
	if target == "" {
		target = "--all"
	}
	return fmt.Sprintf("dispatch server %s %s is still running and will finish on its own; check it with: dispatch server ls", s.run.verb, target)
}
