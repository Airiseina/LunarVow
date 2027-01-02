//go:build integration

package store

import (
	"fmt"
	"lunarvow/internal/prompt"
	"lunarvow/internal/qq"
	"lunarvow/internal/task"
	"lunarvow/internal/worker/profile"
	"strings"
	"testing"
	"time"
)

func TestPassiveProfileHistory(t *testing.T) {
	s := profileAssetDB(t)
	ctx := t.Context()
	if got, err := s.recentPublicProfileContext(ctx); err != nil || got != "" {
		t.Fatal(got, err)
	}
	group := openingGroup(t, s)
	batch2Exec(t, s, `INSERT INTO bot_profile_actions(source_id,module,action,origin,state,done_at,dedup_key,payload) VALUES
	($1,'qzone','send_qzone_msg','bot','done',now()-interval '5 days','post','{"ugc_right":1,"content":"公开晚霞"}'),
	($1,'qzone','send_qzone_msg','bot','done',now(),'image','{"ugc_right":4,"images":["base64://secret"]}'),
	($1,'qzone','send_qzone_msg','bot','done',now(),'private','{"ugc_right":64,"content":"仅自己可见"}'),
	($1,'qzone','send_qzone_msg','bot','done',now(),'targets','{"ugc_right":4,"target_uins":["123"],"content":"定向可见"}'),
	($1,'profile','set_self_longnick','bot','done',now(),'sig','{"longNick":"晚风温柔"}'),
	($1,'profile','set_self_longnick','bot','done',now()-interval '1 day','old','{"longNick":"昨天的雨"}'),
	($1,'profile','set_self_longnick','bot','failed',now(),'failed','{"longNick":"未发布"}')`, s.SourceID)
	check := func(tr *Turn, want bool) {
		t.Helper()
		input, err := s.PrepareContext(ctx, tr)
		if err != nil || len(input) == 0 {
			t.Fatal(tr.EventKind, err)
		}
		var history string
		for _, m := range input {
			if strings.Contains(m.Text, "<bot_profile_history ") {
				history = m.Text
			}
			for _, forbidden := range []string{"仅自己可见", "定向可见", "base64://secret", "未发布"} {
				if strings.Contains(m.Text, forbidden) {
					t.Fatal("unexpected profile data", forbidden)
				}
			}
		}
		if (history != "") != want {
			t.Fatalf("%s: history=%q", tr.EventKind, history)
		}
		if want {
			for _, txt := range []string{"公开晚霞", "发了一条配图/表情包说说", "晚风温柔", "昨天的雨"} {
				if !strings.Contains(history, txt) {
					t.Error("missing", txt, history)
				}
			}
		}
	}
	p := qq.NewPolicy(s.Account, nil)
	var dm string
	for i, body := range []string{"今晚吃什么", "你空间的说说和个签什么意思", "为啥发那个"} {
		raw := fmt.Sprintf(`{"post_type":"message","message_type":"private","sub_type":"friend","self_id":10001,"user_id":20001,"message_id":%d,"time":%d,"message":[{"type":"text","data":{"text":%q}}]}`, i+10, time.Now().Unix(), body)
		m, why := p.Normalize([]byte(raw))
		if why != "" {
			t.Fatal(why)
		}
		if ok, err := s.AcceptChat(ctx, m, p, ChatIngress{Roster: qq.GroupRoster{SenderIsFriend: true}}); !ok || err != nil {
			t.Fatal(ok, err)
		}
		tr, err := s.ClaimTurn(ctx, "profile")
		if err != nil || tr == nil {
			t.Fatal(tr, err)
		}
		dm = tr.Thread
		check(tr, i > 0)
		if err := s.FinishTurn(ctx, tr, "嗯", "", p); err != nil {
			t.Fatal(err)
		}
	}
	batch2Exec(t, s, `UPDATE qq_relations SET score=90 WHERE source_id=$1 AND actor_id='20001'`, s.SourceID)
	open := openingEvent(t, s, dm, "qq_dm_open", "", nil)
	batch2Exec(t, s, `UPDATE events SET actor_id='20001' WHERE id=$1`, open.Event)
	open, err := s.ClaimTurn(ctx, "profile-open", true)
	if err != nil || open == nil {
		t.Fatal(open, err)
	}
	open.Message.Text = "空间"
	check(open, false)
	open = openingEvent(t, s, group, "qq_group_open", "life_feed", nil)
	open.Proactive = true
	open.Message.Text = "个签"
	check(open, false)
}

