package tui

import (
	"fmt"
	"image/color"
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
	light := relativeLuminance(bg) > 0.5
	fallback := func(dark, pale string) string {
		if light {
			return pale
		}
		return dark
	}
	blue := normalizeHexColor(p.ANSI[4], fallback("#7e9cd8", "#255a9e"))
	yellow := normalizeHexColor(p.ANSI[3], fallback("#c0a36e", "#7a5c16"))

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
		Green:    normalizeHexColor(p.ANSI[2], fallback("#76946a", "#3a6b34")),
		Teal:     normalizeHexColor(p.ANSI[6], fallback("#7fb4ca", "#266a70")),
		Yellow:   yellow,
		Peach:    normalizeHexColor(p.ANSI[11], yellow),
		Mauve:    normalizeHexColor(p.ANSI[5], fallback("#957fb8", "#6a4b91")),
		Red:      normalizeHexColor(p.ANSI[1], fallback("#c34043", "#a32121")),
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
	keyCap            lipgloss.Style
	keyCapRaised      lipgloss.Style
	screenDim         lipgloss.Style
	overlayPeach      lipgloss.Style
}

func defaultStyles() styles {
	return stylesFromTheme(KanagawaTheme())
}

func stylesFromTheme(t Theme) styles {
	panelBg := lipgloss.Color(t.PanelBg)
	surface0 := lipgloss.Color(t.Surface0)
	surface1 := lipgloss.Color(t.Surface1)
	readOn := func(colour, background string) color.Color {
		return lipgloss.Color(readableForeground(colour, t.Text, background))
	}
	accent := readOn(t.Accent, t.PanelBg)
	text := readOn(t.Text, t.PanelBg)
	subtext := readOn(t.Subtext0, t.PanelBg)
	overlay1 := readOn(t.Overlay1, t.PanelBg)
	overlay0 := readOn(t.Overlay0, t.PanelBg)
	green := readOn(t.Green, t.PanelBg)
	teal := readOn(t.Teal, t.PanelBg)
	yellow := readOn(t.Yellow, t.PanelBg)
	peach := readOn(t.Peach, t.PanelBg)
	mauve := readOn(t.Mauve, t.PanelBg)
	red := readOn(t.Red, t.PanelBg)

	surfaceText := readOn(t.Text, t.Surface0)
	surfaceSubtext := readOn(t.Subtext0, t.Surface0)
	surfaceAccent := readOn(t.Accent, t.Surface0)
	surfaceOverlay0 := readOn(t.Overlay0, t.Surface0)
	surfaceOverlay1 := readOn(t.Overlay1, t.Surface0)
	surfaceGreen := readOn(t.Green, t.Surface0)
	surfaceTeal := readOn(t.Teal, t.Surface0)
	surfaceMauve := readOn(t.Mauve, t.Surface0)
	surfaceRed := readOn(t.Red, t.Surface0)
	onAccent := readOn(t.PanelBg, t.Accent)
	surface1Text := readOn(t.Text, t.Surface1)
	surface1Accent := readOn(t.Accent, t.Surface1)
	surface2 := mixHexColor(t.Surface1, t.Text, 0.22)

	overlayInput := textinput.Styles{
		Focused: textinput.StyleState{
			Text:        lipgloss.NewStyle().Foreground(surfaceText).Background(surface0),
			Placeholder: lipgloss.NewStyle().Foreground(surfaceOverlay0).Background(surface0),
			Suggestion:  lipgloss.NewStyle().Foreground(surfaceOverlay1).Background(surface0),
			Prompt:      lipgloss.NewStyle().Foreground(surfaceAccent).Background(surface0),
		},
		Blurred: textinput.StyleState{
			Text:        lipgloss.NewStyle().Foreground(surfaceSubtext).Background(surface0),
			Placeholder: lipgloss.NewStyle().Foreground(surfaceOverlay0).Background(surface0),
			Suggestion:  lipgloss.NewStyle().Foreground(surfaceOverlay0).Background(surface0),
			Prompt:      lipgloss.NewStyle().Foreground(surfaceOverlay0).Background(surface0),
		},
		Cursor: textinput.CursorStyle{
			Color: accent,
			Shape: tea.CursorBar,
			Blink: true,
		},
	}

	overlayTextarea := textarea.Styles{
		Focused: textarea.StyleState{
			Base:        lipgloss.NewStyle().Background(surface0).Foreground(surfaceText),
			Text:        lipgloss.NewStyle().Background(surface0).Foreground(surfaceText),
			CursorLine:  lipgloss.NewStyle().Background(surface0).Foreground(surfaceText),
			Placeholder: lipgloss.NewStyle().Background(surface0).Foreground(surfaceOverlay0),
			EndOfBuffer: lipgloss.NewStyle().Background(surface0).Foreground(surface0),
			Prompt:      lipgloss.NewStyle().Background(surface0).Foreground(surfaceAccent),
		},
		Blurred: textarea.StyleState{
			Base:        lipgloss.NewStyle().Background(surface0).Foreground(surfaceSubtext),
			Text:        lipgloss.NewStyle().Background(surface0).Foreground(surfaceSubtext),
			CursorLine:  lipgloss.NewStyle().Background(surface0).Foreground(surfaceSubtext),
			Placeholder: lipgloss.NewStyle().Background(surface0).Foreground(surfaceOverlay0),
			EndOfBuffer: lipgloss.NewStyle().Background(surface0).Foreground(surface0),
			Prompt:      lipgloss.NewStyle().Background(surface0).Foreground(surfaceOverlay0),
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
			Foreground(lipgloss.Color(t.Accent)),
		sectionLabel: lipgloss.NewStyle().
			Bold(true).
			Foreground(accent),
		syncTag: lipgloss.NewStyle().
			Foreground(overlay0),
		selectionPill: lipgloss.NewStyle().
			Background(surface0).
			Foreground(surfaceAccent).
			Bold(true).
			Padding(0, 1),
		rowNormal: lipgloss.NewStyle().
			Foreground(text),
		rowSelected: lipgloss.NewStyle().
			Background(surface1).
			Foreground(surface1Text).
			Bold(true),
		rowMuted: lipgloss.NewStyle().
			Foreground(overlay1),
		rowAdd: lipgloss.NewStyle().
			Foreground(accent),
		rowAddSelected: lipgloss.NewStyle().
			Background(surface1).
			Foreground(surface1Accent).
			Bold(true),
		tabActive: lipgloss.NewStyle().
			Bold(true).
			Foreground(onAccent).
			Background(lipgloss.Color(t.Accent)).
			Padding(0, 1),
		tabActiveDim: lipgloss.NewStyle().
			Bold(true).
			Foreground(surfaceText).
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
			Foreground(surfaceGreen).
			Bold(true).
			Padding(0, 1),
		toastErrPill: lipgloss.NewStyle().
			Background(surface0).
			Foreground(surfaceRed).
			Bold(true).
			Padding(0, 1),
		toastCLIPill: lipgloss.NewStyle().
			Background(surface0).
			Foreground(surfaceTeal).
			Padding(0, 1),
		overlayBox: lipgloss.NewStyle().
			Border(lipgloss.NormalBorder()).
			BorderForeground(lipgloss.Color(t.Accent)).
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
			Foreground(onAccent).
			Background(lipgloss.Color(t.Accent)),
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
			Foreground(surface1Accent).
			Background(surface1),
		overlayBtnPrim: lipgloss.NewStyle().
			Bold(true).
			Foreground(onAccent).
			Background(lipgloss.Color(t.Accent)),
		overlayBtnSec: lipgloss.NewStyle().
			Bold(true).
			Foreground(surfaceText).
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
			Foreground(surfaceText).
			Padding(0, 1),
		fieldBlurred: lipgloss.NewStyle().
			Background(surface0).
			Foreground(surfaceSubtext).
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
			Foreground(surfaceMauve).
			Bold(true).
			Padding(0, 1),
		detailProjectPill: lipgloss.NewStyle().
			Background(surface0).
			Foreground(surfaceSubtext).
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
		keyCap: lipgloss.NewStyle().
			Bold(true).
			Foreground(surface1Text).
			Background(surface1).
			Padding(0, 1),
		keyCapRaised: lipgloss.NewStyle().
			Bold(true).
			Foreground(readOn(t.Text, surface2)).
			Background(lipgloss.Color(surface2)).
			Padding(0, 1),
		overlayPeach: lipgloss.NewStyle().
			Bold(true).
			Background(panelBg).
			Foreground(peach),
		screenDim: lipgloss.NewStyle().
			Foreground(lipgloss.Color(mixHexColor(t.PanelBg, t.Overlay0, 0.7))),
	}
}

func (s styles) bareInputStyles() textinput.Styles {
	bare := s.inputStyles
	bare.Focused = textinput.StyleState{Text: s.overlayLine, Placeholder: s.overlayDim, Suggestion: s.overlayDim, Prompt: s.overlayLine}
	bare.Blurred = bare.Focused
	return bare
}

func (s styles) paneInputBar(focused bool) lipgloss.Style {
	if focused {
		return lipgloss.NewStyle().Foreground(lipgloss.Color(s.readable(s.theme.Accent, s.theme.PanelBg))).Bold(true)
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(s.readable(s.theme.Overlay0, s.theme.PanelBg)))
}

func (s styles) statusStyle(status model.RunStatus) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(lipgloss.Color(s.readable(s.statusColorHex(status), s.theme.PanelBg)))
}

