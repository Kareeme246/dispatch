package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2/ansi"
	glamourstyles "charm.land/glamour/v2/styles"
	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
	xansi "github.com/charmbracelet/x/ansi"
)

type TerminalPalette struct {
	Background  string
	Foreground  string
	SelectionBg string
	SelectionFg string
	CursorColor string
	ANSI        [16]string
}

type Theme struct {
	Name     string
	PanelBg  string
	Surface0 string
	Surface1 string
	Accent   string
	Text     string
	Subtext0 string
	Overlay1 string
	Overlay0 string
	Green    string
	Teal     string
	Yellow   string
	Peach    string
	Mauve    string
	Red      string
	Blue     string
}

func KanagawaPalette() TerminalPalette {
	return TerminalPalette{
		Background:  "#1f1f28",
		Foreground:  "#dcd7ba",
		SelectionBg: "#363646",
		SelectionFg: "#dcd7ba",
		CursorColor: "#c8c093",
		ANSI: [16]string{
			"#2a2a37",
			"#c34043",
			"#76946a",
			"#c0a36e",
			"#7e9cd8",
			"#957fb8",
			"#7fb4ca",
			"#c8c3aa",
			"#727169",
			"#e82424",
			"#98bb6c",
			"#ffa066",
			"#7fb4ca",
			"#938aa9",
			"#7aa89f",
			"#dcd7ba",
		},
	}
}

func FromTerminalPalette(name string, p TerminalPalette) Theme {
	bg := normalizeHexColor(p.Background, "#1f1f28")
	fg := normalizeHexColor(p.Foreground, "#dcd7ba")
	surface0 := normalizeHexColor(p.ANSI[0], "")
	if surface0 == "" || strings.EqualFold(surface0, bg) {
		surface0 = mixHexColor(bg, fg, 0.08)
	}
	surface1 := normalizeHexColor(p.SelectionBg, "")
	if surface1 == "" || strings.EqualFold(surface1, bg) {
		surface1 = mixHexColor(bg, fg, 0.16)
	}
	subtext0 := normalizeHexColor(p.ANSI[7], mixHexColor(fg, bg, 0.12))
	overlay0 := normalizeHexColor(p.ANSI[8], mixHexColor(bg, fg, 0.45))
	overlay1 := mixHexColor(overlay0, subtext0, 0.25)
	blue := normalizeHexColor(p.ANSI[4], "#7e9cd8")
	yellow := normalizeHexColor(p.ANSI[3], "#c0a36e")

	return Theme{
		Name:     strings.ToLower(strings.TrimSpace(name)),
		PanelBg:  bg,
		Surface0: surface0,
		Surface1: surface1,
		Accent:   blue,
		Text:     fg,
		Subtext0: subtext0,
		Overlay1: overlay1,
		Overlay0: overlay0,
		Green:    normalizeHexColor(p.ANSI[2], "#76946a"),
		Teal:     normalizeHexColor(p.ANSI[6], "#7fb4ca"),
		Yellow:   yellow,
		Peach:    normalizeHexColor(p.ANSI[11], yellow),
		Mauve:    normalizeHexColor(p.ANSI[5], "#957fb8"),
		Red:      normalizeHexColor(p.ANSI[1], "#c34043"),
		Blue:     blue,
	}
}

func KanagawaTheme() Theme {
	return FromTerminalPalette("kanagawa", KanagawaPalette())
}

func ParseGhosttyTheme(src string) (TerminalPalette, error) {
	var p TerminalPalette
	found := 0
	for _, rawLine := range strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = strings.TrimSpace(val)
		switch key {
		case "background":
			if hex := normalizeHexColor(val, ""); hex != "" {
				p.Background = hex
				found++
			}
		case "foreground":
			if hex := normalizeHexColor(val, ""); hex != "" {
				p.Foreground = hex
				found++
			}
		case "selection-background", "selection_background":
			if hex := normalizeHexColor(val, ""); hex != "" {
				p.SelectionBg = hex
			}
		case "selection-foreground", "selection_foreground":
			if hex := normalizeHexColor(val, ""); hex != "" {
				p.SelectionFg = hex
			}
		case "cursor-color", "cursor_color":
			if hex := normalizeHexColor(val, ""); hex != "" {
				p.CursorColor = hex
			}
		case "palette":
			idxStr, colorStr, hasEq := strings.Cut(val, "=")
			if !hasEq {
				continue
			}
			idx, err := strconv.Atoi(strings.TrimSpace(idxStr))
			if err != nil || idx < 0 || idx >= 16 {
				continue
			}
			if hex := normalizeHexColor(colorStr, ""); hex != "" {
				p.ANSI[idx] = hex
				found++
			}
		}
	}
	if found == 0 {
		return TerminalPalette{}, fmt.Errorf("no valid theme colors found")
	}
	return p, nil
}

