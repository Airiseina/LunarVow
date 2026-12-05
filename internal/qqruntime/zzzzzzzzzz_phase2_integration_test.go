//go:build integration

package qqruntime_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

type memoryModels struct {
	embedded, ranked   int
	docs, embeddedText []string
	calls              map[string]int
	fail               bool
}

func TestPhaseTwoRevocationDuringCompression(t *testing.T) {
	f := phaseOneDB(t, "24701")
	const actor = "24702"
	f.set("friend", actor, 72)
	command := func(id int, body string) {
		f.receive(id, actor, "", body, false, qq.GroupRoster{}, true)
		f.replyNaturally()
		f.confirm()
	}
	command(1, "记住：偏好=玩星露谷")
	m := &memoryModels{calls: map[string]int{}}
	now := time.Now().UTC()
	night := time.Date(now.Year(), now.Month(), now.Day(), 19, 30, 0, 0, time.UTC)
	interleaved := false
	f.s.Memory = store.MemoryServices{Encoder: m, Transform: func(ctx context.Context, kind, input string, permitted func(context.Context) bool) (string, error) {
		if kind == "navigation" && !interleaved {
			interleaved = true
			if claimed, err := f.s.RunMemoryBatch(ctx, night); claimed || err != nil {
				t.Fatalf("second worker took a live lease: %v, %v", claimed, err)
			}
			command(2, "我的偏好只在私聊提")
			if permitted(ctx) {
				t.Fatal("withdrawal did not invalidate running job")
			}
			// A provider may still return the answer to its already-started request.
			return "STALE_PROVIDER_OUTPUT", nil
		}
		return m.transform(ctx, kind, input, permitted)
	}}
	if _, err := f.s.RunMemoryBatch(f.ctx, night); !errors.Is(err, context.Canceled) || !interleaved {
		t.Fatal("expected revoked job", err)
	}
	if f.n(`SELECT count(*) FROM topic_summaries WHERE source_id=$1`, f.s.SourceID) != 0 ||
		f.n(`SELECT count(*) FROM memory_watermarks WHERE source_id=$1 AND compressed>0`, f.s.SourceID) != 0 {
		t.Fatal("revoked result or checkpoint was committed")
	}
	// Before admission flags existed some facts had neither evidence of friendship nor a score.
	f.sql(`INSERT INTO user_memories(source_id,thread_id,subject,fact_key,body,visibility,external_allowed,revision)
		SELECT source_id,thread_id,subject,'旧记录','LEGACY_UNPROVEN','PRIVATE',true,revision
		FROM user_memories WHERE source_id=$1 AND fact_key='偏好' AND active`, f.s.SourceID)
	f.sql(`INSERT INTO user_memories(source_id,thread_id,subject,fact_key,body,visibility,external_allowed,revision,source_event_id,valid_from,trajectory_state)
		SELECT source_id,thread_id,subject,'对话片段·0','STALE_FRAGMENT','PRIVATE',true,revision,source_event_id,now()-interval '3 years','candidate'
		FROM user_memories WHERE source_id=$1 AND fact_key='偏好' AND active`, f.s.SourceID)
	f.s.Memory.Transform = func(ctx context.Context, kind, input string, active func(context.Context) bool) (string, error) {
		if strings.Contains(input, "LEGACY_UNPROVEN") || strings.Contains(input, "STALE_FRAGMENT") {
			t.Fatal("excluded text reached summary provider")
		}
		return m.transform(ctx, kind, input, active)
	}
	for range 8 {
		progress, err := f.s.RunMemoryBatch(f.ctx, night)
		if err != nil {
			t.Fatal(err)
		}
		if !progress {
			break
		}
	}
	if f.n(`SELECT count(*) FROM user_persona_nav WHERE source_id=$1 AND body LIKE '%星露谷%'`, f.s.SourceID) != 1 ||
		f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND trajectory_state='cold'`, f.s.SourceID) != 1 ||
		f.n(`SELECT count(*) FROM memory_watermarks WHERE source_id=$1 AND compressed<>generation`, f.s.SourceID) != 0 {
		t.Fatal("latest scope was not rebuilt or stale trajectory stayed searchable")
	}
	f.receive(3, actor, "", "回顾一下我以前的偏好", false, qq.GroupRoster{}, true)
	turn := f.turn(false, true)
	history, err := f.s.PrepareContext(f.ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range history {
		if strings.Contains(message.Text, "STALE_") || strings.Contains(message.Text, "LEGACY_UNPROVEN") {
			t.Fatal("unproven or retired fact reached chat")
		}
	}
}

func (m *memoryModels) Space() string { return "disposable-unit-v1" }
func (m *memoryModels) Embed(_ context.Context, input []string) ([][]float32, error) {
	m.embedded++
	m.embeddedText = append(m.embeddedText, input...)
	var out [][]float32
	for _, v := range input {
		vec := []float32{0, 0, 0, 0}
		switch {
		case strings.Contains(v, "星露谷"):
			vec[0] = 1
		case strings.Contains(v, "阿青"):
			vec[1] = 1
		case strings.Contains(v, "生日") || strings.Contains(v, "过敏") || strings.Contains(v, "蛋糕"):
			vec[2] = 1
		default:
			vec[3] = 1
		}
		out = append(out, vec)
	}
	return out, nil
}
func (m *memoryModels) Rank(_ context.Context, q string, docs []string, k int) ([]int, error) {
	m.ranked++
	m.docs = append(m.docs, docs...)
	var ids []int
	for i := 0; i < k; i++ {
		ids = append(ids, i)
	}
	return ids, nil
}
func (m *memoryModels) transform(ctx context.Context, kind, body string, permitted func(context.Context) bool) (string, error) {
	if !permitted(ctx) {
		return "", context.Canceled
	}
	m.calls[kind]++
	if m.fail {
		m.fail = false
		return "", errors.New("temporary provider failure")
	}
	if kind == "graph" {
		if strings.Contains(body, "阿青") {
			return `[{"head":"小林","relation":"认识","tail":"阿青"},{"head":"阿青","relation":"参加","tail":"星河"}]`, nil
		}
		return "[]", nil
	}
	return body, nil
}

func TestPhaseTwoNightIndexAndAudience(t *testing.T) {
	f := phaseOneDB(t, "24601")
	const actor, other, group = "24602", "24603", "34601"
	f.set("friend", actor, 76)
	roster := qq.GroupRoster{SenderIsFriend: true, MemberCount: 2, FriendMembers: []string{actor}}
	m := &memoryModels{calls: map[string]int{}}
	f.s.Memory = store.MemoryServices{Encoder: m, Reranker: m, Transform: m.transform}
	id := 0
	send := func(person, room, body string) { id++; f.receive(id, person, room, body, room != "", roster, true) }
	command := func(body string) {
		send(actor, "", body)
		f.replyNaturally()
		f.confirm()
	}
	ask := func(person, room, body string) string {
		t.Helper()
		send(person, room, body)
		turn := f.turn(false, true)
		messages, err := f.s.PrepareContext(f.ctx, turn)
		if err != nil {
			t.Fatal(err)
		}
		var notes string
		for _, msg := range messages {
			if msg.Context != nil || msg.Kind == "context" {
				notes += msg.Text + "\n"
			}
		}
		f.finish(turn, "收到")
		f.confirm()
		return notes
	}
	ask(actor, "", "我喜欢玩星露谷。")
	if err := f.s.MaintainMemory(f.ctx); err != nil {
		t.Fatal(err)
	}
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND external_allowed AND visibility_level='chat_shareable' AND body LIKE '%星露谷%'`, f.s.SourceID) != 1 {
		t.Fatal("natural public hobby was not extracted")
	}
	command("记住：人物=小林认识阿青，阿青参加星河")
	command("记住：生日=五月")
	command("记住：经历={\"value\":\"一起参观\",\"when\":\"上周\",\"place\":\"私人地点\"}")
	command("记住：共同经历=我们约好下星期一起出发")
	command("仅本地记住：LOCAL_ONLY_SENTINEL")
	if f.n(`SELECT count(DISTINCT note_format) FROM user_memories WHERE source_id=$1`, f.s.SourceID) != 4 {
		t.Fatal("missing note format")
	}
	m.docs = nil
	m.embeddedText = nil
	daytime := ask(actor, group, "我喜欢什么？")
	if !strings.Contains(daytime, "星露谷") || f.n(`SELECT count(*) FROM memory_embeddings v JOIN user_memories m ON m.id=v.memory_id WHERE m.source_id=$1 AND m.visibility_level='chat_shareable'`, f.s.SourceID) != 1 {
		t.Fatal("new public fact was not searchable before the first night")
	}
	if data := strings.Join(append(m.docs, m.embeddedText...), " "); strings.Contains(data, "私人地点") || strings.Contains(data, "阿青") || strings.Contains(data, "LOCAL_ONLY") {
		t.Fatal("private candidate reached a group recall provider")
	}
	// Also exercise the native operators directly on the deployment image. The
	// portable branch intentionally allows the rest of this test on plain PG.
	// Use a stable indexed token: jieba splits 玩星露谷 as 玩星/露谷 but
	// 星露谷 as 星露/谷, so the game name alone is not a shared lexical token.
	if f.n(`SELECT count(*) FROM pg_extension WHERE extname IN ('vector','pg_jieba','pg_textsearch')`) == 3 {
		if f.n(`WITH allowed AS MATERIALIZED (SELECT id,search_text FROM user_memories
			WHERE source_id=$1 AND active AND external_allowed AND visibility_level='chat_shareable')
			SELECT count(*) FROM allowed a JOIN memory_embeddings e ON e.memory_id=a.id WHERE
			(a.search_text <@> to_bm25query('偏好','user_memories_bm25'))<0 AND (e.dense <=> '[1,0,0,0]'::vector)<0.001`, f.s.SourceID) != 1 {
			t.Fatal("native Chinese BM25 and vector distance did not match the authorized fact")
		}
	}
	sample := time.Now().UTC().Add(24 * time.Hour)
	night := time.Date(sample.Year(), sample.Month(), sample.Day(), 19, 30, 0, 0, time.UTC) // 03:30 the next day in Beijing
	drain := func() {
		t.Helper()
		for range 32 {
			progress, err := f.s.RunMemoryBatch(f.ctx, night)
			if err != nil {
				t.Fatal(err)
			}
			if !progress {
				return
			}
		}
		t.Fatal("work failed to converge")
	}
	if worked, err := f.s.RunMemoryBatch(f.ctx, night.Add(2*time.Hour)); worked || err != nil {
		t.Fatal("outside night window", err)
	}
	m.fail = true
	if _, err := f.s.RunMemoryBatch(f.ctx, night); err == nil {
		t.Fatal("ignored summary error")
	}
	if f.n(`SELECT count(*) FROM memory_watermarks WHERE source_id=$1 AND compressed>0`, f.s.SourceID) != 0 {
		t.Fatal("failed summary advanced checkpoint")
	}
	f.sql(`UPDATE memory_watermarks SET retry_at=now() WHERE source_id=$1`, f.s.SourceID)
	drain()
	if f.n(`SELECT count(*) FROM conversation_messages WHERE source_id=$1 AND archived AND text_body LIKE '%星露谷%'`, f.s.SourceID) != 1 {
		t.Fatal("cold evidence not available")
	}
	if f.n(`SELECT count(*) FROM conversation_messages WHERE source_id=$1 AND role='assistant' AND actor_id=$2 AND archived AND text_body='收到'`, f.s.SourceID, f.s.Account) != 1 {
		t.Fatal("confirmed reply was not archived")
	}
	if f.n(`SELECT count(*) FROM topic_summaries WHERE source_id=$1`, f.s.SourceID) < 2 || f.n(`SELECT count(*) FROM user_persona_nav WHERE source_id=$1`, f.s.SourceID) < 2 {
		t.Fatal("missing summaries or navigation")
	}
	if m.calls["raptor"] != 0 || m.calls["graph"] != 0 {
		t.Fatal("disabled index called provider")
	}
	before, rankedBefore := m.embedded, m.ranked
	if greeting := ask(actor, "", "你好"); !strings.Contains(greeting, "画像与话题目录") {
		t.Fatal("cached opening navigation missing", greeting)
	}
	ask(other, "", "帮我回顾之前我们聊过的事")
	if before != m.embedded || rankedBefore != m.ranked {
		t.Fatal("greeting or low score used remote recall")
	}
	m.docs = nil
	groupNotes := ask(actor, group, "回顾一下我喜欢什么？")
	if !strings.Contains(groupNotes, "星露谷") || strings.Contains(groupNotes, "阿青") || strings.Contains(strings.Join(m.docs, " "), "私人地点") {
		t.Fatal("incorrect group audience", groupNotes, m.docs)
	}
	if strings.Contains(groupNotes, "分层回忆") || strings.Contains(groupNotes, "关系线索") {
		t.Fatal("disabled index read")
	}
	f.s.Memory.Graph = true
	drain()
	if m.calls["graph"] == 0 || m.calls["raptor"] != 0 {
		t.Fatal("graph did not backfill independently")
	}
	relations := ask(actor, "", "小林最近在做什么？")
	if !strings.Contains(relations, "小林 —认识→ 阿青；阿青 —参加→ 星河") || strings.Contains(relations, "LOCAL_ONLY_SENTINEL") {
		t.Fatal("two-hop relation missing or private evidence escaped", relations)
	}
	graphCalls := m.calls["graph"]
	f.s.Memory.Graph = false
	f.s.Memory.Raptor = true
	drain()
	tree := ask(actor, "", "总结这段时间的变化，小林和星河有什么关系？")
	if !strings.Contains(tree, "分层回忆") || strings.Contains(tree, "关系线索") || m.calls["raptor"] == 0 || m.calls["graph"] != graphCalls {
		t.Fatal("tree or independent graph gate failed", tree)
	}
	command("别在群里提我的偏好")
	m.docs = nil
	withdrawn := ask(actor, group, "再回顾一下我有什么爱好？")
	if strings.Contains(withdrawn, "星露谷") || strings.Contains(strings.Join(m.docs, " "), "星露谷") {
		t.Fatal("revoked evidence reached group", withdrawn, m.docs)
	}
	command("可以在群里提我的偏好")
	if !strings.Contains(ask(actor, group, "我喜欢什么？"), "星露谷") {
		t.Fatal("explicit oral sharing was not applied")
	}
	if m.ranked == 0 {
		t.Fatal("reranker was never called")
	}
}
