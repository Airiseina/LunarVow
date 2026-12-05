//go:build integration

package qqruntime_test

import (
	"context"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
	"strings"
	"testing"
)

func TestArchitectureHistoryInvalidatesOnlyRevokedReferences(t *testing.T) {
	f := phaseOneDB(t, "40101")
	const actor = "40102"
	f.set("friend", actor, 85)
	id, _ := repairFact(f, 1, actor, "", "饮品", "喜欢咖啡", true)
	m := &memoryModels{calls: map[string]int{}}
	f.s.Memory = store.MemoryServices{Encoder: m, Reranker: m}
	f.receive(2, actor, "", "喜欢什么饮品", false, qq.GroupRoster{}, true)
	referenced := f.turn(false, true)
	if _, err := f.s.PrepareContext(f.ctx, referenced); err != nil {
		t.Fatal(err)
	}
	f.finish(referenced, "REFERENCED_REPLY")
	f.confirm()
	if f.n(`SELECT count(*) FROM memory_dependencies WHERE derived_id=$1 AND resource_kind='memory'`, referenced.ID) != 1 {
		t.Fatal("fixture did not reference fact")
	}
	f.receive(3, actor, "", "你好", false, qq.GroupRoster{}, true)
	plain := f.turn(false, true)
	if _, err := f.s.PrepareContext(f.ctx, plain); err != nil {
		t.Fatal(err)
	}
	f.finish(plain, "UNRELATED_REPLY")
	f.confirm()
	f.sql(`UPDATE user_memories SET body='喜欢冰咖啡',revision=nextval('memory_version_seq') WHERE id=$1`, id)
	history := func(seq int) string {
		f.receive(seq, actor, "", "你好", false, qq.GroupRoster{}, true)
		tr := f.turn(false, true)
		in, err := f.s.PrepareContext(f.ctx, tr)
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for _, v := range in {
			if v.Kind == "dialogue" {
				b.WriteString(v.Text)
			}
		}
		f.finish(tr, "")
		return b.String()
	}
	if body := history(4); !strings.Contains(body, "REFERENCED_REPLY") || !strings.Contains(body, "UNRELATED_REPLY") {
		t.Fatal("ordinary edit hid history", body)
	}
	f.sql(`INSERT INTO memory_hidden_events(event_id) SELECT source_event_id FROM user_memories WHERE id=$1`, id)
	if body := history(5); strings.Contains(body, "REFERENCED_REPLY") || !strings.Contains(body, "UNRELATED_REPLY") {
		t.Fatal("revocation was not precise", body)
	}
}

func TestArchitectureEpisodeSQLPrivacyAndGroupQuotas(t *testing.T) {
	f := phaseOneDB(t, "40201")
	const actor = "40202"
	f.set("friend", actor, 85)
	f.set("group", "40203", 85)
	f.set("group", "40204", 85)
	f.set("group", "40205", 59)
	a, ta := repairFact(f, 1, actor, "40203", "兴趣", "喜欢咖啡", true)
	_, tb := repairFact(f, 2, actor, "40204", "兴趣", "喜欢咖啡", true)
	_, low := repairFact(f, 3, actor, "40205", "兴趣", "喜欢咖啡", true)
	_, dm := repairFact(f, 4, actor, "", "兴趣", "喜欢咖啡", false)
	f.set("group", "40205", 59)
	seed := func(thread, visibility, level string) {
		f.sql(`INSERT INTO memory_episodes(source_id,thread_id,subject,visibility,visibility_level,participant_ids,started_at,ended_at,summary,search_text,embedding,source_event_ids)
 SELECT $1,$2,$3,$4,$5,ARRAY[$3::text],now()-interval '1 day',now()-interval '1 day','咖啡情景','咖啡情景',ARRAY[0,0,0,1]::real[],ARRAY[(SELECT id FROM events WHERE thread_id=$2 ORDER BY seq LIMIT 1)]`, f.s.SourceID, thread, actor, visibility, level)
	}
	seed(ta, "GROUP_ONLY", "chat_shareable")
	seed(ta, "GROUP_ONLY", "chat_shareable")
	seed(tb, "GROUP_ONLY", "chat_shareable")
	seed(low, "GROUP_ONLY", "chat_shareable")
	seed(dm, "PRIVATE", "chat_shareable")
	m := &memoryModels{calls: map[string]int{}}
	f.s.Memory = store.MemoryServices{Encoder: m, Reranker: m}
	recall := func() store.RecallDiagnostic {
		d, err := f.s.DiagnoseRecall(f.ctx, store.AccessScope{Thread: tb, Actor: actor, Kind: "group"}, "咖啡")
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := recall()
	if len(d.L0) != 2 || d.L0[0].CrossGroup || !d.L0[1].CrossGroup || !d.L0[1].Participant {
		t.Fatal("episode SQL authorization or quota", d.L0)
	}
	if strings.Contains(d.L0[1].Label, "40203") || strings.Contains(d.L0[1].Summary, "40203") {
		t.Fatal("source group identity injected")
	}
	f.set("group", "40203", 59)
	if got := recall().L0; len(got) != 1 {
		t.Fatal("low source group recalled", got)
	}
	f.set("group", "40203", 85)
	f.sql(`INSERT INTO memory_hidden_events(event_id) SELECT source_event_id FROM user_memories WHERE id=$1`, a)
	if got := recall().L0; len(got) != 1 {
		t.Fatal("hidden source episode recalled", got)
	}
	f.set("group", "40204", 59)
	if got := recall().L0; len(got) != 0 {
		t.Fatal("low current group recalled", got)
	}
}

func TestArchitectureEpisodePackingCallsModelsOutsideTransaction(t *testing.T) {
	f := phaseOneDB(t, "40301")
	const actor = "40302"
	f.set("friend", actor, 85)
	var thread string
	for i := 1; i <= 8; i++ {
		f.receive(i, actor, "", "一起玩星露谷", false, qq.GroupRoster{}, true)
		tr := f.turn(false, true)
		thread = tr.Thread
		f.finish(tr, "")
	}
	m := &memoryModels{calls: map[string]int{}}
	calls := 0
	f.s.Memory = store.MemoryServices{Encoder: m, Transform: func(ctx context.Context, kind, input string, active func(context.Context) bool) (string, error) {
		calls++
		tx, err := f.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err = tx.Exec(ctx, `SELECT id FROM threads WHERE id=$1 FOR UPDATE NOWAIT`, thread); err != nil {
			t.Fatal("transaction spans model IO", err)
		}
		if !active(ctx) {
			t.Fatal("episode authorization unexpectedly expired")
		}
		return "和朋友一起讨论星露谷联机", nil
	}}
	ok, err := f.s.RunEpisodeBatch(f.ctx)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if calls != 1 || m.embedded != 1 || f.n(`SELECT count(*) FROM memory_episodes WHERE source_id=$1 AND cardinality(source_event_ids)=8`, f.s.SourceID) != 1 {
		t.Fatal("episode not packed", calls, m.embedded)
	}
	if ok, err = f.s.RunEpisodeBatch(f.ctx); err != nil || ok {
		t.Fatal("episode repacked", ok, err)
	}
}
