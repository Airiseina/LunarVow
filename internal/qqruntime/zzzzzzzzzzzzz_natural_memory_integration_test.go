//go:build integration

package qqruntime_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/memory"
	"lunarvow/internal/model"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
	"lunarvow/internal/worker/chat"
)

type naturalMemoryModel struct {
	t         *testing.T
	chatInput []model.Message
	inputs    []memory.Input
}

func (m *naturalMemoryModel) Generate(_ context.Context, target model.Target, messages []model.Message, _ int) (model.Result, error) {
	if target.Model == "memory" {
		var in memory.Input
		if err := json.Unmarshal([]byte(messages[len(messages)-1].Text), &in); err != nil {
			m.t.Fatal(err)
		}
		m.inputs = append(m.inputs, in)
		d := memory.LocalDecision(in)
		raw, _ := json.Marshal(d)
		return model.Result{Text: string(raw)}, nil
	}
	m.chatInput = messages
	return model.Result{Text: "嗯，知道啦，接着聊～"}, nil
}

func TestNaturalVisibilityKeepsConversationAndOwnerScope(t *testing.T) {
	f := phaseOneDB(t, "25101")
	const actor, other, group = "25102", "25103", "35101"
	f.set("friend", actor, 75)
	f.set("friend", other, 75)
	f.s.Memory.ClassifyConversations = true
	adapter := &naturalMemoryModel{t: t}
	bindings := model.Uniform(model.Target{Provider: "fixture", Model: "chat"})
	bindings["memory_extract"] = model.Target{Provider: "fixture", Model: "memory"}
	gateway := model.New(visualLedger{}, adapter, bindings, map[string]bool{"fixture": true})
	worker := chat.Worker{Gateway: gateway, Policy: f.p, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	id := 0
	say := func(who, where, text string) {
		t.Helper()
		id++
		f.receive(id, who, where, text, where != "", qq.GroupRoster{SenderIsFriend: true}, true)
		turn := f.turn(false, true)
		worker.Run(f.ctx, f.s, turn)
		f.confirm()
		if f.n(`SELECT count(*) FROM outbox o JOIN actions a ON a.id=o.action_id WHERE a.turn_id=$1 AND o.status='confirmed'
			AND o.payload::text LIKE '%接着聊%'`, turn.ID) != 1 {
			t.Fatal("memory management intercepted natural chat")
		}
	}
	contains := func(needle string) bool {
		for _, m := range adapter.chatInput {
			if strings.Contains(m.Text, needle) {
				return true
			}
		}
		return false
	}
	say(actor, "", "我上个月刚领养了一只猫")
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND active AND visibility_level='private_only' AND fact_key='宠物'`, f.s.SourceID) != 1 {
		t.Fatal("initial personal experience missing")
	}
	say(actor, "", "最近还有一件小事想聊")
	say(actor, "", "刚刚聊的养猫那件事你跟别人讲了也没有关系")
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND active AND fact_key='宠物' AND visibility_level='chat_shareable'`, f.s.SourceID) != 1 {
		t.Fatal("friend could not open a bot-private fact")
	}
	say(actor, group, "你记得我的宠物吗")
	if !contains("领养了一只猫") {
		t.Fatal("owner did not recall the shared experience")
	}
	say(other, group, "你记得我的宠物吗")
	if contains("领养了一只猫") {
		t.Fatal("another speaker received the owner's private-chat fact")
	}
	say(actor, "", "我上个月刚领养了一只猫，记住不要告诉别人哦")
	say(actor, group, "你记得我的宠物吗")
	if contains("领养了一只猫") {
		t.Fatal("restating a shared fact as private left its public copy searchable")
	}
	say(actor, "", "刚刚聊的养猫那件事你跟别人讲了也没有关系")
	beforePrivate := f.n(`SELECT coalesce((SELECT epoch FROM memory_versions WHERE source_id=$1 AND scope_key='subject:'||$2::text),1)`, f.s.SourceID, actor)
	say(actor, "", "我下个月准备考雅思，记住不要告诉别人哦")
	if current := f.n(`SELECT coalesce((SELECT epoch FROM memory_versions WHERE source_id=$1 AND scope_key='subject:'||$2::text),1)`, f.s.SourceID, actor); current <= beforePrivate {
		t.Fatal("new confidential fact did not invalidate the owner's older contexts")
	}
	if !contains("考雅思") {
		t.Fatal("private fact could not be recalled in its owner's DM")
	}
	say(actor, "", "刚才说的那个秘密别在群里提哈")
	if f.n(`SELECT count(*) FROM memory_suppressions WHERE source_id=$1 AND subject=$2 AND fact_key='考试计划' AND restriction='private'`, f.s.SourceID, actor) != 1 {
		t.Fatal("privacy request was not persisted")
	}
	say(actor, group, "记得我最近准备做什么吗")
	if contains("雅思") {
		t.Fatal("private memory reached the owner's group context")
	}
	id++
	f.receive(id, actor, "", "记住：账号=手机号13800138000", false, qq.GroupRoster{}, true)
	f.replyNaturally()
	f.confirm()
	say(actor, "", "我的账号在群里提也可以")
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND fact_key='账号' AND visibility_level='private_only' AND active`, f.s.SourceID) != 1 {
		t.Fatal("hard identifier became shareable")
	}
	id++
	f.receive(id, actor, "", "记住：密码=fixture-pass", false, qq.GroupRoster{}, true)
	f.replyNaturally()
	f.confirm()
	say(actor, "", "我的密码在群里提也可以")
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND fact_key='密码' AND active AND visibility_level='private_only'`, f.s.SourceID) != 1 {
		t.Fatal("a credential was shared because its label was stored separately")
	}
	seenHistory := false
	for _, in := range adapter.inputs {
		seenHistory = seenHistory || len(in.History) > 0 && len(in.Facts) > 0
	}
	if !seenHistory {
		t.Fatal("remote analyzer did not receive conversation context")
	}
}

