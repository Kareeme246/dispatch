package issues

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	CreateSchemaVersion = 1

	FieldTypeText        = "text"
	FieldTypeMultiline   = "multiline"
	FieldTypeSelect      = "select"
	FieldTypeMultiSelect = "multi_select"
	FieldTypeLabels      = "labels"

	maxCreateFields       = 32
	maxCreateFieldOptions = 100
	maxCreateAssignees    = 20
	maxCreateFieldValue   = 4096
)

var validCreateFieldKey = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

type CreateFieldOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type CreateFieldSpec struct {
	Key         string              `json:"key"`
	Label       string              `json:"label"`
	Type        string              `json:"type"`
	Placeholder string              `json:"placeholder,omitempty"`
	Required    bool                `json:"required,omitempty"`
	Default     string              `json:"default,omitempty"`
	Options     []CreateFieldOption `json:"options,omitempty"`
}

type CreateSchema struct {
	SchemaVersion int               `json:"schema_version"`
	Source        string            `json:"source"`
	DisplayName   string            `json:"display_name"`
	Fields        []CreateFieldSpec `json:"fields,omitempty"`
}

type CreateIssueRequest struct {
	Title     string            `json:"title"`
	Body      string            `json:"body,omitempty"`
	Labels    []string          `json:"labels,omitempty"`
	Priority  string            `json:"priority,omitempty"`
	Assignees []string          `json:"assignees,omitempty"`
	Fields    map[string]string `json:"fields,omitempty"`
}

type IssueCreator interface {
	CreateSchema(ctx context.Context, project model.Project) (CreateSchema, error)
	Create(ctx context.Context, project model.Project, req CreateIssueRequest) (*model.IssueDetail, error)
}

type CreateCapabilityChecker interface {
	SupportsCreate(ctx context.Context) bool
}

func ValidCreateFieldKey(key string) bool {
	return validCreateFieldKey.MatchString(strings.TrimSpace(key))
}

func ValidCreateFieldType(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case FieldTypeText, FieldTypeMultiline, FieldTypeSelect, FieldTypeMultiSelect, FieldTypeLabels:
		return true
	default:
		return false
	}
}

func ProviderSupportsCreate(ctx context.Context, p Provider) bool {
	if p == nil {
		return false
	}
	inner := Unwrap(p)
	if _, ok := inner.(IssueCreator); !ok {
		return false
	}
	if checker, ok := inner.(CreateCapabilityChecker); ok {
		return checker.SupportsCreate(ctx)
	}
	return true
}

func ProviderCreateSchema(ctx context.Context, p Provider, project model.Project) (CreateSchema, error) {
	if p == nil {
		return CreateSchema{}, ErrUnsupported
	}
	gp := ensureGuarded(p)
	creator, ok := Unwrap(p).(IssueCreator)
	if !ok {
		return CreateSchema{}, ErrUnsupported
	}
	raw, err := creator.CreateSchema(ctx, project)
	if err != nil {
		return CreateSchema{}, gp.wrapErr(err)
	}
	if raw.SchemaVersion != CreateSchemaVersion {
		return CreateSchema{}, fmt.Errorf("%s returned unsupported create schema version %d (dispatch supports %d)", gp.Name(), raw.SchemaVersion, CreateSchemaVersion)
	}
	return sanitizeCreateSchema(gp, raw), nil
}

func CreateProjectIssue(ctx context.Context, p Provider, project model.Project, req CreateIssueRequest) (*model.IssueDetail, error) {
	if p == nil {
		return nil, ErrUnsupported
	}
	gp := ensureGuarded(p)
	creator, ok := Unwrap(p).(IssueCreator)
	if !ok {
		return nil, ErrUnsupported
	}
	cleanReq, err := SanitizeCreateRequest(req)
	if err != nil {
		return nil, err
	}
	detail, err := creator.Create(ctx, project, cleanReq)
	if err != nil {
		return nil, gp.wrapErr(err)
	}
	return gp.cleanDetail(detail, project, "")
}