func ResolveTheme(name string, themesDir string) Theme {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || strings.EqualFold(trimmed, "kanagawa") {
		return KanagawaTheme()
	}
	if strings.TrimSpace(themesDir) != "" && !strings.ContainsAny(trimmed, "/\\") && trimmed != "." && trimmed != ".." {
		for _, candidate := range []string{
			filepath.Join(themesDir, trimmed),
			filepath.Join(themesDir, trimmed+".theme"),
			filepath.Join(themesDir, trimmed+".conf"),
		} {
			data, err := os.ReadFile(candidate)
			if err != nil {
				continue
			}
			if pal, perr := ParseGhosttyTheme(string(data)); perr == nil {
				return FromTerminalPalette(trimmed, pal)
			}
		}
	}
	return KanagawaTheme()
}

func normalizeHexColor(raw string, fallback string) string {
	s := strings.TrimSpace(strings.Trim(raw, `"'`))
	s = strings.TrimPrefix(s, "#")
	if len(s) != 6 {
		return fallback
	}
	if _, err := strconv.ParseUint(s, 16, 32); err != nil {
		return fallback
	}
	return "#" + strings.ToLower(s)
}

func mixHexColor(a string, b string, t float64) string {
	ar, ag, ab, okA := parseHexRGB(a)
	br, bg, bb, okB := parseHexRGB(b)
	if !okA || !okB {
		return a
	}
	r := uint8(float64(ar) + (float64(br)-float64(ar))*t)
	g := uint8(float64(ag) + (float64(bg)-float64(ag))*t)
	bl := uint8(float64(ab) + (float64(bb)-float64(ab))*t)
	return fmt.Sprintf("#%02x%02x%02x", r, g, bl)
}

func parseHexRGB(hex string) (uint8, uint8, uint8, bool) {
	s := strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if len(s) != 6 {
		return 0, 0, 0, false
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}
	return uint8(v >> 16), uint8((v >> 8) & 0xff), uint8(v & 0xff), true
}

const paneGutter = 1

type styles struct {
	theme             Theme
	cfg               *config.Config
	tintBackground    bool
	paneTitleAct      lipgloss.Style
	paneTitleInact    lipgloss.Style
	dividerMuted      lipgloss.Style
	dividerActive     lipgloss.Style
	sectionLabel      lipgloss.Style
	syncTag           lipgloss.Style
	selectionPill     lipgloss.Style
	rowNormal         lipgloss.Style
	rowSelected       lipgloss.Style
	rowMuted          lipgloss.Style
	rowAdd            lipgloss.Style
	rowAddSelected    lipgloss.Style
	tabActive         lipgloss.Style
	tabActiveDim      lipgloss.Style
	tabInactive       lipgloss.Style
	badgeIssue        lipgloss.Style
	badgePriority     lipgloss.Style
	badgeP0           lipgloss.Style
	badgeP1           lipgloss.Style
	hostFree          lipgloss.Style
	hostBusy          lipgloss.Style
	hostSaturated     lipgloss.Style
	hostUnknown       lipgloss.Style
	previewTitle      lipgloss.Style
	previewMeta       lipgloss.Style
	previewBody       lipgloss.Style
	footerKeys        lipgloss.Style
	toastInfo         lipgloss.Style
	toastErr          lipgloss.Style
	toastCLI          lipgloss.Style
	toastInfoPill     lipgloss.Style
	toastErrPill      lipgloss.Style
	toastCLIPill      lipgloss.Style
	overlayBox        lipgloss.Style
	overlayToast      string
	overlayToastErr   bool
	overlayLine       lipgloss.Style
	overlayTitle      lipgloss.Style
	overlaySubtitle   lipgloss.Style
	overlayErr        lipgloss.Style
	overlayHint       lipgloss.Style
	overlayTabAct     lipgloss.Style
	overlayTabInact   lipgloss.Style
	overlayTabBadge   lipgloss.Style
	overlayRule       lipgloss.Style
	overlaySection    lipgloss.Style
	overlayRowSel     lipgloss.Style
	overlayBtnPrim    lipgloss.Style
	overlayBtnSec     lipgloss.Style
	overlayMuted      lipgloss.Style
	overlayDone       lipgloss.Style
	overlayWarn       lipgloss.Style
	overlayAuto       lipgloss.Style
	overlayDim        lipgloss.Style
	fieldFocused      lipgloss.Style
	fieldBlurred      lipgloss.Style
	fieldBarActive    lipgloss.Style
	fieldBarInactive  lipgloss.Style
	linkStyle         lipgloss.Style
	stepDone          lipgloss.Style
	stepCurrent       lipgloss.Style
	stepPending       lipgloss.Style
	checkEnabled      lipgloss.Style
	checkDisabled     lipgloss.Style
	badgeGit          lipgloss.Style
	badgeAuto         lipgloss.Style
	badgeWarn         lipgloss.Style
	detailLabel       lipgloss.Style
	detailValue       lipgloss.Style
	detailIssuePill   lipgloss.Style
	detailProjectPill lipgloss.Style
	detailAccentVal   lipgloss.Style
	detailTag         lipgloss.Style
	detailMutedVal    lipgloss.Style
	detailDebugLabel  lipgloss.Style
	detailDebugValue  lipgloss.Style
	detailErrBoxBar   lipgloss.Style
	detailWarnBoxBar  lipgloss.Style
	detailTailLine    lipgloss.Style
	daemonOfflineTag  lipgloss.Style
	errorLine         lipgloss.Style
	inputStyles       textinput.Styles
	paneInputStyles   textinput.Styles
	textareaStyles    textarea.Styles
}

