//go:build integration

package qqruntime_test

import (
	"context"
	"encoding/json"
	"fmt"
	"lunarvow/internal/napcat"
	"lunarvow/internal/qq"
	"lunarvow/internal/worker/profile"
	"strings"
	"testing"
	"time"
)

func TestQzoneFreshFeedFollowupDedupAndCooldown(t *testing.T) {
	f := phaseOneDB(t, "93971")
	profileConfig(t, f)
	const actor = "93972"
	f.set("friend", actor, 85)
	f.p.ProactiveDM = true
	if e := f.s.ConfigurePrivateChat(f.ctx, f.p); e != nil {
		t.Fatal(e)
	}
	var dmEnabled bool
	var dmStart, dmEnd int
	if e := f.pool.QueryRow(f.ctx, `SELECT enabled,active_start_hour,active_end_hour FROM proactive_dm_config`).Scan(&dmEnabled, &dmStart, &dmEnd); e != nil {
		t.Fatal(e)
	}
	f.sql(`UPDATE proactive_dm_config SET enabled=true,active_start_hour=0,active_end_hour=24`)
	t.Cleanup(func() {
		f.sql(`UPDATE proactive_dm_config SET enabled=$1,active_start_hour=$2,active_end_hour=$3`, dmEnabled, dmStart, dmEnd)
	})
	now := time.Now()
	feed := napcat.QzoneFeed{Uin: qq.ID(actor), TID: "fresh-post", Content: "终于打通了那个游戏", Abstime: now.Add(-time.Hour).Unix()}
	if _, e := f.s.PlanQzoneFeed(f.ctx, feed, now, true); e != nil {
		t.Fatal(e)
	}
	w := profile.Worker{Repo: f.s, Client: profileWire{friends: []string{actor}, send: func(context.Context, string, map[string]any) (napcat.Response, error) {
		zero := 0
		return napcat.Response{Status: "ok", Retcode: &zero, Data: json.RawMessage(`{"feeds":[]}`)}, nil
	}}, Decide: func(context.Context, string, json.RawMessage, profile.Material) (profile.Decision, error) {
		return profile.Decision{Action: "skip", DMFollowup: &profile.DMFollowup{Trigger: true, Topic: "游戏通关", Summary: "对方刚通关了共同喜欢的游戏"}}, nil
	}}
	if e := w.Tick(f.ctx, "qzone"); e != nil {
		t.Fatal(e)
	}
	if f.n(`SELECT count(*) FROM proactive_followups WHERE source_id=$1 AND source_kind='qzone_feed'`, f.s.SourceID) != 1 {
		t.Fatal("missing followup")
	}
	if added, e := f.s.PlanQzoneFeed(f.ctx, feed, now, true); e != nil || added {
		t.Fatal(added, e)
	}
	// A future regular heartbeat cooldown and short idle time do not suppress a fresh external event.
	f.sql(`UPDATE qq_relations SET proactive_suspended=true,unanswered_proactive_count=2,next_proactive_after=now()+interval '30 days',last_interaction_at=now()-interval '3 minutes' WHERE source_id=$1 AND actor_id=$2`, f.s.SourceID, actor)
	got, reason, e := f.s.SchedulePrivateChat(f.ctx, f.p, []string{actor}, time.Now())
	if e != nil || got != actor {
		t.Fatal(got, reason, e)
	}
	turn, e := f.s.ClaimTurn(f.ctx, "qzone-test", true)
	if e != nil || turn == nil {
		t.Fatal(turn, e)
	}
	contextText, e := f.s.PrepareContext(f.ctx, turn)
	if e != nil || !strings.Contains(fmt.Sprint(contextText), "你刚才刷 QQ 空间") {
		t.Fatal(contextText, e)
	}
	f.finish(turn, "刚刷到你通关了 最难的是哪段？")
	f.confirm()
	if f.n(`SELECT unanswered_proactive_count FROM qq_relations WHERE source_id=$1 AND actor_id=$2`, f.s.SourceID, actor) != 2 || f.n(`SELECT count(*) FROM qq_relations WHERE source_id=$1 AND actor_id=$2 AND proactive_suspended`, f.s.SourceID, actor) != 1 {
		t.Fatal("external delivery changed heartbeat fatigue")
	}

	var hours float64
	if e = f.pool.QueryRow(f.ctx, `SELECT extract(epoch FROM next_proactive_after-now())/3600 FROM qq_relations WHERE source_id=$1 AND actor_id=$2`, f.s.SourceID, actor).Scan(&hours); e != nil || hours < 23 || hours > 25 {
		t.Fatal(hours, e)
	}
}
