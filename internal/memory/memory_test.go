package memory

import "testing"

func TestMemoryCommandsDoNotGrantAccess(t *testing.T) {
	for _, text := range []string{
		"允许模型使用：偏好", "允许模型记住：偏好=露营", "允许模型提炼：我喜欢露营",
		"分享记忆：偏好=12345", "群聊可提：偏好", "撤回分享：偏好", "仅本地记住：偏好=露营",
	} {
		if intent, ok := Parse(text); ok {
			t.Errorf("%q was dispatched as %q", text, intent.Kind)
		}
		if _, keep := LocalNote(text, "event"); keep {
			t.Errorf("%q created a fact in the mock classifier", text)
		}
	}
	if _, keep := LocalNote("记住：便签=早安", "event"); keep {
		t.Fatal("a name alone forced the fallback classifier to keep a greeting")
	}
}

func TestExplicitLocalRequestAndOrdinaryDiscussion(t *testing.T) {
	for _, line := range []string{"仅本地记住：明天的安排", "仅本地更正：安排=周六", "仅本地记住:安排=周日"} {
		if !LocalOnly(line) || CanClassify(line) {
			t.Errorf("explicit request missed: %q", line)
		}
	}
	for _, line := range []string{"图片里写着“不要上传”，是什么意思？", "游戏存档只在本地", "视频先不要上传", "这句话只存本地：明天的安排", "只存本地的旅行计划怎么备份？", "允许模型讨论：我最近开始学陶艺"} {
		if LocalOnly(line) || !CanClassify(line) {
			t.Errorf("ordinary discussion was blocked: %q", line)
		}
	}
}

func TestClassifiedDistinguishesSkipFromInvalidResult(t *testing.T) {
	const source = "周末喜欢听爵士。"
	if _, keep, err := Classified(`{"keep":false}`, source, "event"); err != nil || keep {
		t.Fatalf("valid skip: keep=%v err=%v", keep, err)
	}
	for _, raw := range []string{`{}`, "SKIP", `{"keep":true,"key":"爱好","value":"爵士","visibility":"public"}`} {
		if _, keep, err := Classified(raw, source, "event"); err == nil || keep {
			t.Fatalf("invalid extraction accepted: %s", raw)
		}
	}
	n, keep, err := Classified(`{"keep":true,"key":"爱好","value":"周末常玩模拟医院","visibility":"chat_shareable"}`, "周末总会和朋友一起玩《模拟医院》。", "event")
	if err != nil || !keep || !n.Public || n.Body != "周末常玩模拟医院" {
		t.Fatal("bot's paraphrase or group classification was lost", n, keep, err)
	}
}

func TestPrivacyChecksUseConcreteIdentifiers(t *testing.T) {
	for _, line := range []string{"中二病也要谈恋爱", "这个游戏好玩得别提了", "我的官服账号练得挺好", "密码学真有趣"} {
		if Sensitive(line) {
			t.Error("ordinary interest marked private", line)
		}
	}
	for _, line := range []string{"手机号13800138000", "身份证110101199001011234", "密码：aB_123", "替我保密", "别在群里说这件事"} {
		if !Sensitive(line) {
			t.Error("explicit private information missed", line)
		}
	}
}

func TestFixedRecallQuestions(t *testing.T) {
	facts := []Fact{
		{ID: 1, Key: "称呼", Body: "小白"},
		{ID: 2, Key: "偏好", Body: "不喜欢芒果"},
		{ID: 3, Key: "LunarVow版本", Body: "v1.3.0"},
		{ID: 4, Key: "发布日期", Body: "2026-11-17"},
		{ID: 5, Key: "常玩游戏", Body: "星露谷物语"},
		{ID: 6, Key: "宠物", Body: "橘猫"},
		{ID: 7, Key: "编辑器", Body: "VS Code"},
		{ID: 8, Key: "常用数据库", Body: "PostgreSQL"},
	}
	tests := []struct {
		q    string
		want int64
	}{
		{"你应该怎么称呼我", 1}, {"我叫什么名字", 1}, {"小白是谁", 1}, {"有什么昵称或称呼", 1},
		{"口味是什么", 2}, {"芒果我喜欢吗", 2}, {"我的爱好或偏好", 2}, {"我不喜欢芒果吗", 2},
		{"ＬＵＮＡＲＶＯＷ的版本", 3}, {"v1.3.0 是哪个版本", 3}, {"LunarVow", 3},
		{"发布日期是哪天", 4}, {"2026-11-17", 4}, {"发行的日期", 4},
		{"我们常玩什么游戏", 5}, {"星露谷物语", 5}, {"养什么宠物", 6}, {"橘猫", 6},
		{"vs code", 7}, {"编辑器是什么", 7}, {"POSTGRESQL", 8}, {"数据库选型", 8},
		{"宇宙中有外星人吗", 0},
	}
	for _, tt := range tests {
		t.Run(tt.q, func(t *testing.T) {
			got := Rank(tt.q, facts, 1)
			if tt.want == 0 {
				if len(got) != 0 {
					t.Fatal("irrelevant memory matched")
				}
				return
			}
			if len(got) != 1 || got[0].ID != tt.want {
				t.Fatalf("wanted %d, got %+v", tt.want, got)
			}
		})
	}
	if _, body, ok := Extract("我不喜欢芒果。"); !ok || body != "不喜欢芒果" {
		t.Fatal("negation was lost")
	}
}
