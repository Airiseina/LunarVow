package strictjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

const MaxFrameBytes = 256 << 10

// Parse consumes the complete token stream before decoding into any DTO.
// Key equality is checked after JSON escape decoding, at every object depth.
func Parse(b []byte) (any, error) {
	if len(b) > MaxFrameBytes {
		return nil, errors.New("frame exceeds 256 KiB")
	}
	if !utf8.Valid(b) {
		return nil, errors.New("invalid UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	v, e := readValue(d)
	if e != nil {
		return nil, e
	}
	if _, e = d.Token(); e != io.EOF {
		return nil, errors.New("trailing JSON data")
	}
	return v, nil
}
func readValue(d *json.Decoder) (any, error) {
	t, e := d.Token()
	if e != nil {
		return nil, errors.New("invalid JSON")
	}
	switch token := t.(type) {
	case json.Delim:
		switch token {
		case '{':
			m := map[string]any{}
			for d.More() {
				k, e := d.Token()
				if e != nil {
					return nil, errors.New("invalid JSON object")
				}
				key, ok := k.(string)
				if !ok {
					return nil, errors.New("invalid JSON key")
				}
				if _, ok = m[key]; ok {
					return nil, errors.New("duplicate JSON key")
				}
				v, e := readValue(d)
				if e != nil {
					return nil, e
				}
				m[key] = v
			}
			if end, e := d.Token(); e != nil || end != json.Delim('}') {
				return nil, errors.New("invalid JSON object")
			}
			return m, nil
		case '[':
			a := []any{}
			for d.More() {
				v, e := readValue(d)
				if e != nil {
					return nil, e
				}
				a = append(a, v)
			}
			if end, e := d.Token(); e != nil || end != json.Delim(']') {
				return nil, errors.New("invalid JSON array")
			}
			return a, nil
		default:
			return nil, errors.New("invalid JSON delimiter")
		}
	default:
		return token, nil
	}
}
