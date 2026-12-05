// Package jsonobject extracts a model's JSON object without changing its schema.
package jsonobject

import (
	"errors"
	"regexp"
	"strings"
)

var thinking = regexp.MustCompile(`(?is)<think>.*?</think>|<analysis>.*?</analysis>`)

func Extract(raw string) (string, error) {
	raw = strings.TrimSpace(thinking.ReplaceAllString(raw, ""))
	start := strings.IndexByte(raw, '{')
	if start < 0 {
		return "", errors.New("missing JSON object")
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
	return "", errors.New("incomplete JSON object")
}
