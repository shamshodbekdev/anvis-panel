package ispmgr

// The decoders below reproduce, line for line, how the two existing clients of the
// protocol read an answer:
//
//   - mobile panel (Go):        mobil-panel/internal/ispmgr/doc.go
//   - hosting-service (Python): xosting-backend/services/hosting-service/app/ispmanager.py
//
// AnvisPanel replaces the panel those clients talk to without changing them, so every
// answer it produces must decode through these exact rules.

import (
	"encoding/json"
	"strings"
	"testing"
)

// ---- mobile panel ------------------------------------------------------------

type mobileDoc map[string]json.RawMessage

func mobileAsList(raw json.RawMessage) []json.RawMessage {
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if raw[0] == '[' {
		var list []json.RawMessage
		if json.Unmarshal(raw, &list) == nil {
			return list
		}
		return nil
	}
	return []json.RawMessage{raw}
}

func mobileFlatten(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	switch raw[0] {
	case '"':
		var s string
		_ = json.Unmarshal(raw, &s)
		return s
	case '{':
		var o struct {
			V json.RawMessage `json:"$"`
		}
		if json.Unmarshal(raw, &o) == nil && o.V != nil {
			return mobileFlatten(o.V)
		}
		return ""
	case '[':
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func mobileOrig(raw json.RawMessage) string {
	if len(raw) == 0 || raw[0] != '{' {
		return ""
	}
	var o struct {
		Orig string `json:"$orig"`
	}
	_ = json.Unmarshal(raw, &o)
	return o.Orig
}

func (d mobileDoc) Rows() []map[string]string {
	var rows []map[string]string
	for _, raw := range mobileAsList(d["elem"]) {
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		row := make(map[string]string, len(m))
		for k, v := range m {
			row[k] = mobileFlatten(v)
			if o := mobileOrig(v); o != "" {
				row[k+"#orig"] = o
			}
		}
		rows = append(rows, row)
	}
	return rows
}

type mobileOption struct{ Key, Label string }

func (d mobileDoc) Options(name string) []mobileOption {
	for _, raw := range mobileAsList(d["slist"]) {
		var s struct {
			Name string          `json:"$name"`
			Val  json.RawMessage `json:"val"`
		}
		if json.Unmarshal(raw, &s) != nil || s.Name != name {
			continue
		}
		var out []mobileOption
		for _, v := range mobileAsList(s.Val) {
			var o struct {
				Key   string `json:"$key"`
				Label string `json:"$"`
			}
			if json.Unmarshal(v, &o) == nil && o.Key != "" {
				out = append(out, mobileOption{o.Key, o.Label})
			}
		}
		return out
	}
	return nil
}

type mobileError struct{ Type, Object, Message string }

func (d mobileDoc) err() *mobileError {
	raw, ok := d["error"]
	if !ok {
		return nil
	}
	var e struct {
		Type   string          `json:"$type"`
		Object string          `json:"$object"`
		Msg    json.RawMessage `json:"msg"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return &mobileError{Type: "unknown", Message: "unreadable error"}
	}
	return &mobileError{Type: e.Type, Object: e.Object, Message: strings.TrimSpace(mobileFlatten(e.Msg))}
}

// decodeMobile does what mobil-panel's Client.Call does with a response body.
func decodeMobile(t *testing.T, body []byte) mobileDoc {
	t.Helper()
	var env struct {
		Doc mobileDoc `json:"doc"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("mobile panel cannot decode %s: %v", body, err)
	}
	return env.Doc
}

// ---- hosting-service ---------------------------------------------------------

// hostingValue is _value(): {"$": "x"} -> "x", None -> "".
func hostingValue(field any) string {
	if m, ok := field.(map[string]any); ok {
		field = m["$"]
	}
	if field == nil {
		return ""
	}
	if s, ok := field.(string); ok {
		return s
	}
	b, _ := json.Marshal(field)
	return string(b)
}

// hostingErrorMessage is _error_message().
func hostingErrorMessage(e map[string]any) string {
	msg := e["msg"]
	if list, ok := msg.([]any); ok {
		if len(list) > 0 {
			msg = list[0]
		} else {
			msg = nil
		}
	}
	var text any
	if m, ok := msg.(map[string]any); ok {
		text = m["$"]
	} else {
		text = msg
	}
	if s, _ := text.(string); s != "" {
		return strings.TrimSpace(s)
	}
	if s, _ := e["$type"].(string); s != "" {
		return strings.TrimSpace(s)
	}
	return "unknown error"
}

// decodeHosting does what ISPManagerClient.call does: response.json().get("doc", {}).
func decodeHosting(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var env map[string]any
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("hosting-service cannot decode %s: %v", body, err)
	}
	doc, _ := env["doc"].(map[string]any)
	if doc == nil {
		doc = map[string]any{}
	}
	return doc
}

// hostingListUsers is list_users(): every value of every elem flattened with .get("$").
func hostingListUsers(doc map[string]any) []map[string]any {
	var out []map[string]any
	elems, _ := doc["elem"].([]any)
	for _, e := range elems {
		m, _ := e.(map[string]any)
		row := map[string]any{}
		for k, v := range m {
			if vm, ok := v.(map[string]any); ok {
				row[k] = vm["$"] // nil for {} — Python's None
			} else {
				row[k] = v
			}
		}
		out = append(out, row)
	}
	return out
}