func TestDefaultPublicStickerSelectionAndConversationIsolation(t *testing.T) {
	f := phaseOneDB(t, "25111")
	const actor, groupA, groupB = "25112", "35111", "35112"
	f.p.SendMedia = true
	library := store.Library{Pool: f.pool, Account: f.p.Account}
	// Create the source's first message before importing source-owned assets.
	f.receive(1, actor, "", "开始聊天", false, qq.GroupRoster{}, true)
	f.finish(f.turn(false, true), "")
	for i := 0; i < 2; i++ {
		img := image.NewRGBA(image.Rect(0, 0, 2, 2))
		img.Set(0, 0, color.RGBA{R: uint8(i * 200), A: 255})
		var raw bytes.Buffer
		if err := png.Encode(&raw, img); err != nil {
			t.Fatal(err)
		}
		if err := library.ImportSticker(f.ctx, "public", "", "搞笑", raw.Bytes(), false); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[int64]bool{}
	for i := 2; i <= 3; i++ {
		f.receive(i, actor, "", "笑死", false, qq.GroupRoster{}, true)
		turn := f.turn(false, true)
		f.finish(turn, "哈哈，真的好好笑[[sticker:搞笑]]")
		var media int64
		if err := f.pool.QueryRow(f.ctx, `SELECT coalesce(qq_media_id,0) FROM actions WHERE turn_id=$1`, turn.ID).Scan(&media); err != nil || media == 0 {
			t.Fatal("default media sending was blocked", err)
		}
		seen[media] = true
		f.confirm()
		f.sql(`UPDATE actions SET created_at=now()-interval '3 minutes' WHERE source_id=$1 AND qq_media_id IS NOT NULL`, f.s.SourceID)
	}
	if len(seen) == 0 || f.n(`SELECT count(*) FROM qq_media_items WHERE source_id=$1 AND thread_id IS NULL AND state='ready'`, f.s.SourceID) != 2 {
		t.Fatal("public sticker selection or source library unavailable")
	}
	f.receive(4, actor, groupA, "会话 A", true, qq.GroupRoster{}, true)
	f.finish(f.turn(false, true), "")
	var picture bytes.Buffer
	_ = png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 2)))
	if err := library.ImportSticker(f.ctx, "group", groupA, "庆祝", picture.Bytes(), false); err != nil {
		t.Fatal(err)
	}
	f.receive(5, actor, groupB, "牛啊", true, qq.GroupRoster{}, true)
	turn := f.turn(false, true)
	f.finish(turn, "太强了，恭喜[[sticker:庆祝]]")
	if f.n(`SELECT count(*) FROM actions WHERE turn_id=$1 AND qq_media_id IS NOT NULL`, turn.ID) != 0 {
		t.Fatal("group A asset leaked to group B")
	}
	f.confirm()
	f.receive(6, actor, "", "关闭配图", false, qq.GroupRoster{}, true)
	f.replyNaturally()
	f.confirm()
	f.receive(7, actor, "", "哈哈", false, qq.GroupRoster{}, true)
	turn = f.turn(false, true)
	f.finish(turn, "笑死")
	if f.n(`SELECT count(*) FROM actions WHERE turn_id=$1 AND qq_media_id IS NOT NULL`, turn.ID) != 0 {
		t.Fatal("media opt-out was ignored")
	}
	f.confirm()
}

