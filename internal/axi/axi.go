package axi

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Doc struct {
	lines []string
}

func NewDoc() *Doc {
	return &Doc{}
}

func (d *Doc) KV(key string, val any) *Doc {
	d.lines = append(d.lines, fmt.Sprintf("%s: %s", key, FormatValue(val)))
	return d
}

func (d *Doc) Object(key string, fields [][2]any) *Doc {
	if len(fields) == 0 {
		d.lines = append(d.lines, fmt.Sprintf("%s: {}", key))
		return d
	}
	d.lines = append(d.lines, fmt.Sprintf("%s:", key))
	for _, kv := range fields {
		d.lines = append(d.lines, fmt.Sprintf("  %v: %s", kv[0], FormatValue(kv[1])))
	}
	return d
}

func (d *Doc) List(key string, items []string) *Doc {
	if len(items) == 0 {
		d.lines = append(d.lines, fmt.Sprintf("%s[0]: []", key))
		return d
	}
	d.lines = append(d.lines, fmt.Sprintf("%s[%d]:", key, len(items)))
	for _, item := range items {
		d.lines = append(d.lines, fmt.Sprintf("  %s", FormatString(item)))
	}
	return d
}

func (d *Doc) Table(name string, cols []string, rows [][]string) *Doc {
	if len(rows) == 0 {
		d.lines = append(d.lines, fmt.Sprintf("%s[0]{%s}: []", name, strings.Join(cols, ",")))
		return d
	}
	d.lines = append(d.lines, fmt.Sprintf("%s[%d]{%s}:", name, len(rows), strings.Join(cols, ",")))
	for _, row := range rows {
		cells := make([]string, len(row))
		for i, c := range row {
			cells[i] = FormatCell(c)
		}
		d.lines = append(d.lines, "  "+strings.Join(cells, ","))
	}
	return d
}

func (d *Doc) Help(hints ...string) *Doc {
	filtered := make([]string, 0, len(hints))
	for _, h := range hints {
		h = strings.TrimSpace(h)
		if h != "" {
			filtered = append(filtered, h)
		}
	}
	if len(filtered) == 0 {
		return d
	}
	d.lines = append(d.lines, fmt.Sprintf("help[%d]:", len(filtered)))
	for _, h := range filtered {
		d.lines = append(d.lines, "  "+h)
	}
	return d
}

func (d *Doc) String() string {
	if len(d.lines) == 0 {
		return ""
	}
	return strings.Join(d.lines, "\n") + "\n"
}

func (d *Doc) WriteTo(w io.Writer) (int64, error) {
	n, err := io.WriteString(w, d.String())
	return int64(n), err
}

func FormatValue(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return FormatString(x)
	case bool:
		if x {
			return "true"
		}
		return "false"
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	default:
		return FormatString(fmt.Sprint(x))
	}
}

func FormatString(s string) string {
	if s == "" {
		return `""`
	}
	if needsQuoting(s, false) {
		return strconv.Quote(s)
	}
	return s
}

func FormatCell(s string) string {
	if s == "" {
		return ""
	}
	if needsQuoting(s, true) {
		return strconv.Quote(s)
	}
	return s
}

func needsQuoting(s string, inCell bool) bool {
	if strings.TrimSpace(s) != s {
		return true
	}
	if inCell && strings.ContainsRune(s, ',') {
		return true
	}
	for _, r := range s {
		switch r {
		case '\n', '\r', '\t', '"', '\\':
			return true
		}
	}
	if strings.Contains(s, ": ") || strings.HasPrefix(s, "[") || strings.HasPrefix(s, "{") {
		return true
	}
	return false
}

func CollapseHome(p string) string {
	if p == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	cleanP := filepath.Clean(p)
	cleanH := filepath.Clean(home)
	if cleanP == cleanH {
		return "~"
	}
	prefix := cleanH + string(filepath.Separator)
	if strings.HasPrefix(cleanP, prefix) {
		return "~/" + strings.TrimPrefix(cleanP, prefix)
	}
	return cleanP
}

func BinaryPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "dispatch"
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err == nil {
		exe = resolved
	}
	return CollapseHome(exe)
}

func WriteJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func ErrorDoc(msg string, hints ...string) *Doc {
	d := NewDoc().KV("error", msg)
	d.Help(hints...)
	return d
}

func FilterColumns(allCols []string, allRows [][]string, fieldsCSV string) ([]string, [][]string, error) {
	if strings.TrimSpace(fieldsCSV) == "" {
		return allCols, allRows, nil
	}
	indexByCol := make(map[string]int, len(allCols))
	for i, c := range allCols {
		indexByCol[c] = i
	}
	reqParts := strings.Split(fieldsCSV, ",")
	selectedCols := make([]string, 0, len(reqParts))
	selectedIdx := make([]int, 0, len(reqParts))
	for _, raw := range reqParts {
		col := strings.TrimSpace(raw)
		if col == "" {
			continue
		}
		idx, ok := indexByCol[col]
		if !ok {
			return nil, nil, fmt.Errorf("unknown field %q (available: %s)", col, strings.Join(allCols, ","))
		}
		selectedCols = append(selectedCols, col)
		selectedIdx = append(selectedIdx, idx)
	}
	if len(selectedCols) == 0 {
		return allCols, allRows, nil
	}
	outRows := make([][]string, len(allRows))
	for rIdx, row := range allRows {
		filtered := make([]string, len(selectedIdx))
		for cIdx, origIdx := range selectedIdx {
			if origIdx < len(row) {
				filtered[cIdx] = row[origIdx]
			}
		}
		outRows[rIdx] = filtered
	}
	return selectedCols, outRows, nil
}
