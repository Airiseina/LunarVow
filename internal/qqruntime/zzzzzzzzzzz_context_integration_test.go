//go:build integration

package qqruntime_test

import (
	"strings"
	"testing"
	"time"

	"lunarvow/internal/memory"
	"lunarvow/internal/prompt"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
	"lunarvow/internal/task"
)

func TestLookupKeepsPrivateMemoryAndOriginalQuestion(t *testing.T) {
	f := phaseOneDB(t, "24931")
	const actor = "24932"
	const question = "帮我查一下今天东京天气，适合穿我喜欢的风衣吗？"
	f.set("friend", actor, 65)
	f.receive(1, actor, "", "记住：偏好=青色防风风衣", false, qq.GroupRoster{}, true)
	f.replyNaturally()
	f.confirm()
	f.lookup = true
	f.receive(2, actor, "", question, false, qq.GroupRoster{}, true)
	route, err := f.s.ClaimRoute(f.ctx, "router")
	if err != nil || route == nil {
		t.Fatal("missing lookup route", err)
	}
	if err = f.s.FinishRoute(f.ctx, route, task.Decision{Kind: "lookup", Query: "东京 天气"}, f.p, true); err != nil {
		t.Fatal(err)
	}
	run, err := f.s.ClaimTask(f.ctx, "search")
	if err != nil || run == nil {
		t.Fatal("missing search task", err)
	}
	var hits []task.Hit
	for _, day := range []string{"today", "evening", "overnight"} {
		hits = append(hits, task.Hit{
			Title:   strings.Repeat("东京天气预报", 10),
			URL:     "https://weather.example/" + strings.Repeat("forecast/", 30) + day,
			Snippet: strings.Repeat("气温下降并有阵风。", 15),
		})
	}
	excerpts, links := task.Evidence(hits)
	ok, err := f.s.FinishTask(f.ctx, run, task.SearchEvidence{Excerpts: excerpts, Links: links}, false, f.p)
	if err != nil || !ok {
		t.Fatal("search did not release its originating chat turn", err)
	}
	turn := f.turn(false, true)
	msgs, err := f.s.PrepareContext(f.ctx, turn)
	if err != nil || len(msgs) < 3 || turn.Event != route.Event || len(turn.Lookup.Links) != 3 || !strings.Contains(contextText(msgs), question) {
		t.Fatal("missing original question or references", err, turn.Event)
	}
	var hasFact, hasSources bool
	for _, m := range msgs {
		if m.Context != nil {
			if strings.Contains(m.Text, links[0]) {
				t.Fatal("web content entered the system instructions")
			}
			hasFact = hasFact || strings.Contains(m.Text, "青色防风风衣")
		} else if strings.Contains(m.Text, "青色防风风衣") {
			hasFact = true
		} else if strings.Contains(m.Text, prompt.EscapeText(excerpts)) {
			hasSources = true
		}
	}
	if !hasFact || !hasSources {
		t.Fatalf("original turn lost its authorized memory (%v) or search results (%v)", hasFact, hasSources)
	}
	f.finish(turn, "")
}

