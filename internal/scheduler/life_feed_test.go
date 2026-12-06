package scheduler

import (
	"lunarvow/internal/jsonobject"
	"testing"
)

func TestLifeFeedTolerantStructuredResult(t *testing.T) {
	for _, raw := range []string{
		`{"interest_score":"8","summary":"一部有意思的番剧","impression":"看得很开心","tags":"番剧,搞笑","memory_worthy":"true"}`,
		"```json\n" + `{"interest_score":7.6,"impression":"看得很开心","tags":["番剧","搞笑"],"memory_worthy":true,"memory_type":"unknown"}` + "\n```",
		`{"interest_score":8,"summary":"看得很开心","tags":"番剧 搞笑","memory_worthy":true,"memory_type":123}`,
	} {
		r, err := parseLifeFeedResult(raw)
		if err != nil || r.InterestScore != 8 || r.Summary == "" || r.Impression == "" || len(r.Tags) != 2 || !r.MemoryWorthy || r.MemoryType != "semantic" {
			t.Fatal(r, err)
		}
	}
	r, err := parseLifeFeedResult(`{"interest_score":6,"summary":"只有摘要","tags":"音乐 爵士","memory_worthy":"false"}`)
	if err != nil || r.Impression != "只有摘要" || r.MemoryWorthy || len(r.Tags) != 2 {
		t.Fatal(r, err)
	}
}
func TestLifeFeedParseFailuresContainOnlyReasonCode(t *testing.T) {
	for _, tc := range []struct{ raw, reason string }{
		{"private_secret_fixture", "missing_json_object"},
		{`{interest_score:8,summary:"private_secret_fixture"}`, "invalid_json"},
		{`{"interest_score":"private_secret_fixture","summary":"hello"}`, "invalid_score"},
	} {
		_, err := parseLifeFeedResult(tc.raw)
		if jsonobject.Reason(err) != tc.reason {
			t.Fatal(tc.reason, err)
		}
	}
}
