package task

import (
	"strings"
	"testing"
)

func TestNaturalSearchTermsAndEvidence(t *testing.T) {
	for _, raw := range []string{`{"kind":"lookup","query":"Go net/http: \"ServeMux\" (1.22), path/?","reason":{"fresh":true}}`, `{"kind":"lookup","query":"2026/11/27"}`} {
		if _, ok := ValidateDecision(raw, false, false); !ok {
			t.Fatal("ordinary search punctuation rejected", raw)
		}
	}
	for _, raw := range []string{`{"kind":"lookup","query":"a\u0000b"}`, `{"kind":"lookup","query":"a\nb"}`} {
		if _, ok := ValidateDecision(raw, false, false); ok {
			t.Fatal("control character accepted")
		}
	}
	body, links := Evidence([]Hit{{Title: "公开结果", URL: "http://example.org/result", Snippet: strings.Repeat("摘要", 200)}})
	if len(links) != 1 || !strings.Contains(body, strings.Repeat("摘要", 140)) || strings.Contains(body, strings.Repeat("摘要", 141)) {
		t.Fatal("HTTP result or 280-character excerpt was lost")
	}
}

func TestOnlyExternalQuestionsUseRouter(t *testing.T) {
	for _, line := range []string{"周末要不要一起打游戏？", "你今年喜欢什么？", "我们什么时候再聊？", "有哪些事让你开心？", "什么是友谊？", "周末在家睡了一天", "你最近怎么样？"} {
		if MayNeedLookup(line) {
			t.Errorf("casual chat entered the search router: %s", line)
		}
	}
	for _, line := range []string{"今天东京天气怎么样，适合穿我那件风衣吗？", "周末有哪些公开展览？", "帮我查一下演出票价", "Go 最近发布了什么版本？", "今年游戏大奖是谁拿的？", "那个游戏近期更新了哪些内容？", "最近星舰试飞有什么进展？"} {
		if !MayNeedLookup(line) {
			t.Errorf("live query skipped search: %s", line)
		}
	}
}

func TestVideoRoutePermissions(t *testing.T) {
	for _, feed := range []string{"popular", "recommend", "invalid"} {
		raw := `{"kind":"video_feed","feed":"` + feed + `"}`
		if _, ok := ValidateDecision(raw, false, true); ok {
			t.Fatal(raw)
		}
		if _, ok := ValidateDecision(raw, true, false); ok != (feed != "invalid") {
			t.Fatal(raw)
		}
	}
	for _, external := range []bool{false, true} {
		if _, ok := ValidateDecision(`{"kind":"video_forward"}`, true, external); ok != external {
			t.Fatal(external)
		}
	}
}
