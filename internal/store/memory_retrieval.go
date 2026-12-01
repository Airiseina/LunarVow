package store

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"lunarvow/internal/memory"
	"lunarvow/internal/memory/retriever"
	"lunarvow/internal/trace"
)

type MemoryServices struct {
	Resolve               func(context.Context) (MemoryServices, error)
	Encoder               retriever.Encoder
	Reranker              retriever.Reranker
	Transform             func(context.Context, string, string, func(context.Context) bool) (string, error)
	CheckModel            func(context.Context, string) error
	Raptor, Graph         bool
	ClassifyConversations bool
}

// Materialize the permitted universe before scoring. Personal information is only
// portable into a group when its owner is the current speaker.
const authorizedFacts = `WITH permitted AS MATERIALIZED (
	SELECT m.* FROM memory_fact_contents m WHERE m.source_id=$1 AND m.active AND m.external_allowed
	AND m.trajectory_state IS DISTINCT FROM 'cold'
	AND ` + admittedMemoryFact + `
	AND EXISTS(SELECT FROM qq_relations r WHERE r.source_id=$1 AND r.actor_id=$3 AND r.score>=60)
	AND NOT EXISTS(SELECT FROM qq_group_activity g WHERE g.thread_id=$2 AND g.score<0)
	AND ($6='' OR m.memory_type=$6) AND ($7::int=0 OR m.valid_from>=now()-make_interval(days=>$7))
	AND ($4<>'group' OR m.visibility_level='chat_shareable')
	AND (m.visibility='BOT_PUBLIC' OR (m.subject=$3 AND (
		(m.visibility='PRIVATE' AND (($4='dm' AND m.thread_id=$2) OR ($4='group' AND $5<>''))) OR
		(m.visibility='GROUP_ONLY' AND $4='group' AND m.thread_id=$2))))
	AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=m.source_event_id)
) `

func scopeArgs(a AccessScope, query string) []any {
	days := 0
	switch {
	case hasPhrase(query, "过去一周", "最近七天", "近七天"):
		days = 7
	case hasPhrase(query, "过去一个月", "最近三十天"):
		days = 30
	case hasPhrase(query, "过去一年", "近一年"):
		days = 365
	}
	return []any{a.Source, a.Thread, a.Actor, a.Kind, a.Group, "", days}
}

