package store

import (
	"strings"
	"testing"
	"time"

	"lunarvow/internal/model"
	"lunarvow/internal/prompt"
	"lunarvow/internal/qq"
)

func TestAssistantRecipientCleanupIsExact(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"[你回复 啊这这.]: 好呀", "好呀"},
		{"[你回复 啊这这.]：好呀", "好呀"},
		{"[你回复 啊这这.] :  好呀", "好呀"},
		{"[你回复 啊这这.]: :笑死", ":笑死"},
		{"[你回复 啊这这.]: [你回复 啊这这.]： [你回复 啊这这.] : 好呀", "好呀"},
		{"[你回复 啊这这.]: [你回复 别人]: 好呀", "[你回复 别人]: 好呀"},
		{"[你回复 别人]: 好呀", "[你回复 别人]: 好呀"},
		{"前文 [你回复 啊这这.]: 好呀", "前文 [你回复 啊这这.]: 好呀"},
		{"[你回复 啊这这X]: 好呀", "[你回复 啊这这X]: 好呀"},
		{"[你回复 啊这这.] 正常引用", "[你回复 啊这这.] 正常引用"},
	} {
		if got := cleanAssistantHistory(tc.text, "啊这这."); got != tc.want {
			t.Fatalf("%q => %q, want %q", tc.text, got, tc.want)
		}
	}
}

func TestAssistantHistoryProjectionMatchesCleanedAndEarlyFallbackNames(t *testing.T) {
	meta := socialContext{Actor: "20001234", Speaker: "新名字"}
	for _, tc := range []struct{ text, originalSpeaker, want string }{
		{"[你回复 啊这这.]: 好呀", " \u200b啊这\n这. ", "好呀"},
		{"[你回复 群友·1234]: [你回复 群友·1234]：好呀", "新名字", "好呀"},
		{"[你回复 群友·1234]: 好呀", "", "好呀"},
		{"[你回复 新名字]: 好呀", "旧名字", "好呀"},
		{"[你回复 旧名字·1234]: 好呀", "旧名字", "好呀"},
		{"[你回复 群友·9999]: 好呀", "新名字", "[你回复 群友·9999]: 好呀"},
	} {
		if got := projectAssistantHistory(tc.text, tc.originalSpeaker, meta); got != tc.want {
			t.Fatalf("%q with %q => %q, want %q", tc.text, tc.originalSpeaker, got, tc.want)
		}
	}
}

func TestMemberNamesAgreeAcrossSocialReferences(t *testing.T) {
	names := map[string]string{"20001234": "同名", "20005678": "同名", "10001": "星奈"}
	c := socialContext{Actor: "20001234", Names: names, Account: "10001", Quoted: true, QuoteActor: "20005678",
		Segments: []qq.Segment{{Type: "at", Data: map[string]string{"qq": " 20005678 ", "name": "错误名字"}}}}
	if got := displayMember(names, c.Actor); got != "同名·1234" {
		t.Fatal(got)
	}
	if got := renderSocial("说的是你", c, true); got != "[回复 同名·5678] @同名·5678 说的是你" {
		t.Fatal(got)
	}
	if got := socialDirection(c); got != "@同名·5678 / 回复同名·5678" {
		t.Fatal(got)
	}
	if got := displayMember(nil, "20009", " 小南\n"); got != "小南" {
		t.Fatal(got)
	}
	if got := displayMember(nil, "20009", "\u200b\n"); got != "群友·0009" {
		t.Fatal(got)
	}
}

func TestOtherMemberNamedYouCannotAcquireBotIdentity(t *testing.T) {
	c := socialContext{Account: "10001", Names: map[string]string{"20002": "你"},
		Segments: []qq.Segment{{Type: "at", Data: map[string]string{"qq": "20002", "name": "星奈"}}}}
	if addressedToBot(c) {
		t.Fatal("display name was treated as bot identity")
	}
	got := groupTranscript([]model.Message{{Role: "user", Text: "@你 来玩"}}, "星奈", "小南", socialDirection(c), addressedToBot(c))
	if !strings.Contains(got[0].Text, "对方并未 @你/引用你") {
		t.Fatal(got)
	}
}

func TestProactiveGroupTranscriptKeepsThirdPersonAndEventIdentity(t *testing.T) {
	now := time.Now()
	history := []model.Message{
		{Role: "user", Speaker: "小北", Text: "[小北 10:00]: 今天打游戏吗 [图片]", Timestamp: now, EventID: "first"},
		{Role: "assistant", Text: "BOT_ONLY_ANSWER", Timestamp: now, EventID: "first"},
		{Role: "user", Speaker: "小南", Text: "[小南 10:01]: [回复 小北] @小北 你先来 [图片]", Timestamp: now, EventID: "candidate"},
	}
	got := groupTranscript(history, "星奈", "小南", "@小北 / 回复小北", false)
	wantRoles := []string{"user", "assistant", "user"}
	for i, m := range got {
		if m.Role != wantRoles[i] || m.Kind != "group_transcript" {
			t.Fatal("transcript changed source speaker role", m)
		}
	}
	if got[2].EventID != "candidate" || !strings.Contains(got[1].Text, "[星奈(你) ") {
		t.Fatal(got)
	}
	query := contextualMemoryQuery(got, "你先来")
	if !strings.Contains(query, "今天打游戏吗") || strings.Contains(query, "BOT_ONLY_ANSWER") {
		t.Fatal("bot reply polluted the memory retrieval query", query)
	}
	assembled := model.AssembleChat(prompt.DefaultPersona(), "", got)
	if len(assembled) != 2 || assembled[1].Role != "user" || assembled[1].Speaker != "" || !strings.Contains(assembled[1].Text, "客观第三人称群聊实录") ||
		!strings.Contains(assembled[1].Text, "实际对象：@小北 / 回复小北") || !strings.Contains(assembled[1].Text, "对方并未 @你/引用你") {
		t.Fatal(assembled)
	}
}
