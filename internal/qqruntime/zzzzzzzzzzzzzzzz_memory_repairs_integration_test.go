//go:build integration

package qqruntime_test

import (
	"fmt"
	"lunarvow/internal/memory"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func repairFact(f *phaseOne, seq int, actor, group, key, body string, public bool) (int64, string) {
	f.t.Helper()
	f.receive(seq, actor, group, "你好", group != "", qq.GroupRoster{SenderIsFriend: true}, true)
	turn := f.turn(false, true)
	visibility := "PRIVATE"
	if group != "" {
		visibility = "GROUP_ONLY"
	}
	level := "private_only"
	if public {
		level = "chat_shareable"
	}
	var id int64
	err := f.pool.QueryRow(f.ctx, `INSERT INTO user_memories(source_id,thread_id,subject,fact_key,body,visibility,visibility_level,external_allowed,revision,source_event_id)
 VALUES($1,$2,$3,$4,$5,$6,$7,true,nextval('memory_version_seq'),$8) RETURNING id`, f.s.SourceID, turn.Thread, actor, key, body, visibility, level, turn.Event).Scan(&id)
	if err != nil {
		f.t.Fatal(err)
	}
	f.finish(turn, "好呀")
	f.confirm()
	return id, turn.Thread
}

func TestMemoryRepairProductsSurviveAppendAndRevokeEvidence(t *testing.T) {
	f := phaseOneDB(t, "28501")
	const actor = "28502"
	f.set("friend", actor, 85)
	old, thread := repairFact(f, 1, actor, "", "伙伴", "阿青喜欢星露谷", true)
	m := &memoryModels{calls: map[string]int{}}
	f.s.Memory = store.MemoryServices{Encoder: m, Reranker: m, Transform: m.transform, Raptor: true, Graph: true}
	sample := time.Now().UTC().Add(24 * time.Hour)
	night := time.Date(sample.Year(), sample.Month(), sample.Day(), 19, 30, 0, 0, time.UTC)
	for range 20 {
		ok, err := f.s.RunMemoryBatch(f.ctx, night)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
	}
	diagnose := func(query string) store.RecallDiagnostic {
		d, err := f.s.DiagnoseRecall(f.ctx, store.AccessScope{Thread: thread, Actor: actor, Kind: "dm"}, query)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	before := diagnose("小林最近在做什么")
	if len(before.L3) == 0 || !strings.Contains(strings.Join(before.Navigation, " "), "分层回忆") {
		t.Fatal("night products not built", before)
	}
	repairFact(f, 2, actor, "", "生日", "3月5日", true)
	after := diagnose("聊聊我的伙伴")
	joined := strings.Join(after.Navigation, " ")
	if len(after.L3) == 0 || !strings.Contains(joined, "话题摘要") || !strings.Contains(joined, "分层回忆") || !strings.Contains(joined, "关系线索") {
		t.Fatal("append invalidated completed products or semantic graph seeds failed", after)
	}
	f.s.Memory.Graph = false
	f.s.Memory.Raptor = false
	off := diagnose("聊聊我的伙伴")
	if strings.Contains(strings.Join(off.Navigation, " "), "关系线索") || strings.Contains(strings.Join(off.Navigation, " "), "分层回忆") {
		t.Fatal("disabled structured branch ran")
	}
	f.s.Memory.Graph = true
	f.s.Memory.Raptor = true
	f.sql(`UPDATE user_memories SET active=false WHERE id=$1`, old)
	revoked := diagnose("小林最近在做什么")
	if len(revoked.L3) != 0 || strings.Contains(strings.Join(revoked.Navigation, " "), "话题摘要") || strings.Contains(strings.Join(revoked.Navigation, " "), "分层回忆") || strings.Contains(strings.Join(revoked.Navigation, " "), "关系线索") {
		t.Fatal("retired evidence survived with structured indexes enabled", revoked)
	}
}

func TestMemoryRepairCrossSessionMentionPrivacyAndDates(t *testing.T) {
	f := phaseOneDB(t, "28511")
	const a, b, group = "28512", "28513", "38511"
	f.set("friend", a, 85)
	f.set("friend", b, 85)
	f.set("group", group, 85)
	repairFact(f, 1, b, "", "称呼", "小北", true)
	allergy, _ := repairFact(f, 2, b, "", "过敏", "对芒果过敏", true)
	repairFact(f, 3, b, "", "隐私", "PRIVATE_CANARY_28513", false)
	_, threadGroup := repairFact(f, 4, b, group, "通勤", "公交18路", true)
	var dm string
	if err := f.pool.QueryRow(f.ctx, `SELECT id::text FROM threads WHERE logical_key=$1`, "qq:"+f.p.Account+":dm:"+b).Scan(&dm); err != nil {
		t.Fatal(err)
	}
	models := &memoryModels{calls: map[string]int{}}
	f.s.Memory = store.MemoryServices{Encoder: models, Reranker: models}
	d, err := f.s.DiagnoseRecall(f.ctx, store.AccessScope{Thread: dm, Actor: b, Kind: "dm"}, "我的通勤公交怎么走")
	if err != nil || !strings.Contains(fmt.Sprint(d.Facts), "公交18路") {
		t.Fatal("own public group fact missing in DM", d, err)
	}
	models.docs = nil
	models.embeddedText = nil
	f.receive(5, a, group, "给小北准备生日礼物和蛋糕要注意啥", true, qq.GroupRoster{SenderIsFriend: true}, true)
	turn := f.turn(false, true)
	prompt, err := f.s.PrepareContext(f.ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	text := fmt.Sprint(prompt)
	if !strings.Contains(text, "群友 小北") || !strings.Contains(text, "芒果") || !strings.Contains(text, time.Now().In(time.FixedZone("BJ", 8*3600)).Format("[2006-01-02")) {
		t.Fatal("missing owner/date/public fact", text)
	}
	if strings.Contains(text+strings.Join(models.docs, " ")+strings.Join(models.embeddedText, " "), "PRIVATE_CANARY") {
		t.Fatal("private fact crossed model boundary")
	}
	diag, err := f.s.DiagnoseRecall(f.ctx, store.AccessScope{Thread: threadGroup, Actor: a, Kind: "group"}, "给小北准备生日礼物和蛋糕要注意啥")
	if err != nil || !strings.Contains(fmt.Sprint(diag.Facts), "芒果") {
		t.Fatal("diagnostic auth diverged", diag, err)
	}
	f.sql(`UPDATE user_memories SET visibility_level='private_only' WHERE id=$1`, allergy)
	if err = f.s.FinishTurn(f.ctx, turn, "小北对芒果过敏", "", f.p); err != nil {
		t.Fatal(err)
	}
	if f.n(`SELECT count(*) FROM actions WHERE turn_id=$1`, turn.ID) != 0 {
		t.Fatal("peer withdrawal leaked an in-flight reply")
	}
	diag, err = f.s.DiagnoseRecall(f.ctx, store.AccessScope{Thread: threadGroup, Actor: a, Kind: "group"}, "小北芒果过敏")
	if err != nil || strings.Contains(fmt.Sprint(diag.Facts), "芒果") {
		t.Fatal("tightened fact leaked", diag, err)
	}
	f.set("friend", b, 59)
	diag, err = f.s.DiagnoseRecall(f.ctx, store.AccessScope{Thread: threadGroup, Actor: a, Kind: "group"}, "小北通勤公交")
	if err != nil || strings.Contains(fmt.Sprint(diag.Facts), "公交18路") {
		t.Fatal("low affinity peer was recalled", diag, err)
	}
}

func TestMemoryRepairSingleValueFallbackAndParallelPreferences(t *testing.T) {
	f := phaseOneDB(t, "28521")
	const actor = "28522"
	f.set("friend", actor, 80)
	f.s.Memory.ClassifyConversations = true
	seq := 0
	save := func(key, value string) {
		seq++
		f.receive(seq, actor, "", "更新我的"+key+"信息", false, qq.GroupRoster{}, true)
		turn := f.turn(false, true)
		x, err := f.s.ClaimTurnExtraction(f.ctx, "repair", turn)
		if err != nil || x == nil {
			t.Fatal("missing extraction", err)
		}
		x.Decision = memory.Decision{Action: "upsert", Key: key, Value: value, Visibility: "private_only"}
		if err = f.s.CompleteExtraction(f.ctx, x, true, nil); err != nil {
			t.Fatal(err)
		}
		f.finish(turn, "知道了")
		f.confirm()
	}
	save("饮食限制", "纯素食")
	save("饮食限制", "现在吃牛肉鸡胸肉")
	save("饮食方式", "纯素食")
	save("饮食方式", "现在吃牛肉鸡胸肉")
	save("居住地", "杭州")
	save("居住地", "深圳")
	save("居住城市", "杭州")
	save("居住城市", "深圳")
	save("偏好", "星露谷")
	save("偏好", "摄影")
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND active AND fact_key LIKE '饮食限制%'`, f.s.SourceID) != 1 || f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND active AND fact_key LIKE '居住地%'`, f.s.SourceID) != 1 || f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND active AND fact_key LIKE '偏好%'`, f.s.SourceID) != 2 {
		t.Fatal("single-value replacement or parallel hobbies failed")
	}
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND active AND fact_key IN ('饮食方式','居住城市') AND body IN ('现在吃牛肉鸡胸肉','深圳')`, f.s.SourceID) != 2 ||
		f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND active AND (fact_key LIKE '饮食方式%' OR fact_key LIKE '居住城市%')`, f.s.SourceID) != 2 {
		t.Fatal("single-value aliases retained conflicting versions")
	}
}

func TestMemoryRepairFollowupRecallAndRandomGreetingBudget(t *testing.T) {
	f := phaseOneDB(t, "28531")
	const actor = "28532"
	f.set("friend", actor, 85)
	repairFact(f, 1, actor, "", "面试计划", "2026-12-03字节终面", false)
	models := &memoryModels{calls: map[string]int{}}
	f.s.Memory = store.MemoryServices{Encoder: models, Reranker: models}
	f.p.ProactiveDM = true
	if err := f.s.ConfigurePrivateChat(f.ctx, f.p); err != nil {
		t.Fatal(err)
	}
	f.sql(`UPDATE events SET received_at=now()-interval '3 days' WHERE source_id=$1`, f.s.SourceID)
	f.sql(`INSERT INTO proactive_followups(source_id,actor_id,topic,context_summary,due_after,expires_at) VALUES($1,$2,'面试计划','关心字节终面结果',now()-interval '1 minute',now()+interval '1 day')`, f.s.SourceID, actor)
	_, reason, err := f.s.SchedulePrivateChat(f.ctx, f.p, []string{actor}, time.Now(), true)
	if err != nil {
		t.Fatal(err)
	}
	turn := f.turn(true, true)
	if turn == nil {
		t.Fatal(reason)
	}
	prompt, err := f.s.PrepareContext(f.ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fmt.Sprint(prompt), "2026-12-03字节终面") || models.embedded == 0 {
		t.Fatal("followup missed relevant atomic context", prompt)
	}
	f.finish(turn, "")
	f.sql(`DELETE FROM proactive_followups WHERE source_id=$1`, f.s.SourceID)
	f.sql(`UPDATE events SET received_at=now()-interval '3 days' WHERE source_id=$1`, f.s.SourceID)
	before := models.embedded
	_, _, err = f.s.SchedulePrivateChat(f.ctx, f.p, []string{actor}, time.Now(), true)
	if err != nil {
		t.Fatal(err)
	}
	turn = f.turn(true, true)
	_, err = f.s.PrepareContext(f.ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	if models.embedded != before {
		t.Fatal("random greeting invoked recall")
	}
}

func TestMemoryRepairGreetingRevokesCrossSessionNavigation(t *testing.T) {
	f := phaseOneDB(t, "28541")
	const actor, group = "28542", "38541"
	f.set("friend", actor, 85)
	f.set("group", group, 85)
	fact, _ := repairFact(f, 1, actor, group, "通勤", "公交18路", true)
	f.sql(`UPDATE memory_watermarks SET compressed=generation WHERE source_id=$1 AND scope_key=(SELECT scope_key FROM user_memories WHERE id=$2)`, f.s.SourceID, fact)
	f.sql(`INSERT INTO user_persona_nav(source_id,scope_key,generation,body,evidence)
 SELECT source_id,scope_key,compressed,'公交18路群公开导航',ARRAY[$2::bigint] FROM memory_watermarks
 WHERE source_id=$1 AND scope_key=(SELECT scope_key FROM user_memories WHERE id=$2)`, f.s.SourceID, fact)
	f.receive(2, actor, "", "你好", false, qq.GroupRoster{}, true)
	turn := f.turn(false, true)
	prompt, err := f.s.PrepareContext(f.ctx, turn)
	if err != nil || !strings.Contains(fmt.Sprint(prompt), "公交18路群公开导航") {
		t.Fatal("greeting missed authorized cross-session L3", prompt, err)
	}
	f.sql(`UPDATE user_memories SET visibility_level='private_only' WHERE id=$1`, fact)
	if err = f.s.FinishTurn(f.ctx, turn, "今天也坐公交18路吗", "", f.p); err != nil {
		t.Fatal(err)
	}
	if f.n(`SELECT count(*) FROM actions WHERE turn_id=$1`, turn.ID) != 0 {
		t.Fatal("withdrawn group navigation survived in greeting")
	}
}

func TestMemoryRepairFactsPrecedeStructuredNavigation(t *testing.T) {
	f := phaseOneDB(t, "28551")
	const actor = "28552"
	f.set("friend", actor, 85)
	var ids []int64
	for i := 1; i <= 8; i++ {
		id, _ := repairFact(f, i, actor, "", fmt.Sprintf("餐馆%d", i), fmt.Sprintf("CORE_RESTAURANT_%d ", i)+strings.Repeat("核心事实", 17), true)
		ids = append(ids, id)
	}
	m := &memoryModels{calls: map[string]int{}}
	f.s.Memory = store.MemoryServices{Encoder: m, Reranker: m, Raptor: true}
	f.sql(`INSERT INTO memory_embeddings(memory_id,revision,space,embedding)
 SELECT id,revision,$2,ARRAY[0,0,0,1]::real[] FROM user_memories WHERE source_id=$1`, f.s.SourceID, m.Space())
	f.sql(`UPDATE memory_watermarks SET compressed=generation,raptor=generation,graph=generation,vector_space=$2 WHERE source_id=$1`, f.s.SourceID, m.Space())
	nav := strings.Repeat("导航描述", 60)
	f.sql(`INSERT INTO topic_summaries(source_id,scope_key,generation,cluster,body,evidence)
 SELECT m.source_id,m.scope_key,w.compressed,n,$2,ARRAY[m.id] FROM user_memories m JOIN memory_watermarks w USING(source_id,scope_key)
 CROSS JOIN generate_series(1,2) n WHERE m.id=$1`, ids[0], nav)
	f.sql(`INSERT INTO raptor_summary_nodes(source_id,scope_key,generation,node,parent,level,body,embedding,evidence)
 SELECT m.source_id,m.scope_key,w.raptor,n.node,n.parent,3-n.node,$2,ARRAY[0,0,0,1]::real[],ARRAY[m.id]
 FROM user_memories m JOIN memory_watermarks w USING(source_id,scope_key)
 CROSS JOIN (VALUES(1,NULL::int),(2,1),(3,2)) n(node,parent) WHERE m.id=$1`, ids[0], nav)
	f.sql(`INSERT INTO memory_graph_edges(source_id,scope_key,generation,head,relation,tail,evidence)
 SELECT m.source_id,m.scope_key,w.graph,n.head,'推荐',n.tail,ARRAY[m.id]
 FROM user_memories m JOIN memory_watermarks w USING(source_id,scope_key)
 CROSS JOIN (VALUES('餐馆甲','餐馆乙'),('餐馆乙','餐馆丙'),('餐馆丙','餐馆丁')) n(head,tail) WHERE m.id=$1`, ids[0])
	for i, graph := range []bool{false, true} {
		f.s.Memory.Graph = graph
		f.receive(20+i, actor, "", "回顾餐馆推荐", false, qq.GroupRoster{}, true)
		turn := f.turn(false, true)
		prompt, err := f.s.PrepareContext(f.ctx, turn)
		if err != nil {
			t.Fatal(err)
		}
		var evidence strings.Builder
		for _, message := range prompt {
			if message.Kind != "context" {
				continue
			}
			if !strings.HasPrefix(message.Text, "<memory_facts ") && !strings.HasPrefix(message.Text, "<memory_graph_raptor ") {
				continue
			}
			_, text, _ := strings.Cut(message.Text, ">")
			text, _, _ = strings.Cut(text, "</")
			evidence.WriteString(strings.NewReplacer("&lt;", "<", "&gt;", ">").Replace(text))
		}
		body := evidence.String()
		if len(body) > 3400 || !utf8.ValidString(body) || !strings.Contains(body, "分层回忆") {
			t.Fatalf("invalid context budget or missing navigation, graph=%t bytes=%d", graph, len(body))
		}
		for n := 1; n <= 8; n++ {
			if !strings.Contains(body, fmt.Sprintf("CORE_RESTAURANT_%d", n)) {
				t.Fatalf("structured navigation displaced an atomic fact, graph=%t fact=%d", graph, n)
			}
		}
		if f.n(`SELECT count(*) FROM memory_dependencies WHERE kind='turn' AND derived_id=$1 AND resource_kind='memory'`, turn.ID) != 8 {
			t.Fatal("prompt facts lost their dependencies")
		}
		f.finish(turn, "")
	}
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND id=ANY($2::bigint[]) AND hits=2`, f.s.SourceID, ids) != 8 {
		t.Fatal("prompt facts lost their hit counts")
	}
}

