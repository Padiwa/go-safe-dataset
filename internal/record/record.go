// Package record models a JSONL record (a flat JSON object) while keeping the
// original key order, and provides streaming readers and writers for JSONL.
package record

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// Record is a JSON object whose key order is preserved.
type Record struct {
	keys []string
	vals map[string]json.RawMessage
}

// New returns an empty record.
func New() *Record {
	return &Record{vals: map[string]json.RawMessage{}}
}

// Parse decodes a single JSON object, preserving key order.
func Parse(b []byte) (*Record, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, errors.New("the line is not a JSON object")
	}
	r := New()
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := kt.(string)
		if !ok {
			return nil, fmt.Errorf("invalid key %v", kt)
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		r.SetRaw(key, raw)
	}
	if _, err := dec.Token(); err != nil { // closing '}'
		return nil, err
	}
	if _, err := dec.Token(); err == nil {
		return nil, errors.New("unexpected data after the JSON object")
	}
	return r, nil
}

// Keys returns the keys in insertion order.
func (r *Record) Keys() []string {
	return append([]string(nil), r.keys...)
}

// Len returns the number of fields.
func (r *Record) Len() int { return len(r.keys) }

// Has reports whether the key exists.
func (r *Record) Has(key string) bool {
	_, ok := r.vals[key]
	return ok
}

// Raw returns the raw JSON value of a key.
func (r *Record) Raw(key string) (json.RawMessage, bool) {
	v, ok := r.vals[key]
	return v, ok
}

// SetRaw sets a raw JSON value, keeping the key position if it already exists.
func (r *Record) SetRaw(key string, raw json.RawMessage) {
	if _, ok := r.vals[key]; !ok {
		r.keys = append(r.keys, key)
	}
	r.vals[key] = append(json.RawMessage(nil), raw...)
}

// Set marshals v and stores it under key.
func (r *Record) Set(key string, v any) error {
	b, err := marshalNoEscape(v)
	if err != nil {
		return err
	}
	r.SetRaw(key, b)
	return nil
}

// SetString stores a string value.
func (r *Record) SetString(key, v string) {
	_ = r.Set(key, v)
}

// Delete removes a key.
func (r *Record) Delete(key string) {
	if _, ok := r.vals[key]; !ok {
		return
	}
	delete(r.vals, key)
	for i, k := range r.keys {
		if k == key {
			r.keys = append(r.keys[:i], r.keys[i+1:]...)
			break
		}
	}
}

// Kind describes the JSON type of a value.
type Kind int

const (
	KindMissing Kind = iota
	KindNull
	KindString
	KindNumber
	KindBool
	KindOther // object or array
)

// KindOf returns the JSON type of a field.
func (r *Record) KindOf(key string) Kind {
	raw, ok := r.vals[key]
	if !ok {
		return KindMissing
	}
	t := bytes.TrimSpace(raw)
	if len(t) == 0 {
		return KindMissing
	}
	switch t[0] {
	case 'n':
		return KindNull
	case '"':
		return KindString
	case 't', 'f':
		return KindBool
	case '{', '[':
		return KindOther
	default:
		return KindNumber
	}
}

// String returns a field as a string. Strings are decoded, numbers and booleans
// are returned as their JSON literal. Missing, null, objects and arrays return
// ok=false.
func (r *Record) String(key string) (string, bool) {
	raw, ok := r.vals[key]
	if !ok {
		return "", false
	}
	switch r.KindOf(key) {
	case KindString:
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", false
		}
		return s, true
	case KindNumber, KindBool:
		return string(bytes.TrimSpace(raw)), true
	default:
		return "", false
	}
}

// Clone returns a deep copy.
func (r *Record) Clone() *Record {
	c := New()
	for _, k := range r.keys {
		c.SetRaw(k, r.vals[k])
	}
	return c
}

// MarshalJSON encodes the record with its keys in order, on a single line.
func (r *Record) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range r.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, err := marshalNoEscape(k)
		if err != nil {
			return nil, err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		var compact bytes.Buffer
		if err := json.Compact(&compact, r.vals[k]); err != nil {
			return nil, err
		}
		buf.Write(compact.Bytes())
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func marshalNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// DedupKey normalizes a text for duplicate detection: case-folded, with
// whitespace collapsed and leading/trailing spaces removed.
func DedupKey(s string) string {
	var b strings.Builder
	space := false
	for _, r := range strings.TrimSpace(s) {
		if unicode.IsSpace(r) {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// ParseValue turns a command-line value into a JSON value: true/false/null and
// numbers keep their type only when written as json:<literal>; everything else
// is a string. Example: "json:1" -> 1, "1" -> "1".
func ParseValue(s string) json.RawMessage {
	if lit, ok := strings.CutPrefix(s, "json:"); ok && json.Valid([]byte(lit)) {
		return json.RawMessage(lit)
	}
	b, _ := marshalNoEscape(s)
	return b
}
