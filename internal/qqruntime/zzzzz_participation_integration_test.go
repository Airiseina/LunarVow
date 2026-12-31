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
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/config"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

func TestA6ParticipationAndStickerDelivery(t *testing.T) {
	port, err := strconv.Atoi(os.Getenv("LUNARVOW_TEST_DB_PORT"))
	if err != nil {
		t.Skip("use disposable integration database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db := config.Database{Host: "127.0.0.1", Port: port, Name: "lunarvow", User: "lunarvow", SSLMode: "disable", MaxConnections: 8}
	password := os.Getenv("LUNARVOW_TEST_DB_PASSWORD")
	if err = store.Migrate(ctx, db, password, "up", slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, db, password)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	const account, group, user, admin = "20601", "20602", "20603", "20604"
	const secondGroup = "20605"
	ledger, err := store.OpenQQ(ctx, pool, account)
	if err != nil {
		t.Fatal(err)
	}
	p := qq.NewPolicy(account, nil)
	p.TrialGroup, p.ProactiveDM, p.SendMedia, p.AdminID = group, true, true, admin
	ledger.AdminID = admin
	if err := ledger.ConfigurePrivateChat(ctx, p); err != nil {
		t.Fatal(err)
	}
	library := store.Library{Pool: pool, Account: account}
	groupKey := "qq:" + account + ":group:" + group
	sequence := 0

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	count := func(sql string, args ...any) int {
		t.Helper()
		var value int
		if err := pool.QueryRow(ctx, sql, args...).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	makeMessage := func(actor, room, body, reply string, mentioned bool, extra ...qq.Segment) qq.Message {
		t.Helper()
		sequence++
		parts := []qq.Segment{{Type: "text", Data: map[string]string{"text": body}}}
		if mentioned {
			parts = append(parts, qq.Segment{Type: "at", Data: map[string]string{"qq": account}})
		}
		if reply != "" {
			parts = append(parts, qq.Segment{Type: "reply", Data: map[string]string{"id": reply}})
		}
		parts = append(parts, extra...)
		envelope := map[string]any{"post_type": "message", "message_type": "group", "sub_type": "normal",
			"self_id": account, "group_id": room, "user_id": actor, "message_id": strconv.Itoa(sequence),
			"time": time.Now().Unix(), "message": parts}
		if room == "" {
			envelope["message_type"], envelope["sub_type"] = "private", "friend"
			delete(envelope, "group_id")
		}
		raw, err := json.Marshal(envelope)
		if err != nil {
			t.Fatal(err)
		}
		m, reason := p.Normalize(raw)
		if reason != "" {
			t.Fatalf("normalize: %s", reason)
		}
		return m
	}
	accept := func(m qq.Message, want bool) {
		t.Helper()
		roster := qq.GroupRoster{SenderIsFriend: m.Actor == user || m.Actor == "20611" || m.Actor == "20613"}
		if ok, err := ledger.AcceptChat(ctx, m, p, store.ChatIngress{AdminID: admin, Roster: roster}); ok != want || err != nil {
			t.Fatalf("accept %q = %v, %v", m.Text, ok, err)
		}
	}
	turn := func(background, want bool) *store.Turn {
		t.Helper()
		x, err := ledger.ClaimTurn(ctx, "a6", background)
		if err != nil || (x != nil) != want {
			t.Fatalf("claim turn: %v, %v", x != nil, err)
		}
		return x
	}
	finish := func(x *store.Turn, reply string) {
		t.Helper()
		if err := ledger.FinishTurn(ctx, x, reply, "", p); err != nil {
			t.Fatal(err)
		}
	}
	claim := func() *store.QQDelivery {
		t.Helper()
		d, err := ledger.Claim(ctx, "a6", p)
		if err != nil || d == nil {
			t.Fatalf("claim delivery: %v", err)
		}
		return d
	}
	confirm := func(d *store.QQDelivery) {
		t.Helper()
		sequence++
		if err := ledger.Finish(ctx, d.ActionID, d.Fence, "confirmed", "receipt", strconv.Itoa(sequence+10000)); err != nil {
			t.Fatal(err)
		}
	}
	age := func(m qq.Message) {
		t.Helper()
		exec(`UPDATE events e SET received_at=LEAST(e.received_at,now()-interval '10 seconds')
          FROM events target WHERE target.source_id=$1 AND target.dedup_key=$2 AND e.thread_id=target.thread_id AND e.seq<=target.seq`,
			ledger.SourceID, m.DedupKey)
	}
	schedule := func() {
		t.Helper()
		exec(`UPDATE qq_group_activity SET next_check_at=now() WHERE thread_id=(SELECT id FROM threads WHERE logical_key=$1)`, groupKey)
		if err := ledger.ScheduleParticipation(ctx, p); err != nil {
			t.Fatal(err)
		}
	}

	accept(makeMessage(user, group, "新群普通正文", "", false), false)
	if count(`SELECT count(*) FROM events WHERE source_id=$1`, ledger.SourceID) != 0 {
		t.Fatal("unfamiliar group saved ordinary content")
	}
	for range 3 {
		accept(makeMessage(user, group, "帮我看下星露谷联机", "", true), true)
		finish(turn(false, true), "联机设置可以在游戏菜单里查看。")
		d := claim()
		confirm(d)
		confirm(d)
	}
	if count(`SELECT score FROM qq_relations WHERE source_id=$1 AND actor_id=$2`, ledger.SourceID, user) != 6 ||
		count(`SELECT g.score FROM qq_group_activity g JOIN threads t ON t.id=g.thread_id WHERE t.logical_key=$1`, groupKey) != 6 {
		t.Fatal("interaction rate cap or receipt deduplication failed")
	}
	exec(`UPDATE qq_group_activity SET score=85,band='familiar' WHERE thread_id=(SELECT id FROM threads WHERE logical_key=$1)`, groupKey)

	first := makeMessage(user, group, "有人知道星露谷联机位置吗？", "", false)
	accept(first, true)
	age(first)
	schedule()
	turn(false, false)
	proactive := turn(true, true)
	if !proactive.Proactive {
		t.Fatal("ordinary group input was not queued as background")
	}
	finish(proactive, "联机入口在游戏菜单。")
	d := claim()
	accept(makeMessage(admin, group, "哈哈", "", false), true)
	comment := makeMessage(admin, group, "星露谷联机我也很感兴趣", "", false)
	accept(comment, true)
	if ok, err := ledger.DeliveryParticipationActive(ctx, d, p); !ok || err != nil {
		t.Fatalf("an unrelated reaction suppressed a valid reply: %v %v", ok, err)
	}
	human := makeMessage(admin, group, "找到啦", first.MessageID, false)
	accept(human, true)
	if ok, err := ledger.DeliveryParticipationActive(ctx, d, p); !ok || err != nil {
		t.Fatalf("a peer reply hard-blocked an eligible generation: %v %v", ok, err)
	}
	if err := ledger.Finish(ctx, d.ActionID, d.Fence, "not_sent", "participation_revoked", ""); err != nil {
		t.Fatal(err)
	}
	age(human)
	schedule()
	// Selection is score-based; a later peer reaction does not require another reply.
	if pending, err := ledger.ClaimTurn(ctx, "a6-drain", true); err != nil {
		t.Fatal(err)
	} else if pending != nil {
		finish(pending, "")
	}

	answered := makeMessage(user, group, "图书馆开放到几点？", "", false)
	accept(answered, true)
	accept(makeMessage(admin, group, "图书馆开放到晚上八点", "", false), true)
	age(answered)
	schedule()
	if pending, err := ledger.ClaimTurn(ctx, "a6-answered", true); err != nil {
		t.Fatal(err)
	} else if pending != nil {
		finish(pending, "")
	}

	preempted := makeMessage(user, group, "去图书馆要不要预约", "", false)
	accept(preempted, true)
	age(preempted)
	schedule()
	if count(`SELECT count(*) FROM events WHERE source_id=$1 AND dedup_key=$2 AND chat_pending`, ledger.SourceID, preempted.DedupKey) != 1 {
		t.Fatal("proactive input was not pending ahead of the direct mention")
	}
	accept(makeMessage(admin, group, "请介绍明天的运动会", "", true), true)
	direct := turn(true, true)
	if direct.Proactive {
		t.Fatal("an observed question took priority over a real mention")
	}
	finish(direct, "")
	turn(true, false)

	next := makeMessage(user, group, "桌游聚会在哪儿", "", false)
	accept(next, true)
	age(next)
	schedule()
	finish(turn(true, true), "可以先看群公告里的聚会地址。")
	d = claim()
	if ok, err := ledger.DeliveryParticipationActive(ctx, d, p); !ok || err != nil {
		t.Fatalf("valid participation rejected: %v %v", ok, err)
	}
	confirm(d)
	cooldown := makeMessage(user, group, "有人了解小游戏规则吗？", "", false)
	accept(cooldown, true)
	age(cooldown)
	schedule()
	turn(true, false)
	accept(makeMessage(user, group, "小游戏规则说一下", "", true), true)
	finish(turn(false, true), "")
	accept(makeMessage(admin, "", "/bot group "+group+" 静默", "", false), true)
	confirm(claim())
	accept(makeMessage(user, group, "静默期普通消息", "", false), false)

	accept(makeMessage(user, "", "/bot todo add 不允许创建", "", false), true)
	finish(turn(false, true), "")
	accept(makeMessage(user, "", "记录待办：周六带骰子", "", false), true)
	finish(turn(false, true), "")
	if count(`SELECT count(*) FROM qq_admin_todos WHERE source_id=$1`, ledger.SourceID) != 0 {
		t.Fatal("ordinary conversation created an administrator todo")
	}
	accept(makeMessage(admin, "", "/bot todo add 验证原会话", "", false), true)
	confirm(claim())
	id := count(`SELECT id FROM qq_admin_todos WHERE source_id=$1`, ledger.SourceID)
	accept(makeMessage(admin, "", "/bot todo list", "", false), true)
	d = claim()
	if d.Owner != admin || !bytes.Contains(d.Payload, []byte("验证原会话")) {
		t.Fatal("todo list did not go to the authorized administrator")
	}
	confirm(d)
	accept(makeMessage(admin, "", "/bot todo done "+strconv.Itoa(id), "", false), true)
	confirm(claim())
	if count(`SELECT count(*) FROM qq_admin_todos WHERE source_id=$1 AND done_at IS NOT NULL`, ledger.SourceID) != 1 {
		t.Fatal("admin todo completion did not persist")
	}

	exec(`UPDATE qq_relations SET score=2 WHERE source_id=$1 AND actor_id=$2`, ledger.SourceID, user)
	accept(makeMessage(user, "", "这条回复先排队", "", false), true)
	finish(turn(false, true), "旧待发回复")
	accept(makeMessage(admin, "", "/bot relation "+user+" 刷屏", "", false), true)
	if d, err := ledger.Claim(ctx, "a6", p); d != nil || err != nil {
		t.Fatalf("negative score failed to revoke an already queued reply: %v", err)
	}
	confirm(claim())
	if count(`SELECT count(*) FROM qq_relation_adjustments WHERE source_id=$1 AND actor_id=$2`, ledger.SourceID, user) != 1 {
		t.Fatal("reviewed adjustment was not recorded")
	}
	accept(makeMessage(user, "", "负分私聊应静默", "", false), false)
	turn(false, false)
	accept(makeMessage(admin, "", "/bot relation "+user+" 恢复", "", false), true)
	confirm(claim())

	const friendOnlyInGroup, notAFriend, justBelow = "20611", "20612", "20613"
	for _, actor := range []string{friendOnlyInGroup, notAFriend, justBelow} {
		accept(makeMessage(actor, group, "问个群聊里的问题", "", true), true)
		finish(turn(false, true), "这是一条正常的群回复。")
		confirm(claim())
	}
	p.ProactiveDM = false
	if err := ledger.ConfigurePrivateChat(ctx, p); err != nil {
		t.Fatal(err)
	}
	p.ProactiveDM = true
	if err := ledger.ConfigurePrivateChat(ctx, p); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT score FROM qq_relations WHERE source_id=$1 AND actor_id=$2`, ledger.SourceID, friendOnlyInGroup) != 6 ||
		count(`SELECT count(*) FROM qq_relations WHERE source_id=$1 AND actor_id=$2`, ledger.SourceID, notAFriend) != 0 {
		t.Fatal("toggling proactive DM changed affinity or credited a non-friend")
	}
	exec(`UPDATE qq_relations SET score=60 WHERE source_id=$1 AND actor_id=ANY($2)`, ledger.SourceID, []string{friendOnlyInGroup, notAFriend})
	exec(`UPDATE qq_relations SET score=59 WHERE source_id=$1 AND actor_id=$2`, ledger.SourceID, justBelow)
	if err := ledger.ConfigurePrivateChat(ctx, p); err != nil {
		t.Fatal(err)
	}
	local := time.Now().In(time.FixedZone("Beijing", 8*60*60))
	noon := time.Date(local.Year(), local.Month(), local.Day(), 12, 0, 0, 0, local.Location())
	if !noon.After(local) {
		noon = noon.AddDate(0, 0, 1)
	}
	if _, _, err := ledger.SchedulePrivateChat(ctx, p, []string{friendOnlyInGroup, justBelow}, noon, true); err != nil {
		t.Fatal(err)
	}
	opener := turn(true, true)
	openerContext, err := ledger.PrepareContext(ctx, opener)
	if err != nil || !opener.Proactive || opener.Message.Actor != friendOnlyInGroup || len(openerContext) == 0 {
		t.Fatalf("private opener context: %v", err)
	}
	finish(opener, "今天的桌游局还顺利吗？")
	d = claim()
	if d.Proactive != "dm" || d.Owner != friendOnlyInGroup || !bytes.Contains(d.Payload, []byte("今天的桌游局")) {
		t.Fatal("a 60-point friend who never sent a DM did not receive the opener")
	}
	confirm(d)
	if _, _, err := ledger.SchedulePrivateChat(ctx, p, []string{friendOnlyInGroup, justBelow}, noon, true); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT count(*) FROM events WHERE source_id=$1 AND kind='qq_dm_open'`, ledger.SourceID) != 1 {
		t.Fatal("cooldown, friendship or threshold gate failed")
	}
	accept(makeMessage(friendOnlyInGroup, "", "我很好", "", false), true)
	firstChat := turn(false, true)
	firstHistory, err := ledger.PrepareContext(ctx, firstChat)
	hasOpener := false
	for _, m := range firstHistory {
		hasOpener = hasOpener || (m.Role == "assistant" && m.Kind == "dialogue" && strings.Contains(m.Text, "今天的桌游局"))
	}
	if err != nil || !hasOpener {
		t.Fatal("confirmed opener missing from conversation context", err)
	}
	finish(firstChat, "")

	accept(makeMessage(admin, "", "/bot interest add 桌游", "", false), true)
	confirm(claim())
	if count(`SELECT count(*) FROM bot_public_interests WHERE interest='桌游'`) != 1 {
		t.Fatal("approved interest missing from table")
	}
	accept(makeMessage(user, "", "你的兴趣是什么？", "", false), true)
	x := turn(false, true)
	history, err := ledger.PrepareContext(ctx, x)
	if err != nil || len(history) < 2 || strings.Contains(contextText(history), "已发布的兴趣：桌游") {
		t.Fatalf("status bar should not stamp fixed interests on every turn: %v", err)
	}
	finish(x, "")

	// Reset the earlier administrator mute before testing collection.
	exec(`UPDATE qq_group_activity SET muted_until=NULL WHERE thread_id=(SELECT id FROM threads WHERE logical_key=$1)`, groupKey)
	// Collection is global; the conversation entry is only a send exception.
	exec(`INSERT INTO qq_media_scopes(thread_id,collect,send) SELECT id,true,true FROM threads WHERE logical_key=$1`, groupKey)
	face := qq.Segment{Type: "face", Data: map[string]string{"id": "88"}}
	received := makeMessage(user, group, "", "", false, face)
	accept(received, true)
	accept(received, false)
	if count(`SELECT count(*) FROM qq_media_items WHERE source_id=$1 AND state='pending'`, ledger.SourceID) != 1 {
		t.Fatal("opted-in face was not collected once as a pending candidate")
	}
	accept(makeMessage(admin, group, "收藏表情：无语", received.MessageID, true), true)
	finish(turn(false, true), "")
	faceID := count(`SELECT id FROM qq_media_items WHERE source_id=$1 AND state='pending'`, ledger.SourceID)
	if err := library.UpdateSticker(ctx, int64(faceID), "无语", false); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT count(*) FROM qq_media_items WHERE source_id=$1 AND tag='无语' AND state='ready'`, ledger.SourceID) != 1 {
		t.Fatal("reference into the approved conversation did not tag the face")
	}

	var file bytes.Buffer
	if err := png.Encode(&file, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	photo := qq.Segment{Type: "image", Data: map[string]string{"file": "0123456789abcdef0123456789abcdef.png", "url": "https://gchat.qpic.cn/test/asset"}}
	market := qq.Segment{Type: "mface", Data: map[string]string{"emoji_package_id": "120", "emoji_id": "abcd", "key": "testkey"}}
	mediaMessage := makeMessage(user, group, "", "", false, photo, market)
	accept(mediaMessage, true)
	if count(`SELECT count(*) FROM qq_media_items WHERE source_id=$1 AND platform_ref IS NOT NULL`, ledger.SourceID) != 2 {
		t.Fatal("ordinary group image / market face were dropped")
	}
	captured, err := ledger.EvaluateAndCaptureSticker(ctx, func(_ context.Context, ref qq.Segment) ([]byte, error) {
		if ref.Data["url"] != photo.Data["url"] {
			t.Fatal("wrong media capture")
		}
		return file.Bytes(), nil
	}, func(context.Context, string, func(context.Context) bool) (string, error) {
		return `{"is_meme":true,"taste_score":8,"tags":["安慰"],"description":"通用表情"}`, nil
	})
	if err != nil || !captured || count(`SELECT count(*) FROM qq_media_items WHERE source_id=$1 AND origin_asset_key LIKE 'qqimg:%' AND blob_sha IS NOT NULL AND tag='安慰' AND state='ready' AND platform_ref IS NULL`, ledger.SourceID) != 1 {
		t.Fatal("image was not captured automatically using the collection setting", err)
	}
	accept(makeMessage(admin, group, "收藏表情：安慰", mediaMessage.MessageID, true), true)
	finish(turn(false, true), "")
	imageID := count(`SELECT id FROM qq_media_items WHERE source_id=$1 AND origin_asset_key LIKE 'qqimg:%' AND blob_sha IS NOT NULL`, ledger.SourceID)
	if err := library.UpdateSticker(ctx, int64(imageID), "安慰", false); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT count(*) FROM qq_media_items WHERE source_id=$1 AND origin_asset_key LIKE 'qqimg:%' AND blob_sha IS NOT NULL AND tag='安慰'`, ledger.SourceID) != 1 {
		t.Fatal("quote did not tag an already collected image")
	}
	file.Reset()
	_ = png.Encode(&file, image.NewRGBA(image.Rect(0, 0, 3, 3)))
	if err := library.ImportSticker(ctx, "group", group, "庆祝", file.Bytes(), true); err != nil {
		t.Fatal(err)
	}
	if err := library.ImportSticker(ctx, "group", group, "庆祝", file.Bytes(), true); err != nil {
		t.Fatal(err)
	}
	job, err := ledger.ClaimStickerVision(ctx)
	if err != nil || job == nil || !strings.HasPrefix(job.Data, "data:image/png;base64,") || !ledger.StickerVisionActive(ctx, job) {
		t.Fatalf("authorized local image was not eligible for vision: %v", err)
	}
	if err := ledger.CompleteStickerVision(ctx, job, `{"is_meme":true,"taste_score":8,"taste_reason":"符合人设，画面生动","tags":["安慰"],"description":"通用表情"}`, nil); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT count(*) FROM qq_media_items WHERE id=$1 AND '安慰'=ANY(tags) AND is_manual AND tag='庆祝' AND state='ready' AND vision_state='done'`, job.ID) != 1 {
		t.Fatal("valid visual label did not make the captured image usable")
	}
	accept(makeMessage(user, secondGroup, "介绍一下活动", "", true), true)
	finish(turn(false, true), "")
	if err := library.SetStickerScope(ctx, "group", secondGroup, false, true); err != nil {
		t.Fatal(err)
	}
	accept(makeMessage(user, secondGroup, "来张安慰表情包", "", true), true)
	finish(turn(false, true), "抱抱你！[[sticker:安慰]]")
	d = claim()
	if d.MediaID == 0 || bytes.Contains(d.Payload, []byte("[[sticker:")) {
		t.Fatal("approved public sticker was not shared cleanly across conversations")
	}
	confirm(d)
	accept(makeMessage(user, group, "发个安慰表情包", "", true), true)
	finish(turn(false, true), "抱抱！[[sticker:安慰]]")
	d = claim()
	segment, err := ledger.StickerSegment(ctx, d, p)
	if err != nil || !bytes.Contains(segment, []byte("base64://")) || d.MediaID == 0 {
		t.Fatalf("authorized sticker missing base64 segment: %v", err)
	}
	accept(makeMessage(user, "", "关闭配图", "", false), true)
	finish(turn(false, true), "好呀，先聊文字。")
	confirm(claim())
	if segment, err = ledger.StickerSegment(ctx, d, p); len(segment) == 0 || err != nil {
		t.Fatalf("ordinary chat changed the media switch: %v", err)
	}
	relations := store.Relations{Pool: pool, Account: account}
	optedOut := true
	if err = relations.SetControls(ctx, user, &optedOut, nil, nil, "admin:"+admin); err != nil {
		t.Fatal(err)
	}
	if segment, err = ledger.StickerSegment(ctx, d, p); len(segment) != 0 || err != nil {
		t.Fatalf("administrator opt-out was ignored: %v", err)
	}
	accept(makeMessage(user, "", "开启配图", "", false), true)
	finish(turn(false, true), "遇到合适的再发给你。")
	confirm(claim())
	if err = ledger.Finish(ctx, d.ActionID, d.Fence, "unknown", "receipt_not_observed", ""); err != nil {
		t.Fatal(err)
	}
	if replay, err := ledger.Claim(ctx, "a6-retry", p); replay != nil || err != nil {
		t.Fatalf("unknown media action was eligible for replay: %v", err)
	}
	if err := library.UpdateSticker(ctx, d.MediaID, "", true); err != nil {
		t.Fatal(err)
	}
	if segment, err = ledger.StickerSegment(ctx, d, p); len(segment) != 0 || err != nil {
		t.Fatalf("withdrawn sticker escaped the final check: %v", err)
	}
	confirm(d)
}