func openingGroup(t *testing.T, s *QQStore) string {
	t.Helper()
	s.Account = "10001"
	if _, e := s.Pool.Exec(t.Context(), `UPDATE sources SET account_id=$2 WHERE id=$1`, s.SourceID, s.Account); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Pool.Exec(t.Context(), `UPDATE proactive_group_config SET enabled=true`); e != nil {
		t.Fatal(e)
	}
	p := qq.NewPolicy(s.Account, nil)
	if _, e := s.AcceptChat(t.Context(), anchorMessage(t, p, 1, "20001", "postgres database query", "", s.Account), p, ChatIngress{Roster: qq.GroupRoster{SenderIsFriend: true}}); e != nil {
		t.Fatal(e)
	}
	var thread string
	if e := s.Pool.QueryRow(t.Context(), `UPDATE qq_group_activity SET score=90 RETURNING thread_id::text`).Scan(&thread); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Pool.Exec(t.Context(), `UPDATE events SET chat_pending=false WHERE source_id=$1`, s.SourceID); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Pool.Exec(t.Context(), `UPDATE qq_relations SET score=90 WHERE source_id=$1`, s.SourceID); e != nil {
		t.Fatal(e)
	}
	return thread
}
func openingFeed(t *testing.T, s *QQStore, title string) int64 {
	t.Helper()
	var id int64
	if e := s.Pool.QueryRow(t.Context(), `INSERT INTO bot_life_feeds(source_id,origin,idempotency_key,kind,title,url,summary,impression,state,interest_score,summarized_at) VALUES($1,'surf',$2,'article',$2,'https://example.com/'||$2,$2,'这个细节挺好笑','ready',9,now()) RETURNING id`, s.SourceID, title).Scan(&id); e != nil {
		t.Fatal(e)
	}
	return id
}
func openingEvent(t *testing.T, s *QQStore, thread, kind, angle string, feed *int64) *Turn {
	t.Helper()
	tr := &Turn{Thread: thread, EventKind: kind, Message: qq.Message{Kind: "group", Group: "30001", Actor: s.Account}}
	e := s.Pool.QueryRow(t.Context(), `WITH p AS(UPDATE threads SET next_seq=next_seq+1 WHERE id=$2 RETURNING next_seq-1 seq)
 INSERT INTO events(source_id,thread_id,seq,actor_id,dedup_key,kind,open_angle,open_feed_id,chat_pending,proactive_until,occurred_at)
 SELECT $1,$2,seq,$3,'test-open:'||seq,$4,nullif($5,''),$6,true,now()+interval '2 minutes',now() FROM p RETURNING id::text,seq`, s.SourceID, thread, s.Account, kind, angle, feed).Scan(&tr.Event, &tr.Watermark)
	if e != nil {
		t.Fatal(e)
	}
	return tr
}
func TestOpeningContextExactFeedPrivacyAndDelivery(t *testing.T) {
	s := profileAssetDB(t)
	ctx := t.Context()
	thread := openingGroup(t, s)
	selected := openingFeed(t, s, "SELECTED")
	openingFeed(t, s, "UNRELATED")
	for _, level := range []string{"chat_shareable", "private_only"} {
		if _, e := s.Pool.Exec(ctx, `INSERT INTO user_memories(source_id,thread_id,subject,fact_key,body,visibility,visibility_level,external_allowed,admin_curated,revision) VALUES($1,$2,'20001',$3,$3,'GROUP_ONLY',$3,true,true,1)`, s.SourceID, thread, level); e != nil {
			t.Fatal(e)
		}
	}
	tr := openingEvent(t, s, thread, "qq_group_open", "group_care", nil)
	if _, e := s.Pool.Exec(ctx, `UPDATE events SET open_memory_id=(SELECT m.id `+freshGroupCare+` LIMIT 1) WHERE id=$3`, s.SourceID, thread, tr.Event); e != nil {
		t.Fatal(e)
	}
	input, e := s.scheduledContext(ctx, tr)
	if e != nil {
		t.Fatal(e)
	}
	var text string
	for _, m := range input {
		text += m.Text
	}
	if strings.Contains(text, "private_only") || !strings.Contains(text, "chat_shareable") {
		t.Fatal("group privacy", text)
	}
	if c := input[0].Context; prompt.DefaultPersona().Relationship(c.Group, c.Score, c.ActorFriend, c.ActorScore) != prompt.DefaultPersona().AffinityHigh {
		t.Fatal(c)
	}
	for _, tc := range []struct {
		kind string
		feed *int64
		want bool
	}{{"external_event", &selected, true}, {"self_timer", nil, false}, {"self_timer", &selected, true}} {
		if _, e = s.Pool.Exec(ctx, `DELETE FROM bot_schedules WHERE fired_event_id=$1`, tr.Event); e != nil {
			t.Fatal(e)
		}
		if _, e = s.Pool.Exec(ctx, `INSERT INTO bot_schedules(source_id,kind,target_kind,target_id,created_by,fire_at,expires_at,context_summary,visibility_level,feed_id,fired_event_id,dedup_key) VALUES($1,$2,'group','30001','bot',now(),now()+interval '1 hour','约定','chat_shareable',$3,$4,$2)`, s.SourceID, tc.kind, tc.feed, tr.Event); e != nil {
			t.Fatal(e)
		}
		tr.EventKind = "qq_schedule_fire"
		tr.ScheduleKind = tc.kind
		input, e = s.scheduledContext(ctx, tr)
		if e != nil {
			t.Fatal(e)
		}
		text = ""
		for _, m := range input {
			text += m.Text
		}
		if strings.Contains(text, "UNRELATED") || strings.Contains(text, "SELECTED") != tc.want || tc.want && !strings.Contains(text, "https://example.com/SELECTED") {
			t.Fatal(tc, text)
		}
	}
	if _, e = s.Pool.Exec(ctx, `DELETE FROM bot_schedules WHERE fired_event_id=$1`, tr.Event); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Pool.Exec(ctx, `UPDATE events SET kind='qq_group_open',open_angle='life_feed',open_feed_id=$2 WHERE id=$1`, tr.Event, selected); e != nil {
		t.Fatal(e)
	}
	turn, e := s.ClaimTurn(ctx, "open-test", true)
	if e != nil || turn == nil {
		t.Fatal(turn, e)
	}
	p := qq.NewPolicy(s.Account, nil)
	if e = s.FinishTurn(ctx, turn, "", "", p); e != nil {
		t.Fatal(e)
	}
	var count int
	var angle string
	if e = s.Pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM bot_feed_deliveries),coalesce(last_open_angle,'') FROM qq_group_activity WHERE thread_id=$1`, thread).Scan(&count, &angle); e != nil || count != 0 || angle != "" {
		t.Fatal(count, angle, e)
	}
	next := openingEvent(t, s, thread, "qq_group_open", "life_feed", &selected)
	if _, e = s.Pool.Exec(ctx, `INSERT INTO bot_feed_claims(source_id,feed_key,feed_id,owner_kind,owner_id) SELECT source_id,bot_feed_key(f),id,'group_open',$2 FROM bot_life_feeds f WHERE id=$1`, selected, next.Event); e != nil {
		t.Fatal(e)
	}
	turn, e = s.ClaimTurn(ctx, "open-test", true)
	if e != nil || turn == nil {
		t.Fatal(turn, e)
	}
	if e = s.FinishTurn(ctx, turn, "刚刷到这个挺好笑 https://example.com/SELECTED", "", p); e != nil {
		t.Fatal(e)
	}
	delivery, e := s.Claim(ctx, "open-send", p)
	if e != nil || delivery == nil {
		t.Fatal(delivery, e)
	}
	// Unknown delivery retains the reservation until the receipt arrives.
	if e = s.Finish(ctx, delivery.ActionID, delivery.Fence, "unknown", "timeout", ""); e != nil {
		t.Fatal(e)
	}
	var owner string
	if e = s.Pool.QueryRow(ctx, `SELECT owner_kind FROM bot_feed_claims WHERE source_id=$1 AND feed_id=$2`, s.SourceID, selected).Scan(&owner); e != nil || owner != "group_open" {
		t.Fatal(owner, e)
	}
	for range 2 {
		if e = s.Finish(ctx, delivery.ActionID, delivery.Fence, "confirmed", "", "90001"); e != nil {
			t.Fatal(e)
		}
	}
	if e = s.Pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM bot_feed_deliveries),coalesce(last_open_angle,'') FROM qq_group_activity WHERE thread_id=$1`, thread).Scan(&count, &angle); e != nil || count != 1 || angle != "life_feed" {
		t.Fatal(count, angle, e)
	}
	if e = s.Pool.QueryRow(ctx, `SELECT owner_kind FROM bot_feed_claims WHERE source_id=$1 AND feed_id=$2`, s.SourceID, selected).Scan(&owner); e != nil || owner != "confirmed" {
		t.Fatal(owner, e)
	}
}