func defaultStyles() styles {
	return stylesFromTheme(KanagawaTheme())
}

func stylesFromTheme(t Theme) styles {
	panelBg := lipgloss.Color(t.PanelBg)
	surface0 := lipgloss.Color(t.Surface0)
	surface1 := lipgloss.Color(t.Surface1)
	accent := lipgloss.Color(t.Accent)
	text := lipgloss.Color(t.Text)
	subtext := lipgloss.Color(t.Subtext0)
	overlay1 := lipgloss.Color(t.Overlay1)
	overlay0 := lipgloss.Color(t.Overlay0)
	green := lipgloss.Color(t.Green)
	teal := lipgloss.Color(t.Teal)
	yellow := lipgloss.Color(t.Yellow)
	peach := lipgloss.Color(t.Peach)
	mauve := lipgloss.Color(t.Mauve)
	red := lipgloss.Color(t.Red)

	overlayInput := textinput.Styles{
		Focused: textinput.StyleState{
			Text:        lipgloss.NewStyle().Foreground(text).Background(surface0),
			Placeholder: lipgloss.NewStyle().Foreground(overlay0).Background(surface0),
			Suggestion:  lipgloss.NewStyle().Foreground(overlay1).Background(surface0),
			Prompt:      lipgloss.NewStyle().Foreground(accent).Background(surface0),
		},
		Blurred: textinput.StyleState{
			Text:        lipgloss.NewStyle().Foreground(subtext).Background(surface0),
			Placeholder: lipgloss.NewStyle().Foreground(overlay0).Background(surface0),
			Suggestion:  lipgloss.NewStyle().Foreground(overlay0).Background(surface0),
			Prompt:      lipgloss.NewStyle().Foreground(overlay0).Background(surface0),
		},
		Cursor: textinput.CursorStyle{
			Color: accent,
			Shape: tea.CursorBar,
			Blink: true,
		},
	}

	overlayTextarea := textarea.Styles{
		Focused: textarea.StyleState{
			Base:        lipgloss.NewStyle().Background(surface0).Foreground(text),
			Text:        lipgloss.NewStyle().Background(surface0).Foreground(text),
			CursorLine:  lipgloss.NewStyle().Background(surface0).Foreground(text),
			Placeholder: lipgloss.NewStyle().Background(surface0).Foreground(overlay0),
			EndOfBuffer: lipgloss.NewStyle().Background(surface0).Foreground(surface0),
			Prompt:      lipgloss.NewStyle().Background(surface0).Foreground(accent),
		},
		Blurred: textarea.StyleState{
			Base:        lipgloss.NewStyle().Background(surface0).Foreground(subtext),
			Text:        lipgloss.NewStyle().Background(surface0).Foreground(subtext),
			CursorLine:  lipgloss.NewStyle().Background(surface0).Foreground(subtext),
			Placeholder: lipgloss.NewStyle().Background(surface0).Foreground(overlay0),
			EndOfBuffer: lipgloss.NewStyle().Background(surface0).Foreground(surface0),
			Prompt:      lipgloss.NewStyle().Background(surface0).Foreground(overlay0),
		},
		Cursor: textarea.CursorStyle{
			Color: accent,
			Shape: tea.CursorBar,
			Blink: true,
		},
	}

	return styles{
		theme: t,
		paneTitleAct: lipgloss.NewStyle().
			Bold(true).
			Foreground(accent),
		paneTitleInact: lipgloss.NewStyle().
			Bold(true).
			Foreground(overlay1),
		dividerMuted: lipgloss.NewStyle().
			Foreground(surface0),
		dividerActive: lipgloss.NewStyle().
			Foreground(accent),
		sectionLabel: lipgloss.NewStyle().
			Bold(true).
			Foreground(accent),
		syncTag: lipgloss.NewStyle().
			Foreground(overlay0),
		selectionPill: lipgloss.NewStyle().
			Background(surface0).
			Foreground(accent).
			Bold(true).
			Padding(0, 1),
		rowNormal: lipgloss.NewStyle().
			Foreground(text),
		rowSelected: lipgloss.NewStyle().
			Background(surface1).
			Foreground(text).
			Bold(true),
		rowMuted: lipgloss.NewStyle().
			Foreground(overlay1),
		rowAdd: lipgloss.NewStyle().
			Foreground(accent),
		rowAddSelected: lipgloss.NewStyle().
			Background(surface1).
			Foreground(accent).
			Bold(true),
		tabActive: lipgloss.NewStyle().
			Bold(true).
			Foreground(panelBg).
			Background(accent).
			Padding(0, 1),
		tabActiveDim: lipgloss.NewStyle().
			Bold(true).
			Foreground(text).
			Background(surface0).
			Padding(0, 1),
		tabInactive: lipgloss.NewStyle().
			Foreground(overlay1).
			Padding(0, 1),
		badgeIssue: lipgloss.NewStyle().
			Foreground(mauve).
			Bold(true),
		badgePriority: lipgloss.NewStyle().
			Foreground(yellow).
			Bold(true),
		badgeP0: lipgloss.NewStyle().
			Foreground(red).
			Bold(true),
		badgeP1: lipgloss.NewStyle().
			Foreground(peach).
			Bold(true),
		hostFree: lipgloss.NewStyle().
			Foreground(green).
			Bold(true),
		hostBusy: lipgloss.NewStyle().
			Foreground(yellow).
			Bold(true),
		hostSaturated: lipgloss.NewStyle().
			Foreground(red).
			Bold(true),
		hostUnknown: lipgloss.NewStyle().
			Foreground(overlay0),
		previewTitle: lipgloss.NewStyle().
			Bold(true).
			Foreground(text),
		previewMeta: lipgloss.NewStyle().
			Foreground(overlay1),
		previewBody: lipgloss.NewStyle().
			Foreground(subtext),
		footerKeys: lipgloss.NewStyle().
			Foreground(overlay1),
		toastInfo: lipgloss.NewStyle().
			Foreground(green).
			Bold(true),
		toastErr: lipgloss.NewStyle().
			Foreground(red).
			Bold(true),
		toastCLI: lipgloss.NewStyle().
			Foreground(teal),
		toastInfoPill: lipgloss.NewStyle().
			Background(surface0).
			Foreground(green).
			Bold(true).
			Padding(0, 1),
		toastErrPill: lipgloss.NewStyle().
			Background(surface0).
			Foreground(red).
			Bold(true).
			Padding(0, 1),
		toastCLIPill: lipgloss.NewStyle().
			Background(surface0).
			Foreground(teal).
			Padding(0, 1),
		overlayBox: lipgloss.NewStyle().
			Border(lipgloss.NormalBorder()).
			BorderForeground(accent).
			BorderBackground(panelBg).
			Background(panelBg).
			Foreground(text),
		overlayLine: lipgloss.NewStyle().
			Background(panelBg).
			Foreground(text),
		overlayTitle: lipgloss.NewStyle().
			Bold(true).
			Background(panelBg).
			Foreground(text),
		overlaySubtitle: lipgloss.NewStyle().
			Background(panelBg).
			Foreground(overlay1),
		overlayErr: lipgloss.NewStyle().
			Background(panelBg).
			Foreground(red).
			Bold(true),
		overlayHint: lipgloss.NewStyle().
			Background(panelBg).
			Foreground(overlay0),
		overlayTabAct: lipgloss.NewStyle().
			Bold(true).
			Foreground(panelBg).
			Background(accent),
		overlayTabInact: lipgloss.NewStyle().
			Background(panelBg).
			Foreground(overlay1),
		overlayTabBadge: lipgloss.NewStyle().
			Bold(true).
			Background(panelBg).
			Foreground(accent),
		overlayRule: lipgloss.NewStyle().
			Background(panelBg).
			Foreground(surface0),
		overlaySection: lipgloss.NewStyle().
			Bold(true).
			Background(panelBg).
			Foreground(text),
		overlayRowSel: lipgloss.NewStyle().
			Bold(true).
			Foreground(panelBg).
			Background(accent),
		overlayBtnPrim: lipgloss.NewStyle().
			Bold(true).
			Foreground(panelBg).
			Background(accent),
		overlayBtnSec: lipgloss.NewStyle().
			Bold(true).
			Foreground(text).
			Background(surface0),
		overlayMuted: lipgloss.NewStyle().
			Background(panelBg).
			Foreground(overlay1),
		overlayDone: lipgloss.NewStyle().
			Background(panelBg).
			Foreground(green).
			Bold(true),
		overlayWarn: lipgloss.NewStyle().
			Background(panelBg).
			Foreground(yellow),
		overlayAuto: lipgloss.NewStyle().
			Background(panelBg).
			Foreground(teal),
		overlayDim: lipgloss.NewStyle().
			Background(panelBg).
			Foreground(overlay0),
		fieldFocused: lipgloss.NewStyle().
			Background(surface0).
			Foreground(text).
			Padding(0, 1),
		fieldBlurred: lipgloss.NewStyle().
			Background(surface0).
			Foreground(subtext).
			Padding(0, 1),
		fieldBarActive: lipgloss.NewStyle().
			Background(panelBg).
			Foreground(accent).
			Bold(true),
		fieldBarInactive: lipgloss.NewStyle().
			Background(panelBg).
			Foreground(overlay0),
		linkStyle: lipgloss.NewStyle().
			Foreground(accent).
			Underline(true),
		stepDone: lipgloss.NewStyle().
			Foreground(green),
		stepCurrent: lipgloss.NewStyle().
			Foreground(accent).
			Bold(true),
		stepPending: lipgloss.NewStyle().
			Foreground(overlay0),
		checkEnabled: lipgloss.NewStyle().
			Foreground(green).
			Bold(true),
		checkDisabled: lipgloss.NewStyle().
			Foreground(overlay0),
		badgeGit: lipgloss.NewStyle().
			Foreground(green).
			Bold(true),
		badgeAuto: lipgloss.NewStyle().
			Foreground(teal),
		badgeWarn: lipgloss.NewStyle().
			Foreground(yellow),
		detailLabel: lipgloss.NewStyle().
			Foreground(overlay1).
			Bold(true),
		detailValue: lipgloss.NewStyle().
			Foreground(text),
		detailIssuePill: lipgloss.NewStyle().
			Background(surface0).
			Foreground(mauve).
			Bold(true).
			Padding(0, 1),
		detailProjectPill: lipgloss.NewStyle().
			Background(surface0).
			Foreground(subtext).
			Padding(0, 1),
		detailAccentVal: lipgloss.NewStyle().
			Foreground(teal).
			Bold(true),
		detailTag: lipgloss.NewStyle().
			Foreground(peach),
		detailMutedVal: lipgloss.NewStyle().
			Foreground(subtext),
		detailDebugLabel: lipgloss.NewStyle().
			Foreground(overlay0),
		detailDebugValue: lipgloss.NewStyle().
			Foreground(overlay1),
		detailErrBoxBar: lipgloss.NewStyle().
			Foreground(red).
			Bold(true),
		detailWarnBoxBar: lipgloss.NewStyle().
			Foreground(yellow).
			Bold(true),
		detailTailLine: lipgloss.NewStyle().
			Foreground(subtext),
		daemonOfflineTag: lipgloss.NewStyle().
			Foreground(yellow).
			Bold(true),
		errorLine: lipgloss.NewStyle().
			Foreground(red),
		inputStyles:     overlayInput,
		paneInputStyles: overlayInput,
		textareaStyles:  overlayTextarea,
	}
}

