// Package ispmgr implements the ISPmanager 6 HTTP API wire protocol (POST /ispmgr,
// func=…, out=json) on top of AnvisPanel's service layer, so that existing clients of
// that protocol work against AnvisPanel unchanged. See docs/ISPMGR-COMPAT.md.
package ispmgr

import (
	"bytes"
	"encoding/json"
	"io"
	"unicode/utf8"
)

// Scalar is one value of a document. The protocol wraps every value in an object:
// "x" travels as {"$": "x"}, an empty value as {}, and a localised label carries its
// stable key as {"$": "Issued", "$orig": "ssl_existing"}.
type Scalar struct {
	Text string
	Orig string
	ID   string // "$id", as a session's auth element carries it
}

// S is a plain scalar.
func S(text string) Scalar { return Scalar{Text: text} }

// L is a localised label with its stable key.
func L(label, orig string) Scalar { return Scalar{Text: label, Orig: orig} }

// On is the protocol's boolean: "on" or empty.
func On(b bool) Scalar {
	if b {
		return S("on")
	}
	return Scalar{}
}

// MarshalJSON writes the wrapped form.
func (s Scalar) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	writeScalar(&b, s)
	return b.Bytes(), nil
}

// writeScalar appends a scalar straight to the document (no buffer per value).
func writeScalar(b *bytes.Buffer, s Scalar) {
	if s.Text == "" && s.Orig == "" && s.ID == "" {
		b.WriteString("{}")
		return
	}
	b.WriteByte('{')
	if s.ID != "" {
		b.WriteString(`"$id":`)
		writeString(b, s.ID)
		b.WriteByte(',')
	}
	if s.Orig != "" {
		b.WriteString(`"$orig":`)
		writeString(b, s.Orig)
		b.WriteByte(',')
	}
	b.WriteString(`"$":`)
	writeString(b, s.Text)
	b.WriteByte('}')
}

// Field is one key of an element or a form. Order is kept: the protocol is read by
// humans too (logs, debugging), and a stable order makes golden tests exact.
type Field struct {
	Key string
	Val Scalar
}

// Elem is one row of a list ("elem").
type Elem []Field

// Get returns the value of key (zero Scalar when absent).
func (e Elem) Get(key string) Scalar {
	for _, f := range e {
		if f.Key == key {
			return f.Val
		}
	}
	return Scalar{}
}

// Option is one choice of a select list.
type Option struct {
	Key   string
	Label string
}

// SList is a select list ("slist"): the choices of a form field.
type SList struct {
	Name    string
	Options []Option
}

// Doc is the answer of one function call.
type Doc struct {
	Func   string
	Fields []Field // form values (top-level keys)
	Elems  []Elem  // list rows; nil means "not a list"
	SLists []SList
	OK     bool   // a form submit (sok=ok) succeeded
	Err    *Error // the call failed
	// Redirect sends a browser on to a path of this site (303) instead of a document:
	// the one-time key sign-in. Only a path starting with a single "/" is followed.
	Redirect string
	// File is sent as a download instead of a document (file.download).
	File *FileBody
}

// FileBody is a file sent to the browser as an attachment; the server closes Body.
type FileBody struct {
	Name string
	Size int64
	Body io.ReadCloser
}

// List makes a list answer. A list with no rows still sends "elem": [] so that
// clients see an empty list rather than a form.
func List(fn string, rows []Elem) *Doc {
	if rows == nil {
		rows = []Elem{}
	}
	return &Doc{Func: fn, Elems: rows}
}

// Form makes a form answer.
func Form(fn string, fields ...Field) *Doc { return &Doc{Func: fn, Fields: fields} }

// Done is the answer of a successful submit or action.
func Done(fn string) *Doc { return &Doc{Func: fn, OK: true} }

// Set adds or replaces a top-level field.
func (d *Doc) Set(key string, v Scalar) *Doc {
	for i := range d.Fields {
		if d.Fields[i].Key == key {
			d.Fields[i].Val = v
			return d
		}
	}
	d.Fields = append(d.Fields, Field{Key: key, Val: v})
	return d
}