func (s *QQStore) recall(ctx context.Context, a AccessScope, query string, epoch int64, queryVector ...*[]float32) ([]memory.Fact, []string, error) {
	return s.recallMode(ctx, a, query, epoch, nil, queryVector...)
}
func (s *QQStore) recallMode(ctx context.Context, a AccessScope, query string, epoch int64, diagnostic *RecallDiagnostic, queryVector ...*[]float32) ([]memory.Fact, []string, error) {
	started := time.Now()

	args := scopeArgs(a, query)
	var permitted, nativeBM, dense bool
	err := s.Pool.QueryRow(ctx, authorizedFacts+`SELECT EXISTS(SELECT FROM permitted),
		to_regclass('user_memories_bm25') IS NOT NULL,EXISTS(SELECT FROM pg_attribute
			WHERE attrelid='memory_embeddings'::regclass AND attname='dense' AND NOT attisdropped)`, args...).Scan(&permitted, &nativeBM, &dense)
	if err != nil || !permitted {
		if err == nil && diagnostic != nil {
			for _, name := range []string{"前置准入过滤", "BM25", "向量", "RRF", "Reranker"} {
				diagnostic.Stages = append(diagnostic.Stages, RecallStage{Name: name, Candidates: []memory.Fact{}})
			}
		}
		return nil, nil, err
	}

	capture := func(name string, start time.Time, ids []int64) error {
		if diagnostic == nil {
			return nil
		}
		selection := "ORDER BY valid_from DESC,id DESC LIMIT 256"
		values := args
		if ids != nil {
			selection = "WHERE id=ANY($8::bigint[])"
			values = append(append([]any{}, args...), ids)
		}
		facts, err := s.recallFacts(ctx, values, selection)
		if err != nil {
			return err
		}
		if ids != nil {
			byID := map[int64]memory.Fact{}
			for _, f := range facts {
				byID[f.ID] = f
			}
			facts = nil
			for _, id := range ids {
				if f, ok := byID[id]; ok {
					facts = append(facts, f)
				}
			}
		}
		diagnostic.Stages = append(diagnostic.Stages, RecallStage{Name: name, DurationMS: float64(time.Since(start).Microseconds()) / 1000, Candidates: facts})
		return nil
	}
	if err = capture("前置准入过滤", started, nil); err != nil {
		return nil, nil, err
	}
	started = time.Now()

	query = memory.Bound(query, 1200)
	lex, err := s.sparseRecall(ctx, args, query, nativeBM)
	if err != nil {
		return nil, nil, err
	}
	if err = capture("BM25", started, nonNilIDs(lex)); err != nil {
		return nil, nil, err
	}
	started = time.Now()
	var vector []float32
	var semantic []int64
	if s.Memory.Encoder != nil {
		vector, err = s.queryEmbedding(ctx, a, args, query, lex, epoch, diagnostic)
		if err != nil {
			return nil, nil, err
		}
		if len(vector) > 0 {
			semantic, err = s.neighbors(ctx, args, vector, dense, diagnostic)
			if err != nil {
				return nil, nil, err
			}
		}
	}
	if len(queryVector) > 0 {
		*queryVector[0] = vector
	}
	if err = capture("向量", started, nonNilIDs(semantic)); err != nil {
		return nil, nil, err
	}
	started = time.Now()
	ids := retriever.Fuse(24, lex, semantic)
	if err = capture("RRF", started, nonNilIDs(ids)); err != nil {
		return nil, nil, err
	}
	started = time.Now()
	var selected []memory.Fact
	var inputs []string
	if len(ids) > 0 {
		facts, e := s.recallFacts(ctx, append(args, ids), "WHERE id=ANY($8::bigint[])")
		if e != nil {
			return nil, nil, e
		}
		byID := make(map[int64]memory.Fact, len(facts))
		for _, f := range facts {
			byID[f.ID] = f
		}
		for _, id := range ids {
			if f, ok := byID[id]; ok {
				selected = append(selected, f)
				inputs = append(inputs, f.Key+" "+f.Body)
			}
		}
	}
	k := min(8, len(selected))
	if k > 0 && s.Memory.Reranker != nil && s.MemoryCurrent(ctx, a.Thread, a.Actor, epoch) {
		call, stop := context.WithTimeout(ctx, 1200*time.Millisecond)
		idx, e := s.Memory.Reranker.Rank(call, query, inputs, k)
		stop()
		if e == nil && len(idx) == k {
			chosen := make([]memory.Fact, 0, k)
			seen := make(map[int]bool, k)
			for _, i := range idx {
				if i >= 0 && i < len(selected) && !seen[i] {
					chosen = append(chosen, selected[i])
					seen[i] = true
				}
			}
			if len(chosen) == k {
				selected = chosen
			}
		}
	}
	selected = selected[:k]
	if diagnostic != nil {
		diagnostic.Stages = append(diagnostic.Stages, RecallStage{Name: "Reranker", DurationMS: float64(time.Since(started).Microseconds()) / 1000, Candidates: append([]memory.Fact{}, selected...)})
	}
	seeds := make([]int64, 0, k)
	for _, f := range selected {
		seeds = append(seeds, f.ID)
	}
	nav, err := s.memoryNavigation(ctx, args, query, vector, seeds)
	slog.InfoContext(ctx, "记忆混合召回完成", "thread", a.Thread, "subject", a.Actor, "bm25_candidates", len(lex), "vector_candidates", len(semantic), "selected", len(selected), "diagnostic", diagnostic != nil)
	for _, f := range selected {
		slog.InfoContext(ctx, "记忆召回命中", append(trace.MemoryFields(f.Key, f.Body, f.Format, f.Kind, f.Visibility), "id", f.ID)...)
	}
	return selected, nav, err
}

