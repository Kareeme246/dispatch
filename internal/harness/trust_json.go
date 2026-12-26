package harness

import (
	"bytes"
	"encoding/json"
	"fmt"
)

var utf8BOM = []byte("\xef\xbb\xbf")

type textEdit struct {
	start int
	end   int
	text  string
}

type jsonSpan struct {
	start int
	end   int
}

func (e textEdit) apply(data []byte) []byte {
	out := make([]byte, 0, len(data)+len(e.text))
	out = append(out, data[:e.start]...)
	out = append(out, e.text...)
	return append(out, data[e.end:]...)
}

func withoutBOM(data []byte) []byte {
	return bytes.TrimPrefix(data, utf8BOM)
}

func quoteJSON(s string) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return "", err
	}
	return string(bytes.TrimRight(buf.Bytes(), "\n")), nil
}

func setJSONPath(data []byte, path []string, value string) (textEdit, error) {
	span := documentSpan(data)
	for i, key := range path {
		found, ok, err := findJSONMember(data, span, key)
		if err != nil {
			return textEdit{}, err
		}
		if !ok {
			return insertJSONMember(data, span, path[i:], value)
		}
		span = found
	}
	return verifiedEdit(data, textEdit{start: span.start, end: span.end, text: value})
}

func addToJSONArray(data []byte, key, value string) (textEdit, error) {
	span, ok, err := findJSONMember(data, documentSpan(data), key)
	if err != nil {
		return textEdit{}, err
	}
	if !ok {
		return insertJSONMember(data, documentSpan(data), []string{key}, "["+value+"]")
	}
	if data[span.start] != '[' {
		return verifiedEdit(data, textEdit{start: span.start, end: span.end, text: "[" + value + "]"})
	}
	return insertFirst(data, span, value)
}

func documentSpan(data []byte) jsonSpan {
	body := withoutBOM(data)
	start := len(data) - len(bytes.TrimLeft(body, " \t\r\n"))
	return jsonSpan{start: start, end: len(bytes.TrimRight(data, " \t\r\n"))}
}

func findJSONMember(data []byte, object jsonSpan, key string) (jsonSpan, bool, error) {
	if object.start >= object.end || data[object.start] != '{' {
		return jsonSpan{}, false, fmt.Errorf("expected a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(data[object.start:object.end]))
	if _, err := dec.Token(); err != nil {
		return jsonSpan{}, false, err
	}
	var found jsonSpan
	ok := false
	for dec.More() {
		name, err := dec.Token()
		if err != nil {
			return jsonSpan{}, false, err
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return jsonSpan{}, false, err
		}
		if name != key {
			continue
		}
		end := object.start + int(dec.InputOffset())
		found = jsonSpan{start: end - len(raw), end: end}
		if !bytes.Equal(data[found.start:found.end], raw) {
			return jsonSpan{}, false, fmt.Errorf("could not locate %q", key)
		}
		ok = true
	}
	return found, ok, nil
}

func insertJSONMember(data []byte, object jsonSpan, path []string, value string) (textEdit, error) {
	text := value
	for i := len(path) - 1; i >= 0; i-- {
		name, err := quoteJSON(path[i])
		if err != nil {
			return textEdit{}, err
		}
		text = name + ": " + text
		if i > 0 {
			text = "{" + text + "}"
		}
	}
	return insertFirst(data, object, text)
}

func insertFirst(data []byte, container jsonSpan, text string) (textEdit, error) {
	at := container.start + 1
	rest := data[at:container.end]
	trimmed := bytes.TrimLeft(rest, " \t\r\n")
	if len(trimmed) > 1 {
		text = string(rest[:len(rest)-len(trimmed)]) + text + ","
	}
	return verifiedEdit(data, textEdit{start: at, end: at, text: text})
}

func verifiedEdit(data []byte, edit textEdit) (textEdit, error) {
	if !json.Valid(withoutBOM(edit.apply(data))) {
		return textEdit{}, fmt.Errorf("the edit would not leave valid JSON")
	}
	return edit, nil
}
