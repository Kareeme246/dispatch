package approval

import (
	"regexp"
	"strconv"
	"strings"
)

const (
	maxQuestionLines  = 4
	maxAgyStatusLines = 4
	maxPiStatusLines  = 4
)

var (
	claudeFooter    = regexp.MustCompile(`^ (\S.* · )?esc to cancel( · .*)?$`)
	claudeApprove   = regexp.MustCompile(`^ [❯ ] 1\. Yes$`)
	claudeOption    = regexp.MustCompile(`^ [❯ ] \d\. \S`)
	claudeOptionRow = regexp.MustCompile(`^ {5,}\S`)
	claudeQuestion  = regexp.MustCompile(`^ Do you want to \S`)
	claudeTopRule   = regexp.MustCompile(`^─{20,}$`)
	claudeSeparator = regexp.MustCompile(`^╌{20,}$`)
	claudeClipped   = regexp.MustCompile(`^ [↑↓] \d+ more lines?`)

	codexFooter    = regexp.MustCompile(`^  Press enter to confirm or esc to cancel$`)
	codexApprove   = regexp.MustCompile(`^[› ] 1\. Yes, proceed \(y\)$`)
	codexOption    = regexp.MustCompile(`^[› ] \d\. \S`)
	codexOptionRow = regexp.MustCompile(`^ {5,}\S`)
	codexHeading   = regexp.MustCompile(`^  Would you like to run the following command\?$`)
	codexClipped   = regexp.MustCompile(`^\s*\[… \d+ lines?\]`)

	agyFooter   = regexp.MustCompile(`^  ↑/↓ Navigate · tab Amend · ctrl\+g edit/expand command$`)
	agyApprove  = regexp.MustCompile(`^[> ] 1\. Yes, run command$`)
	agyOption   = regexp.MustCompile(`^[> ] (\d+)\. \S`)
	agyQuestion = regexp.MustCompile(`^Run this command\?$`)
	agyHeading  = regexp.MustCompile(`^Requesting permission for:$`)
	agyRule     = regexp.MustCompile(`^─{20,}$`)
	agyClipped  = regexp.MustCompile(`^\s*⋯ \(\d+ lines? hidden\)$`)

	piFooter = regexp.MustCompile(`^ ↑↓ navigate  enter select  escape/ctrl\+c cancel$`)
	piYes    = regexp.MustCompile(`^ → Yes$`)
	piNo     = regexp.MustCompile(`^   No$`)
	piRule   = regexp.MustCompile(`^─{20,}$`)
)

func parseClaude(lines []string) ([]string, []string, error) {
	approve, err := findOptions(lines, claudeFooter, claudeApprove, claudeOption, claudeOptionRow, claudeClipped)
	if err != nil {
		return nil, nil, err
	}
	question := lastNonBlank(lines[:approve])
	if question < 0 || !strings.HasSuffix(lines[question], "?") {
		return nil, nil, ErrNoPrompt
	}
	asked := false
	for i := question; i >= 0 && i > question-maxQuestionLines && lines[i] != ""; i-- {
		if claudeQuestion.MatchString(lines[i]) {
			asked = true
			break
		}
	}
	if !asked {
		return nil, nil, ErrNoPrompt
	}
	top := -1
	for i := question - 1; i >= 0; i-- {
		if claudeTopRule.MatchString(lines[i]) {
			top = i
			break
		}
		if claudeClipped.MatchString(lines[i]) {
			return nil, nil, ErrClipped
		}
	}
	if top < 0 {
		return nil, nil, ErrClipped
	}
	text := make([]string, 0, question-top)
	for _, line := range lines[top+1 : question+1] {
		if claudeSeparator.MatchString(line) {
			line = ""
		}
		text = append(text, strings.TrimPrefix(line, " "))
	}
	return text, lines[top:], nil
}

func parseCodex(lines []string) ([]string, []string, error) {
	approve, err := findOptions(lines, codexFooter, codexApprove, codexOption, codexOptionRow, codexClipped)
	if err != nil {
		return nil, nil, err
	}
	heading, count := -1, 0
	for i, line := range lines[:approve] {
		if codexHeading.MatchString(line) {
			heading = i
			count++
		}
	}
	switch {
	case count == 0:
		return nil, nil, ErrClipped
	case count > 1:
		return nil, nil, ErrNoPrompt
	}
	text := make([]string, 0, approve-heading)
	for _, line := range lines[heading:approve] {
		if codexClipped.MatchString(line) {
			return nil, nil, ErrClipped
		}
		text = append(text, strings.TrimPrefix(line, "  "))
	}
	return text, lines[heading:], nil
}

func parseAgy(lines []string) ([]string, []string, error) {
	footer := findAgyFooter(lines)
	if footer < 0 {
		return nil, nil, ErrNoPrompt
	}
	approve, err := findAgyApprove(lines, footer)
	if err != nil {
		return nil, nil, err
	}
	question := lastNonBlank(lines[:approve])
	if question < 0 || !agyQuestion.MatchString(lines[question]) {
		return nil, nil, ErrNoPrompt
	}
	heading, count := -1, 0
	for i, line := range lines[:question] {
		if agyHeading.MatchString(line) {
			heading = i
			count++
		}
	}
	switch {
	case count == 0:
		return nil, nil, ErrClipped
	case count > 1:
		return nil, nil, ErrNoPrompt
	}
	ruleIdx := lastNonBlank(lines[:heading])
	if ruleIdx < 0 || !agyRule.MatchString(lines[ruleIdx]) {
		return nil, nil, ErrClipped
	}
	top := ruleIdx
	if ruleIdx > 0 && lines[ruleIdx-1] == "Command" {
		top = ruleIdx - 1
	}
	text := make([]string, 0, question-heading+1)
	for _, line := range lines[heading : question+1] {
		if agyClipped.MatchString(line) {
			return nil, nil, ErrClipped
		}
		text = append(text, line)
	}
	return text, lines[top : footer+1], nil
}