func (s styles) paneInputBar(focused bool) lipgloss.Style {
	if focused {
		return lipgloss.NewStyle().Foreground(lipgloss.Color(s.theme.Accent)).Bold(true)
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(s.theme.Overlay0))
}

func (s styles) statusStyle(status model.RunStatus) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(lipgloss.Color(s.statusColorHex(status)))
}

func (s styles) detailStatusBadge(status model.RunStatus) lipgloss.Style {
	return lipgloss.NewStyle().
		Background(lipgloss.Color(s.theme.Surface0)).
		Foreground(lipgloss.Color(s.statusColorHex(status))).
		Bold(true).
		Padding(0, 1)
}

func (s styles) prStateStyle(state string) lipgloss.Style {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "merged":
		return lipgloss.NewStyle().Foreground(lipgloss.Color(s.theme.Green)).Bold(true)
	case "open":
		return lipgloss.NewStyle().Foreground(lipgloss.Color(s.theme.Teal)).Bold(true)
	case "closed":
		return lipgloss.NewStyle().Foreground(lipgloss.Color(s.theme.Red)).Bold(true)
	default:
		return lipgloss.NewStyle().Foreground(lipgloss.Color(s.theme.Overlay1)).Bold(true)
	}
}

func (s styles) statusColorHex(status model.RunStatus) string {
	switch status {
	case model.RunWorking:
		return s.theme.Teal
	case model.RunFinished:
		return s.theme.Blue
	case model.RunBlocked:
		return s.theme.Yellow
	case model.RunDisconnected:
		return s.theme.Yellow
	case model.RunFailed:
		return s.theme.Red
	case model.RunIdle:
		return s.theme.Overlay0
	case model.RunQueued:
		return s.theme.Yellow
	case model.RunProvisioning:
		return s.theme.Mauve
	case model.RunCancelled:
		return s.theme.Overlay0
	case model.RunParked:
		return s.theme.Peach
	case model.RunAwaitingMerge:
		return s.theme.Green
	default:
		return s.theme.Overlay0
	}
}

