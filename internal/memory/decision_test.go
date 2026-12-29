package memory

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestGroupMessageContextDoesNotChangeLocalDecision(t *testing.T) {
	for _, tc := range []struct {
		text, action, value string
		id                  int64
	}{
		{"记住：偏好=星露谷", "upsert", "星露谷", 0},
		{"忘记：偏好", "forget", "", 8},
		{"我下周去成都出差", "upsert", "我下周去成都出差", 0},
	} {
		in := Input{Kind: "group", Text: tc.text, MessageContext: "[张三]: @李四 [回复 李四] " + tc.text, Facts: []KnownFact{{ID: 8, Key: "偏好", Body: "旧偏好"}}}
		d := LocalDecision(in)
		if d.Action != tc.action || d.Value != tc.value || d.MemoryID != tc.id {
			t.Fatalf("%s: %+v", tc.text, d)
		}
		if !CanClassify(in.Text) {
			t.Fatal("group context changed admission")
		}
		if tc.id != 0 {
			if intent, ok := Parse(in.Text); !ok || intent.Kind != "forget" {
				t.Fatal("forget prefix changed", in.Text)
			}
		}
	}
	raw, err := json.Marshal(Input{Text: "你好"})
	if err != nil || strings.Contains(string(raw), "message_context") {
		t.Fatal("empty context should be omitted", string(raw), err)
	}
}

func TestFollowupDefaultsMissingOrNullDelayToZero(t *testing.T) {
	for _, delay := range []string{"", `,"delay_hours":null`, `,"delay_hours":0`} {
		d, err := ParseDecision(fmt.Sprintf(`{"followup":{"topic":"面试","summary":"关心进展"%s}}`, delay), Input{Kind: "dm"})
		if err != nil || d.Action != "none" || d.Followup == nil || d.Followup.DelayHours != 0 || d.ParseWarning != "" {
			t.Fatalf("%s: %+v, %v", delay, d, err)
		}
	}
	for _, delay := range []string{`"bad"`, `-1`, `121`} {
		d, err := ParseDecision(fmt.Sprintf(`{"action":"none","followup":{"topic":"面试","summary":"关心进展","delay_hours":%s}}`, delay), Input{Kind: "dm"})
		if err != nil || d.Followup != nil || d.ParseWarning != "invalid_followup" {
			t.Fatalf("%s: %+v, %v", delay, d, err)
		}
	}
}

func TestConversationalMemoryIntent(t *testing.T) {
	in := Input{Facts: []KnownFact{{ID: 8, Revision: 2, Key: "宠物", Body: "上个月领养了一只猫"}}}
	for _, tc := range []struct{ text, action, level string }{
		{"刚刚聊的养猫那件事你跟别人讲了也没有关系", "set_visibility", "chat_shareable"},
		{"刚才说的那个秘密别在群里提哈", "set_visibility", "private_only"},
		{"记住不要告诉别人哦", "set_visibility", "private_only"},
		{"我的宠物，群里聊这个也没事", "set_visibility", "chat_shareable"},
	} {
		in.Text = tc.text
		d := LocalDecision(in)
		if d.Action != tc.action || d.MemoryID != 8 || d.Visibility != tc.level {
			t.Fatalf("%q produced %+v", tc.text, d)
		}
		if _, command := Parse(tc.text); command {
			t.Fatal("natural conversation was intercepted")
		}
	}
	d := LocalDecision(Input{Text: "我下个月准备考雅思，记住不要告诉别人哦"})
	if d.Action != "upsert" || !d.Private || d.Visibility != "private_only" {
		t.Fatal(d)
	}
	d = LocalDecision(Input{Text: "这事替我保密", History: []Statement{{Role: "user", Text: "我下周去成都出差"}, {Role: "assistant", Text: "我准备去上海玩"}}})
	if d.Action != "upsert" || d.Value != "我下周去成都出差" || !d.Private {
		t.Fatal("reference lost the speaker", d)
	}
	d = LocalDecision(Input{Text: "我喜欢星露谷，记住不要告诉别人哦", Facts: []KnownFact{{ID: 9, Key: "偏好", Body: "星露谷"}}})
	if d.Action != "set_visibility" || d.MemoryID != 9 || d.Visibility != "private_only" {
		t.Fatal("privacy created a second fact and left the original public", d)
	}
}