func TestMoodNudgePersistsReasonAge(t *testing.T) {
	s := profileAssetDB(t)
	ctx := t.Context()
	at := time.Now().Add(-7 * time.Hour)
	if _, e := s.Pool.Exec(ctx, `INSERT INTO bot_mood_state(source_id,reason,updated_at,reason_updated_at) VALUES($1,'旧原因',now(),$2)`, s.SourceID, at); e != nil {
		t.Fatal(e)
	}
	s.NudgeMood(ctx, .01, .01, .01, "")
	var reason string
	var reasonAt *time.Time
	if e := s.Pool.QueryRow(ctx, `SELECT reason,reason_updated_at FROM bot_mood_state WHERE source_id=$1`, s.SourceID).Scan(&reason, &reasonAt); e != nil || reason != "" || reasonAt != nil {
		t.Fatal(reason, reasonAt, e)
	}
	s.NudgeMood(ctx, 0, 0, 0, "新原因")
	if e := s.Pool.QueryRow(ctx, `SELECT reason_updated_at FROM bot_mood_state WHERE source_id=$1`, s.SourceID).Scan(&at); e != nil {
		t.Fatal(e)
	}
	s.NudgeMood(ctx, .01, 0, 0, "")
	if e := s.Pool.QueryRow(ctx, `SELECT reason,reason_updated_at FROM bot_mood_state WHERE source_id=$1`, s.SourceID).Scan(&reason, &reasonAt); e != nil || reason != "新原因" || reasonAt == nil || !reasonAt.Equal(at) {
		t.Fatal(reason, reasonAt, at, e)
	}
}