func TestMemoryRepairCrossMonthQueryKeepsCurrentFacts(t *testing.T) {
	f := phaseOneDB(t, "28561")
	const actor = "28562"
	f.set("friend", actor, 85)
	last, thread := repairFact(f, 1, actor, "", "饮食往事", "上月纯素食", false)
	current, _ := repairFact(f, 2, actor, "", "饮食方式", "本月吃牛肉", false)
	older, _ := repairFact(f, 3, actor, "", "居住城市", "三个月前在杭州", false)
	stale, _ := repairFact(f, 4, actor, "", "旧经历", "三年前的往事", false)
	f.sql(`UPDATE user_memories SET valid_from=(date_trunc('month',now() AT TIME ZONE 'Asia/Shanghai')-interval '1 month'+interval '14 days') AT TIME ZONE 'Asia/Shanghai' WHERE id=$1`, last)
	f.sql(`UPDATE user_memories SET valid_from=now()-interval '3 months' WHERE id=$1`, older)
	f.sql(`UPDATE user_memories SET valid_from=now()-interval '3 years' WHERE id=$1`, stale)
	m := &memoryModels{calls: map[string]int{}}
	f.s.Memory = store.MemoryServices{Encoder: m, Reranker: m}
	for _, tc := range []struct {
		query string
		want  []int64
	}{
		{"上个月饮食后来怎么样", []int64{last, current}},
		{"我上个月说吃素，这周改吃牛肉了", []int64{current}},
		{"上个月和近半年饮食居住情况", []int64{last, current, older}},
		{"上个月和最近三天饮食变化", []int64{current}},
	} {
		d, err := f.s.DiagnoseRecall(f.ctx, store.AccessScope{Thread: thread, Actor: actor, Kind: "dm"}, tc.query)
		if err != nil || len(d.Stages) == 0 {
			t.Fatal(tc.query, err)
		}
		seen := map[int64]bool{}
		for _, fact := range d.Stages[0].Candidates {
			seen[fact.ID] = true
		}
		if len(seen) != len(tc.want) {
			t.Fatalf("wrong authorized time window for %q: %v", tc.query, seen)
		}
		for _, id := range tc.want {
			if !seen[id] {
				t.Fatalf("time-window priority filtered fact %d for %q", id, tc.query)
			}
		}
	}
}