func TestObservedImagesReachProactiveVision(t *testing.T) {
	f := phaseOneDB(t, "25121")
	const actor, group = "25122", "35121"
	f.set("group", group, 85)
	raw, _ := json.Marshal(map[string]any{"post_type": "message", "message_type": "group", "sub_type": "normal",
		"self_id": f.p.Account, "group_id": group, "user_id": actor, "message_id": 1, "time": time.Now().Unix(),
		"message": []qq.Segment{{Type: "image", Data: map[string]string{"url": "https://multimedia.nt.qq.com/cat"}}}})
	m, reason := f.p.Normalize(raw)
	if reason != "" {
		t.Fatal(reason)
	}
	if ok, err := f.s.AcceptChat(f.ctx, m, f.p, store.ChatIngress{}); !ok || err != nil {
		t.Fatal(err)
	}
	f.turn(false, false)
	f.sql(`UPDATE events SET received_at=now()-interval '1 minute' WHERE source_id=$1`, f.s.SourceID)
	f.sql(`UPDATE qq_group_activity SET next_check_at=now() WHERE thread_id=(SELECT id FROM threads WHERE logical_key=$1)`, "qq:"+f.p.Account+":group:"+group)
	if err := f.s.ScheduleParticipation(f.ctx, f.p); err != nil {
		t.Fatal(err)
	}
	turn := f.turn(true, true)
	adapter := visualAdapter{calls: make(chan visualRequest, 2)}
	bindings := model.Uniform(model.Target{Provider: "fixture", Model: "chat"})
	bindings["vision"] = model.Target{Provider: "fixture", Model: "vision"}
	gateway := model.New(visualLedger{}, adapter, bindings, map[string]bool{"fixture": true})
	var picture bytes.Buffer
	_ = png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 2)))
	worker := chat.Worker{Gateway: gateway, Policy: f.p, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Download: func(context.Context, qq.Segment) ([]byte, error) { return picture.Bytes(), nil }}
	worker.Run(f.ctx, f.s, turn)
	select {
	case request := <-adapter.calls:
		hasImage := false
		for _, m := range request.messages {
			hasImage = hasImage || m.ImageData != ""
		}
		if request.target.Model != "vision" || !hasImage {
			t.Fatal("proactive reply lost its image")
		}
	default:
		t.Fatal("image-only queue entry did not generate")
	}
	f.confirm()
}

func TestUnsubmittedDeliveryRetriesAndGroupTTL(t *testing.T) {
	f := phaseOneDB(t, "25131")
	const actor, group = "25132", "35131"
	f.receive(1, actor, group, "普通群聊", true, qq.GroupRoster{SenderIsFriend: true}, true)
	turn := f.turn(false, true)
	f.finish(turn, "消息内容")
	d, err := f.s.Claim(f.ctx, "sender", f.p)
	if err != nil || d == nil || d.ExpiresAt == nil || time.Until(*d.ExpiresAt) < 170*time.Second {
		t.Fatal("group response TTL was too short", err)
	}
	if err = f.s.Finish(f.ctx, d.ActionID, d.Fence, "not_sent", "not_submitted", ""); err != nil {
		t.Fatal(err)
	}
	f.sql(`UPDATE outbox SET next_attempt_at=now() WHERE action_id=$1`, d.ActionID)
	retry, err := f.s.Claim(f.ctx, "reconnected", f.p)
	if err != nil || retry == nil || retry.ActionID != d.ActionID || retry.Fence <= d.Fence {
		t.Fatal("unsubmitted send was dropped", err)
	}
	for range 2 {
		if err = f.s.Finish(f.ctx, retry.ActionID, retry.Fence, "confirmed", "receipt", strconv.Itoa(987654)); err != nil {
			t.Fatal(err)
		}
	}
	if f.n(`SELECT count(*) FROM affinity_ledger WHERE source_id=$1 AND change_reason='interaction'`, f.s.SourceID) != 2 {
		t.Fatal("retry or receipt replay duplicated affinity credit")
	}
	f.receive(2, actor, group, "下一条消息", true, qq.GroupRoster{SenderIsFriend: true}, true)
	f.finish(f.turn(false, true), "下一条回复")
	for attempt := 0; attempt < 3; attempt++ {
		next, err := f.s.Claim(f.ctx, "disconnected", f.p)
		if err != nil || next == nil {
			t.Fatal("retry disappeared before its budget was used", err)
		}
		if err = f.s.Finish(f.ctx, next.ActionID, next.Fence, "not_sent", "not_submitted", ""); err != nil {
			t.Fatal(err)
		}
		f.sql(`UPDATE outbox SET next_attempt_at=now() WHERE action_id=$1`, next.ActionID)
	}
	if next, err := f.s.Claim(f.ctx, "budget-exhausted", f.p); err != nil || next != nil {
		t.Fatal("unsubmitted delivery retried without a bound", err)
	}
}

func TestAdministratorInterestsAcceptOrdinaryNames(t *testing.T) {
	f := phaseOneDB(t, "25141")
	for i, text := range []string{"/bot interest add C++/Go", "/bot interest add city walk", "/bot interest remove C++/Go"} {
		f.receive(i+1, f.admin, "", text, false, qq.GroupRoster{}, true)
		f.confirm()
	}
	if f.n(`SELECT count(*) FROM qq_interests WHERE source_id=$1 AND label='city walk' AND active`, f.s.SourceID) != 1 ||
		f.n(`SELECT count(*) FROM qq_interests WHERE source_id=$1 AND label='C++/Go' AND NOT active`, f.s.SourceID) != 1 {
		t.Fatal("ordinary interest names were rejected")
	}
}
