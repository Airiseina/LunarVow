package memory

import "testing"

func TestConversationalMemoryIntent(t *testing.T) {
	in := Input{Facts: []KnownFact{{ID: 8, Revision: 2, Key: "宠物", Body: "上个月领养了一只猫"}}}
	for _, tc := range []struct{ text, action, level string }{
		{"刚刚聊的养猫那件事你跟别人讲了也没有关系", "set_visibility", "chat_shareable"},
		{"刚才说的那个秘密别在群里提哈", "set_visibility", "private_only"},
		{"记住不要告诉别人哦", "set_visibility", "private_only"},
		{"群里聊这个也没事", "set_visibility", "chat_shareable"},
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
