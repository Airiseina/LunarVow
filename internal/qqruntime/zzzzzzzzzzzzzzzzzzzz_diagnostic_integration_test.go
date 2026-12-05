//go:build integration

package qqruntime_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

type diagnosticNoHits struct{}

func (diagnosticNoHits) Rank(context.Context, string, []string, int) ([]int, error) {
	return []int{}, nil
}

type diagnosticNoRemote struct{ t *testing.T }

func (diagnosticNoRemote) Space() string { return "no-remote" }
func (m diagnosticNoRemote) Embed(context.Context, []string) ([][]float32, error) {
	m.t.Fatal("disabled/empty diagnostic made a remote call")
	return nil, nil
}

func TestDiagnosticWholeChainReadonlyAndIndependentL2(t *testing.T) {
	f := phaseOneDB(t, "42101")
	const actor = "42102"
	f.set("friend", actor, 85)
	name, thread := repairFact(f, 1, actor, "", "称呼", "小北", false)
	interest, _ := repairFact(f, 2, actor, "", "游戏", "喜欢星露谷", false)
	partner, _ := repairFact(f, 3, actor, "", "伙伴", "阿青喜欢星露谷 PRIVATE_FACT", false)
	ids := []int64{name, interest, partner}
	m := &memoryModels{calls: map[string]int{}}
	f.s.Memory = store.MemoryServices{Encoder: m, Reranker: m, Raptor: true, Graph: true}
	f.sql(`UPDATE memory_watermarks SET compressed=generation,raptor=generation,graph=generation,vector_space=$2 WHERE source_id=$1`, f.s.SourceID, m.Space())
	f.sql(`INSERT INTO user_persona_nav SELECT source_id,scope_key,generation,'PRIVATE_NAV 星露谷画像',$2::bigint[] FROM memory_watermarks WHERE source_id=$1`, f.s.SourceID, ids)
	f.sql(`INSERT INTO topic_summaries(source_id,scope_key,generation,cluster,body,evidence) SELECT source_id,scope_key,generation,1,'星露谷话题摘要',$2::bigint[] FROM memory_watermarks WHERE source_id=$1`, f.s.SourceID, ids)
	f.sql(`INSERT INTO raptor_summary_nodes(source_id,scope_key,generation,node,level,body,embedding,evidence) SELECT source_id,scope_key,generation,1,1,'TREE_ONLY 星露谷树',ARRAY[1,0,0,0]::real[],$2::bigint[] FROM memory_watermarks WHERE source_id=$1`, f.s.SourceID, ids)
	f.sql(`INSERT INTO memory_graph_edges SELECT source_id,scope_key,generation,'阿青','喜欢','星露谷',$2::bigint[] FROM memory_watermarks WHERE source_id=$1`, f.s.SourceID, ids)
	f.sql(`INSERT INTO memory_episodes(source_id,thread_id,subject,visibility,visibility_level,participant_ids,started_at,ended_at,summary,search_text,embedding,source_event_ids) VALUES($1,$2,$3,'PRIVATE','private_only',ARRAY[$3::text],now()-interval '1 day',now()-interval '1 day','阿青星露谷联机往事','星露谷',ARRAY[1,0,0,0]::real[],ARRAY(SELECT source_event_id FROM user_memories WHERE id=ANY($4::bigint[])))`, f.s.SourceID, thread, actor, ids)
	snapshot := func() string {
		var value string
		if err := f.pool.QueryRow(f.ctx, `SELECT jsonb_build_array((SELECT count(*) FROM events),(SELECT count(*) FROM turns),(SELECT count(*) FROM memory_dependencies),(SELECT coalesce(sum(hits),0) FROM user_memories),(SELECT count(*) FROM memory_embeddings),(SELECT count(*) FROM topic_summaries),(SELECT count(*) FROM user_persona_nav),(SELECT count(*) FROM memory_summaries))::text`).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	before := snapshot()
	diagnose := func(query string) store.RecallDiagnostic {
		d, err := f.s.DiagnoseRecall(f.ctx, store.AccessScope{Thread: thread, Actor: actor, Kind: "dm"}, query)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := diagnose("阿青星露谷")
	if !d.Eligible || len(d.L0Hot) < 6 || len(d.L0) != 1 || d.L0Total != 1 || len(d.L3) < 2 || !strings.Contains(strings.Join(d.L3, ""), "对方希望的称呼：小北") || len(d.Stages) != 5 || len(d.Facts) == 0 {
		t.Fatal("incomplete chain", d)
	}
	if d.L2Status.TopicSummaryCount != 1 || d.L2Status.RaptorNodeCount != 1 || d.L2Status.GraphEdgeCount != 1 || len(d.L2) == 0 {
		t.Fatal("missing index diagnostics", d)
	}
	for _, v := range d.L0Hot {
		if v.Track != "main" || v.TopicID == "" || v.ReceivedAt.IsZero() || v.Body == "" {
			t.Fatal("invalid hot trajectory", v)
		}
	}
	if snapshot() != before {
		t.Fatal("diagnostic mutated state")
	}
	f.s.Memory.Reranker = diagnosticNoHits{}
	independent := diagnose("阿青星露谷")
	if len(independent.Facts) != 0 || !strings.Contains(strings.Join(independent.L2, ""), "TREE_ONLY") || !strings.Contains(strings.Join(independent.L2, ""), "关系线索") {
		t.Fatal("L2 depended on L1 hits", independent)
	}
	if snapshot() != before {
		t.Fatal("independent diagnostic mutated state")
	}
	unmatched := diagnose("量子物理显微镜")
	if len(unmatched.L0) != 0 || unmatched.L0Total != 1 || !strings.Contains(unmatched.L0Note, "0.35") || len(unmatched.L0Candidates) != 1 || unmatched.L0Candidates[0].FilterReason == "" {
		t.Fatal("missing episode miss reason", unmatched)
	}
	beforeEmbedded, beforeRanked := m.embedded, m.ranked
	greeting := diagnose("你好")
	if len(greeting.L3) < 2 || len(greeting.Stages) != 5 || len(greeting.L0Hot) == 0 || !strings.Contains(greeting.L2Note, "寒暄") {
		t.Fatal(greeting)
	}
	if m.embedded != beforeEmbedded || m.ranked != beforeRanked {
		t.Fatal("greeting made remote calls")
	}
	f.set("group", "42103", 85)
	f.receive(4, actor, "42103", "GROUP_PUBLIC", true, qq.GroupRoster{SenderIsFriend: true}, true)
	groupTurn := f.turn(false, true)
	f.finish(groupTurn, "")
	group, err := f.s.DiagnoseRecall(f.ctx, store.AccessScope{Thread: groupTurn.Thread, Actor: actor, Kind: "group"}, "星露谷")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(group)
	if strings.Contains(string(raw), "PRIVATE_") || strings.Contains(string(raw), "小北") || group.L0Total != 0 || group.L2Status.RaptorNodeCount != 0 {
		t.Fatal("private data leaked to group", string(raw))
	}
	f.sql(`INSERT INTO memory_hidden_events(event_id) SELECT source_event_id FROM user_memories WHERE id=$1`, name)
	hidden := diagnose("阿青星露谷")
	if hidden.L0Total != 0 || hidden.L2Status.RaptorNodeCount != 0 || strings.Contains(strings.Join(hidden.L3, ""), "PRIVATE_NAV") {
		t.Fatal("hidden evidence remained visible", hidden)
	}
}

func TestDiagnosticEmptyLayersAndDisabledIndexes(t *testing.T) {
	f := phaseOneDB(t, "42201")
	const actor = "42202"
	f.set("friend", actor, 85)
	f.sql(`INSERT INTO threads(logical_key,kind,owner_id) VALUES('qq:42201:dm:42202','dm','42202')`)
	var thread string
	if err := f.pool.QueryRow(f.ctx, `SELECT id::text FROM threads WHERE logical_key='qq:42201:dm:42202'`).Scan(&thread); err != nil {
		t.Fatal(err)
	}
	f.s.Memory = store.MemoryServices{Encoder: diagnosticNoRemote{t: t}}
	d, err := f.s.DiagnoseRecall(f.ctx, store.AccessScope{Thread: thread, Actor: actor, Kind: "dm"}, "无匹配事实")
	if err != nil || !d.Eligible || len(d.L0Hot) != 0 || d.L0HotNote == "" || d.L0Total != 0 || d.L0Note == "" || d.L3Note == "" || len(d.Stages) != 5 || !strings.Contains(d.L2Note, "RAPTOR 已关闭") || !strings.Contains(d.L2Note, "Graph 已关闭") {
		t.Fatal(d, err)
	}
	f.s.Memory.Raptor, f.s.Memory.Graph = true, true
	building, e := f.s.DiagnoseRecall(f.ctx, store.AccessScope{Thread: thread, Actor: actor, Kind: "dm"}, "你好")
	if e != nil || !strings.Contains(building.L2Note, "尚未构建") {
		t.Fatal(building, e)
	}
	_, _ = repairFact(f, 1, actor, "", "兴趣", "喜欢星露谷", false)
	d, err = f.s.DiagnoseRecall(f.ctx, store.AccessScope{Thread: thread, Actor: actor, Kind: "dm"}, "你好")
	if err != nil || !strings.Contains(d.L3Note, "首次记忆压缩") || len(d.L0Hot) == 0 {
		t.Fatal(d, err)
	}
}
