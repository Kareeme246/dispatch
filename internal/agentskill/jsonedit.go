package agentskill

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

type member struct {
	Key   string
	Value json.RawMessage
}

type object []member

func parseObject(data []byte) (object, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return object{}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, fmt.Errorf("expected a JSON object")
	}
	var out object
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, fmt.Errorf("expected an object key")
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		out = append(out, member{Key: key, Value: raw})
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	return out, nil
}

func (o object) get(key string) (json.RawMessage, bool) {
	for _, m := range o {
		if m.Key == key {
			return m.Value, true
		}
	}
	return nil, false
}

func (o object) set(key string, value json.RawMessage) object {
	for i, m := range o {
		if m.Key == key {
			o[i].Value = value
			return o
		}
	}
	return append(o, member{Key: key, Value: value})
}

func (o object) without(key string) object {
	out := make(object, 0, len(o))
	for _, m := range o {
		if m.Key != key {
			out = append(out, m)
		}
	}
	return out
}

func (o object) compact() (json.RawMessage, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, m := range o {
		if i > 0 {
			buf.WriteByte(',')
		}
		key, err := marshal(m.Key)
		if err != nil {
			return nil, err
		}
		buf.Write(key)
		buf.WriteByte(':')
		if err := json.Compact(&buf, m.Value); err != nil {
			return nil, err
		}
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func (o object) pretty() ([]byte, error) {
	raw, err := o.compact()
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, raw, "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

func marshal(v any) (json.RawMessage, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func parseArray(raw json.RawMessage) ([]json.RawMessage, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	return items, nil
}

type hookCommand struct {
	Command string `json:"command"`
}

func isOurHook(raw json.RawMessage) bool {
	var h hookCommand
	return json.Unmarshal(raw, &h) == nil && strings.Contains(h.Command, contextCommand)
}

func withoutOurHooks(entries []json.RawMessage, nested bool) ([]json.RawMessage, bool, error) {
	out := make([]json.RawMessage, 0, len(entries))
	changed := false
	for _, entry := range entries {
		if !nested {
			if isOurHook(entry) {
				changed = true
				continue
			}
			out = append(out, entry)
			continue
		}
		group, err := parseObject(entry)
		if err != nil {
			out = append(out, entry)
			continue
		}
		innerRaw, ok := group.get("hooks")
		if !ok {
			out = append(out, entry)
			continue
		}
		inner, err := parseArray(innerRaw)
		if err != nil {
			out = append(out, entry)
			continue
		}
		kept, innerChanged, _ := withoutOurHooks(inner, false)
		if !innerChanged {
			out = append(out, entry)
			continue
		}
		changed = true
		if len(kept) == 0 {
			continue
		}
		keptRaw, err := marshalArray(kept)
		if err != nil {
			return nil, false, err
		}
		rebuilt, err := group.set("hooks", keptRaw).compact()
		if err != nil {
			return nil, false, err
		}
		out = append(out, rebuilt)
	}
	return out, changed, nil
}

func marshalArray(items []json.RawMessage) (json.RawMessage, error) {
	var buf bytes.Buffer
	buf.WriteByte('[')
	for i, item := range items {
		if i > 0 {
			buf.WriteByte(',')
		}
		if err := json.Compact(&buf, item); err != nil {
			return nil, err
		}
	}
	buf.WriteByte(']')
	return buf.Bytes(), nil
}
