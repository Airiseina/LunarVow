//go:build integration

package store

import "testing"

func TestMemoryReferencesCurrentTruthTable(t *testing.T) {
	s := profileAssetDB(t)
	ctx := t.Context()
	id := func(query string, args ...any) string {
		t.Helper()
		var value string
		if err := s.Pool.QueryRow(ctx, query, args...).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	thread := id(`INSERT INTO threads(logical_key,kind,group_id) VALUES('refs','group','30001') RETURNING id::text`)
	batch2Exec(t, s, `INSERT INTO qq_group_activity(thread_id,score) VALUES($1,85)`, thread)
	batch2Exec(t, s, `INSERT INTO qq_relations(source_id,actor_id,score) VALUES($1,'20001',85)`, s.SourceID)
	turn := id(`INSERT INTO turns(thread_id,input_watermark,status,input_actor) VALUES($1,1,'completed','20001') RETURNING id::text`, thread)
	action := id(`INSERT INTO actions(source_id,turn_id,actor_account,operation,destination,payload_hash,idempotency_key,policy_revision,status)
		VALUES($1,$2,'10001','send','30001','hash','idem',1,'authorized') RETURNING id::text`, s.SourceID, turn)
	batch2Exec(t, s, `WITH fact AS (
		INSERT INTO user_memories(source_id,subject,visibility,visibility_level,revision,external_allowed,fact_key,body)
		VALUES($1,'bot_self','BOT_PUBLIC','chat_shareable',1,true,'兴趣','旅行') RETURNING id
	), episode AS (
		INSERT INTO memory_episodes(source_id,thread_id,subject,visibility,visibility_level,started_at,ended_at,summary,search_text)
		VALUES($1,$2,'20001','GROUP_ONLY','chat_shareable',now(),now(),'群聊','群聊') RETURNING id
	) INSERT INTO memory_dependencies(kind,derived_id,resource_kind,resource_id,resource_revision)
		SELECT 'turn',$3::text,'memory',id,1 FROM fact UNION ALL SELECT 'turn',$3::text,'episode',id,1 FROM episode`,
		s.SourceID, thread, turn)

	for _, score := range []int{85, 59} {
		batch2Exec(t, s, `UPDATE qq_group_activity SET score=$1 WHERE thread_id=$2`, score, thread)
		for _, allowed := range []bool{true, false} {
			batch2Exec(t, s, `UPDATE user_memories SET external_allowed=$1 WHERE source_id=$2`, allowed, s.SourceID)
			for isAction, target := range map[bool]string{false: turn, true: action} {
				got, err := memoryReferencesCurrent(ctx, s.Pool, target, isAction)
				if err != nil || got != (allowed && score >= 60) {
					t.Fatalf("action=%v memory=%v group=%d got=%v err=%v", isAction, allowed, score, got, err)
				}
			}
		}
	}
}