func TestFeedDedupGroupRoutingAndQzoneDelivery(t *testing.T) {
	s := profileAssetDB(t)
	ctx := t.Context()
	thread := openingGroup(t, s)
	if e := s.FinishSurf(ctx, time.Now(), 1, []task.Hit{{Title: "原文", URL: "https://example.com/item/?utm_source=surf&x=1", Snippet: "postgres database"}}, false); e != nil {
		t.Fatal(e)
	}
	if e := s.FinishSurf(ctx, time.Now().Add(24*time.Hour), 2, []task.Hit{{Title: "重复", URL: "https://example.com/item?x=1#anchor", Snippet: "postgres"}}, false); e != nil {
		t.Fatal(e)
	}
	var count int
	if e := s.Pool.QueryRow(ctx, `SELECT count(*) FROM bot_life_feeds WHERE source_id=$1`, s.SourceID).Scan(&count); e != nil || count != 1 {
		t.Fatal(count, e)
	}

	if _, e := s.Pool.Exec(ctx, `INSERT INTO external_plugins(plugin_id,name,version) VALUES('rss-other','Other','1')`); e != nil {
		t.Fatal(e)
	}
	external := ExternalPlugins{Pool: s.Pool, SourceID: s.SourceID}
	duplicateID, duplicate, e := external.AddLifeFeed(ctx, "rss-other", LifeFeed{IdempotencyKey: "another-plugin", Kind: "article", Title: "同一原文", URL: "https://example.com/item?utm_medium=plugin&x=1", Meta: []byte(`{}`), Images: []string{}})
	if e != nil || !duplicate || duplicateID == 0 {
		t.Fatal(duplicateID, duplicate, e)
	}
	feed := openingFeed(t, s, "空间素材")
	tx, e := s.Pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(ctx)
	groups, e := feedGroupCandidates(ctx, tx, s.SourceID, feed)
	if e != nil || len(groups) != 1 {
		t.Fatal(groups, e)
	}
	if _, e = tx.Exec(ctx, `INSERT INTO bot_feed_deliveries(source_id,feed_id,channel_kind,target_id) VALUES($1,$2,'group_open','30001')`, s.SourceID, feed); e != nil {
		t.Fatal(e)
	}
	groups, e = feedGroupCandidates(ctx, tx, s.SourceID, feed)
	if e != nil || len(groups) != 0 {
		t.Fatal(groups, e)
	}
	if e = tx.Commit(ctx); e != nil {
		t.Fatal(e)
	}
	for _, level := range []string{"chat_shareable", "private_only"} {
		if _, e = s.Pool.Exec(ctx, `INSERT INTO user_memories(source_id,subject,fact_key,body,visibility,visibility_level,external_allowed,admin_curated,thread_id) VALUES($1,'20001',$2,$2,'PRIVATE',$2,true,true,$3)`, s.SourceID, level, thread); e != nil {
			t.Fatal(e)
		}
	}
	m, e := s.ProfileMaterial(ctx, "20001")
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(strings.Join(m.Friend, " "), "private_only") || len(m.Feeds) != 0 || m.LifeState == "" {
		t.Fatal(m)
	}
	feed = openingFeed(t, s, "全新空间素材")
	var action int64
	if e = s.Pool.QueryRow(ctx, `INSERT INTO bot_profile_actions(source_id,module,action,origin,payload,dedup_key,state) VALUES($1,'qzone','send_qzone_msg','bot','{"content":"随口吐槽","ugc_right":4}','post-test','running') RETURNING id`, s.SourceID).Scan(&action); e != nil {
		t.Fatal(e)
	}
	if _, e = s.FinishProfile(ctx, profile.Action{ID: action, Module: "qzone", Action: "send_qzone_msg", FeedID: feed, Params: []byte(`{"content":"随口吐槽"}`)}, "done", "", false, time.Now()); e != nil {
		t.Fatal(e)
	}
	m, e = s.ProfileMaterial(ctx, "")
	if e != nil || len(m.Feeds) != 0 {
		t.Fatal(m.Feeds, e)
	}
	if e = s.Pool.QueryRow(ctx, `SELECT count(*) FROM user_memories WHERE subject='bot_self' AND fact_key LIKE '形象与空间:%'`).Scan(&count); e != nil || count != 0 {
		t.Fatal(count, e)
	}
}

