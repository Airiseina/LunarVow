package jsonobject

import (
	"encoding/json"
	"testing"
)

func TestBooleanAcceptsCaseAndWhitespace(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{`true`, true}, {`false`, false}, {`"True"`, true},
		{`"False"`, false}, {`"  TRUE  "`, true}, {`" false "`, false},
	} {
		got, err := Boolean(json.RawMessage(tc.raw))
		if err != nil || got != tc.want {
			t.Fatalf("%s: got %v, %v", tc.raw, got, err)
		}
	}
	if _, err := Boolean(json.RawMessage(`"yes"`)); err == nil {
		t.Fatal("invalid boolean accepted")
	}
}