func TestAdminMemoryAndGroupPrivacy(t *testing.T) {
	f := phaseOneDB(t, "24901")
	const group = "34901"
	f.receive(1, f.admin, "", "今天来聊聊", false, qq.GroupRoster{}, true)
	f.finish(f.turn(false, true), "欢迎回来")
	f.confirm()
	if f.n(`SELECT score FROM qq_relations WHERE source_id=$1 AND actor_id=$2`, f.s.SourceID, f.admin) != 6 {
		t.Fatal("admin did not earn ordinary interaction credit")
	}
	f.set("friend", f.admin, 65)
	f.s.Memory.ClassifyConversations = true
	const line = "下班后常打开赛博朋克2077，周日更爱打篮球。"
	f.receive(2, f.admin, "", line, false, qq.GroupRoster{}, true)
	f.finish(f.turn(false, true), "")
	if err := f.s.MaintainMemory(f.ctx); err != nil {
		t.Fatal(err)
	}
	x, err := f.s.ClaimExtraction(f.ctx, "classifier")
	if err != nil || x == nil || x.Text != line || !f.s.ExtractionActive(f.ctx, x) {
		t.Fatal("missing original eligible statement", err, x)
	}
	n, ok, err := memory.Classified(`{"keep":true,"key":"偏好","value":"赛博朋克2077","visibility":"chat_shareable"}`, x.Text, x.Event)
	if err != nil || !ok {
		t.Fatal("valid card rejected")
	}
	x.Note = n
	if err = f.s.CompleteExtraction(f.ctx, x, true, nil); err != nil {
		t.Fatal(err)
	}
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND external_allowed AND visibility_level='chat_shareable' AND fact_key='偏好'`, f.s.SourceID) != 1 {
		t.Fatal("approved remote extraction was not searchable")
	}
	roster := qq.GroupRoster{SenderIsFriend: true, MemberCount: 1, FriendMembers: []string{f.admin}}
	contextFor := func(id int, actor string) string {
		t.Helper()
		f.receive(id, actor, group, "我上次说自己喜欢什么？", true, roster, true)
		turn := f.turn(false, true)
		msgs, err := f.s.PrepareContext(f.ctx, turn)
		if err != nil {
			t.Fatal(err)
		}
		var refs []string
		for _, msg := range msgs {
			if msg.Context != nil || msg.Kind == "context" {
				refs = append(refs, msg.Text)
			}
		}
		f.finish(turn, "")
		return strings.Join(refs, " ")
	}
	if got := contextFor(3, f.admin); !strings.Contains(got, "赛博朋克2077") {
		t.Fatal("group @ lacked authorized friend profile", got)
	}
	f.set("friend", "24905", 70)
	if got := contextFor(4, "24905"); strings.Contains(got, "赛博朋克2077") {
		t.Fatal("another speaker obtained the admin's DM interest", got)
	}
	f.receive(5, f.admin, "", "别在群里提我喜欢赛博朋克2077", false, qq.GroupRoster{}, true)
	f.finish(f.turn(false, true), "这件事只在私聊说。")
	f.confirm()
	if got := contextFor(6, f.admin); strings.Contains(got, "赛博朋克2077") {
		t.Fatal("oral withdrawal by content did not apply", got)
	}
	f.receive(7, f.admin, "", "记住：称呼=青禾", false, qq.GroupRoster{}, true)
	f.replyNaturally()
	f.confirm()
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND fact_key='称呼' AND body='青禾' AND active`, f.s.SourceID) != 1 {
		t.Fatal("explicitly named memory was deferred to model approval", err)
	}
	f.receive(8, f.admin, "", "早安", false, qq.GroupRoster{}, true)
	greeting := f.turn(false, true)
	msgs, err := f.s.PrepareContext(f.ctx, greeting)
	if err != nil || len(msgs) < 2 || !strings.Contains(msgs[0].Text, "青禾") {
		t.Fatal("ordinary memory command and greeting lost preferred name", err, msgs)
	}
	f.finish(greeting, "")
}

