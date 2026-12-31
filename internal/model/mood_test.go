package model

import (
	"context"
	"testing"

	"lunarvow/internal/prompt"
	"lunarvow/internal/rsi"
)

func TestDailyMoodAndCommentRoles(t *testing.T) {
	l := &roleLedger{}
	b := Uniform(Target{"fixture", "chat", ""})
	b["critic"] = Target{"fixture", "critic", ""}
	g := New(l, rsiAdapter(func(_ context.Context, _ Target, m []Message, n int) (Result, error) {
		if m[0].Text == prompt.MineBilibiliCommentStyle {
			return Result{Text: `{"expressions":[{"situation":"碰上反转","style_note":"先停半拍再反问"}]}`}, nil
		}
		if n != 1024 {
			t.Errorf("mood budget %d", n)
		}
		return Result{Text: `{"label":"有点期待","reason":"想去散步","energy":0.7,"snark":0,"valence":-0.1}`}, nil
	}), b, map[string]bool{"fixture": true})
	d, err := g.GenerateDailyMood(t.Context(), prompt.DefaultPersona(), "平静", "2026-12-31", []string{"跨年"})
	if err != nil || d.Label != "有点期待" || l.calls[0].Role != "summary" {
		t.Fatal(d, err, l.calls)
	}
	v, err := g.MineStyle(t.Context(), rsi.HumanStyleInput{Scope: "bilibili_comments", Snippets: []string{"这也行？"}}, nil)
	if err != nil || len(v.Expressions) != 1 || l.calls[1].Role != "critic" {
		t.Fatal(v, err, l.calls)
	}
}

func TestDailyMoodRejectsPartialOrOutOfRange(t *testing.T) {
	for _, v := range []string{`{"label":"期待","reason":"快放假了"}`, `{"label":"期待","reason":"快放假了","energy":1.1,"snark":0,"valence":0}`} {
		if _, err := parseDailyMood(v); err == nil {
			t.Fatal(v)
		}
	}
}
