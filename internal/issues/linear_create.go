package issues

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/Kareeme246/dispatch/internal/model"
)

const linearTeamMetaQuery = `query DispatchTeamCreateMeta($key: String!) {
  teams(filter: { key: { eqIgnoreCase: $key } }) {
    nodes {
      id
      key
      name
      labels(first: 100) {
        nodes { id name }
      }
    }
  }
  issueLabels(first: 100) {
    nodes { id name }
  }
}`

const linearWorkspaceLabelsQuery = `query DispatchWorkspaceLabels($first: Int) {
  issueLabels(first: $first) {
    nodes { id name }
  }
}`

const linearUsersQuery = `query DispatchUsers($first: Int) {
  users(first: $first) {
    nodes { id name displayName email active }
  }
}`

const linearCreateIssueMutation = `mutation DispatchIssueCreate($input: IssueCreateInput!) {
  issueCreate(input: $input) {
    success
    issue {
      ` + linearIssueFields + `
      description
    }
  }
}`

type linearLabelNode struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type linearUserNode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	Email       string `json:"email"`
	Active      bool   `json:"active"`
}

func DefaultLinearCreateSchema() CreateSchema {
	return CreateSchema{
		SchemaVersion: CreateSchemaVersion,
		Source:        model.SourceLinear,
		DisplayName:   "Linear",
		Fields: []CreateFieldSpec{
			{
				Key:     "priority",
				Label:   "Priority",
				Type:    FieldTypeSelect,
				Default: "none",
				Options: []CreateFieldOption{
					{Value: "none", Label: "No priority"},
					{Value: "urgent", Label: "Urgent"},
					{Value: "high", Label: "High"},
					{Value: "medium", Label: "Medium"},
					{Value: "low", Label: "Low"},
				},
			},
			{
				Key:         "labels",
				Label:       "Labels",
				Type:        FieldTypeLabels,
				Placeholder: "bug, feature",
			},
			{
				Key:         "assignee",
				Label:       "Assignee",
				Type:        FieldTypeText,
				Placeholder: "name, display name, or email",
			},
		},
	}
}

func (l *LinearProvider) CreateSchema(ctx context.Context, project model.Project) (CreateSchema, error) {
	schema := DefaultLinearCreateSchema()
	if !l.Available() {
		return schema, nil
	}
	scope, _ := project.SourceScope(model.SourceLinear)
	teamKey, projName := parseLinearScope(scope)
	if teamKey == "" && projName == "" {
		return schema, nil
	}

	if teamKey == "" && projName != "" {
		if proj, err := l.lookupProject(ctx, projName, ""); err == nil && len(proj.Teams.Nodes) > 1 {
			teamOpts := make([]CreateFieldOption, 0, len(proj.Teams.Nodes))
			for _, t := range proj.Teams.Nodes {
				if k := strings.TrimSpace(t.Key); k != "" {
					label := k
					if name := strings.TrimSpace(t.Name); name != "" && !strings.EqualFold(name, k) {
						label = fmt.Sprintf("%s — %s", k, name)
					}
					teamOpts = append(teamOpts, CreateFieldOption{Value: k, Label: label})
				}
			}
			if len(teamOpts) > 0 {
				teamField := CreateFieldSpec{
					Key:      "team",
					Label:    "Team",
					Type:     FieldTypeSelect,
					Required: true,
					Default:  teamOpts[0].Value,
					Options:  teamOpts,
				}
				schema.Fields = append([]CreateFieldSpec{teamField}, schema.Fields...)
			}
		}
	}

	labels, err := l.fetchAvailableLabels(ctx, teamKey)
	if err == nil && len(labels) > 0 {
		for i := range schema.Fields {
			if schema.Fields[i].Key != "labels" {
				continue
			}
			opts := make([]CreateFieldOption, 0, len(labels))
			for _, lbl := range labels {
				opts = append(opts, CreateFieldOption{Value: lbl.Name, Label: lbl.Name})
			}
			schema.Fields[i].Options = opts
			break
		}
	}
	return schema, nil
}