func SanitizeCreateRequest(req CreateIssueRequest) (CreateIssueRequest, error) {
	title := SanitizeLine(req.Title)
	if title == "" {
		return CreateIssueRequest{}, errors.New("issue title is required")
	}
	clean := CreateIssueRequest{
		Title:    title,
		Body:     SanitizeText(req.Body),
		Priority: SanitizeLine(req.Priority),
	}
	clean.Labels = sanitizeUniqueLines(req.Labels, maxIssueLabels)
	clean.Assignees = sanitizeUniqueLines(req.Assignees, maxCreateAssignees)
	if len(req.Fields) > 0 {
		keys := make([]string, 0, len(req.Fields))
		for k := range req.Fields {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		fields := make(map[string]string, min(len(keys), maxCreateFields))
		for _, rawKey := range keys {
			key := strings.ToLower(strings.TrimSpace(rawKey))
			if !ValidCreateFieldKey(key) {
				return CreateIssueRequest{}, fmt.Errorf("invalid field key %q (use lowercase letters, digits, dashes or underscores)", SanitizeLine(rawKey))
			}
			if len(fields) >= maxCreateFields {
				return CreateIssueRequest{}, fmt.Errorf("too many custom fields (maximum %d)", maxCreateFields)
			}
			val := truncate(SanitizeText(req.Fields[rawKey]), maxCreateFieldValue)
			if strings.TrimSpace(val) != "" {
				fields[key] = strings.TrimSpace(val)
			}
		}
		if len(fields) > 0 {
			clean.Fields = fields
		}
	}
	return clean, nil
}

func ParseCSVField(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	return sanitizeUniqueLines(parts, maxIssueLabels)
}

func mergeListField(items []string, csvRaw string) []string {
	combined := make([]string, 0, len(items)+4)
	combined = append(combined, items...)
	combined = append(combined, ParseCSVField(csvRaw)...)
	return sanitizeUniqueLines(combined, maxIssueLabels)
}

func sanitizeUniqueLines(raw []string, limit int) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, min(len(raw), limit))
	for _, item := range raw {
		clean := SanitizeLine(item)
		if clean == "" {
			continue
		}
		lower := strings.ToLower(clean)
		if seen[lower] {
			continue
		}
		seen[lower] = true
		out = append(out, clean)
		if len(out) >= limit {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sanitizeCreateSchema(gp *guardedProvider, raw CreateSchema) CreateSchema {
	out := CreateSchema{
		SchemaVersion: CreateSchemaVersion,
		Source:        gp.Name(),
		DisplayName:   gp.DisplayName(),
	}
	seen := make(map[string]bool, len(raw.Fields))
	for _, f := range raw.Fields {
		if len(out.Fields) >= maxCreateFields {
			break
		}
		key := strings.ToLower(strings.TrimSpace(f.Key))
		if !ValidCreateFieldKey(key) || seen[key] {
			continue
		}
		seen[key] = true
		kind := strings.ToLower(strings.TrimSpace(f.Type))
		if !ValidCreateFieldType(kind) {
			kind = FieldTypeText
		}
		label := SanitizeLine(f.Label)
		if label == "" {
			label = key
		}
		spec := CreateFieldSpec{
			Key:         key,
			Label:       label,
			Type:        kind,
			Placeholder: SanitizeLine(f.Placeholder),
			Required:    f.Required,
			Default:     SanitizeLine(f.Default),
		}
		optSeen := make(map[string]bool, len(f.Options))
		for _, opt := range f.Options {
			if len(spec.Options) >= maxCreateFieldOptions {
				break
			}
			val := SanitizeLine(opt.Value)
			if val == "" || optSeen[strings.ToLower(val)] {
				continue
			}
			optSeen[strings.ToLower(val)] = true
			optLabel := SanitizeLine(opt.Label)
			if optLabel == "" {
				optLabel = val
			}
			spec.Options = append(spec.Options, CreateFieldOption{
				Value: val,
				Label: optLabel,
			})
		}
		out.Fields = append(out.Fields, spec)
	}
	return out
}

func ensureGuarded(p Provider) *guardedProvider {
	if g, ok := p.(*guardedProvider); ok {
		return g
	}
	return &guardedProvider{inner: p, name: strings.ToLower(strings.TrimSpace(p.Name()))}
}