func TestMemoryPhrasesUseSemanticChatBeforeReply(t *testing.T) {
	f := phaseOneDB(t, "24951")
	const actor = "24952"
	f.set("friend", actor, 70)
	f.s.Memory.ClassifyConversations = true
	command := func(id int, body string) {
		t.Helper()
		f.receive(id, actor, "", body, false, qq.GroupRoster{}, true)
		f.replyNaturally()
		f.confirm()
	}
	command(1, "记住：暗号=旧值")
	command(2, "更正记忆：暗号=地振高冈")
	if f.n(`SELECT count(*) FROM memory_fact_contents WHERE source_id=$1 AND fact_key='暗号' AND full_body='地振高冈' AND active`, f.s.SourceID) != 1 {
		t.Fatal("explicit correction did not atomically replace the old value")
	}
	if pending, err := f.s.ClaimExtraction(f.ctx, "classifier"); err != nil || pending != nil {
		t.Fatal("explicit write required model approval", err)
	}
	f.receive(3, actor, "", "我喜欢露营。", false, qq.GroupRoster{}, true)
	f.finish(f.turn(false, true), "")
	stale, err := f.s.ClaimExtraction(f.ctx, "classifier")
	if err != nil || stale == nil {
		t.Fatal("missing natural candidate", err)
	}
	command(4, "记住：偏好=章鱼烧")
	stale.Note = memory.Describe("偏好", "露营", stale.Event)
	if err = f.s.CompleteExtraction(f.ctx, stale, true, nil); err != nil {
		t.Fatal(err)
	}
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND fact_key='偏好' AND body='章鱼烧' AND active`, f.s.SourceID) != 1 {
		t.Fatal("an older natural extraction overwrote the explicit correction")
	}
	const chatter = "下课铃刚好响了两声，我正从走廊经过。"
	f.receive(5, actor, "", chatter, false, qq.GroupRoster{}, true)
	f.finish(f.turn(false, true), "")
	x, err := f.s.ClaimExtraction(f.ctx, "classifier")
	if err != nil || x == nil {
		t.Fatal(err)
	}
	if err = f.s.CompleteExtraction(f.ctx, x, false, nil); err != nil {
		t.Fatal(err)
	}
	f.sql(`UPDATE events SET received_at=now()-interval '2 days' WHERE id=$1`, x.Event)
	if err = f.s.MaintainMemory(f.ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	night := time.Date(now.Year(), now.Month(), now.Day(), 19, 30, 0, 0, time.UTC)
	if _, err = f.s.RunMemoryBatch(f.ctx, night); err != nil {
		t.Fatal(err)
	}
	if f.n(`SELECT count(*) FROM user_memories WHERE source_event_id=$1`, x.Event) != 0 {
		t.Fatal("night processing resurrected rejected chatter")
	}
}

func TestRepeatedStrangerViolationAndLiveGroupTopic(t *testing.T) {
	f := phaseOneDB(t, "24911")
	const group, friend, other = "34911", "24912", "24913"
	f.set("group", group, 85)
	f.set("friend", friend, 80)
	for id := 1; id <= 3; id++ {
		f.receive(id, other, group, "重度测试词", false, qq.GroupRoster{}, false)
	}
	if f.n(`SELECT score FROM qq_relations WHERE source_id=$1 AND actor_id=$2`, f.s.SourceID, other) != -5 ||
		f.n(`SELECT count(*) FROM affinity_ledger WHERE source_id=$1 AND target_type='group' AND change_reason='severe'`, f.s.SourceID) != 1 {
		t.Fatal("stranger could repeatedly debit the group")
	}
	f.receive(4, other, "34912", "去别的群再说", true, qq.GroupRoster{}, false)
	roster := qq.GroupRoster{SenderIsFriend: true}
	f.receive(5, friend, group, "新预告的画风真好看", false, roster, true)
	f.receive(6, "24914", group, "我也喜欢这一版画风", false, qq.GroupRoster{}, true, "5")
	f.sql(`UPDATE events SET received_at=now()-interval '1 minute' WHERE source_id=$1`, f.s.SourceID)
	f.sql(`UPDATE qq_group_activity SET next_check_at=now() WHERE thread_id=(SELECT id FROM threads WHERE logical_key=$1)`, "qq:"+f.p.Account+":group:"+group)
	if err := f.s.ScheduleParticipation(f.ctx, f.p); err != nil {
		t.Fatal(err)
	}
	turn := f.turn(true, true)
	msgs, err := f.s.PrepareContext(f.ctx, turn)
	if err != nil || turn.Message.Actor != friend {
		t.Fatal("familiar statement lost after the follow-up", turn, err)
	}
	speakers := map[string]bool{}
	for _, m := range msgs {
		if m.Role == "user" && m.Kind == "group_transcript" {
			speakers[m.Speaker] = true
		}
	}
	ambient := ""
	for _, m := range msgs {
		if m.Kind == "context" && strings.Contains(m.Text, "group_ambient") {
			ambient += m.Text
		}
	}
	if len(speakers) != 1 || speakers[""] || !strings.Contains(ambient, "我也喜欢这一版画风") {
		t.Fatal("group history needs two attributable speakers", msgs)
	}
	f.receive(7, "24914", group, "预告里还有新角色", false, qq.GroupRoster{}, true, "5")
	if ok, err := f.s.TurnParticipationActive(f.ctx, turn, f.p); err != nil || !ok {
		t.Fatal("later comment invalidated a non-question", err)
	}
	f.finish(turn, "我也喜欢那个新角色。")
	f.confirm()
}

func TestMemoryQuotaAndColdOriginal(t *testing.T) {
	f := phaseOneDB(t, "24921")
	const actor = "24922"
	f.set("friend", actor, 65)
	f.receive(1, actor, "", "今天开始写旅行笔记", false, qq.GroupRoster{}, true)
	f.finish(f.turn(false, true), "")
	f.sql(`INSERT INTO user_memories(source_id,thread_id,subject,fact_key,body,visibility,external_allowed,revision,source_event_id,card)
		SELECT e.source_id,e.thread_id,e.actor_id,'笔记'||i,CASE WHEN i=1 THEN repeat('旅行手册',70)||'原文末尾' ELSE '嗯' END,
			'PRIVATE',true,1,e.id,jsonb_build_object('value','原始卡片') FROM events e CROSS JOIN generate_series(1,80)i WHERE e.source_id=$1`, f.s.SourceID)
	command := func(id int, body string) {
		t.Helper()
		f.receive(id, actor, "", body, false, qq.GroupRoster{}, true)
		f.replyNaturally()
		f.confirm()
	}
	command(2, "记住：新偏好=我喜欢吃火锅")
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND active AND coalesce(trajectory_state,'candidate')='candidate'`, f.s.SourceID) != 80 ||
		f.n(`SELECT count(*) FROM memory_fact_contents WHERE source_id=$1 AND fact_key='笔记1' AND trajectory_state='deferred' AND full_body LIKE '%原文末尾'`, f.s.SourceID) != 1 {
		t.Fatal("full hot set rejected the new fact or lost an original while offline")
	}
	command(3, "仅本地记住：旅行清单=这次的旅行计划")
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND fact_key='旅行清单'`, f.s.SourceID) != 0 {
		t.Fatal("a local-only statement entered long-term memory")
	}
	m := &memoryModels{calls: map[string]int{}}
	f.s.Memory = store.MemoryServices{Encoder: m, Transform: m.transform}
	now := time.Now().UTC()
	night := time.Date(now.Year(), now.Month(), now.Day(), 19, 30, 0, 0, time.UTC)
	for range 10 {
		progress, err := f.s.RunMemoryBatch(f.ctx, night)
		if err != nil {
			t.Fatal(err)
		}
		if !progress {
			break
		}
	}
	if f.n(`SELECT count(*) FROM memory_fact_contents WHERE source_id=$1 AND fact_key='笔记1' AND trajectory_state='consolidated' AND length(body)<length(full_body) AND full_card->>'value'='原始卡片'`, f.s.SourceID) != 1 {
		t.Fatal("clustered original and its card were not moved to cold storage")
	}
	f.receive(4, actor, "", "笔记1的原文末尾是什么", false, qq.GroupRoster{}, true)
	readTurn := f.turn(false, true)
	msgs, err := f.s.PrepareContext(f.ctx, readTurn)
	if err != nil {
		t.Fatal(err)
	}
	f.finish(readTurn, "原文末尾")
	f.confirm()
	_ = msgs
	if f.n(`SELECT count(*) FROM actions a JOIN outbox o ON o.action_id=a.id WHERE a.source_id=$1 AND o.payload::text LIKE '%原文末尾%'`, f.s.SourceID) != 1 {
		t.Fatal("explicit read lost cold tail")
	}
	command(5, "忘记：笔记1")
	if f.n(`SELECT count(*) FROM user_memory_cold c JOIN user_memories m ON m.id=c.memory_id WHERE m.source_id=$1 AND m.fact_key='笔记1'`, f.s.SourceID) != 0 {
		t.Fatal("forget left a cold copy")
	}
}

func TestNightSummariesSurviveMultipleBatchesAndWithdrawal(t *testing.T) {
	f := phaseOneDB(t, "24941")
	const actor = "24942"
	f.set("friend", actor, 75)
	f.receive(1, actor, "", "一起回顾喜欢的旅行地点", false, qq.GroupRoster{}, true)
	f.finish(f.turn(false, true), "")
	f.sql(`INSERT INTO user_memories(source_id,thread_id,subject,fact_key,body,visibility,external_allowed,revision,source_event_id,hits)
		SELECT e.source_id,e.thread_id,e.actor_id,'旅记'||i,'喜欢的旅行地点'||i,'PRIVATE',true,1,e.id,20
		FROM events e CROSS JOIN generate_series(1,163)i WHERE e.source_id=$1`, f.s.SourceID)
	models := &memoryModels{calls: map[string]int{}}
	f.s.Memory = store.MemoryServices{Encoder: models, Transform: models.transform, Raptor: true}
	today := time.Now().UTC()
	night := time.Date(today.Year(), today.Month(), today.Day(), 19, 30, 0, 0, time.UTC)
	check := func(want int, now time.Time) {
		t.Helper()
		for i := 0; ; i++ {
			again, err := f.s.RunMemoryBatch(f.ctx, now)
			if err != nil || i > 12 {
				t.Fatal("nightly work failed to converge", err)
			}
			if !again {
				break
			}
		}
		n := f.n(`SELECT count(*) FROM (SELECT refs.id FROM topic_summaries d JOIN memory_watermarks w USING(source_id,scope_key,generation)
			CROSS JOIN LATERAL unnest(d.evidence) refs(id) WHERE d.source_id=$1 GROUP BY refs.id HAVING count(*)=1) evidence`, f.s.SourceID)
		if n != want || f.n(`SELECT count(*) FROM raptor_summary_nodes WHERE source_id=$1 AND parent IS NULL AND cardinality(evidence)=$2`, f.s.SourceID, want) != 1 {
			t.Fatalf("expected all %d retained memories in the root and exactly one leaf each, got %d", want, n)
		}
	}
	check(163, night)
	f.receive(2, actor, "", "忘记：旅记1", false, qq.GroupRoster{}, true)
	f.replyNaturally()
	f.confirm()
	check(162, night)
	check(162, night.AddDate(0, 0, 8))
	if f.n(`SELECT count(*) FROM topic_summaries d JOIN user_memories m ON m.id=ANY(d.evidence)
		WHERE d.source_id=$1 AND m.fact_key='旅记1'`, f.s.SourceID) != 0 {
		t.Fatal("forgotten evidence returned after a later review")
	}
}
