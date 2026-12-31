package store

import (
	"encoding/json"
	"testing"

	"lunarvow/internal/worker/profile"
)

func TestProfileTestAllowsPostOptionsWithoutContent(t *testing.T) {
	for _, raw := range []string{
		`{"ugc_right":64}`,
		`{"ugc_right":64,"images":["https://example.com/a.gif"]}`,
		`{"content":"  ","ugc_right":64}`,
	} {
		r, err := normalizeProfileTest(profile.Request{Action: "send_qzone_msg", Params: json.RawMessage(raw)})
		var got map[string]json.RawMessage
		if err != nil || json.Unmarshal(r.Params, &got) != nil || string(got["ugc_right"]) != "64" || got["content"] != nil {
			t.Fatalf("%s: %s, %v", raw, r.Params, err)
		}
		if _, err := profile.Normalize(r); (err == nil) != (got["images"] != nil) {
			t.Fatal("an incomplete post must still fail final/plugin validation")
		}
	}
	for _, raw := range []string{`{"ugc_right":999}`, `{"ugc_right":64,"images":[17]}`} {
		if _, err := normalizeProfileTest(profile.Request{Action: "send_qzone_msg", Params: json.RawMessage(raw)}); err == nil {
			t.Fatalf("invalid post options accepted: %s", raw)
		}
	}
}