func (s styles) detailStatusBadge(status model.RunStatus) lipgloss.Style {
	return lipgloss.NewStyle().
		Background(lipgloss.Color(s.theme.Surface0)).
		Foreground(lipgloss.Color(s.readable(s.statusColorHex(status), s.theme.Surface0))).
		Bold(true).
		Padding(0, 1)
}

func (s styles) prStateStyle(state string) lipgloss.Style {
	colour := s.theme.Overlay1
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "merged":
		colour = s.theme.Green
	case "open":
		colour = s.theme.Teal
	case "closed":
		colour = s.theme.Red
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(s.readable(colour, s.theme.PanelBg))).Bold(true)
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
	onPanel := func(colour string) *string {
		resolved := s.readable(colour, s.theme.PanelBg)
		return &resolved
	}
	codeColour := s.readable(s.theme.Peach, s.theme.Surface0)
	cfg.Document.Color = onPanel(s.theme.Subtext0)
	cfg.Heading.Color = onPanel(s.theme.Accent)
	cfg.H1.Color = onPanel(s.theme.Text)
	cfg.H1.BackgroundColor = nil
	cfg.H2.Color = onPanel(s.theme.Accent)
	cfg.H3.Color = onPanel(s.theme.Teal)
	cfg.Code.Color = &codeColour
	cfg.Code.BackgroundColor = &s.theme.Surface0
	cfg.Link.Color = onPanel(s.theme.Accent)
	cfg.LinkText.Color = onPanel(s.theme.Accent)
	cfg.BlockQuote.Color = onPanel(s.theme.Overlay1)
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

func runStatusGlyphParts(st styles, run model.Run, spinnerView string) (string, lipgloss.Style) {
	if run.WasInterrupted() {
		return "⚠", st.statusStyle(model.RunFailed)
	}
	return statusGlyph(run.Status, spinnerView), st.statusStyle(run.Status)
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

func formatPRBadge(number int, state string) string {
	label := fmt.Sprintf("PR #%d", number)
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "":
		return label
	case "merged":
		return label + " ✓ merged"
	case "open":
		return label + " open"
	case "closed":
		return label + " closed"
	default:
		return label + " " + strings.ToLower(strings.TrimSpace(state))
	}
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
	case "free", "ok", "healthy", "ready":
		return st.hostFree
	case "busy", "moderate", "warn", "connecting", "needs-update":
		return st.hostBusy
	case "saturated", "critical", "unreachable", "offline":
		return st.hostSaturated
	default:
		return st.hostUnknown
	}
}