func findAgyApprove(lines []string, footer int) (int, error) {
	end := lastNonBlank(lines[:footer])
	if end < 0 {
		return 0, ErrNoPrompt
	}
	start := end
	for start > 0 && lines[start-1] != "" {
		start--
	}
	approve := -1
	for i := start; i <= end; i++ {
		if agyClipped.MatchString(lines[i]) {
			return 0, ErrClipped
		}
		if approve < 0 {
			if agyApprove.MatchString(lines[i]) {
				approve = i
			} else if agyOption.MatchString(lines[i]) {
				return 0, ErrNoPrompt
			}
		}
	}
	if approve < 0 || approve == end {
		return 0, ErrNoPrompt
	}
	option := 1
	for i := approve + 1; i <= end; i++ {
		line := lines[i]
		if agyQuestion.MatchString(line) {
			return 0, ErrNoPrompt
		}
		if m := agyOption.FindStringSubmatch(line); m != nil {
			if m[1] != strconv.Itoa(option+1) {
				return 0, ErrNoPrompt
			}
			option++
			continue
		}
		if option == 1 || option >= 4 || strings.HasPrefix(line, " ") {
			return 0, ErrNoPrompt
		}
	}
	return approve, nil
}

func findAgyFooter(lines []string) int {
	limit := len(lines) - 1 - maxAgyStatusLines
	if limit < 0 {
		limit = 0
	}
	for i := len(lines) - 1; i >= limit; i-- {
		if agyFooter.MatchString(lines[i]) {
			return i
		}
	}
	return -1
}

// parsePi matches pi's ExtensionSelectorComponent rendered by ctx.ui.confirm(title, message).
// It requires "→ Yes" to be highlighted so Approve ("enter") can never accidentally select "No".
func parsePi(lines []string) ([]string, []string, error) {
	bottom := findPiBottomRule(lines)
	if bottom < 0 {
		return nil, nil, ErrNoPrompt
	}
	footer := lastNonBlank(lines[:bottom])
	if footer < 0 || !piFooter.MatchString(lines[footer]) {
		return nil, nil, ErrNoPrompt
	}
	noIdx := lastNonBlank(lines[:footer])
	if noIdx <= 0 || !piNo.MatchString(lines[noIdx]) {
		return nil, nil, ErrNoPrompt
	}
	yesIdx := noIdx - 1
	if yesIdx == 0 || !piYes.MatchString(lines[yesIdx]) || lines[yesIdx-1] != "" {
		return nil, nil, ErrNoPrompt
	}
	bodyEnd := lastNonBlank(lines[:yesIdx])
	if bodyEnd < 0 {
		return nil, nil, ErrNoPrompt
	}
	top := -1
	for i := bodyEnd; i >= 0; i-- {
		if piRule.MatchString(lines[i]) {
			top = i
			break
		}
	}
	if top < 0 {
		return nil, nil, ErrClipped
	}
	if top >= bodyEnd || lines[top] != lines[bottom] || lines[top+1] != "" {
		return nil, nil, ErrNoPrompt
	}
	bodyStart := top + 2
	for bodyStart < bodyEnd && lines[bodyStart] == "" {
		bodyStart++
	}
	text := make([]string, 0, bodyEnd-bodyStart+1)
	for _, line := range lines[bodyStart : bodyEnd+1] {
		if line != "" && !strings.HasPrefix(line, " ") {
			return nil, nil, ErrNoPrompt
		}
		text = append(text, strings.TrimPrefix(line, " "))
	}
	return text, lines[top : bottom+1], nil
}

func findPiBottomRule(lines []string) int {
	limit := len(lines) - 1 - maxPiStatusLines
	if limit < 0 {
		limit = 0
	}
	for i := len(lines) - 1; i >= limit; i-- {
		if piRule.MatchString(lines[i]) {
			return i
		}
	}
	return -1
}

func findOptions(lines []string, footer, approve, option, optionRow, clipped *regexp.Regexp) (int, error) {
	last := len(lines) - 1
	if last < 0 || !footer.MatchString(lines[last]) {
		return 0, ErrNoPrompt
	}
	for i := last - 1; i >= 0; i-- {
		line := lines[i]
		switch {
		case line == "":
		case clipped.MatchString(line):
			return 0, ErrClipped
		case approve.MatchString(line):
			return i, nil
		case option.MatchString(line), optionRow.MatchString(line):
		default:
			return 0, ErrNoPrompt
		}
	}
	return 0, ErrNoPrompt
}

func lastNonBlank(lines []string) int {
	for i := len(lines) - 1; i >= 0; i-- {
		if lines[i] != "" {
			return i
		}
	}
	return -1
}
