package qq

import (
	"strings"
	"testing"
)

func TestForwardNormalization(t *testing.T) {
	for _, tc := range []struct{ id, want string }{{" opaque-id ", "opaque-id"}, {"", ""}, {strings.Repeat("a", 257), ""}, {"a\x00b", ""}} {
		m, reason := NewPolicy("10001", nil).Normalize(fixture(t, map[string]any{"message": []Segment{{Type: "forward", Data: map[string]string{"id": tc.id, "file": "/local/path"}}, {Type: "reply", Data: map[string]string{"id": "42", "quoted_bot": "1"}}}}))
		if reason != "" || m.Mentioned || !m.Observed {
			t.Fatal(m, reason)
		}
		count := 0
		for _, seg := range m.Segments {
			if seg.Type == "forward" {
				count++
				if seg.Data["id"] != tc.want || len(seg.Data) != 1 {
					t.Fatal(seg)
				}
			}
			if seg.Data["quoted_bot"] != "" {
				t.Fatal("untrusted snapshot admitted")
			}
		}
		if (count == 1) != (tc.want != "") {
			t.Fatal(m)
		}
	}
}
