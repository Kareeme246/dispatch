package tui

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/link"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/tools"
)

type serverStanding int

const (
	serverUnknown serverStanding = iota
	serverNotSetUp
	serverCurrent
	serverOlder
	serverDiffers
	serverNewer
	serverNeedsUpdate
	serverConnecting
	serverOffline
)

const (
	serverNewerNote   = "newer than this machine"
	serverRowChrome   = 8
	serverAliasMin    = 8
	serverAliasMax    = 20
	serverNoteMin     = 6
	serverVersionMin  = 4
	serverTextDivider = " · "
)

type serverRow struct {
	alias    string
	version  string
	local    string
	detail   string
	setUp    bool
	ahead    bool
	standing serverStanding
	active   int
	slots    int
}

func describeServer(hc config.HostConfig, live *model.HostMetrics, local string) serverRow {
	row := serverRow{alias: hc.Alias, local: local, setUp: hc.Server}
	if live == nil {
		return row
	}
	row.version, row.detail, row.active, row.slots = live.Version, live.LinkDetail, live.ActiveRuns, live.MaxRuns
	order, known := tools.CompareReleases(row.version, local)
	row.ahead = known && order > 0
	switch live.Link {
	case model.LinkNotSetUp:
		if !hc.Server {
			row.standing = serverNotSetUp
		}
	case string(link.NeedsUpdate):
		row.standing = serverNeedsUpdate
	case string(link.Connecting):
		row.standing = serverConnecting
	case string(link.Offline):
		row.standing = serverOffline
	case string(link.Ready):
		switch {
		case sameVersion(row.version, local):
			row.standing = serverCurrent
		case row.ahead:
			row.standing = serverNewer
		case known && order < 0:
			row.standing = serverOlder
		default:
			row.standing = serverDiffers
		}
	}
	return row
}

func sameVersion(a, b string) bool {
	return strings.TrimPrefix(strings.TrimSpace(a), "v") == strings.TrimPrefix(strings.TrimSpace(b), "v")
}

func (r serverRow) behind() bool {
	return r.standing == serverOlder || r.standing == serverNeedsUpdate && !r.ahead
}

func (r serverRow) stateText() string {
	switch r.standing {
	case serverNotSetUp:
		return model.LinkNotSetUp
	case serverNeedsUpdate:
		return "needs update"
	case serverConnecting:
		return string(link.Connecting)
	case serverOffline:
		return string(link.Offline)
	case serverCurrent, serverOlder, serverDiffers, serverNewer:
		return fmt.Sprintf("ready (%d/%d)", r.active, r.slots)
	default:
		return "state unknown"
	}
}

func (r serverRow) versionText() string {
	if r.standing == serverUnknown || r.standing == serverNotSetUp || r.version == "" {
		return ""
	}
	shown := tools.ShortVersion(r.version)
	drifts := r.standing == serverOlder || r.standing == serverDiffers || r.standing == serverNeedsUpdate
	if drifts && !r.ahead && r.local != "" && !sameVersion(r.version, r.local) {
		return shown + " → " + tools.ShortVersion(r.local)
	}
	return shown
}

func (r serverRow) note() string {
	if r.ahead {
		return serverNewerNote
	}
	return ""
}

func (r serverRow) style(st styles) lipgloss.Style {
	switch r.standing {
	case serverCurrent:
		return st.overlayLine
	case serverOlder, serverConnecting:
		return st.overlayWarn
	case serverNeedsUpdate:
		if r.ahead {
			return st.overlayMuted
		}
		return st.overlayWarn
	case serverOffline:
		return st.overlayErr
	default:
		return st.overlayMuted
	}
}

func (r serverRow) check() checkState {
	switch {
	case r.standing == serverCurrent:
		return checkEnabledState
	case r.behind():
		return checkWarnState
	default:
		return checkDisabledState
	}
}

func joinServerText(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), serverTextDivider)
}

func (r serverRow) fit(budget int) string {
	version, state, note := r.versionText(), r.stateText(), r.note()
	divider := lipgloss.Width(serverTextDivider)
	if note != "" {
		room := budget - lipgloss.Width(joinServerText(version, state)) - divider
		if room < serverNoteMin {
			note = ""
		} else {
			note = truncateText(note, room)
		}
	}
	if version != "" && lipgloss.Width(joinServerText(version, state)) > budget {
		room := budget - lipgloss.Width(state) - divider
		if room < serverVersionMin {
			version = ""
		} else {
			version = truncateText(version, room)
		}
	}
	return truncateText(joinServerText(version, state, note), budget)
}

func serverAliasWidth(rows []serverRow, innerWidth int) int {
	alias, text := 0, 0
	for _, r := range rows {
		alias = maxInt(alias, lipgloss.Width(r.alias))
		text = maxInt(text, lipgloss.Width(joinServerText(r.versionText(), r.stateText())))
	}
	alias = minInt(alias, serverAliasMax)
	return minInt(alias, maxInt(serverAliasMin, innerWidth-serverRowChrome-text))
}

func renderServerRows(st styles, innerWidth int, rows []serverRow, cursor int) []string {
	aliasWidth := serverAliasWidth(rows, innerWidth)
	lines := make([]string, 0, len(rows))
	for i, r := range rows {
		alias := truncateText(r.alias, aliasWidth)
		alias += strings.Repeat(" ", maxInt(0, aliasWidth-lipgloss.Width(alias)))
		text := r.fit(maxInt(1, innerWidth-serverRowChrome-aliasWidth))
		lines = append(lines, renderOverlayCheckRow(st, innerWidth, r.check(), alias, 0, text, r.style(st).Render(text), i == cursor))
	}
	return lines
}
