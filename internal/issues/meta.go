package issues

import (
	"regexp"
	"strings"

	"github.com/Kareeme246/dispatch/internal/model"
)

const maxLinearPriority = 4

var labelColor = regexp.MustCompile(`^#?([0-9a-fA-F]{6})$`)

func setLabelColor(issue *model.Issue, name, color string) {
	match := labelColor.FindStringSubmatch(strings.TrimSpace(color))
	if name == "" || match == nil {
		return
	}
	if issue.LabelColors == nil {
		issue.LabelColors = make(map[string]string)
	}
	issue.LabelColors[name] = "#" + strings.ToLower(match[1])
}

func cleanIssueMeta(out *model.Issue, in model.Issue) {
	out.Assignee = SanitizeLine(in.Assignee)
	out.StateType = strings.ToLower(SanitizeLine(in.StateType))
	if in.Priority > 0 && in.Priority <= maxLinearPriority {
		out.Priority = in.Priority
		out.PriorityLabel = SanitizeLine(in.PriorityLabel)
	}
	for name, color := range in.LabelColors {
		if len(out.LabelColors) >= maxIssueLabels {
			break
		}
		setLabelColor(out, SanitizeLine(name), color)
	}
}