func TestDisclosureRefusalsTakePrecedence(t *testing.T) {
	for _, text := range []string{
		"不可以在群里提我的偏好", "不 可以在群里提我的偏好", "别在群里提我的偏好", "不能在群里提我的偏好",
		"不要告诉别人我的偏好", "不可以告诉别人我的偏好", "不准在群里说我的偏好", "不能跟别人说我的偏好",
		"别跟别人提我的偏好", "不能告诉别人我喜欢拉面", "别跟别人提拉面", "不能说可以在群里提，我不可以告诉别人我的偏好",
		"莫在群里提我的偏好", "休跟别人说我的偏好", "勿告诉别人我的偏好", "不可在群里提我的偏好",
		"我的偏好以前可以在群里提，现在别在群里说了",
	} {
		in := Input{Text: text, Facts: []KnownFact{{ID: 1, Key: "宠物", Body: "金鱼"}, {ID: 2, Key: "偏好", Body: "拉面"}}}
		if !PrivateRequest(text) || ShareRequest(text) {
			t.Errorf("did not recognize refusal %q", text)
		}
		d := LocalDecision(in)
		if d.Action != "set_visibility" || d.MemoryID != 2 || !d.Private || d.Visibility != "private_only" {
			t.Errorf("%q: %+v", text, d)
		}
		d, err := ParseDecision(`{"action":"set_visibility","memory_id":2,"visibility":"chat_shareable"}`, in)
		if err != nil || d.Visibility != "private_only" || !d.Private {
			t.Errorf("model overrode refusal %q: %+v %v", text, d, err)
		}
	}
}

func TestDisclosureQuotesQuestionsAndHypotheses(t *testing.T) {
	for _, text := range []string{
		"他说可以在群里提，但我不想", "他说可以在群里提我的偏好", "“可以在群里提我的偏好”是他的原话",
		"如果我说可以在群里提我的偏好呢", "可以在群里提我的偏好吗", "可以告诉别人我喜欢拉面？",
		"我没说可以在群里提我的偏好", "我不是说可以在群里提我的偏好", "我喜欢拉面，“可以在群里提”这话是他说的",
	} {
		in := Input{Text: text, Facts: []KnownFact{{ID: 2, Key: "偏好", Body: "拉面"}}}
		if ShareRequest(text) || LocalDecision(in).Visibility == "chat_shareable" {
			t.Errorf("misread %q as consent", text)
		}
		d, err := ParseDecision(`{"action":"set_visibility","memory_id":2,"visibility":"chat_shareable"}`, in)
		if err != nil || d.Visibility == "chat_shareable" {
			t.Errorf("model misread %q as consent: %+v %v", text, d, err)
		}
	}
	for _, negation := range []string{"不", "别", "莫", "休", "没", "勿", "不要", "不能", "不可"} {
		if ShareRequest(negation + "可以在群里提我的偏好") {
			t.Error("ignored negation", negation)
		}
	}
}

func TestLocalShareRequiresSpecificTarget(t *testing.T) {
	in := Input{Facts: []KnownFact{{ID: 3, Key: "宠物", Body: "小金鱼"}, {ID: 4, Key: "偏好", Body: "拉面"}},
		History: []Statement{{Role: "user", Text: "我喜欢吃火锅"}}}
	for _, text := range []string{"群里聊这个也没事", "这个可以在群里提", "可以告诉别人这件事", "可以在群里提我的生日"} {
		in.Text = text
		if d := LocalDecision(in); d.Action != "none" {
			t.Errorf("%q picked unrelated fact or history: %+v", text, d)
		}
	}
	for _, text := range []string{"我喜欢吃拉面，这个可以在群里提", "可以在群里提我的偏好", "我的偏好在群里提也可以"} {
		in.Text = text
		d := LocalDecision(in)
		if !ShareRequest(text) || d.Action != "set_visibility" || d.MemoryID != 4 || d.Visibility != "chat_shareable" {
			t.Errorf("missing explicit consent %q: %+v", text, d)
		}
	}
	in.Facts = append(in.Facts, KnownFact{ID: 5, Key: "偏好·火锅", Body: "火锅"})
	in.Text = "可以在群里提我的偏好"
	if d := LocalDecision(in); d.Action != "none" {
		t.Error("ambiguous preference", d)
	}
	in.Text = "我喜欢吃拉面，这个可以在群里提"
	if d := LocalDecision(in); d.MemoryID != 4 || d.Visibility != "chat_shareable" {
		t.Error("wrong preference", d)
	}
	if d := LocalDecision(Input{Text: in.Text}); d.Action != "upsert" || d.Visibility != "chat_shareable" || d.Value != "吃拉面" {
		t.Error("new explicitly shared fact", d)
	}
	in.Text = "忘记：偏好"
	if d := LocalDecision(in); d.Action != "forget" || d.MemoryID != 4 {
		t.Error("explicit forget", d)
	}
}