func (s styles) markdownStyleConfig() ansi.StyleConfig {
	cfg := glamourstyles.DarkStyleConfig
	zero := uint(0)
	cfg.Document.Margin = &zero
	cfg.Document.BlockPrefix = ""
	cfg.Document.BlockSuffix = ""
	cfg.Document.Color = &s.theme.Subtext0
	cfg.Heading.Color = &s.theme.Accent
	cfg.H1.Color = &s.theme.Text
	cfg.H1.BackgroundColor = nil
	cfg.H2.Color = &s.theme.Accent
	cfg.H3.Color = &s.theme.Teal
	cfg.Code.Color = &s.theme.Peach
	cfg.Code.BackgroundColor = &s.theme.Surface0
	cfg.Link.Color = &s.theme.Accent
	cfg.LinkText.Color = &s.theme.Accent
	cfg.BlockQuote.Color = &s.theme.Overlay1
	return cfg
}

func statusColorHex(status model.RunStatus) string {
	return defaultStyles().statusColorHex(status)
}

func renderStatusIcon(status model.RunStatus, spinnerView string) string {
	return renderStatusIconWith(defaultStyles(), status, spinnerView)
}

func statusGlyph(status model.RunStatus, spinnerView string) string {
	switch status {
	case model.RunWorking:
		frame := strings.TrimSpace(spinnerView)
		if frame == "" {
			frame = "⠋"
		}
		return frame
	case model.RunFinished:
		return "✓"
	case model.RunBlocked:
		return "●"
	case model.RunDisconnected:
		return "⊘"
	case model.RunFailed:
		return "✗"
	case model.RunParked:
		return "‖"
	case model.RunAwaitingMerge:
		return "⎇"
	case model.RunIdle:
		return "○"
	case model.RunQueued:
		return "◷"
	case model.RunProvisioning:
		return "◌"
	case model.RunCancelled:
		return "×"
	default:
		return "○"
	}
}

