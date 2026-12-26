package tui

import (
	"fmt"
	"hash/fnv"
	"math"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	minTextContrast   = 4.5
	chipTint          = 0.22
	rowLabelMaxWidth  = 14
	rowNameMaxWidth   = 12
	maxIssueNameWidth = 40
)

func stylesForConfig(cfg *config.Config) styles {
	st := stylesFromTheme(ResolveTheme(cfg.Theme, cfg.ThemesDir()))
	st.cfg = cfg
	return st
}

func (s styles) labelMetaStyle() bool {
	return s.cfg != nil && s.cfg.UI.IssueMetaStyle == config.IssueMetaLabel
}

type metaPart struct {
	plain  string
	styled string
}

func (p metaPart) width() int { return lipgloss.Width(p.plain) }

func relativeLuminance(hex string) float64 {
	r, g, b, ok := parseHexRGB(hex)
	if !ok {
		return 0
	}
	linear := func(v uint8) float64 {
		c := float64(v) / 255
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*linear(r) + 0.7152*linear(g) + 0.0722*linear(b)
}

func contrastRatio(a, b string) float64 {
	la, lb := relativeLuminance(a), relativeLuminance(b)
	return (math.Max(la, lb) + 0.05) / (math.Min(la, lb) + 0.05)
}

func readableForeground(colour, text, background string) string {
	for step := 0; step < 10; step++ {
		mixed := mixHexColor(colour, text, float64(step)/10)
		if contrastRatio(mixed, background) >= minTextContrast {
			return mixed
		}
	}
	return text
}

func (s styles) readable(colour, background string) string {
	return readableForeground(colour, s.theme.Text, background)
}

func (s styles) tinted(colour string) lipgloss.Style {
	style := lipgloss.NewStyle().Foreground(lipgloss.Color(s.readable(colour, s.theme.PanelBg)))
	if s.tintBackground {
		style = style.Background(lipgloss.Color(s.theme.PanelBg))
	}
	return style
}

func (s styles) metaChip(glyph, text, colour string) metaPart {
	if s.labelMetaStyle() {
		return metaPart{
			plain:  glyph + " " + text,
			styled: s.tinted(colour).Render(glyph + " " + text),
		}
	}
	body := " " + text + " "
	if glyph != "" && glyph != "●" {
		body = " " + glyph + " " + text + " "
	}
	background := mixHexColor(s.theme.PanelBg, colour, chipTint)
	return metaPart{
		plain: body,
		styled: lipgloss.NewStyle().
			Foreground(lipgloss.Color(s.readable(colour, background))).
			Background(lipgloss.Color(background)).
			Render(body),
	}
}

func issueSourceKey(source string) string {
	key := strings.ToLower(strings.TrimSpace(source))
	if key == "" {
		return model.SourceGitHub
	}
	return key
}

func (s styles) sourceMark(source string) (string, string) {
	switch issueSourceKey(source) {
	case model.SourceLinear:
		return "◆", s.theme.Mauve
	case model.SourceGitHub:
		return "◇", s.theme.Subtext0
	case model.SourceDispatch:
		return "◈", s.theme.Teal
	default:
		return "▪", s.theme.Blue
	}
}

func (s styles) issueIDPart(source, id string) metaPart {
	glyph, colour := s.sourceMark(source)
	text := glyph + " " + id
	return metaPart{plain: text, styled: s.tinted(colour).Render(text)}
}

func (s styles) stateMark(issue model.Issue) (string, string) {
	kind := strings.ToLower(strings.TrimSpace(issue.StateType))
	name := strings.ToLower(strings.TrimSpace(issue.State))
	if kind == "" {
		kind = name
	}
	switch kind {
	case "backlog", "triage":
		return "◌", s.theme.Overlay1
	case "unstarted":
		return "○", s.theme.Subtext0
	case "started", "in progress":
		if strings.Contains(name, "review") {
			return "◑", s.theme.Mauve
		}
		return "◐", s.theme.Yellow
	case "completed", "done":
		return "●", s.theme.Green
	case "canceled", "cancelled", "duplicate":
		return "×", s.theme.Overlay1
	case "open":
		return "⊙", s.theme.Green
	case "closed", "merged":
		return "⊘", s.theme.Mauve
	default:
		return "○", s.theme.Subtext0
	}
}

func (s styles) stateGlyphPart(issue model.Issue) metaPart {
	glyph, colour := s.stateMark(issue)
	return metaPart{plain: glyph, styled: s.tinted(colour).Render(glyph)}
}

func (s styles) statePart(issue model.Issue) metaPart {
	name := strings.TrimSpace(issue.State)
	if name == "" {
		return metaPart{}
	}
	glyph, colour := s.stateMark(issue)
	return s.metaChip(glyph, name, colour)
}

func (s styles) priorityPart(issue model.Issue) metaPart {
	var glyph, name, colour string
	switch issue.Priority {
	case 1:
		glyph, name, colour = "⚠", "Urgent", s.theme.Red
	case 2:
		glyph, name, colour = "▮▮▮", "High", s.theme.Peach
	case 3:
		glyph, name, colour = "▮▮▯", "Medium", s.theme.Yellow
	case 4:
		glyph, name, colour = "▮▯▯", "Low", s.theme.Overlay1
	default:
		return metaPart{}
	}
	if issue.PriorityLabel != "" {
		name = issue.PriorityLabel
	}
	return s.metaChip(glyph, name, colour)
}

func (s styles) labelColour(issue model.Issue, label string) string {
	if colour := issue.LabelColors[label]; colour != "" {
		return colour
	}
	fallback := []string{s.theme.Accent, s.theme.Green, s.theme.Teal, s.theme.Yellow, s.theme.Peach, s.theme.Mauve, s.theme.Blue, s.theme.Red}
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(label))
	return fallback[int(hash.Sum32()%uint32(len(fallback)))]
}

func (s styles) labelPart(issue model.Issue, label string, maxWidth int) metaPart {
	return s.metaChip("●", truncateText(label, maxWidth), s.labelColour(issue, label))
}

func (s styles) rowLabelPart(issue model.Issue) metaPart {
	if len(issue.Labels) == 0 {
		return metaPart{}
	}
	part := s.labelPart(issue, issue.Labels[0], rowLabelMaxWidth)
	if extra := len(issue.Labels) - 1; extra > 0 {
		more := fmt.Sprintf(" +%d", extra)
		part.plain += more
		part.styled += s.rowMuted.Render(more)
	}
	return part
}

func (s styles) assigneePart(name string, maxWidth int) metaPart {
	if name == "" {
		return metaPart{}
	}
	name = truncateText(strings.TrimPrefix(name, "@"), maxWidth)
	return metaPart{
		plain:  "◉ " + name,
		styled: s.tinted(s.theme.Teal).Render("◉") + s.rowNormal.Render(" "+name),
	}
}

func knowsAssignee(issue model.Issue) bool {
	if issue.Assignee != "" {
		return true
	}
	source := issueSourceKey(issue.Source)
	return issue.StateType != "" && (source == model.SourceLinear || source == model.SourceGitHub)
}

func (s styles) assigneeOrNonePart(issue model.Issue) metaPart {
	if issue.Assignee != "" {
		return s.assigneePart(issue.Assignee, maxIssueNameWidth)
	}
	if !knowsAssignee(issue) {
		return metaPart{}
	}
	return metaPart{plain: "○ unassigned", styled: s.rowMuted.Render("○ unassigned")}
}
