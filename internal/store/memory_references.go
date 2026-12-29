package store

import "context"

// Derived text may refer to a mentioned peer or another group. Those edits do
// not change the current speaker's epoch, so check only this turn's references.
const validMemoryReferences = `(NOT EXISTS (
 SELECT FROM memory_dependencies dep LEFT JOIN memory_fact_contents m ON m.id=dep.resource_id
 WHERE dep.kind='turn' AND dep.derived_id=tr.id::text AND dep.resource_kind='memory'
 AND (m.id IS NULL OR NOT m.external_allowed

 OR EXISTS(SELECT FROM memory_suppressions ms WHERE ms.source_id=m.source_id AND ms.thread_id=m.thread_id AND ms.subject=m.subject AND ms.fact_key=m.fact_key AND ms.restriction='forget')
 OR EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=m.source_event_id)
 OR (th.kind='group' AND m.visibility_level<>'chat_shareable')
 OR (m.visibility<>'BOT_PUBLIC' AND (
 NOT EXISTS(SELECT FROM qq_relations r WHERE r.source_id=m.source_id AND r.actor_id=m.subject AND r.score>=60)
 OR (th.kind='dm' AND m.subject<>tr.input_actor)
 OR (m.visibility='GROUP_ONLY' AND (m.visibility_level<>'chat_shareable' OR th.kind='group' AND m.thread_id<>th.id OR EXISTS(SELECT FROM qq_group_activity g WHERE g.thread_id=m.thread_id AND g.score<0))))))
) AND NOT EXISTS(SELECT FROM memory_dependencies dep LEFT JOIN memory_episodes ep ON ep.id=dep.resource_id
 WHERE dep.kind='turn' AND dep.derived_id=tr.id::text AND dep.resource_kind='episode'
 AND (ep.id IS NULL OR EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=ANY(ep.source_event_ids))
 OR NOT EXISTS(SELECT FROM qq_relations r WHERE r.source_id=ep.source_id AND r.actor_id=tr.input_actor AND r.score>=60)
 OR EXISTS(SELECT FROM events e JOIN qq_messages q ON q.event_id=e.id LEFT JOIN qq_relations r ON r.source_id=e.source_id AND r.actor_id=e.actor_id WHERE e.id=ANY(ep.source_event_ids) AND (q.anonymous OR NOT q.memory_eligible OR coalesce(r.score,0)<60))
 OR (th.kind='group' AND (ep.visibility<>'GROUP_ONLY' OR ep.visibility_level<>'chat_shareable'
 OR NOT EXISTS(SELECT FROM qq_group_activity g WHERE g.thread_id=ep.thread_id AND g.score>=60)
 OR NOT EXISTS(SELECT FROM qq_group_activity g WHERE g.thread_id=th.id AND g.score>=60))))))`

func memoryReferencesCurrent(ctx context.Context, q taskQuery, id string, action bool) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM turns tr JOIN threads th ON th.id=tr.thread_id
 WHERE (NOT $2 AND tr.id=$1::uuid OR $2 AND tr.id=(SELECT turn_id FROM actions WHERE id=$1::uuid))
 AND NOT (`+validMemoryReferences+`))`, id, action).Scan(&ok)
	return ok, err
}
