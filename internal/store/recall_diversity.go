package store

import (
	"context"
	"lunarvow/internal/memory"
	"lunarvow/internal/memory/retriever"
	"math"
	"time"
)

func (s *QQStore) diverseFacts(ctx context.Context, a AccessScope, facts []memory.Fact) []memory.Fact {
	var ids []int64
	for _, f := range facts {
		ids = append(ids, f.ID)
	}
	rows, err := s.Pool.Query(ctx, `SELECT DISTINCT resource_id FROM memory_dependencies WHERE resource_kind='memory' AND kind='turn'
 AND resource_id=ANY($1::bigint[]) AND derived_id IN (SELECT id::text FROM turns WHERE thread_id=$2 ORDER BY created_at DESC LIMIT 5)`, ids, a.Thread)
	recent := map[int64]bool{}
	if err == nil {
		for rows.Next() {
			var id int64
			if rows.Scan(&id) == nil {
				recent[id] = true
			}
		}
		rows.Close()
	}
	rows, err = s.Pool.Query(ctx, `SELECT m.id FROM user_memories m JOIN bot_recent_openings o ON o.source_id=m.source_id
 AND o.dedup_key IN ('memory:'||m.id,'topic:'||md5(lower(regexp_replace(m.fact_key,'[[:space:][:punct:]]','','g'))))
 WHERE m.source_id=$1 AND m.id=ANY($2::bigint[]) AND m.subject='bot_self' AND o.mentioned_at>now()-interval '48 hours' AND (o.thread_id<>$3 OR $4)`, s.SourceID, ids, a.Thread, a.opener)
	if err == nil {
		used := map[int64]bool{}
		for rows.Next() {
			var id int64
			if rows.Scan(&id) == nil {
				used[id] = true
			}
		}
		rows.Close()
		var fresh []memory.Fact
		for _, f := range facts {
			if !used[f.ID] {
				fresh = append(fresh, f)
			}
		}
		facts = fresh
	}
	return diversifyFacts(facts, recent, time.Now())
}
func diversifyFacts(facts []memory.Fact, recent map[int64]bool, now time.Time) []memory.Fact {
	remaining := append([]memory.Fact(nil), facts...)

	// Relevance is fixed before MMR selection so removing a candidate cannot
	// promote the remaining low-ranked candidates to first-place relevance.
	for i := range remaining {
		remaining[i].Score = .75 / (1 + float64(i)*.2)
	}
	var out []memory.Fact
	for len(remaining) > 0 && len(out) < 5 {
		best, score := -1, -math.MaxFloat64
		for i, f := range remaining {
			age := max(0, now.Sub(f.ValidFrom).Hours()/24)

			duplicate := false
			for _, used := range out {
				if topicOverlap(f.Key+f.Body, used.Key+used.Body) >= .90 && topicOverlap(used.Key+used.Body, f.Key+f.Body) >= .90 {
					duplicate = true
					break
				}
			}
			if duplicate {
				continue
			}
			v := f.Score + .15*math.Exp(-age/90) + .10*min(1, float64(f.Weight)/5)
			if recent[f.ID] {
				v *= .65
			}
			for _, used := range out {
				v -= .35 * max(topicOverlap(f.Key+f.Body, used.Key+used.Body), retriever.Cosine(f.Embedding, used.Embedding))
			}
			if v > score {
				best, score = i, v
			}
		}
		if best < 0 {
			break
		}
		f := remaining[best]
		f.Score = score
		out = append(out, f)
		remaining = append(remaining[:best], remaining[best+1:]...)
	}
	return out
}
