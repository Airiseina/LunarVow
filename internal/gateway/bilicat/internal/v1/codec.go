package v1

import (
	"encoding/json"
	"errors"
	"fmt"
	"lunarvow/internal/gateway/internal/strictjson"

	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

func parseJSON(b []byte) (any, error) { return strictjson.Parse(b) }

var patterns sync.Map

func patternMatches(pattern, value string) bool {
	r, ok := patterns.Load(pattern)
	if !ok {
		r, _ = patterns.LoadOrStore(pattern, regexp.MustCompile(pattern))
	}
	return r.(*regexp.Regexp).MatchString(value)
}
func number(v any) (float64, bool) {
	s := ""
	switch n := v.(type) {
	case json.Number:
		s = string(n)
	case int64:
		s = fmt.Sprint(n)
	case int:
		s = fmt.Sprint(n)
	default:
		return 0, false
	}
	r, err := strconv.ParseFloat(s, 64)
	return r, err == nil
}
func equalLiteral(a, b any) bool {
	if ar, ok := number(a); ok {
		if br, ok := number(b); ok {
			return ar == br
		}
	}
	return reflect.DeepEqual(a, b)
}
func list(v any) []any {
	switch x := v.(type) {
	case []any:
		return x
	case []string:
		r := make([]any, len(x))
		for i := range x {
			r[i] = x[i]
		}
		return r
	}
	return nil
}
func validateSchema(s schema, v any, path string) error {
	fail := func(reason string) error { return fmt.Errorf("%s: %s", path, reason) }
	if ref, ok := s["$ref"].(string); ok {
		def, ok := contract.document["$defs"].(schema)[strings.TrimPrefix(ref, "#/$defs/")].(schema)
		if !ok {
			return fail("invalid schema reference")
		}
		if e := validateSchema(def, v, path); e != nil {
			return e
		}
	}
	for _, union := range []string{"oneOf", "anyOf"} {
		if branches, ok := s[union]; ok {
			matches := 0
			for _, b := range list(branches) {
				if validateSchema(b.(schema), v, path) == nil {
					matches++
				}
			}
			if matches == 0 || union == "oneOf" && matches != 1 {
				return fail("invalid union variant")
			}
		}
	}
	if c, ok := s["const"]; ok && !equalLiteral(c, v) {
		return fail("invalid constant")
	}
	if values, ok := s["enum"]; ok {
		found := false
		for _, e := range list(values) {
			if equalLiteral(e, v) {
				found = true
				break
			}
		}
		if !found {
			return fail("invalid enum")
		}
	}
	if typ, ok := s["type"].(string); ok {
		switch typ {
		case "null":
			if v != nil {
				return fail("expected null")
			}
		case "string":
			if _, ok := v.(string); !ok {
				return fail("expected string")
			}
		case "boolean":
			if _, ok := v.(bool); !ok {
				return fail("expected boolean")
			}
		case "number", "integer":
			_, ok := number(v)
			if typ == "integer" {
				raw, isNumber := v.(json.Number)
				if !isNumber {
					return fail("expected integer")
				}
				if _, err := strconv.ParseInt(string(raw), 10, 64); err != nil {
					return fail("expected bounded integer")
				}
			}
			if !ok {
				return fail("expected number")
			}
		case "array":
			if _, ok := v.([]any); !ok {
				return fail("expected array")
			}
		case "object":
			if _, ok := v.(map[string]any); !ok {
				return fail("expected object")
			}
		}
	}
	if obj, ok := v.(map[string]any); ok {
		props, _ := s["properties"].(schema)
		for _, r := range list(s["required"]) {
			if _, ok := obj[r.(string)]; !ok {
				return fail("missing required field " + r.(string))
			}
		}
		for k, val := range obj {
			if p, ok := props[k]; ok {
				if e := validateSchema(p.(schema), val, path+"."+k); e != nil {
					return e
				}
			} else if s["additionalProperties"] == false {
				return fail("unknown field")
			}
		}
	}
	if a, ok := v.([]any); ok {
		if item, ok := s["items"].(schema); ok {
			for _, val := range a {
				if e := validateSchema(item, val, path+"[]"); e != nil {
					return e
				}
			}
		}
	}
	if str, ok := v.(string); ok {
		if p, ok := s["pattern"].(string); ok && !patternMatches(p, str) {
			return fail("invalid scalar format")
		}
		if s["format"] == "date-time" {
			if UTC(str).Validate() != nil {
				return fail("invalid UTC")
			}
		}
	}
	if n, ok := number(v); ok {
		if min, ok := number(s["minimum"]); ok && n < min {
			return fail("below minimum")
		}
		if max, ok := number(s["maximum"]); ok && n > max {
			return fail("above maximum")
		}
	}
	return nil
}

// DecodeWSFrame requires a non-null canonical session UUID on every frame.
func DecodeWSFrame(b []byte) (Frame, error) { return decode(b, false, "") }

// DecodeHTTPActionRequest accepts only action.request with explicit session_id:null.
func DecodeHTTPActionRequest(b []byte) (Frame, error) { return decode(b, true, "action.request") }

// DecodeHTTPActionResponse accepts only action.response with explicit session_id:null.
func DecodeHTTPActionResponse(b []byte) (Frame, error) { return decode(b, true, "action.response") }
func decode(b []byte, http bool, expected string) (Frame, error) {
	v, e := parseJSON(b)
	if e != nil {
		return nil, e
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("expected frame object")
	}
	kind, _ := obj["type"].(string)
	if expected != "" && kind != expected {
		return nil, errors.New("unexpected HTTP frame type")
	}
	d, ok := obj["data"].(map[string]any)
	if !ok {
		return nil, errors.New("expected data object")
	}
	action, status, mode := "", "", ""
	if kind == "action.request" || kind == "action.response" {
		action, _ = d["action"].(string)
	}
	if kind == "action.response" {
		status, _ = d["status"].(string)
	}
	if kind == "meta.ready" {
		mode, _ = d["mode"].(string)
	}
	key := variantKey(kind, action, status, mode, http)
	variant, ok := contract.variants[key]
	if !ok {
		return nil, errors.New("unsupported frame variant")
	}
	if e = validateSchema(contract.schemas[key], v, "frame"); e != nil {
		return nil, e
	}
	if e = validateSemantics(kind, obj, d); e != nil {
		return nil, e
	}
	value := reflect.New(variant.typ).Interface()
	// encoding/json can fill a preselected concrete pointer held by an interface.
	switch f := value.(type) {
	case *Wire[IncomingData]:
		f.Data.Content = contentFor(d["content"].(map[string]any)["kind"].(string))
	case *Wire[ReadOrAdminResponse[Delivery]]:
		f.Data.Result = deliveryFor(d["result"].(map[string]any)["state"].(string))
	case *HTTPWire[ReadOrAdminResponse[Delivery]]:
		f.Data.Result = deliveryFor(d["result"].(map[string]any)["state"].(string))
	}
	if e = json.Unmarshal(b, value); e != nil {
		return nil, errors.New("cannot decode wire DTO")
	}
	return value.(Frame), nil
}
func contentFor(kind string) Content {
	switch kind {
	case "text":
		return &TextContent{}
	case "image":
		return &ImageContent{}
	case "video":
		return &VideoContent{}
	case "share":
		return &ShareContent{}
	default:
		return &UnsupportedContent{}
	}
}
func deliveryFor(state string) Delivery {
	switch state {
	case "confirmed":
		return &ConfirmedDelivery{}
	case "not_sent":
		return &NotSentDelivery{}
	default:
		return &UnresolvedDelivery{}
	}
}
func validateSemantics(kind string, obj, d map[string]any) error {
	self, _ := obj["self_id"].(string)
	peer, _ := d["peer_id"].(string)
	key, _ := d["msg_key"].(string)
	expected := ""
	switch kind {
	case "dm.message":
		expected = MessageEventID(ID(self), ID(peer), ID(key))
	case "dm.self_observed":
		expected = SelfEventID(ID(self), ID(peer), ID(key))
	case "dm.revoked":
		expected = RevokeEventID(ID(self), ID(peer), ID(key))
	case "dm.window_end":
		expected = WindowEndEventID(UUID(d["window_id"].(string)))
	}
	if expected != "" && d["event_id"] != expected {
		return errors.New("event_id does not match stable identity")
	}
	if kind == "action.response" && d["outcome"] == "confirmed" {
		if d["result"].(map[string]any)["action_id"] != d["action_id"] {
			return errors.New("receipt action_id mismatch")
		}
	}
	return nil
}

// EncodeFrame validates outgoing DTOs using the same strict path as incoming
// frames. Go strings are checked before Marshal can replace malformed UTF-8.
func EncodeFrame(frame Frame) ([]byte, error) {
	if frame == nil {
		return nil, errors.New("nil frame")
	}
	if !validStrings(reflect.ValueOf(frame)) {
		return nil, errors.New("invalid UTF-8 in DTO")
	}
	b, e := json.Marshal(frame)
	if e != nil {
		return nil, errors.New("cannot encode frame")
	}
	var base struct {
		SessionID json.RawMessage `json:"session_id"`
		Type      string          `json:"type"`
	}
	if json.Unmarshal(b, &base) != nil {
		return nil, errors.New("invalid frame")
	}
	if string(base.SessionID) == "null" {
		if base.Type == "action.request" {
			_, e = DecodeHTTPActionRequest(b)
		} else {
			_, e = DecodeHTTPActionResponse(b)
		}
	} else {
		_, e = DecodeWSFrame(b)
	}
	if e != nil {
		return nil, e
	}
	return b, nil
}
func validStrings(v reflect.Value) bool {
	if !v.IsValid() {
		return true
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			return validStrings(v.Elem())
		}
	case reflect.String:
		return utf8.ValidString(v.String())
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if !validStrings(v.Field(i)) {
				return false
			}
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			if !validStrings(v.Index(i)) {
				return false
			}
		}
	case reflect.Map:
		iter := v.MapRange()
		for iter.Next() {
			if !validStrings(iter.Key()) || !validStrings(iter.Value()) {
				return false
			}
		}
	}
	return true
}