func TestDecisionValidationAllowsSemanticControl(t *testing.T) {
	in := Input{Text: "你可以跟别人说这件事"}
	d, err := ParseDecision(`{"action":"set_visibility","memory_id":8,"visibility":"chat_shareable"}`, in)
	if err != nil || d.Action != "set_visibility" {
		t.Fatal(d, err)
	}
	d, err = ParseDecision(`{"action":"upsert","key":"密码","value":"密码：clear-text","visibility":"chat_shareable"}`, Input{Text: "记住我的密码"})
	if err != nil || d.Visibility != "private_only" {
		t.Fatal("hard identifier was made public", d, err)
	}
	d, err = ParseDecision(`{"action":"upsert","key":"密码","value":"fixture-pass","visibility":"chat_shareable"}`, Input{Text: "记住这件事"})
	if err != nil || d.Visibility != "private_only" {
		t.Fatal("credential label was ignored", d, err)
	}
	for _, phone := range []string{"+8613800138000", "138-0013-8000", "+86 138 0013 8000"} {
		if !HardSensitive(phone) {
			t.Fatal("formatted phone number was not recognized", phone)
		}
	}
}

func TestReminderFieldsSurviveIndependentDecoding(t *testing.T) {
	in := Input{Text: "5分钟后提醒我喝水", Kind: "dm", Now: "2026-12-06T14:00:00+08:00"}
	for _, tc := range []struct {
		raw    string
		action string
	}{
		{`{"action":"none","memory_id":null,"schedules":[{"kind":"reminder","fire_at":"2026-12-06T14:05:00+08:00","summary":"提醒对方喝水","target":"dm"}]}`, "none"},
		{`{"action":"none","memory_id":null,"schedules":[{"kind":"reminder","fire_at":"2026-12-06 14:05:00","summary":"提醒对方喝水"}],"anniversaries":"bad optional field","cancel_schedule_ids":["12"]}`, "none"},
		{`{"schedules":[{"kind":"reminder","fire_at":"2026-12-06 14:05","summary":"提醒对方喝水"}],"followup":{"topic":"喝水","summary":"可以关心一下","delay_hours":"1"}}`, "none"},
		{`{"action":"upsert","memory_id":null,"schedules":[{"kind":"reminder","fire_at":"2026-12-06 14:05","summary":"提醒对方喝水"}]}`, "none"},
		{`{"action":"upsert","key":"近况","value":"准备开始锻炼","schedules":[{"kind":"reminder","fire_at":"2026-12-06 14:05","summary":"提醒对方喝水"}]}`, "upsert"},
	} {
		d, err := ParseDecision(tc.raw, in)
		if err != nil || d.Action != tc.action || len(d.Schedules) != 1 || d.Schedules[0].Target != "dm" {
			t.Fatal(d, err)
		}
		if got := d.Schedules[0].FireAt.Format(time.RFC3339); got != "2026-12-06T14:05:00+08:00" {
			t.Fatal(got)
		}
		if d.Action == "upsert" && d.Visibility != "private_only" {
			t.Fatal(d)
		}
	}
	d, err := ParseDecision(`{"memory_id":null,"cancel_schedule_ids":["12",13,"bad"],"followup":{"topic":"面试","summary":"关心进展","delay_hours":2}}`, in)
	if err != nil || d.Action != "none" || len(d.CancelScheduleIDs) != 2 || d.Followup == nil {
		t.Fatal(d, err)
	}
}