func (l *LinearProvider) Create(ctx context.Context, project model.Project, req CreateIssueRequest) (*model.IssueDetail, error) {
	scope, _ := project.SourceScope(model.SourceLinear)
	teamKey, projName := parseLinearScope(scope)
	if teamKey == "" && projName == "" {
		return nil, fmt.Errorf("project %q has no Linear team or project scope", project.Name)
	}
	if strings.TrimSpace(req.Title) == "" {
		return nil, errors.New("issue title is required")
	}

	teamOverride := strings.TrimSpace(req.Fields["team"])
	if teamOverride != "" {
		teamKey = teamOverride
	}

	var projectID string
	var teamID string
	var labels []linearLabelNode

	if projName != "" {
		proj, err := l.lookupProject(ctx, projName, teamKey)
		if err != nil {
			return nil, err
		}
		projectID = strings.TrimSpace(proj.ID)
		if teamKey == "" {
			switch len(proj.Teams.Nodes) {
			case 0:
				return nil, fmt.Errorf("linear project %q has no linked team; pass --field team=<KEY>", proj.Name)
			case 1:
				teamKey = strings.TrimSpace(proj.Teams.Nodes[0].Key)
				teamID = strings.TrimSpace(proj.Teams.Nodes[0].ID)
			default:
				keys := make([]string, 0, len(proj.Teams.Nodes))
				for _, t := range proj.Teams.Nodes {
					if k := strings.TrimSpace(t.Key); k != "" {
						keys = append(keys, k)
					}
				}
				return nil, fmt.Errorf("linear project %q spans multiple teams (%s); pass --field team=<KEY>", proj.Name, strings.Join(keys, ", "))
			}
		}
	}

	resolvedTeamID, fetchedLabels, err := l.resolveTeamMeta(ctx, teamKey)
	if err != nil {
		if teamID == "" {
			return nil, err
		}
	} else {
		teamID = resolvedTeamID
		labels = fetchedLabels
	}
	if teamID == "" {
		return nil, fmt.Errorf("could not resolve Linear team ID for %q", teamKey)
	}

	input := map[string]any{
		"teamId": teamID,
		"title":  req.Title,
	}
	if strings.TrimSpace(req.Body) != "" {
		input["description"] = req.Body
	}
	if projectID != "" {
		input["projectId"] = projectID
	}

	rawPriority := strings.TrimSpace(req.Priority)
	if rawPriority == "" {
		rawPriority = strings.TrimSpace(req.Fields["priority"])
	}
	if prio, set, perr := parseLinearPriority(rawPriority); perr != nil {
		return nil, perr
	} else if set {
		input["priority"] = prio
	}

	wantLabels := mergeListField(req.Labels, req.Fields["labels"])
	if len(wantLabels) > 0 {
		if len(labels) == 0 {
			if fetched, lerr := l.fetchAvailableLabels(ctx, teamKey); lerr == nil {
				labels = fetched
			}
		}
		labelIDs, missing := matchLinearLabels(wantLabels, labels)
		if len(missing) > 0 {
			return nil, fmt.Errorf("unknown Linear label(s): %s", strings.Join(missing, ", "))
		}
		if len(labelIDs) > 0 {
			input["labelIds"] = labelIDs
		}
	}

	assignees := mergeListField(req.Assignees, req.Fields["assignee"])
	if len(assignees) == 0 {
		assignees = mergeListField(nil, req.Fields["assignees"])
	}
	if len(assignees) > 0 {
		assigneeID, aerr := l.resolveAssigneeID(ctx, assignees[0])
		if aerr != nil {
			return nil, aerr
		}
		input["assigneeId"] = assigneeID
	}

	var data struct {
		IssueCreate struct {
			Success bool         `json:"success"`
			Issue   *linearIssue `json:"issue"`
		} `json:"issueCreate"`
	}
	if err := l.query(ctx, linearCreateIssueMutation, map[string]any{"input": input}, &data); err != nil {
		return nil, err
	}
	if !data.IssueCreate.Success || data.IssueCreate.Issue == nil {
		return nil, errors.New("linear api: issueCreate did not return a created issue")
	}
	created := data.IssueCreate.Issue
	return &model.IssueDetail{
		Issue: created.toIssue(project, l.now()),
		Body:  created.Description,
	}, nil
}

