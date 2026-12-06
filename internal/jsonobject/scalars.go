package jsonobject

import (
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"unicode"
)

// ParseError is a fixed diagnostic category, never model output or source text.
type ParseError string

func (e ParseError) Error() string { return string(e) }
func Reason(err error) string {
	var p ParseError
	if errors.As(err, &p) {
		return string(p)
	}
	return ""
}
func Number(raw json.RawMessage) (float64, error) {
	var n float64
	if len(raw) == 0 || string(raw) == "null" {
		return 0, ParseError("invalid_number")
	}
	if json.Unmarshal(raw, &n) != nil {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return 0, ParseError("invalid_number")
		}
		var err error
		n, err = strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil {
			return 0, ParseError("invalid_number")
		}
	}
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, ParseError("invalid_number")
	}
	return n, nil
}
func Integer(raw json.RawMessage) (int64, error) {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		s = string(raw)
	}
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0, ParseError("invalid_integer")
	}
	return n, nil
}
func Boolean(raw json.RawMessage) (bool, error) {
	var b bool
	if len(raw) == 0 || string(raw) == "null" {
		return false, ParseError("invalid_boolean")
	}
	if json.Unmarshal(raw, &b) == nil {
		return b, nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "true" {
			return true, nil
		}
		if s == "false" {
			return false, nil
		}
	}
	return false, ParseError("invalid_boolean")
}
func StringList(raw json.RawMessage) ([]string, error) {
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return list, nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || r == ',' || r == '，' }), nil
	}
	return nil, ParseError("invalid_string_list")
}
