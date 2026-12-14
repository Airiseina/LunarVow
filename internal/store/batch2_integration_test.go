//go:build integration

package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/qq"
	"lunarvow/internal/worker/profile"
)

func batch2Exec(t *testing.T, s *QQStore, q string, args ...any) {
	t.Helper()
	if _, err := s.Pool.Exec(t.Context(), q, args...); err != nil {
		t.Fatal(err)
	}
}
func batch2Count(t *testing.T, s *QQStore, q string, args ...any) int {
	t.Helper()
	var n int
	if err := s.Pool.QueryRow(t.Context(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
func batch2Poke(t *testing.T, p qq.Policy, group string, stamp int64) qq.Message {
	t.Helper()
	fields := map[string]any{"post_type": "notice", "notice_type": "notify", "sub_type": "poke", "self_id": p.Account, "user_id": "20001", "target_id": p.Account, "time": stamp}
	if group != "" {
		fields["group_id"] = group
	}
	raw, _ := json.Marshal(fields)
	m, why := p.Normalize(raw)
	if why != "" {
		t.Fatal(why)
	}
	return m
}

func TestPokeDirectCooldownHistoryAndIsolation(t *testing.T) {
	for _, group := range []string{"", "30001"} {
		t.Run("group="+group, func(t *testing.T) {
			s := profileAssetDB(t)
			s.Account = "10001"
			p := qq.NewPolicy(s.Account, nil)
			ctx := t.Context()
			stamp := time.Now().Unix()
			m := batch2Poke(t, p, group, stamp)
			in := ChatIngress{LookupEnabled: true, Roster: qq.GroupRoster{SenderIsFriend: true}}
			if ok, err := s.AcceptChat(ctx, m, p, in); !ok || err != nil {
				t.Fatal(ok, err)
			}
			for i := range 3 {
				next := batch2Poke(t, p, group, stamp+int64(i+1))
				if ok, err := s.AcceptChat(ctx, next, p, in); ok || err != nil {
					t.Fatal("rapid poke", ok, err)
				}
			}
			if n := batch2Count(t, s, `SELECT count(*) FROM events`); n != 1 {
				t.Fatal(n)
			}
			if batch2Count(t, s, `SELECT count(*) FROM qq_group_queue`) != 0 || batch2Count(t, s, `SELECT count(*) FROM jobs WHERE kind IN ('chat_lookup_route','a5_extract')`) != 0 {
				t.Fatal("poke entered patrol/router/extraction")
			}
			batch2Exec(t, s, `UPDATE events SET received_at=now()-interval '11 seconds'`)
			if ok, err := s.AcceptChat(ctx, batch2Poke(t, p, group, stamp+4), p, in); ok || err != nil {
				t.Fatal("pending poke", ok, err)
			}
			turn, err := s.ClaimTurn(ctx, "poke")
			if err != nil || turn == nil {
				t.Fatal(turn, err)
			}
			if ok, err := s.AcceptChat(ctx, batch2Poke(t, p, group, stamp+5), p, in); ok || err != nil {
				t.Fatal("running poke", ok, err)
			}
			messages, err := s.PrepareContext(ctx, turn)
			if err != nil {
				t.Fatal(err)
			}
			var rendered string
			for _, v := range messages {
				rendered += v.Text
			}
			if !strings.Contains(rendered, "被戳一戳") || !strings.Contains(rendered, "[戳了戳你]") || !strings.Contains(rendered, "对方刚刚戳了戳你") {
				t.Fatal(rendered)
			}
			if err = s.FinishTurn(ctx, turn, "干嘛 [[poke]]", "", p); err != nil {
				t.Fatal(err)
			}
			d, err := s.Claim(ctx, "poke", p)
			if err != nil || d == nil || d.PokeTarget != "20001" || d.Text != "干嘛" {
				t.Fatal(d, err)
			}
			if target, err := s.DeliveryReplyTarget(ctx, d); err != nil || target != "" {
				t.Fatal("synthetic QQ reply", target, err)
			}
			if ok, err := s.AcceptChat(ctx, batch2Poke(t, p, group, stamp+6), p, in); !ok || err != nil {
				t.Fatal("cooldown expired", ok, err)
			}
			batch2Exec(t, s, `UPDATE qq_relations SET score=-1`)
			if ok, err := s.AcceptChat(ctx, batch2Poke(t, p, group, stamp+7), p, in); ok || err != nil {
				t.Fatal("negative affinity", ok, err)
			}
		})
	}
}

func TestPokeOrdinaryCooldownAndReminders(t *testing.T) {
	s := profileAssetDB(t)
	s.Account = "10001"
	p := qq.NewPolicy(s.Account, nil)
	ctx := t.Context()
	for i, tc := range []struct {
		kind, schedule, reply, want string
		poke                        bool
		code                        string
	}{
		{"dm", "", "好 [[poke]] [[sticker:哈哈]]", "20001", false, ""},
		{"dm", "", "又来 [[sticker:哈哈]] [[poke]]", "", false, ""},
		{"dm", "", "回戳 [[poke]]", "20001", true, ""},
		{"dm", "reminder", "喝水去", "20001", false, ""},
		{"group", "reminder", "打团了", "20002", false, ""},
		{"dm", "reminder", "到点喊你了", "20001", false, "model_unavailable"},
		{"dm", "", "等会聊 [[poke]]", "", false, "model_unavailable"},
	} {
		m := qq.Message{Account: s.Account, Actor: "20001", Kind: tc.kind, Text: "测试", MessageID: fmt.Sprint(100 + i), DedupKey: fmt.Sprint(100 + i), OccurredAt: time.Now()}
		m.ThreadKey = "qq:" + s.Account + ":dm:20001"
		if tc.kind == "group" {
			m.Group = "30001"
			m.ThreadKey = "qq:" + s.Account + ":group:30001"
			m.Mentioned = true
		}
		if tc.poke {
			m.Text = ""
			m.Segments = []qq.Segment{{Type: "poke"}}
		}
		if ok, err := s.AcceptChat(ctx, m, p, ChatIngress{}); !ok || err != nil {
			t.Fatal(ok, err)
		}
		turn, err := s.ClaimTurn(ctx, "poke")
		if err != nil || turn == nil {
			t.Fatal(turn, err)
		}
		turn.ScheduleKind = tc.schedule
		if tc.schedule != "" {
			batch2Exec(t, s, `INSERT INTO bot_schedules(source_id,kind,target_kind,target_id,created_by,fire_at,expires_at,context_summary,visibility_level,fired_event_id,creator_actor_id,dedup_key) VALUES($1,'reminder',$2,$3,'chat',now(),now()+interval '1 hour','约定','chat_shareable',$4::uuid,'20002',$4::text)`, s.SourceID, tc.kind, map[string]string{"dm": "20001", "group": "30001"}[tc.kind], turn.Event)
		}
		if err = s.FinishTurn(ctx, turn, tc.reply, tc.code, p); err != nil {
			t.Fatal(err)
		}
		var target string
		var raw []byte
		if err = s.Pool.QueryRow(ctx, `SELECT a.qq_poke_target,o.payload FROM actions a JOIN outbox o ON o.action_id=a.id WHERE a.turn_id=$1`, turn.ID).Scan(&target, &raw); err != nil || target != tc.want || strings.Contains(string(raw), "[[poke") || strings.Contains(string(raw), "[[sticker:") {
			t.Fatal(i, target, string(raw), err)
		}
	}
	batch2Exec(t, s, `UPDATE actions SET created_at=now()-interval '31 minutes'`)
	m := qq.Message{Account: s.Account, Actor: "20001", Kind: "dm", Text: "继续聊", MessageID: "200", DedupKey: "after-poke-cooldown", OccurredAt: time.Now(), ThreadKey: "qq:10001:dm:20001"}
	if ok, err := s.AcceptChat(ctx, m, p, ChatIngress{}); !ok || err != nil {
		t.Fatal(ok, err)
	}
	turn, err := s.ClaimTurn(ctx, "poke")
	if err != nil || turn == nil {
		t.Fatal(turn, err)
	}
	if err = s.FinishTurn(ctx, turn, "继续 [[poke]]", "", p); err != nil {
		t.Fatal(err)
	}
	if batch2Count(t, s, `SELECT count(*) FROM actions WHERE turn_id=$1 AND qq_poke_target='20001'`, turn.ID) != 1 {
		t.Fatal("outbound cooldown did not expire")
	}
}

func TestPokeTenSecondAndCoalescedRunningGuards(t *testing.T) {
	s := profileAssetDB(t)
	s.Account = "10001"
	ctx := t.Context()
	p := qq.NewPolicy(s.Account, nil)
	stamp := time.Now().Unix()
	first := batch2Poke(t, p, "", stamp)
	if ok, err := s.AcceptChat(ctx, first, p, ChatIngress{}); !ok || err != nil {
		t.Fatal(ok, err)
	}
	batch2Exec(t, s, `UPDATE events SET chat_pending=false`)
	if ok, err := s.AcceptChat(ctx, batch2Poke(t, p, "", stamp+1), p, ChatIngress{}); ok || err != nil {
		t.Fatal("ten-second guard", ok, err)
	}
	batch2Exec(t, s, `UPDATE events SET received_at=now()-interval '11 seconds'`)
	ordinary := qq.Message{Account: s.Account, Actor: "20001", Kind: "dm", Text: "先说一句", MessageID: "2", DedupKey: "coalesced-poke", OccurredAt: time.Now(), ThreadKey: first.ThreadKey}
	if ok, err := s.AcceptChat(ctx, ordinary, p, ChatIngress{}); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := s.AcceptChat(ctx, batch2Poke(t, p, "", stamp+2), p, ChatIngress{}); !ok || err != nil {
		t.Fatal(ok, err)
	}
	turn, err := s.ClaimTurn(ctx, "poke")
	if err != nil || turn == nil {
		t.Fatal(turn, err)
	}
	if turn.Watermark != 3 || batch2Count(t, s, `SELECT count(*) FROM events WHERE chat_pending`) != 0 {
		t.Fatal("fixture did not coalesce the poke", turn.Watermark)
	}
	batch2Exec(t, s, `UPDATE events SET received_at=now()-interval '11 seconds'`)
	if ok, err := s.AcceptChat(ctx, batch2Poke(t, p, "", stamp+3), p, ChatIngress{}); ok || err != nil {
		t.Fatal("coalesced running poke guard", ok, err)
	}
}

func TestPokeWakesFamiliarGroupDuringPatrolCooldown(t *testing.T) {
	s := profileAssetDB(t)
	ctx := t.Context()
	thread := openingGroup(t, s)
	p := qq.NewPolicy(s.Account, nil)
	batch2Exec(t, s, `UPDATE qq_group_activity SET active_until=NULL,next_check_at=now()+interval '1 day'`)
	ambient := anchorMessage(t, p, 2, "20001", "普通群聊消息", "")
	if ok, err := s.AcceptChat(ctx, ambient, p, ChatIngress{}); !ok || err != nil {
		t.Fatal(ok, err)
	}
	batch2Exec(t, s, `UPDATE events SET chat_pending=true WHERE dedup_key=$1`, ambient.DedupKey)
	poke := batch2Poke(t, p, "30001", time.Now().Unix())
	if ok, err := s.AcceptChat(ctx, poke, p, ChatIngress{LookupEnabled: true}); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if batch2Count(t, s, `SELECT count(*) FROM events e JOIN qq_messages q ON q.event_id=e.id WHERE e.thread_id=$1 AND q.segments @> '[{"type":"poke"}]' AND NOT e.qq_observed AND e.chat_pending`, thread) != 1 {
		t.Fatal("poke did not enter direct reply")
	}
	if batch2Count(t, s, `SELECT count(*) FROM events WHERE dedup_key=$1 AND chat_pending`, ambient.DedupKey) != 0 {
		t.Fatal("stale patrol still pending")
	}
	if batch2Count(t, s, `SELECT count(*) FROM qq_group_queue queue JOIN qq_messages q ON q.event_id=queue.event_id WHERE q.segments @> '[{"type":"poke"}]'`) != 0 {
		t.Fatal("poke queued for patrol")
	}
	if batch2Count(t, s, `SELECT count(*) FROM qq_group_activity WHERE thread_id=$1 AND active_until>now()`, thread) != 1 {
		t.Fatal("group window not activated")
	}
}

func TestChatAvatarSaveRejectDedupHotSettingsAndDailyCap(t *testing.T) {
	s := profileAssetDB(t)
	ctx := t.Context()
	batch2Exec(t, s, `UPDATE profile_config SET avatar_enabled=true,avatar_min_score=7,avatar_pool_max=10`)
	raw := avatarPNG(t, 128, 128)
	calls := 0
	review := func(ctx context.Context, src string) (profile.Review, error) {
		calls++
		if !strings.HasPrefix(src, "base64://") {
			t.Fatal(src)
		}
		return profile.Review{Score: 9, Description: "头像"}, nil
	}
	if ok, err := s.EvaluateChatAvatar(ctx, raw, "qq:dm:20001", review); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := s.EvaluateChatAvatar(ctx, raw, "qq:group:30001", review); ok || err != nil || calls != 1 {
		t.Fatal(ok, err, calls)
	}
	if batch2Count(t, s, `SELECT count(*) FROM bot_profile_assets WHERE origin='chat' AND source_url='qq:dm:20001'`) != 1 {
		t.Fatal("origin/label")
	}
	material, err := s.ProfileMaterial(ctx, "")
	if err != nil || len(material.AvatarReviews) != 1 {
		t.Fatal("chat avatar loses prior review", material.AvatarReviews, err)
	}
	low := func(context.Context, string) (profile.Review, error) { calls++; return profile.Review{Score: 6}, nil }
	if ok, err := s.EvaluateChatAvatar(ctx, avatarPNG(t, 129, 129), "qq:dm:20001", low); ok || err != nil {
		t.Fatal(ok, err)
	}
	if _, err := s.EvaluateChatAvatar(ctx, avatarPNG(t, 129, 129), "qq:dm:20001", review); err != nil || calls != 2 {
		t.Fatal(calls, err)
	}
	if batch2Count(t, s, `SELECT count(*) FROM bot_profile_asset_rejected WHERE reason='chat_taste_low'`) != 1 {
		t.Fatal("rejection missing")
	}
	// Re-read the switch after remote review, while no PG transaction holds a config lock.
	hotReview := func(context.Context, string) (profile.Review, error) {
		batch2Exec(t, s, `UPDATE profile_config SET avatar_enabled=false`)
		return profile.Review{Score: 10}, nil
	}
	if ok, err := s.EvaluateChatAvatar(ctx, avatarPNG(t, 130, 130), "qq:dm:20001", hotReview); ok || err != nil {
		t.Fatal(ok, err)
	}
	batch2Exec(t, s, `UPDATE profile_config SET avatar_enabled=true`)
	batch2Exec(t, s, `INSERT INTO bot_profile_asset_rejected(source_id,content_sha,reason) SELECT $1,'cap-'||g,'chat_taste_low' FROM generate_series(1,14) g`, s.SourceID)
	if _, err := s.EvaluateChatAvatar(ctx, avatarPNG(t, 131, 131), "qq:dm:20001", review); err != nil || calls != 2 {
		t.Fatal("daily cap", calls, err)
	}
}

func TestChatAndSurfAvatarCleanupProtectsAdmin(t *testing.T) {
	s := profileAssetDB(t)
	ctx := t.Context()
	for i, origin := range []string{"admin", "surf", "chat"} {
		batch2Exec(t, s, `INSERT INTO bot_profile_assets(source_id,data,origin,content_sha,taste_score,used_at) VALUES($1,'asset',$2,$3,8,now()-interval '40 days')`, s.SourceID, origin, fmt.Sprint(i))
	}
	if n, err := s.CleanupProfileAssets(ctx, true); err != nil || n != 2 || batch2Count(t, s, `SELECT count(*) FROM bot_profile_assets WHERE origin='admin'`) != 1 {
		t.Fatal(n, err)
	}
	for _, origin := range []string{"surf", "chat"} {
		batch2Exec(t, s, `INSERT INTO bot_profile_assets(source_id,data,origin,content_sha,taste_score) VALUES($1,'asset',$2,$2,8)`, s.SourceID, origin)
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err = s.evictProfileAssets(ctx, tx, 1); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if batch2Count(t, s, `SELECT count(*) FROM bot_profile_assets WHERE origin IN ('surf','chat')`) != 1 || batch2Count(t, s, `SELECT count(*) FROM bot_profile_assets WHERE origin='admin'`) != 1 {
		t.Fatal("pool eviction")
	}
	var id int64
	var sha string
	if err = s.Pool.QueryRow(ctx, `SELECT id,content_sha FROM bot_profile_assets WHERE origin IN ('surf','chat')`).Scan(&id, &sha); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteProfileAsset(ctx, id); err != nil {
		t.Fatal(err)
	}
	if batch2Count(t, s, `SELECT count(*) FROM bot_profile_asset_rejected WHERE content_sha=$1 AND reason='admin_deleted'`, sha) != 1 {
		t.Fatal("delete rejection")
	}
	if err = s.Pool.QueryRow(ctx, `SELECT id FROM bot_profile_assets WHERE origin='admin'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteProfileAsset(ctx, id); err != nil {
		t.Fatal(err)
	}
	if batch2Count(t, s, `SELECT count(*) FROM bot_profile_asset_rejected WHERE content_sha='0'`) != 0 {
		t.Fatal("admin upload entered rejection cache")
	}
}

func TestChatAvatarDailyCapSurvivesPoolEviction(t *testing.T) {
	s := profileAssetDB(t)
	batch2Exec(t, s, `UPDATE profile_config SET avatar_enabled=true,avatar_pool_max=2`)
	calls := 0
	review := func(context.Context, string) (profile.Review, error) { calls++; return profile.Review{Score: 10}, nil }
	for i := range 17 {
		ok, err := s.EvaluateChatAvatar(t.Context(), avatarPNG(t, 128+i, 128+i), "qq:dm:20001", review)
		if err != nil || ok != (i < 16) {
			t.Fatal(i, ok, err)
		}
	}
	if calls != 16 || batch2Count(t, s, `SELECT count(*) FROM bot_profile_assets WHERE origin='chat'`) != 2 || batch2Count(t, s, `SELECT count(*) FROM bot_profile_asset_rejected WHERE reason='chat_pool_eviction'`) != 14 {
		t.Fatal(calls)
	}
}

func TestCollectChatAvatarGroupAdmission(t *testing.T) {
	s := profileAssetDB(t)
	ctx := t.Context()
	thread := openingGroup(t, s)
	batch2Exec(t, s, `UPDATE profile_config SET avatar_enabled=true`)
	batch2Exec(t, s, `UPDATE sticker_global_config SET auto_collect=false`)
	for i, tc := range []struct {
		score            int
		muted, anonymous bool
		want             int
	}{
		{5, false, false, 0}, {60, true, false, 0}, {60, false, true, 0}, {60, false, false, 1},
	} {
		batch2Exec(t, s, `UPDATE qq_group_activity SET score=$1,muted_until=CASE WHEN $2 THEN now()+interval '1 hour' ELSE NULL END`, tc.score, tc.muted)
		segments := []qq.Segment{{Type: "image", Data: map[string]string{"url": fmt.Sprintf("https://gchat.qpic.cn/%d", i)}}}
		event := batchEvent(t, s, thread, i+10, "20001", "qq_message", fmt.Sprint(i+10), "", segments)
		m := qq.Message{Kind: "group", Group: "30001", Actor: "20001", Anonymous: tc.anonymous, Segments: segments}
		tx, err := s.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.collectStickers(ctx, tx, m, event, thread); err != nil {
			tx.Rollback(ctx)
			t.Fatal(err)
		}
		if err = tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if n := batch2Count(t, s, `SELECT count(*) FROM qq_media_items WHERE platform_ref IS NOT NULL`); n != tc.want {
			t.Fatal(i, n)
		}
	}
}

func TestCaptureChatAvatarWithoutStickerCollection(t *testing.T) {
	for _, tc := range []struct {
		name          string
		auto, nonMeme bool
		limit         int
	}{
		{"avatar only", false, false, 12}, {"quota full", true, false, 0}, {"non meme fallback", true, true, 12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := profileAssetDB(t)
			s.Account = "10001"
			ctx := t.Context()
			p := qq.NewPolicy(s.Account, nil)
			batch2Exec(t, s, `UPDATE profile_config SET avatar_enabled=true,avatar_min_score=7`)
			// Quota-full case uses the normal minimum limit and fills its one daily slot.
			limit := max(1, tc.limit)
			batch2Exec(t, s, `UPDATE sticker_global_config SET auto_collect=$1,daily_auto_limit=$2`, tc.auto, limit)
			if tc.limit == 0 {
				batch2Exec(t, s, `INSERT INTO qq_media_items(source_id,asset_key,state,face_id,last_reviewed_at) VALUES($1,'existing','ready','1',now())`, s.SourceID)
			}
			m := qq.Message{Account: s.Account, Kind: "dm", Actor: "20001", ThreadKey: "qq:10001:dm:20001", MessageID: "1", DedupKey: "avatar", OccurredAt: time.Now(), Segments: []qq.Segment{{Type: "image", Data: map[string]string{"url": "https://gchat.qpic.cn/avatar.jpg"}}}}
			if ok, err := s.AcceptChat(ctx, m, p, ChatIngress{}); !ok || err != nil {
				t.Fatal(ok, err)
			}
			calls := 0
			raw := avatarPNG(t, 128, 128)
			tagger := func(ctx context.Context, _ string, active func(context.Context) bool) (string, error) {
				calls++
				if !active(ctx) {
					t.Fatal("not active")
				}
				return `{"is_meme":false,"taste_score":8,"tags":["风景"],"description":"图片"}`, nil
			}
			review := func(context.Context, string) (profile.Review, error) { return profile.Review{Score: 9}, nil }
			ok, err := s.EvaluateAndCaptureSticker(ctx, func(context.Context, qq.Segment) ([]byte, error) { return raw, nil }, tagger, review)
			if !ok || err != nil || calls != map[bool]int{false: 0, true: 1}[tc.nonMeme] {
				t.Fatal(ok, err, calls)
			}
			if batch2Count(t, s, `SELECT count(*) FROM bot_profile_assets WHERE origin='chat' AND source_url='qq:dm:20001'`) != 1 || batch2Count(t, s, `SELECT count(*) FROM qq_media_items WHERE platform_ref IS NOT NULL`) != 0 {
				t.Fatal("avatar not captured / candidate not deleted")
			}
			if batch2Count(t, s, `SELECT count(*) FROM qq_media_rejected`) != map[bool]int{false: 0, true: 1}[tc.nonMeme] {
				t.Fatal("sticker rejection pollution")
			}
		})
	}
}