func TestSelfMemoryRecallRetainsOriginalURL(t *testing.T) {
	s := profileAssetDB(t)
	ctx := t.Context()
	thread := openingGroup(t, s)
	feed := openingFeed(t, s, "原始链接")
	var id int64
	if e := s.Pool.QueryRow(ctx, `INSERT INTO user_memories(source_id,subject,fact_key,body,visibility,visibility_level,external_allowed) VALUES($1,'bot_self','原始链接','公开摘要','BOT_PUBLIC','chat_shareable',true) RETURNING id`, s.SourceID).Scan(&id); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Pool.Exec(ctx, `UPDATE bot_life_feeds SET promoted_memory_id=$2 WHERE id=$1`, feed, id); e != nil {
		t.Fatal(e)
	}
	args := scopeArgs(AccessScope{Source: s.SourceID, Thread: thread, Actor: "20001", Kind: "group", Group: "30001"}, "原始链接")
	facts, e := s.recallFacts(ctx, args, "")
	if e != nil || len(facts) != 1 || !strings.Contains(memoryFactLine(facts[0], "20001"), "https://example.com/原始链接") {
		t.Fatal(facts, e)
	}
}

func TestFeedDeliveryFallsBackToActorWhenDMOwnerIsNull(t *testing.T) {
	s := profileAssetDB(t)
	ctx := t.Context()
	feed := openingFeed(t, s, "NULL_OWNER_FEED")
	var thread, event, turn, action string
	if e := s.Pool.QueryRow(ctx, `INSERT INTO threads(logical_key,kind) VALUES('null-owner-test','dm') RETURNING id::text`).Scan(&thread); e != nil {
		t.Fatal(e)
	}
	if e := s.Pool.QueryRow(ctx, `INSERT INTO events(source_id,thread_id,seq,actor_id,dedup_key,kind) VALUES($1,$2,1,'20001','null-owner-event','qq_schedule_fire') RETURNING id::text`, s.SourceID, thread).Scan(&event); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Pool.Exec(ctx, `INSERT INTO bot_schedules(source_id,kind,target_kind,target_id,created_by,fire_at,expires_at,context_summary,visibility_level,feed_id,fired_event_id,dedup_key) VALUES($1,'external_event','dm','20001','bot',now(),now()+interval '1 hour','公开见闻','private_only',$2,$3,'null-owner-schedule')`, s.SourceID, feed, event); e != nil {
		t.Fatal(e)
	}
	if e := s.Pool.QueryRow(ctx, `INSERT INTO turns(thread_id,input_event_id,input_watermark,status) VALUES($1,$2,1,'completed') RETURNING id::text`, thread, event).Scan(&turn); e != nil {
		t.Fatal(e)
	}
	if e := s.Pool.QueryRow(ctx, `INSERT INTO actions(source_id,thread_id,turn_id,event_id,actor_account,operation,destination,payload_hash,idempotency_key,policy_revision,status) VALUES($1,$2,$3,$4,'10001','send_message','dm:20001','hash','null-owner-action',0,'confirmed') RETURNING id::text`, s.SourceID, thread, turn, event).Scan(&action); e != nil {
		t.Fatal(e)
	}
	tx, e := s.Pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(ctx)
	if e = s.recordFeedDelivery(ctx, tx, action); e != nil {
		t.Fatal(e)
	}
	if e = tx.Commit(ctx); e != nil {
		t.Fatal(e)
	}
	var target string
	if e = s.Pool.QueryRow(ctx, `SELECT target_id FROM bot_feed_deliveries WHERE source_id=$1 AND feed_id=$2`, s.SourceID, feed).Scan(&target); e != nil || target != "dm:20001" {
		t.Fatal(target, e)
	}
}

