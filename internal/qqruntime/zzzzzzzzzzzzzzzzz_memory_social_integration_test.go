//go:build integration

package qqruntime_test

import (
	"fmt"
	"strings"
	"testing"

	"lunarvow/internal/memory"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

func TestMemorySocialPeerNicknameFallbackAndSections(t *testing.T) {
	f := phaseOneDB(t, "29101")
	const actor, peer, group = "29102", "29103", "39101"
	f.set("friend", actor, 85)
	f.set("friend", peer, 85)
	f.set("group", group, 85)
	peerID, thread := repairFact(f, 1, peer, group, "饮食限制", "芒果过敏", true)
	f.sql(`UPDATE qq_messages q SET sender_name='小北' FROM events e WHERE e.id=q.event_id AND e.source_id=$1 AND q.platform_message_id='1'`, f.s.SourceID)
	for i := 2; i <= 3; i++ {
		f.receive(i, peer, group, "随便聊聊", true, qq.GroupRoster{SenderIsFriend: true}, true)
		f.finish(f.turn(false, true), "")
	}
	f.sql(`UPDATE qq_messages q SET sender_name='   ' FROM events e WHERE e.id=q.event_id AND e.source_id=$1 AND q.platform_message_id='2'`, f.s.SourceID)
	f.sql(`UPDATE qq_messages q SET sender_name='匿名伪名',anonymous=true FROM events e WHERE e.id=q.event_id AND e.source_id=$1 AND q.platform_message_id='3'`, f.s.SourceID)
	repairFact(f, 4, actor, group, "聚餐偏好", "喜欢清汤", true)
	models := &memoryModels{calls: map[string]int{}}
	f.s.Memory = store.MemoryServices{Encoder: models, Reranker: models}
	f.receive(5, actor, group, "我和小北聚餐，清汤和芒果该怎么安排？", true, qq.GroupRoster{SenderIsFriend: true}, true)
	turn := f.turn(false, true)
	messages, err := f.s.PrepareContext(f.ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	text := fmt.Sprint(messages)
	ownAt := strings.Index(text, "当前发言者本人记忆：")
	peerAt := strings.Index(text, "被提及群友的公开信息")
	if ownAt < 0 || peerAt <= ownAt || !strings.Contains(text, "群友 小北") || strings.Contains(text, "匿名伪名") {
		t.Fatal("owner boundaries or nickname fallback failed", text)
	}
	if !strings.Contains(strings.Join(models.docs, "\n"), "小北 饮食限制 芒果过敏") {
		t.Fatal("reranker lost peer name", models.docs)
	}
	d, err := f.s.DiagnoseRecall(f.ctx, store.AccessScope{Thread: thread, Actor: actor, Kind: "group"}, "小北芒果过敏")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, fact := range d.Facts {
		if fact.ID == peerID {
			found = fact.SubjectName == "小北"
		}
	}
	if !found {
		t.Fatal("nickname absent without a 称呼 memory", d.Facts)
	}
	f.finish(turn, "")
}

func TestMemorySocialActivityOrderAndQuotedReply(t *testing.T) {
	f := phaseOneDB(t, "29111")
	const actor, other, group = "29112", "29113", "39111"
	f.set("friend", actor, 85)
	f.set("friend", other, 85)
	f.set("group", group, 85)
	f.s.Memory.ClassifyConversations = true
	texts := []string{"更早的话题", "搬走以后有点难过，想找人说说话", "先聊今晚比赛", "我刚看到，愿意听你聊聊", "比赛几点开始", "窗口之外的消息"}
	var original *store.Turn
	for i, text := range texts {
		who := other
		if i == 1 {
			who = actor
		}
		quote := []string{}
		if i == 3 {
			quote = append(quote, "2")
		}
		f.receive(i+1, who, group, text, true, qq.GroupRoster{SenderIsFriend: true}, true, quote...)
		turn := f.turn(false, true)
		if i == 1 {
			original = turn
		}
		f.finish(turn, "")
	}
	f.sql(`UPDATE events e SET received_at=now() + CASE q.platform_message_id
 WHEN '1' THEN interval '-5 minutes' WHEN '2' THEN interval '-4 minutes'
 WHEN '3' THEN interval '-3 minutes' WHEN '4' THEN interval '-2 minutes'
 WHEN '5' THEN interval '-1 minute' ELSE interval '7 minutes' END
 FROM qq_messages q WHERE q.event_id=e.id AND e.source_id=$1`, f.s.SourceID)
	x, err := f.s.ClaimTurnExtraction(f.ctx, "activity-test", original)
	if err != nil || x == nil {
		t.Fatal("missing original extraction", err)
	}
	if len(x.Input.GroupActivity) != 3 {
		t.Fatal("original/prior/out-of-window message included", x.Input.GroupActivity)
	}
	for i, statement := range x.Input.GroupActivity {
		if !strings.Contains(statement.Text, texts[i+2]) {
			t.Fatal("group activity is not chronological", x.Input.GroupActivity)
		}
		if strings.HasPrefix(statement.Text, "[回复原消息] ") != (i == 1) || strings.Contains(statement.Text, "[回复 群友·9112: ") != (i == 1) {
			t.Fatal("quote marker does not identify the original reply", x.Input.GroupActivity)
		}
	}
	x.Decision = memory.Decision{Action: "none"}
	if err := f.s.CompleteExtraction(f.ctx, x, true, nil); err != nil {
		t.Fatal(err)
	}
}
