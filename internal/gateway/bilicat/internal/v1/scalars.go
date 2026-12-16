// Package v1 defines the BiliCat 1.0 wire contract. It uses only the Go standard
// library. Transport users must use DecodeWSFrame or the HTTP decoders before
// acting on input; encoding/json alone does not enforce the contract.
package v1

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const (
	ProtocolVersion = "1.0"
	Subprotocol     = "bilicat.v1"
	MaxFrameBytes   = 256 << 10
	utcPattern      = "^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\\.[0-9]+)?Z$"
)

type ID string
type Seq string
type UTC string
type UUID string

func decimal(s string, zero bool) bool {
	if zero && s == "0" {
		return true
	}
	if len(s) < 1 || len(s) > 40 || s[0] < '1' || s[0] > '9' {
		return false
	}
	for i := range s {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
func (s ID) Validate() error {
	if !decimal(string(s), false) {
		return errors.New("invalid ID")
	}
	return nil
}
func (s Seq) Validate() error {
	if !decimal(string(s), true) {
		return errors.New("invalid Seq")
	}
	return nil
}
func (s UTC) Validate() error {
	if !patternMatches(utcPattern, string(s)) {
		return errors.New("invalid UTC")
	}
	if _, err := time.Parse(time.RFC3339Nano, string(s)); err != nil {
		return errors.New("invalid UTC")
	}
	return nil
}

// UUID accepts canonical lower-case UUIDs of any version, as specified by §6.2.
// Installation identifiers must separately require v4 at their creation boundary.
func (s UUID) Validate() error {
	if len(s) != 36 {
		return errors.New("invalid UUID")
	}
	for i := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if s[i] != '-' {
				return errors.New("invalid UUID")
			}
			continue
		}
		if !(s[i] >= '0' && s[i] <= '9' || s[i] >= 'a' && s[i] <= 'f') {
			return errors.New("invalid UUID")
		}
	}
	return nil
}
func decodeScalar(b []byte, validate func(string) error) (string, error) {
	var s string
	if len(b) == 0 || b[0] != '"' || json.Unmarshal(b, &s) != nil {
		return "", errors.New("expected scalar string")
	}
	return s, validate(s)
}
func (s *ID) UnmarshalJSON(b []byte) error {
	v, e := decodeScalar(b, func(v string) error { return ID(v).Validate() })
	if e == nil {
		*s = ID(v)
	}
	return e
}
func (s *Seq) UnmarshalJSON(b []byte) error {
	v, e := decodeScalar(b, func(v string) error { return Seq(v).Validate() })
	if e == nil {
		*s = Seq(v)
	}
	return e
}
func (s *UTC) UnmarshalJSON(b []byte) error {
	v, e := decodeScalar(b, func(v string) error { return UTC(v).Validate() })
	if e == nil {
		*s = UTC(v)
	}
	return e
}
func (s *UUID) UnmarshalJSON(b []byte) error {
	v, e := decodeScalar(b, func(v string) error { return UUID(v).Validate() })
	if e == nil {
		*s = UUID(v)
	}
	return e
}

// CompareSeq compares validated canonical decimal strings without numeric conversion.
// Callers must validate inputs first. The result is always -1, 0, or 1.
func CompareSeq(a, b string) int {
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return strings.Compare(a, b)
}

// Null models the explicit HTTP session_id:null, never an omitted session field.
type Null struct{}

func (Null) MarshalJSON() ([]byte, error) { return []byte("null"), nil }
func (*Null) UnmarshalJSON(b []byte) error {
	if string(b) != "null" {
		return errors.New("expected null")
	}
	return nil
}

// NullableInt64 distinguishes an omitted optional platform_code from explicit
// null. Use with json:",omitzero" to preserve both wire forms on round trips.
type NullableInt64 struct {
	Value   *int64
	Present bool
}

func (n NullableInt64) IsZero() bool                 { return !n.Present }
func (n NullableInt64) MarshalJSON() ([]byte, error) { return json.Marshal(n.Value) }
func (n *NullableInt64) UnmarshalJSON(b []byte) error {
	n.Present = true
	return json.Unmarshal(b, &n.Value)
}
