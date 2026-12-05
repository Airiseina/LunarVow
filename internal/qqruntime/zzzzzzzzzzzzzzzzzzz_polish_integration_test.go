//go:build integration

package qqruntime_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

func TestPolishEpisodesSkipSingleAndAssistantOnlyTopics(t *testing.T) {
	f := phaseOneDB(t, "41101")
	for _, actor := range []string{"41102", "41103", "41104"} {
		f.set("friend", actor, 85)
	}
	f.receive(1, "41102", "", "哈哈", false, qq.GroupRoster{}, true)
	f.finish(f.turn(false, true), "")
	f.receive(2, "41103", "", "旧输入", false, qq.GroupRoster{}, true)
	bad := f.turn(false, true)
	f.finish(bad, "仅剩的 Bot 行")
	f.confirm()
	for i := 3; i <= 4; i++ {
		f.receive(i, "41104", "", "准备一起去看展", false, qq.GroupRoster{}, true)
		f.finish(f.turn(false, true), "")
	}
	f.sql(`UPDATE events SET received_at=now()-interval '20 minutes' WHERE source_id=$1`, f.s.SourceID)
	f.sql(`UPDATE message_anchors SET created_at=now()-interval '20 minutes' WHERE source_id=$1`, f.s.SourceID)
	f.sql(`UPDATE outbox o SET created_at=now()-interval '20 minutes' FROM actions a WHERE a.id=o.action_id AND a.source_id=$1`, f.s.SourceID)
	// Shadow the read model to reproduce a topic whose remaining rows are assistant-only.
	schema := "polish_episode_41101"
	f.sql("CREATE SCHEMA " + schema)
	defer f.sql("DROP SCHEMA " + schema + " CASCADE")
	f.sql("CREATE VIEW " + schema + `.conversation_messages AS SELECT * FROM public.conversation_messages WHERE role='assistant' OR thread_id<>(SELECT id FROM public.threads WHERE logical_key='qq:41101:dm:41103')`)
	cfg := f.pool.Config().Copy()
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(f.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	copy := *f.s
	copy.Pool = pool
	calls := 0
	m := &memoryModels{calls: map[string]int{}}
	copy.Memory = store.MemoryServices{Encoder: m, Transform: func(context.Context, string, string, func(context.Context) bool) (string, error) {
		calls++
		return "有效看展讨论", nil
	}}
	if ok, err := copy.RunEpisodeBatch(f.ctx); err != nil || !ok {
		t.Fatal("bad topic blocked valid topic", ok, err)
	}
	if calls != 1 || m.embedded != 1 || f.n(`SELECT count(*) FROM memory_episodes WHERE source_id=$1 AND subject='41104' AND cardinality(source_event_ids)=2`, f.s.SourceID) != 1 {
		t.Fatal("wrong topic packaged", calls, m.embedded)
	}
	if ok, err := copy.RunEpisodeBatch(f.ctx); err != nil || ok {
		t.Fatal("single/assistant-only topic consumed model work", ok, err)
	}
	if calls != 1 {
		t.Fatal("unnecessary model calls", calls)
	}
}

func TestPolishMentionedPeerWithoutBotMentionRemainsOnMainTrack(t *testing.T) {
	f := phaseOneDB(t, "41201")
	const group = "41202"
	const peer = "41203"
	const actor = "41204"
	f.set("group", group, 85)
	f.set("friend", peer, 85)
	f.set("friend", actor, 85)
	f.receive(1, peer, group, "PEER_ORIGINAL_CONTEXT", false, qq.GroupRoster{SenderIsFriend: true}, true)
	f.sql(`UPDATE events SET received_at=now()-interval '3 minutes' WHERE source_id=$1`, f.s.SourceID)
	for i := 2; i <= 25; i++ {
		f.receive(i, fmt.Sprint(41300+i), group, fmt.Sprintf("旁边的群友聊不同的游戏%d", i), false, qq.GroupRoster{}, true)
	}
	raw, _ := json.Marshal(map[string]any{"post_type": "message", "message_type": "group", "sub_type": "normal", "self_id": f.p.Account, "group_id": group, "user_id": actor, "message_id": 26, "time": time.Now().Unix(), "message": []qq.Segment{{Type: "at", Data: map[string]string{"qq": peer}}, {Type: "at", Data: map[string]string{"qq": f.p.Account}}, {Type: "text", Data: map[string]string{"text": "想听听你刚才说的那个"}}}})
	msg, reason := f.p.Normalize(raw)
	if reason != "" {
		t.Fatal(reason)
	}
	if ok, err := f.s.AcceptChat(f.ctx, msg, f.p, store.ChatIngress{Roster: qq.GroupRoster{SenderIsFriend: true}}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	// Equal topic bonuses and 24 newer candidates force @ topology to decide inclusion.
	f.sql(`UPDATE qq_topic_members SET topic_id=(SELECT tm.topic_id FROM qq_topic_members tm JOIN events e ON e.id=tm.event_id WHERE e.source_id=$1 AND e.seq=1 LIMIT 1) WHERE event_id IN(SELECT id FROM events WHERE source_id=$1)`, f.s.SourceID)
	tr := f.turn(false, true)
	in, err := f.s.PrepareContext(f.ctx, tr)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range in {
		if m.Kind == "dialogue" && strings.Contains(m.Text, "PEER_ORIGINAL_CONTEXT") {
			found = true
		}
	}
	if !found {
		t.Fatal("explicit @ peer was lost from the main track", in)
	}
	f.finish(tr, "")
}

func TestPolishPanelWithdrawalInvalidatesProductsAndRunsDayRefresh(t *testing.T) {
	f := phaseOneDB(t, "41401")
	const actor = "41402"
	f.set("friend", actor, 85)
	f.set("friend", "41403", 85)
	id, _ := repairFact(f, 1, actor, "", "同伴", "阿青喜欢星露谷", true)
	_, _ = repairFact(f, 2, actor, "", "活动", "周末计划星露谷联机", true)
	other, _ := repairFact(f, 3, "41403", "", "兴趣", "喜欢看电影", true)
	seed := func(id int64) {
		f.sql(`INSERT INTO user_persona_nav(source_id,scope_key,generation,body,evidence) SELECT m.source_id,m.scope_key,w.generation,'旧画像',ARRAY[m.id] FROM user_memories m JOIN memory_watermarks w USING(source_id,scope_key) WHERE m.id=$1`, id)
		f.sql(`INSERT INTO raptor_summary_nodes(source_id,scope_key,generation,node,level,body,embedding,evidence) SELECT m.source_id,m.scope_key,w.generation,1,1,'旧树',ARRAY[1,0]::real[],ARRAY[m.id] FROM user_memories m JOIN memory_watermarks w USING(source_id,scope_key) WHERE m.id=$1`, id)
	}
	seed(id)
	seed(other)
	f.sql(`UPDATE user_memories SET body='阿青喜欢一起联机',revision=nextval('memory_version_seq') WHERE id=$1`, id)
	if f.n(`SELECT count(*) FROM user_persona_nav WHERE source_id=$1`, f.s.SourceID) != 2 || f.n(`SELECT count(*) FROM raptor_summary_nodes WHERE source_id=$1`, f.s.SourceID) != 2 {
		t.Fatal("ordinary edit cleared navigation")
	}
	m := &memoryModels{calls: map[string]int{}}
	f.s.Memory = store.MemoryServices{Encoder: m, Transform: m.transform}
	f.sql(`UPDATE memory_watermarks SET compressed=generation,vector_space=$2,dirty_count=0,last_compressed_at=now() WHERE source_id=$1`, f.s.SourceID, m.Space())
	console := store.Console{Pool: f.pool, Account: f.p.Account}
	if _, err := console.EditMemory(f.ctx, store.MemoryEdit{ID: id, Delete: true}, "test-admin"); err != nil {
		t.Fatal(err)
	}
	if f.n(`SELECT count(*) FROM user_persona_nav WHERE source_id=$1`, f.s.SourceID) != 1 || f.n(`SELECT count(*) FROM raptor_summary_nodes WHERE source_id=$1`, f.s.SourceID) != 1 {
		t.Fatal("withdrawal did not precisely remove products")
	}
	if ok, err := f.s.RunDayMemory(f.ctx, time.Now()); err != nil || !ok {
		t.Fatal("withdrawal did not schedule a day refresh", ok, err)
	}
	if f.n(`SELECT count(*) FROM user_persona_nav WHERE source_id=$1`, f.s.SourceID) != 2 {
		t.Fatal("remaining fact did not rebuild L3")
	}
}