func TestSharedVideoClaimSilenceAndCover(t *testing.T) {
	s := profileAssetDB(t)
	ctx := t.Context()
	thread := openingGroup(t, s)
	first, second := openingFeed(t, s, "first"), openingFeed(t, s, "second")
	if _, err := s.Pool.Exec(ctx, `UPDATE bot_life_feeds SET video_bvid='BV1234567890',raw_meta='{"pic_url":"https://example.com/p.jpg"}' WHERE source_id=$1`, s.SourceID); err != nil {
		t.Fatal(err)
	}
	tr := openingEvent(t, s, thread, "qq_group_open", "life_feed", &first)
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if ok, e := claimFeed(ctx, tx, s.SourceID, first, "group_open", tr.Event); e != nil || !ok {
		t.Fatal(ok, e)
	}
	if ok, e := claimFeed(ctx, tx, s.SourceID, second, "schedule", "2"); e != nil || ok {
		t.Fatal(ok, e)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = s.scheduledContext(ctx, tr); err != nil || tr.ScheduledVideo == nil || tr.ScheduledVideo.PicURL != "https://example.com/p.jpg" {
		t.Fatal(err, tr.ScheduledVideo)
	}
	turn, err := s.ClaimTurn(ctx, "silent-video", true)
	if err != nil || turn == nil {
		t.Fatal(err)
	}
	if err = s.FinishTurn(ctx, turn, "", "", qq.NewPolicy(s.Account, nil)); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = s.Pool.QueryRow(ctx, `SELECT count(*) FROM bot_feed_claims WHERE source_id=$1`, s.SourceID).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}