func (s *QQStore) recallFacts(ctx context.Context, args []any, selection string) ([]memory.Fact, error) {
	rows, err := s.Pool.Query(ctx, authorizedFacts+`SELECT id,revision,fact_key,full_body,CASE WHEN fact_key='称呼' AND subject=$3 THEN 5 ELSE 0 END,note_format,memory_type,visibility_level FROM permitted `+selection, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var facts []memory.Fact
	for rows.Next() {
		var f memory.Fact
		if err = rows.Scan(&f.ID, &f.Revision, &f.Key, &f.Body, &f.Weight, &f.Format, &f.Kind, &f.Visibility); err != nil {
			return nil, err
		}
		facts = append(facts, f)
	}
	return facts, rows.Err()
}
func (s *QQStore) sparseRecall(ctx context.Context, args []any, query string, native bool) ([]int64, error) {
	if hasPhrase(query, "喜欢", "爱好") {
		query += " 偏好"
	}
	if native {
		ids, err := s.rankedIDs(ctx, authorizedFacts+`SELECT id FROM permitted
			WHERE (search_text <@> to_bm25query($8,'user_memories_bm25'))<0
			ORDER BY search_text <@> to_bm25query($8,'user_memories_bm25'),id LIMIT 24`, append(args, query)...)
		if err == nil || ctx.Err() != nil {
			return ids, err
		}
	}
	docs, err := s.recallFacts(ctx, args, "ORDER BY valid_from DESC,id DESC LIMIT 256")
	if err != nil {
		return nil, err
	}
	return retriever.Keywords(query, docs, 24), nil
}

// Embed new, permitted facts with the query so a daytime conversation need not wait for compaction.
func (s *QQStore) queryEmbedding(ctx context.Context, a AccessScope, args []any, query string, lex []int64, epoch int64, diagnostic *RecallDiagnostic) ([]float32, error) {
	space := s.Memory.Encoder.Space()
	rows, err := s.Pool.Query(ctx, authorizedFacts+`SELECT p.id,p.revision,p.fact_key||'：'||p.full_body FROM permitted p
		WHERE NOT EXISTS(SELECT FROM memory_embeddings v WHERE v.memory_id=p.id AND v.revision=p.revision AND v.space=$8)
		ORDER BY array_position($9::bigint[],p.id) NULLS LAST,p.valid_from DESC,p.id DESC LIMIT 6`, append(args, space, lex)...)
	if err != nil {
		return nil, err
	}
	texts := []string{query}
	type version struct{ id, revision int64 }
	var pending []version
	for rows.Next() {
		var v version
		var text string
		if err = rows.Scan(&v.id, &v.revision, &text); err != nil {
			rows.Close()
			return nil, err
		}
		texts = append(texts, text)
		pending = append(pending, v)
	}
	rows.Close()
	if rows.Err() != nil {
		return nil, rows.Err()
	}
	if !s.MemoryCurrent(ctx, a.Thread, a.Actor, epoch) {
		return nil, context.Canceled
	}
	call, stop := context.WithTimeout(ctx, 3500*time.Millisecond)
	vecs, err := s.Memory.Encoder.Embed(call, texts)
	stop()
	if err != nil || len(vecs) != len(texts) {
		slog.WarnContext(ctx, "在线向量召回失败，降级至 BM25", "reason", retrievalReason(err))
		return nil, nil
	}
	for _, v := range vecs {
		if len(v) != len(vecs[0]) || !retriever.ValidVector(v) {
			slog.WarnContext(ctx, "在线向量召回失败，降级至 BM25", "reason", "向量维度不一致或包含无效数值")
			return nil, nil
		}
	}
	if diagnostic != nil {
		diagnostic.pending = map[int64][]float32{}
		for i, v := range pending {
			diagnostic.pending[v.id] = vecs[i+1]
		}
		return vecs[0], nil
	}
	if len(pending) == 0 {
		return vecs[0], nil
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	current, err := currentMemory(ctx, tx, a, true)
	if err != nil {
		return nil, err
	}
	if current != epoch {
		return nil, context.Canceled
	}
	for i, v := range pending {
		_, err = tx.Exec(ctx, authorizedFacts+`INSERT INTO memory_embeddings(memory_id,revision,space,embedding)
			SELECT id,revision,$10,$11 FROM permitted WHERE id=$8 AND revision=$9
			ON CONFLICT(memory_id) DO UPDATE SET revision=excluded.revision,space=excluded.space,embedding=excluded.embedding
			WHERE memory_embeddings.revision<>excluded.revision OR memory_embeddings.space<>excluded.space`,
			append(args, v.id, v.revision, space, vecs[i+1])...)
		if err != nil {
			return nil, err
		}
	}
	return vecs[0], tx.Commit(ctx)
}
func (s *QQStore) rankedIDs(ctx context.Context, q string, args ...any) ([]int64, error) {
	rows, err := s.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
func vectorLiteral(v []float32) string {
	parts := make([]string, len(v))
	for i, n := range v {
		parts[i] = strconv.FormatFloat(float64(n), 'g', -1, 32)
	}
	return "[" + strings.Join(parts, ",") + "]"
}
func (s *QQStore) neighbors(ctx context.Context, args []any, v []float32, native bool, diagnostic ...*RecallDiagnostic) ([]int64, error) {
	base := ` FROM permitted p JOIN memory_embeddings v ON v.memory_id=p.id AND v.revision=p.revision
		WHERE v.space=$8 AND cardinality(v.embedding)=$9 `
	args = append(args, s.Memory.Encoder.Space(), len(v))
	if native && !(len(diagnostic) > 0 && diagnostic[0] != nil) {
		ids, err := s.rankedIDs(ctx, authorizedFacts+"SELECT p.id"+base+`ORDER BY v.dense <=> $10::vector,p.id LIMIT 24`, append(args, vectorLiteral(v))...)
		if err == nil || ctx.Err() != nil {
			return ids, err
		}
	}
	rows, err := s.Pool.Query(ctx, authorizedFacts+"SELECT p.id,v.embedding"+base+"ORDER BY p.valid_from DESC,p.id DESC LIMIT 256", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var scored []retriever.Scored
	for rows.Next() {
		var id int64
		var b []float32
		if err = rows.Scan(&id, &b); err != nil {
			return nil, err
		}
		scored = append(scored, retriever.Scored{ID: id, Score: retriever.Cosine(v, b)})
	}
	if len(diagnostic) > 0 && diagnostic[0] != nil {
		for id, b := range diagnostic[0].pending {
			scored = append(scored, retriever.Scored{ID: id, Score: retriever.Cosine(v, b)})
		}
	}
	return retriever.Ordered(scored, 24), rows.Err()
}

const validProduct = ` JOIN memory_watermarks w USING(source_id,scope_key)
	WHERE d.source_id=$1 AND w.generation=d.generation AND cardinality(d.evidence)>0
	AND d.evidence <@ ARRAY(SELECT id FROM permitted) `

func (s *QQStore) readMemoryLines(ctx context.Context, dest *[]string, sql string, values []any, label string) error {
	rows, err := s.Pool.Query(ctx, sql, values...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var body string
		if err = rows.Scan(&body); err != nil {
			return err
		}
		*dest = append(*dest, label+memory.Bound(body, 230))
	}
	return rows.Err()
}

const personaNavigation = authorizedFacts + `SELECT d.body FROM user_persona_nav d` + validProduct + `ORDER BY
	EXISTS(SELECT FROM permitted p WHERE p.scope_key=d.scope_key AND p.subject=$3 AND p.thread_id=$2) DESC,
	EXISTS(SELECT FROM permitted p WHERE p.scope_key=d.scope_key AND p.subject=$3) DESC,d.scope_key LIMIT 2`

func (s *QQStore) memoryNavigation(ctx context.Context, args []any, query string, vec []float32, seeds []int64) ([]string, error) {
	var summaries, quotes, trees, pathsFound []string

	if err := s.readMemoryLines(ctx, &summaries, authorizedFacts+`SELECT d.body FROM topic_summaries d`+validProduct+`AND d.evidence && $8::bigint[] ORDER BY d.cluster LIMIT 2`, append(args, seeds), "话题摘要："); err != nil {
		return nil, err
	}
	if hasPhrase(query, "原话", "怎么说的", "消息原文") && len(seeds) > 0 {
		if err := s.readMemoryLines(ctx, &quotes, authorizedFacts+`SELECT left(c.text_body,140) FROM permitted d
			JOIN memory_evidence me ON me.memory_id=d.id JOIN events e ON e.id=me.event_id JOIN conversation_messages_cold c ON c.event_id=e.id
			WHERE d.id=ANY($8) AND e.thread_id=$2 AND e.actor_id=$3 AND `+eligibleMemoryEvent+`
			AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id)
			AND NOT EXISTS(SELECT FROM event_assignments a WHERE a.event_id=e.id AND a.handler<>'chat')
			ORDER BY e.received_at DESC LIMIT 2`, append(args, seeds), "当时的原话："); err != nil {
			return nil, err
		}
	}
	if s.Memory.Raptor && len(vec) > 0 && !memory.Greeting(query) {
		nodes, err := s.treeRecall(ctx, args, vec)
		if err != nil {
			return nil, err
		}
		trees = nodes
	}
	if s.Memory.Graph && !memory.Greeting(query) {
		// Traverse edges in either direction, retain the relation in its original direction.
		const paths = `, edges AS MATERIALIZED (SELECT d.head,d.relation,d.tail FROM memory_graph_edges d` + validProduct + `),
		seeds AS (SELECT v FROM (SELECT head v FROM edges UNION SELECT tail FROM edges) e
			WHERE strpos(lower($8),lower(v))>0 ORDER BY length(v) DESC,v LIMIT 6),
		walk(entity,visited,body,depth) AS (
		  SELECT v,ARRAY[v],''::text,0 FROM seeds
		  UNION ALL SELECT n.v,w.visited||n.v,concat_ws('；',nullif(w.body,''),e.head||' —'||e.relation||'→ '||e.tail),w.depth+1
		    FROM walk w CROSS JOIN LATERAL (SELECT * FROM edges x WHERE w.entity=x.head OR w.entity=x.tail ORDER BY x.head,x.tail LIMIT 6) e
		    CROSS JOIN LATERAL (SELECT CASE WHEN e.head=w.entity THEN e.tail ELSE e.head END v) n
		    WHERE w.depth<3 AND NOT n.v=ANY(w.visited)
		) SELECT body FROM walk WHERE depth>0 GROUP BY body ORDER BY max(depth) DESC,body LIMIT 4`
		if err := s.readMemoryLines(ctx, &pathsFound, strings.Replace(authorizedFacts, "WITH permitted", "WITH RECURSIVE permitted", 1)+paths, append(args, query), "关系线索："); err != nil {
			return nil, err
		}
	}
	// Give each requested kind of evidence a place before filling the remaining prompt budget.
	var lines []string
	for i := 0; i < max(len(quotes), len(pathsFound), len(trees), len(summaries)); i++ {
		for _, section := range [][]string{quotes, pathsFound, trees, summaries} {
			if i < len(section) {
				lines = append(lines, section[i])
			}
		}
	}
	return lines, nil
}
func hasPhrase(s string, phrases ...string) bool {
	for _, p := range phrases {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

func retrievalReason(err error) string {
	if err == nil {
		return "向量结果格式错误"
	}
	return err.Error()
}