func (l *LinearProvider) resolveTeamMeta(ctx context.Context, teamKey string) (string, []linearLabelNode, error) {
	key := strings.TrimSpace(teamKey)
	if key == "" {
		return "", nil, errors.New("linear team key is required")
	}
	var data struct {
		Teams struct {
			Nodes []struct {
				ID     string `json:"id"`
				Key    string `json:"key"`
				Name   string `json:"name"`
				Labels struct {
					Nodes []linearLabelNode `json:"nodes"`
				} `json:"labels"`
			} `json:"nodes"`
		} `json:"teams"`
		IssueLabels struct {
			Nodes []linearLabelNode `json:"nodes"`
		} `json:"issueLabels"`
	}
	if err := l.query(ctx, linearTeamMetaQuery, map[string]any{"key": key}, &data); err != nil {
		return "", nil, err
	}
	if len(data.Teams.Nodes) == 0 {
		return "", nil, fmt.Errorf("no Linear team with key %q", key)
	}
	team := data.Teams.Nodes[0]
	return strings.TrimSpace(team.ID), mergeLinearLabelNodes(team.Labels.Nodes, data.IssueLabels.Nodes), nil
}

func (l *LinearProvider) fetchAvailableLabels(ctx context.Context, teamKey string) ([]linearLabelNode, error) {
	if strings.TrimSpace(teamKey) != "" {
		_, labels, err := l.resolveTeamMeta(ctx, teamKey)
		return labels, err
	}
	var data struct {
		IssueLabels struct {
			Nodes []linearLabelNode `json:"nodes"`
		} `json:"issueLabels"`
	}
	if err := l.query(ctx, linearWorkspaceLabelsQuery, map[string]any{"first": 100}, &data); err != nil {
		return nil, err
	}
	return mergeLinearLabelNodes(data.IssueLabels.Nodes, nil), nil
}

func (l *LinearProvider) resolveAssigneeID(ctx context.Context, query string) (string, error) {
	want := strings.TrimSpace(query)
	if want == "" {
		return "", nil
	}
	var data struct {
		Users struct {
			Nodes []linearUserNode `json:"nodes"`
		} `json:"users"`
	}
	if err := l.query(ctx, linearUsersQuery, map[string]any{"first": 100}, &data); err != nil {
		return "", err
	}
	for _, u := range data.Users.Nodes {
		if strings.EqualFold(strings.TrimSpace(u.DisplayName), want) ||
			strings.EqualFold(strings.TrimSpace(u.Name), want) ||
			strings.EqualFold(strings.TrimSpace(u.Email), want) ||
			strings.EqualFold(strings.TrimSpace(u.ID), want) {
			return strings.TrimSpace(u.ID), nil
		}
	}
	return "", fmt.Errorf("no Linear user matching %q", want)
}

func mergeLinearLabelNodes(primary []linearLabelNode, secondary []linearLabelNode) []linearLabelNode {
	seen := make(map[string]bool, len(primary)+len(secondary))
	out := make([]linearLabelNode, 0, len(primary)+len(secondary))
	for _, list := range [][]linearLabelNode{primary, secondary} {
		for _, node := range list {
			id := strings.TrimSpace(node.ID)
			name := strings.TrimSpace(node.Name)
			if id == "" || name == "" {
				continue
			}
			key := strings.ToLower(name)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, linearLabelNode{ID: id, Name: name})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

func matchLinearLabels(requested []string, available []linearLabelNode) (ids []string, missing []string) {
	byName := make(map[string]string, len(available))
	for _, lbl := range available {
		byName[strings.ToLower(strings.TrimSpace(lbl.Name))] = strings.TrimSpace(lbl.ID)
	}
	seenID := make(map[string]bool, len(requested))
	for _, req := range requested {
		id, ok := byName[strings.ToLower(strings.TrimSpace(req))]
		if !ok || id == "" {
			missing = append(missing, req)
			continue
		}
		if !seenID[id] {
			seenID[id] = true
			ids = append(ids, id)
		}
	}
	return ids, missing
}

func parseLinearPriority(raw string) (int, bool, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "":
		return 0, false, nil
	case "0", "none":
		return 0, true, nil
	case "1", "urgent", "p0":
		return 1, true, nil
	case "2", "high", "p1":
		return 2, true, nil
	case "3", "medium", "normal", "p2":
		return 3, true, nil
	case "4", "low", "p3":
		return 4, true, nil
	default:
		return 0, false, fmt.Errorf("invalid Linear priority %q (valid: none, urgent, high, medium, low, or 0-4)", raw)
	}
}
