package store

import (
	"strings"
	"testing"
	"time"
)

func TestManualMoodDoesNotDecay(t *testing.T) {
	now := time.Now()
	st := MoodState{ControlMode: "manual", Label: "等着放假", Reason: "想出去玩", Energy: .3, Valence: -.2, Snark: .6, UpdatedAt: now.AddDate(0, -1, 0)}
	if DecayMood(st, now) != st {
		t.Fatal("manual mood changed")
	}
	line := FormatMoodLine(st, now, "新的见闻")
	for _, part := range []string{st.Label, st.Reason, "0.3", "-0.2", "0.6"} {
		if !strings.Contains(line, part) {
			t.Fatal(line)
		}
	}
	if expressionsContext([]ExpressionRecord{{Situation: "无关", Support: 5}}, "global", " ") != "" {
		t.Fatal("unrelated expression in opening")
	}
}

func TestBilibiliCommentsFallback(t *testing.T) {
	raw := "视频正文\n\n评论区总结 Bot / 精选热评\n- 总结Bot（9赞）：摘要\n- 小明（3赞）：这也行？\n\n热门弹幕\n- 其他"
	if got := bilibiliComments(nil, raw); len(got) != 1 || got[0] != "这也行？" {
		t.Fatal(got)
	}
	if got := bilibiliComments([]byte(`[{"text":"新格式","likes":555}]`), raw); len(got) != 1 || got[0] != "新格式" {
		t.Fatal(got)
	}
}
