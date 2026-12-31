//go:build integration

package store

import (
	"context"
	"testing"
	"time"

	"lunarvow/internal/model"
	"lunarvow/internal/rsi"
)

func TestMoodLeaseAndManualOverride(t *testing.T) {
	q := profileAssetDB(t)
	s := &RSI{Pool: q.Pool}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	now := time.Date(2026, 12, 31, 17, 0, 0, 0, time.UTC)
	in, ok, err := s.ClaimDailyAIMood(ctx, now, false)
	if !ok || err != nil || in.Today != "2027-01-01" {
		t.Fatal(in, err)
	}
	if _, ok, err = s.ClaimDailyAIMood(ctx, now, true); ok || err != nil {
		t.Fatal(ok, err)
	}
	if err = s.SetMood(ctx, "manual", "开心", "放假", .4, .3, .2, 180, "admin"); err != nil {
		t.Fatal(err)
	}
	q.NudgeMood(ctx, 1, 1, 1, "覆盖")
	d := model.DailyMoodDecision{Label: "发呆", Reason: "没睡好"}
	if _, err = s.SaveDailyAIMood(ctx, in, d); err == nil {
		t.Fatal("stale lease accepted")
	}
	m, _, _, _, err := s.InspectHumanStyle(ctx)
	if err != nil || m.Label != "开心" || m.Reason != "放假" || m.Energy != .3 {
		t.Fatal(m, err)
	}
	if _, ok, err = s.ClaimDailyAIMood(ctx, now, true); ok || err != nil {
		t.Fatal(ok, err)
	}
	if err = s.SetMood(ctx, "ai_auto", "", "", 0, 0, 0, 0, "admin"); err != nil {
		t.Fatal(err)
	}
	in, ok, err = s.ClaimDailyAIMood(ctx, now, false)
	if !ok || err != nil {
		t.Fatal(err)
	}
	if _, err = s.SaveDailyAIMood(ctx, in, d); err != nil {
		t.Fatal(err)
	}
	if _, ok, err = s.ClaimDailyAIMood(ctx, now, false); ok || err != nil {
		t.Fatal(ok, err)
	}
}

func TestBilibiliDailyMining(t *testing.T) {
	q := profileAssetDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err := q.Pool.Exec(ctx, `INSERT INTO bot_life_feeds(source_id,origin,kind,raw_meta) VALUES($1,'gateway','video','{"hot_comments":[{"text":"这也行？","likes":99}]}')`, q.SourceID)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	s := &RSI{Pool: q.Pool, MineStyle: func(_ context.Context, in rsi.HumanStyleInput, _ func(context.Context) bool) (rsi.HumanStyleResult, error) {
		calls++
		if in.Scope != "bilibili_comments" || len(in.Snippets) != 1 {
			t.Fatal(in)
		}
		return rsi.HumanStyleResult{Expressions: []rsi.ExpressionCandidate{{Situation: "剧情反转", StyleNote: "停顿后反问"}}, Jargons: []rsi.JargonCandidate{{Term: "整活", Meaning: "搞点新花样"}}}, nil
	}}
	for range 2 {
		if _, err = s.MineBilibiliCommentsBatch(ctx, q.SourceID, true); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 || batch2Count(t, q, "SELECT count(*) FROM bot_expression_patterns WHERE scope_key='bilibili_comments'") != 1 {
		t.Fatal(calls)
	}
}