// Lang is the language the answer's texts are in.
const Lang = "en"

// MarshalJSON writes {"doc": {...}}.
func (d *Doc) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.Grow(256 + 64*len(d.Fields) + 320*len(d.Elems))
	b.WriteString(`{"doc":{`)
	b.WriteString(`"$lang":`)
	writeString(&b, Lang)
	b.WriteString(`,"$func":`)
	writeString(&b, d.Func)
	b.WriteString(`,"$binary":"/ispmgr"`)

	if d.Err != nil {
		b.WriteString(`,"error":`)
		raw, err := json.Marshal(d.Err)
		if err != nil {
			return nil, err
		}
		b.Write(raw)
		b.WriteString(`}}`)
		return b.Bytes(), nil
	}

	for _, f := range d.Fields {
		if err := writeField(&b, f); err != nil {
			return nil, err
		}
	}
	if d.Elems != nil {
		b.WriteString(`,"elem":[`)
		for i, row := range d.Elems {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteByte('{')
			for j, f := range row {
				if j > 0 {
					b.WriteByte(',')
				}
				writeString(&b, f.Key)
				b.WriteByte(':')
				writeScalar(&b, f.Val)
			}
			b.WriteByte('}')
		}
		b.WriteByte(']')
	}
	if len(d.SLists) > 0 {
		b.WriteString(`,"slist":[`)
		for i, s := range d.SLists {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(`{"$name":`)
			writeString(&b, s.Name)
			b.WriteString(`,"val":[`)
			for j, o := range s.Options {
				if j > 0 {
					b.WriteByte(',')
				}
				b.WriteString(`{"$key":`)
				writeString(&b, o.Key)
				b.WriteString(`,"$":`)
				writeString(&b, o.Label)
				b.WriteByte('}')
			}
			b.WriteString(`]}`)
		}
		b.WriteByte(']')
	}
	if d.OK {
		b.WriteString(`,"ok":{"$type":"form"}`)
	}
	b.WriteString(`}}`)
	return b.Bytes(), nil
}

func writeField(b *bytes.Buffer, f Field) error {
	b.WriteByte(',')
	writeString(b, f.Key)
	b.WriteByte(':')
	writeScalar(b, f.Val)
	return nil
}

// writeString writes s as a JSON string. encoding/json escapes <, > and & for HTML
// safety; the protocol does not need that, but it is harmless and keeps one encoder.
// writeString writes s as a JSON string, escaped exactly like encoding/json (HTML
// characters and U+2028/U+2029 included, invalid UTF-8 replaced), without its overhead:
// documents are mostly strings, and this is the hottest path of every answer.
func writeString(b *bytes.Buffer, s string) {
	const hex = "0123456789abcdef"
	b.WriteByte('"')
	start := 0
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			if c >= 0x20 && c != '"' && c != '\\' && c != '<' && c != '>' && c != '&' {
				i++
				continue
			}
			b.WriteString(s[start:i])
			switch c {
			case '"', '\\':
				b.WriteByte('\\')
				b.WriteByte(c)
			case '\n':
				b.WriteString(`\n`)
			case '\r':
				b.WriteString(`\r`)
			case '\t':
				b.WriteString(`\t`)
			case '\b':
				b.WriteString(`\b`)
			case '\f':
				b.WriteString(`\f`)
			default:
				b.WriteString(`\u00`)
				b.WriteByte(hex[c>>4])
				b.WriteByte(hex[c&0xF])
			}
			i++
			start = i
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteString(s[start:i])
			b.WriteString("\ufffd") // encoding/json writes the replacement character itself
			i += size
			start = i
			continue
		}
		if r == '\u2028' || r == '\u2029' {
			b.WriteString(s[start:i])
			b.WriteString(`\u202`)
			b.WriteByte(hex[r&0xF])
			i += size
			start = i
			continue
		}
		i += size
	}
	b.WriteString(s[start:])
	b.WriteByte('"')
}
