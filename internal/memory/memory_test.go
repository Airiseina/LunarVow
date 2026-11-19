package memory

import "testing"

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
