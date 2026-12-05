//go:build integration

package qqruntime_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/app"
	"lunarvow/internal/model"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
	"lunarvow/internal/transport"
	"lunarvow/internal/worker/chat"
)

func TestMemoryChangesOnlyInvalidateTheirAudience(t *testing.T) {
	f := phaseOneDB(t, "25001")
	const actor, other, group, elsewhere = "25002", "25003", "35001", "35002"
	f.set("friend", actor, 75)
	f.set("friend", other, 75)
	f.receive(1, actor, "", "记住：偏好=玩星露谷", false, qq.GroupRoster{}, true)
	f.replyNaturally()
	f.confirm()
	f.set("group", group, 85)
	f.set("group", elsewhere, 85)
	prepare := func(id int, who, where string) *store.Turn {
		f.receive(id, who, where, "聊聊最近玩的游戏", where != "", qq.GroupRoster{SenderIsFriend: true}, true)
		turn := f.turn(false, true)
		if _, err := f.s.PrepareContext(f.ctx, turn); err != nil {
			t.Fatal(err)
		}
		return turn
	}
	a := prepare(2, actor, group)
	b := prepare(3, other, "")
	c := prepare(4, other, elsewhere)
	edit, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer edit.Rollback(context.Background())
	if _, err = edit.Exec(f.ctx, `UPDATE user_memories SET body=body||'临时更正' WHERE source_id=$1 AND subject=$2 AND active`, f.s.SourceID, actor); err != nil {
		t.Fatal(err)
	}
	unrelated, stop := context.WithTimeout(f.ctx, 2*time.Second)
	defer stop()
	for _, reply := range []struct {
		turn *store.Turn
		text string
	}{{b, "好友B正常回复"}, {c, "群C正常回复"}} {
		if err = f.s.FinishTurn(unrelated, reply.turn, reply.text, "", f.p); err != nil {
			t.Fatal("another user's uncommitted edit blocked delivery", err)
		}
	}
	if err = edit.Rollback(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.receive(5, actor, "", "别在群里提我的偏好", false, qq.GroupRoster{}, true)
	f.finish(f.turn(false, true), "只在我们私聊说。")
	if f.s.MemoryCurrent(f.ctx, a.Thread, actor, a.MemoryEpoch) {
		t.Fatal("affected prompt remained usable")
	}
	for _, turn := range []*store.Turn{b, c} {
		if !f.s.MemoryCurrent(f.ctx, turn.Thread, turn.Message.Actor, turn.MemoryEpoch) {
			t.Fatal("a memory change invalidated another audience")
		}
	}
	f.finish(a, "旧的公开偏好")
	for range 3 {
		f.confirm()
	}
	if f.n(`SELECT count(*) FROM turns WHERE id=$1 AND outcome_code='memory_scope_changed'`, a.ID) != 1 ||
		f.n(`SELECT count(*) FROM outbox o JOIN actions a ON a.id=o.action_id WHERE a.turn_id IN ($1,$2) AND o.status='confirmed'`, b.ID, c.ID) != 2 {
		t.Fatal("scoped revocation discarded unrelated deliveries")
	}
}

func TestLowScoreTrajectoryLivesForFourteenDays(t *testing.T) {
	f := phaseOneDB(t, "25011")
	const actor = "25012"
	f.set("friend", actor, 10)
	for i := 1; i <= 2; i++ {
		f.receive(i, actor, "", "我们刚聊过的破冰话题", false, qq.GroupRoster{}, true)
		f.finish(f.turn(false, true), "这段近期对话还记得")
		f.confirm()
	}
	f.sql(`UPDATE events SET received_at=now()-CASE WHEN dedup_key=(SELECT dedup_key FROM events WHERE source_id=$1 ORDER BY seq LIMIT 1)
		THEN interval '3 days' ELSE interval '16 days' END WHERE source_id=$1`, f.s.SourceID)
	now := time.Now().UTC()
	night := time.Date(now.Year(), now.Month(), now.Day(), 19, 30, 0, 0, time.UTC)
	if _, err := f.s.RunMemoryBatch(f.ctx, night); err != nil {
		t.Fatal(err)
	}
	if f.n(`SELECT count(*) FROM qq_messages q JOIN events e ON e.id=q.event_id WHERE e.source_id=$1 AND q.text_body<>''`, f.s.SourceID) != 1 ||
		f.n(`SELECT count(*) FROM outbox o JOIN actions a ON a.id=o.action_id WHERE a.source_id=$1 AND o.payload ? 'message'`, f.s.SourceID) != 1 ||
		f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1`, f.s.SourceID) != 0 {
		t.Fatal("temporary trajectory retention or long-term admission was violated")
	}
}

func TestGroupTopicCooldownExpires(t *testing.T) {
	f := phaseOneDB(t, "25041")
	const actor, group = "25042", "35041"
	f.p.SendMedia = true
	f.set("friend", actor, 80)
	f.set("group", group, 85)
	roster := qq.GroupRoster{SenderIsFriend: true}
	schedule := func() {
		t.Helper()
		f.sql(`UPDATE events SET received_at=now()-interval '1 minute' WHERE source_id=$1`, f.s.SourceID)
		f.sql(`UPDATE qq_group_activity SET next_check_at=now() WHERE thread_id=(SELECT id FROM threads WHERE logical_key=$1)`, "qq:"+f.p.Account+":group:"+group)
		if err := f.s.ScheduleParticipation(f.ctx, f.p); err != nil {
			t.Fatal(err)
		}
	}
	f.receive(1, actor, group, "救命，比赛的官服账号终于满级了", false, roster, true)
	schedule()
	first := f.turn(true, true)
	library := store.Library{Pool: f.pool, Account: f.p.Account}
	if err := library.SetStickerScope(f.ctx, "group", group, true, true); err != nil {
		t.Fatal(err)
	}
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if err := library.ImportSticker(f.ctx, "public", "", "庆祝", picture.Bytes(), false); err != nil {
		t.Fatal(err)
	}
	f.finish(first, "恭喜你终于练满级了！[[sticker:庆祝]]")
	if f.n(`SELECT count(*) FROM actions WHERE turn_id=$1 AND qq_media_id IS NOT NULL`, first.ID) != 1 {
		t.Fatal("proactive group reply could not carry a sticker")
	}
	f.confirm()
	f.receive(2, actor, group, "密码学比赛的新赛制也很有意思", false, roster, true, "1")
	schedule()
	f.finish(f.turn(true, true), "")
	f.sql(`UPDATE actions SET created_at=now()-interval '31 minutes' WHERE turn_id=$1`, first.ID)
	f.receive(3, actor, group, "官服账号还有一套新的比赛皮肤", false, roster, true, "1")
	schedule()
	second := f.turn(true, true)
	if f.n(`SELECT count(*) FROM qq_topic_members a JOIN qq_topic_members b ON a.topic_id=b.topic_id WHERE a.event_id=$1 AND b.event_id=$2`, first.Event, second.Event) != 1 {
		t.Fatal("test did not resume the same topic after cooldown")
	}
	f.finish(second, "")
}

type visualLedger struct{}

func (visualLedger) Active(context.Context) (model.Revision, error)                { return model.Revision{}, nil }
func (visualLedger) StartCall(context.Context, model.Call) (int64, error)          { return 1, nil }
func (visualLedger) FinishCall(context.Context, int64, string, *model.Usage) error { return nil }

type visualRequest struct {
	target   model.Target
	messages []model.Message
}
type visualAdapter struct{ calls chan visualRequest }

func (a visualAdapter) Generate(_ context.Context, target model.Target, messages []model.Message, _ int) (model.Result, error) {
	a.calls <- visualRequest{target, messages}
	return model.Result{Text: "图里有一只猫"}, nil
}

func TestPrivateAndMentionedGroupImagesReachVision(t *testing.T) {
	f := phaseOneDB(t, "25021")
	const actor, group = "25022", "35021"
	adapter := visualAdapter{calls: make(chan visualRequest, 4)}
	bindings := model.Uniform(model.Target{Provider: "text", Model: "chat"})
	bindings["vision"] = model.Target{Provider: "pictures", Model: "vision"}
	gateway := model.New(visualLedger{}, adapter, bindings, map[string]bool{"text": true, "pictures": true})
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	worker := chat.Worker{Gateway: gateway, Policy: f.p, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Download: func(_ context.Context, ref qq.Segment) ([]byte, error) {
			if ref.Data["url"] != "https://gchat.qpic.cn/visual/cat" {
				t.Error("unexpected picture reference")
			}
			return picture.Bytes(), nil
		}}
	for i, tc := range []struct{ group, text string }{{"", ""}, {group, "这是什么猫？"}} {
		parts := []qq.Segment{{Type: "image", Data: map[string]string{"url": "https://gchat.qpic.cn/visual/cat"}}}
		msg := map[string]any{"post_type": "message", "self_id": f.p.Account, "user_id": actor, "message_id": i + 1, "time": time.Now().Unix(),
			"sender": map[string]string{"card": "小猫\n同学", "nickname": "fallback"}}
		if tc.text != "" {
			parts = append(parts, qq.Segment{Type: "text", Data: map[string]string{"text": tc.text}})
		}
		if tc.group == "" {
			msg["message_type"] = "private"
			msg["sub_type"] = "friend"
		} else {
			msg["message_type"] = "group"
			msg["sub_type"] = "normal"
			msg["group_id"] = tc.group
			parts = append(parts, qq.Segment{Type: "at", Data: map[string]string{"qq": f.p.Account}})
		}
		msg["message"] = parts
		raw, _ := json.Marshal(msg)
		m, reason := f.p.Normalize(raw)
		if reason != "" || m.DisplayName != "小猫同学" {
			t.Fatal("nickname lost", reason, m.DisplayName)
		}
		if ok, err := f.s.AcceptChat(f.ctx, m, f.p, store.ChatIngress{Roster: qq.GroupRoster{SenderIsFriend: true}}); err != nil || !ok {
			t.Fatal(err)
		}
		turn := f.turn(false, true)
		worker.Run(f.ctx, f.s, turn)
		select {
		case request := <-adapter.calls:
			if request.target != bindings["vision"] {
				t.Fatal("image used the text-only role")
			}
			seen := false
			for _, m := range request.messages {
				if m.ImageData != "" {
					seen = true
					if !strings.HasPrefix(m.ImageData, "data:image/png;base64,") || tc.group != "" && m.Speaker != "小猫同学" {
						t.Fatal("image or readable name was lost")
					}
				}
			}
			if !seen {
				t.Fatal("current image missing from model request")
			}
		default:
			t.Fatal("pure image or mixed message was silently dropped")
		}
		f.confirm()
	}
}

func TestAutomaticStickerTagsAndPreview(t *testing.T) {
	f := phaseOneDB(t, "25031")
	const actor, group = "25032", "35031"
	f.set("group", group, 85)
	f.receive(1, actor, group, "视频先不要上传，游戏存档只在本地", false, qq.GroupRoster{}, true)
	library := store.Library{Pool: f.pool, Account: f.p.Account}
	if err := library.SetStickerScope(f.ctx, "group", group, true, true); err != nil {
		t.Fatal(err)
	}
	p := f.p
	raw, _ := json.Marshal(map[string]any{"post_type": "message", "message_type": "group", "sub_type": "normal", "self_id": p.Account, "group_id": group,
		"user_id": actor, "message_id": 2, "time": time.Now().Unix(), "message": []qq.Segment{{Type: "image", Data: map[string]string{"url": "https://gchat.qpic.cn/emote"}}}})
	m, reason := p.Normalize(raw)
	if reason != "" {
		t.Fatal(reason)
	}
	if ok, err := f.s.AcceptChat(f.ctx, m, p, store.ChatIngress{}); !ok || err != nil {
		t.Fatal(err)
	}
	var imageBytes bytes.Buffer
	if err := png.Encode(&imageBytes, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if captured, err := f.s.EvaluateAndCaptureSticker(f.ctx, func(context.Context, qq.Segment) ([]byte, error) { return imageBytes.Bytes(), nil }, func(context.Context, string, func(context.Context) bool) (string, error) {
		return `{"is_meme":true,"taste_score":8,"tags":["庆祝"],"description":"通用表情"}`, nil
	}); !captured || err != nil {
		t.Fatal(err)
	}
	job := &store.StickerVision{}
	err := f.pool.QueryRow(f.ctx, `SELECT id FROM qq_media_items WHERE source_id=$1 AND state='ready' AND vision_state='done' AND NOT is_manual`, f.s.SourceID).Scan(&job.ID)
	if err != nil {
		t.Fatal("prescreened image was not immediately ready", err)
	}

	if f.n(`SELECT count(*) FROM qq_media_items WHERE id=$1 AND state='ready' AND tag='庆祝'`, job.ID) != 1 {
		t.Fatal("visual tagging required manual approval")
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	server := transport.NewHTTP(app.StatusService{}, "admin", "test-admin-password", log, transport.Options{Library: &library})
	req := httptest.NewRequest(http.MethodGet, "/stickers", nil)
	req.SetBasicAuth("admin", "test-admin-password")
	response := httptest.NewRecorder()
	server.ServeHTTP(response, req)
	if response.Code != http.StatusOK || !strings.Contains(response.Header().Get("Content-Security-Policy"), "img-src 'self' data:") ||
		strings.Contains(response.Body.String(), "licensed") || !strings.Contains(response.Body.String(), "/image") {
		t.Fatal("sticker management preview remained blocked")
	}
	req = httptest.NewRequest(http.MethodGet, "/stickers/"+strconv.FormatInt(job.ID, 10)+"/image", nil)
	req.SetBasicAuth("admin", "test-admin-password")
	response = httptest.NewRecorder()
	server.ServeHTTP(response, req)
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "image/png" {
		t.Fatal("preview endpoint unavailable")
	}
	if err = library.ImportSticker(f.ctx, "public", "", "管理员收藏", func() []byte {
		img := image.NewRGBA(image.Rect(0, 0, 3, 3))
		var b bytes.Buffer
		_ = png.Encode(&b, img)
		return b.Bytes()
	}(), true, "管理员选择的照片"); err != nil {
		t.Fatal(err)
	}
	manual, err := f.s.ClaimStickerVision(f.ctx)
	if err != nil || manual == nil {
		t.Fatal("manual upload was not queued for vision", err)
	}
	if err = f.s.CompleteStickerVision(f.ctx, manual, `{"is_meme":false,"taste_score":1,"tags":["照片"],"description":"视觉补充描述"}`, nil); err != nil {
		t.Fatal(err)
	}
	if f.n(`SELECT count(*) FROM qq_media_items WHERE id=$1 AND is_manual AND state='ready' AND vision_state='done'
 AND blob_sha IS NOT NULL AND taste_score=1 AND '管理员收藏'=ANY(tags) AND '照片'=ANY(tags) AND description='管理员选择的照片'`, manual.ID) != 1 {
		t.Fatal("vision revoked a manual collection or replaced its administrator description")
	}
	preview, err := library.StickerPreview(f.ctx, manual.ID)
	if err != nil || len(preview) == 0 {
		t.Fatal("manual image was deleted after a non-meme vision result", err)
	}
}
