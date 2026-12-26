package approval

import (
	"regexp"
	"strings"
)

const maxQuestionLines = 4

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