func renderStatusIconWith(st styles, status model.RunStatus, spinnerView string) string {
	return st.statusStyle(status).Render(statusGlyph(status, spinnerView))
}

func renderRunStatusIconWith(st styles, run model.Run, spinnerView string) string {
	if run.WasInterrupted() {
		return st.statusStyle(model.RunFailed).Render("⚠")
	}
	return renderStatusIconWith(st, run.Status, spinnerView)
}

func renderRunStatusBadge(run model.Run, spinnerView string, st styles) string {
	icon := renderRunStatusIconWith(st, run, spinnerView)
	if run.Status == model.RunQueued {
		badge := run.Priority.Badge()
		bStyle := st.badgePriority
		switch run.Priority {
		case model.PriorityCritical:
			bStyle = st.badgeP0
		case model.PriorityHigh:
			bStyle = st.badgeP1
		}
		return icon + " " + bStyle.Render(badge)
	}
	return icon
}

func formatIssueBadge(source string, issueID string) string {
	src := strings.ToLower(strings.TrimSpace(source))
	prefix := src
	switch src {
	case "github", "":
		prefix = "gh"
	case "linear":
		if id := strings.TrimSpace(issueID); id != "" {
			return id
		}
		prefix = "lin"
	case model.SourceDispatch:
		if id := strings.TrimSpace(issueID); id != "" {
			return id
		}
	}
	id := strings.TrimPrefix(strings.TrimSpace(issueID), "#")
	if id == "" {
		return prefix
	}
	return fmt.Sprintf("%s#%s", prefix, id)
}

