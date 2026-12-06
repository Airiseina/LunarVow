// Package jsonobject extracts a model's JSON object without changing its schema.
package jsonobject

import (
	"regexp"
	"strings"
)

var thinking = regexp.MustCompile(`(?is)<think>.*?</think>|<analysis>.*?</analysis>`)

func Clean(raw string) string { return strings.TrimSpace(thinking.ReplaceAllString(raw, "")) }

func Extract(raw string) (string, error) {
	raw = Clean(raw)
	start := strings.IndexByte(raw, '{')
	if start < 0 {
		return "", ParseError("missing_json_object")
	}
	depth, quoted, escape := 0, false, false
	for i := start; i < len(raw); i++ {
		c := raw[i]
		if quoted {
			if escape {
				escape = false
			} else if c == '\\' {
				escape = true
			} else if c == '"' {
				quoted = false
			}
			continue
		}
		switch c {
		case '"':
			quoted = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return raw[start : i+1], nil
			}
		}
	}
	return "", ParseError("incomplete_json_object")
}