func truncateText(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	if lipgloss.Width(s) <= maxWidth {
		return s
	}
	if maxWidth == 1 {
		return "…"
	}
	var b strings.Builder
	curW := 0
	targetW := maxWidth - 1
	for rest := s; len(rest) > 0; {
		cluster, _ := xansi.FirstGraphemeCluster(rest, xansi.GraphemeWidth)
		if cluster == "" {
			break
		}
		cw := lipgloss.Width(cluster)
		if curW+cw > targetW {
			break
		}
		b.WriteString(cluster)
		curW += cw
		rest = rest[len(cluster):]
	}
	return b.String() + "…"
}

func wrapText(s string, maxWidth int) []string {
	if maxWidth <= 0 {
		return []string{""}
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	rawLines := strings.Split(s, "\n")
	out := make([]string, 0, len(rawLines))
	for _, raw := range rawLines {
		trimmed := strings.TrimRight(raw, " \t")
		if trimmed == "" {
			out = append(out, "")
			continue
		}
		words := strings.Fields(trimmed)
		if len(words) == 0 {
			out = append(out, "")
			continue
		}
		cur := ""
		curW := 0
		flush := func() {
			if cur != "" {
				out = append(out, cur)
				cur = ""
				curW = 0
			}
		}
		for _, w := range words {
			wW := lipgloss.Width(w)
			if wW > maxWidth {
				flush()
				chunks := wrapLongToken(w, maxWidth)
				for i, chunk := range chunks {
					if i < len(chunks)-1 {
						out = append(out, chunk)
						continue
					}
					cur = chunk
					curW = lipgloss.Width(chunk)
				}
				continue
			}
			if cur == "" {
				cur = w
				curW = wW
				continue
			}
			if curW+1+wW <= maxWidth {
				cur += " " + w
				curW += 1 + wW
			} else {
				flush()
				cur = w
				curW = wW
			}
		}
		flush()
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

func wrapLongToken(token string, maxWidth int) []string {
	var chunks []string
	var b strings.Builder
	curW := 0
	for rest := token; len(rest) > 0; {
		cluster, _ := xansi.FirstGraphemeCluster(rest, xansi.GraphemeWidth)
		if cluster == "" {
			break
		}
		cw := lipgloss.Width(cluster)
		if cw > 0 && curW > 0 && curW+cw > maxWidth {
			chunks = append(chunks, b.String())
			b.Reset()
			curW = 0
		}
		b.WriteString(cluster)
		curW += cw
		rest = rest[len(cluster):]
	}
	if b.Len() > 0 || len(chunks) == 0 {
		chunks = append(chunks, b.String())
	}
	return chunks
}

func providerDisplayName(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "github":
		return "GitHub"
	case "linear":
		return "Linear"
	default:
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			return "Issues"
		}
		return strings.ToUpper(trimmed[:1]) + trimmed[1:]
	}
}

func verdictStyle(verdict string, st styles) lipgloss.Style {
	switch strings.ToLower(strings.TrimSpace(verdict)) {
	case "free", "ok", "healthy":
		return st.hostFree
	case "busy", "moderate", "warn":
		return st.hostBusy
	case "saturated", "critical", "unreachable", "offline":
		return st.hostSaturated
	default:
		return st.hostUnknown
	}
}
