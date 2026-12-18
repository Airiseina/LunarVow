package store

import (
	"context"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
	"log/slog"
	"lunarvow/internal/telemetry"
	"sort"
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

// Positive windows are rolling day counts; negative windows use Beijing calendar boundaries.
const (
	memoryPreviousMonth = -1
	memoryCurrentWeek   = -2
)

// Authorization is shared by chat, diagnostics, embeddings and derived products.
// Mentioned peers must be verified high-affinity friends with history in this group.
const authorizedFacts = `WITH mention_context AS MATERIALIZED (
 SELECT ($8::text[])[1] || coalesce((SELECT string_agg('@'||(part->'data'->>'qq'),' ') FROM jsonb_array_elements(q.segments) part WHERE part->>'type'='at'),'')
 || coalesce((SELECT ' @'||origin.actor_id||' '||left(coalesce(c.text_body,body.text_body),500)
  FROM events origin JOIN qq_messages body ON body.event_id=origin.id
  LEFT JOIN conversation_messages_cold c ON c.event_id=origin.id
  WHERE origin.source_id=$1 AND origin.thread_id=$2 AND body.platform_message_id=q.reply_to_message_id
  AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=origin.id) LIMIT 1),'') AS text
 FROM events e JOIN qq_messages q ON q.event_id=e.id
 WHERE $4='group' AND e.source_id=$1 AND e.thread_id=$2 AND e.actor_id=$3 AND NOT q.anonymous
 AND CASE WHEN ($8::text[])[2]<>'' THEN e.id=NULLIF(($8::text[])[2],'')::uuid
 ELSE ($8::text[])[1]<>'' AND q.text_body=($8::text[])[1] END
 ORDER BY e.seq DESC LIMIT 1
), mentioned AS MATERIALIZED (
 SELECT r.actor_id FROM qq_relations r WHERE $4='group' AND r.source_id=$1 AND r.score>=60 AND r.actor_id<>$3
 AND EXISTS(SELECT FROM events e JOIN qq_messages q ON q.event_id=e.id
  WHERE e.source_id=$1 AND e.thread_id=$2 AND e.actor_id=r.actor_id AND q.sender_is_friend AND NOT q.anonymous
  AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id))
 AND (EXISTS(SELECT FROM events e JOIN qq_messages q ON q.event_id=e.id WHERE e.source_id=$1 AND e.thread_id=$2
  AND e.actor_id=r.actor_id AND q.sender_is_friend AND NOT q.anonymous AND length(btrim(q.sender_name))>=2
  AND strpos(lower(coalesce((SELECT text FROM mention_context),($8::text[])[1])),lower(q.sender_name))>0)
 OR EXISTS(SELECT FROM memory_fact_contents n WHERE n.source_id=$1 AND n.subject=r.actor_id AND n.active AND n.external_allowed
  AND n.visibility_level='chat_shareable' AND n.fact_key='称呼' AND (n.visibility='PRIVATE' OR n.thread_id=$2)
  AND length(btrim(n.full_body))>=2 AND strpos(lower(coalesce((SELECT text FROM mention_context),($8::text[])[1])),lower(n.full_body))>0)
 OR EXISTS(SELECT FROM regexp_matches(coalesce((SELECT text FROM mention_context),($8::text[])[1]),'@([0-9]+)','g') hit WHERE hit[1]=r.actor_id))
 ORDER BY r.actor_id LIMIT 3
), permitted AS MATERIALIZED (
 SELECT m.* FROM memory_fact_contents m WHERE m.source_id=$1 AND m.active AND m.external_allowed
 AND m.trajectory_state IS DISTINCT FROM 'cold' AND ` + admittedMemoryFact + `
 AND EXISTS(SELECT FROM sources WHERE id=$1 AND enabled)
 AND EXISTS(SELECT FROM qq_relations r WHERE r.source_id=$1 AND r.actor_id=$3 AND r.score>=60)
 AND NOT EXISTS(SELECT FROM qq_group_activity g WHERE g.thread_id=$2 AND g.score<0)
 AND ($6='' OR m.memory_type=$6)
 AND ($7::int=0 OR m.valid_from>=CASE
  WHEN $7=-1 THEN (date_trunc('month',now() AT TIME ZONE 'Asia/Shanghai')-interval '1 month') AT TIME ZONE 'Asia/Shanghai'
  WHEN $7=-2 THEN date_trunc('week',now() AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai'
  ELSE now()-make_interval(days=>$7) END)
 AND ($4<>'group' OR m.visibility_level='chat_shareable')
 AND (m.visibility='BOT_PUBLIC' OR (
  EXISTS(SELECT FROM qq_relations owner WHERE owner.source_id=$1 AND owner.actor_id=m.subject AND owner.score>=60)
  AND (($4='dm' AND m.subject=$3 AND (
   (m.visibility='PRIVATE' AND m.thread_id=$2) OR
   (m.visibility='GROUP_ONLY' AND m.visibility_level='chat_shareable' AND EXISTS(
    SELECT FROM qq_group_activity g WHERE g.thread_id=m.thread_id AND g.score>=0))))
  OR ($4='group' AND (m.subject=$3 OR m.subject IN (SELECT actor_id FROM mentioned)) AND (
   (m.visibility='PRIVATE' AND $5<>'') OR (m.visibility='GROUP_ONLY' AND m.thread_id=$2))))))
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=m.source_event_id)
) `

func scopeArgs(a AccessScope, query string) []any {
	days := 0
	switch {
	case hasPhrase(query, "近三天", "最近三天", "最近几天"):
		days = 3
	case hasPhrase(query, "本周", "这周"):
		days = memoryCurrentWeek
	case hasPhrase(query, "过去一周", "最近七天", "近七天", "最近一周"):
		days = 7
	case hasPhrase(query, "近半年", "最近半年"):
		days = 183
	case hasPhrase(query, "上个月"):
		days = memoryPreviousMonth
	case hasPhrase(query, "过去一个月", "最近三十天", "最近一个月", "近一个月"):
		days = 30
	case hasPhrase(query, "过去一年", "近一年"):
		days = 365
	}
	// Keep the query and its optional trigger identity together; later retrieval
	// parameters retain their shared positions across lexical, vector and L2 reads.
	return []any{a.Source, a.Thread, a.Actor, a.Kind, a.Group, "", days, []string{query, a.Event}}
}

func (s *QQStore) recall(ctx context.Context, a AccessScope, query string, epoch int64, queryVector ...*[]float32) ([]memory.Fact, []string, error) {
	return s.recallMode(ctx, a, query, epoch, nil, queryVector...)
}
func (s *QQStore) recallMode(ctx context.Context, a AccessScope, query string, epoch int64, diagnostic *RecallDiagnostic, queryVector ...*[]float32) (result []memory.Fact, navigation []string, recallErr error) {
	ctx, span := telemetry.Start(ctx, "memory.recall", attribute.String("thread_id", a.Thread))
	defer func() {
		span.SetAttributes(attribute.Int("hits", len(result)))
		telemetry.End(span, recallErr, "recall_failed")
	}()
	started := time.Now()

	semanticQuery := query
	if a.current != "" {
		semanticQuery = a.current
	}
	args := scopeArgs(a, query)
	var permitted, nativeBM, dense bool
	err := s.Pool.QueryRow(ctx, authorizedFacts+`SELECT EXISTS(SELECT FROM permitted),
		to_regclass('user_memories_bm25') IS NOT NULL,EXISTS(SELECT FROM pg_attribute
			WHERE attrelid='memory_embeddings'::regclass AND attname='dense' AND NOT attisdropped)`, args...).Scan(&permitted, &nativeBM, &dense)
	if err != nil {
		return nil, nil, err
	}
	if !permitted {
		if diagnostic != nil {
			diagnostic.emptyStages()
		}
		var vector []float32
		if s.Memory.Raptor && s.Memory.Encoder != nil && !memory.Greeting(query) {
			call, stop := context.WithTimeout(ctx, 3500*time.Millisecond)
			vectors, e := s.Memory.Encoder.Embed(call, []string{semanticQuery})
			stop()
			if e == nil && len(vectors) == 1 && retriever.ValidVector(vectors[0]) {
				vector = vectors[0]
			}
		}
		if len(queryVector) > 0 {
			*queryVector[0] = vector
		}
		nav, e := s.memoryNavigation(ctx, args, query, vector, []int64{})
		return []memory.Fact{}, nav, e
	}
	scoreByID := map[int64]float64{}
	var allFacts []memory.Fact

	capture := func(name string, start time.Time, ids []int64) error {
		if diagnostic == nil {
			return nil
		}
		selection := "ORDER BY valid_from DESC,id DESC LIMIT 256"
		values := args
		if ids != nil {
			selection = "WHERE id=ANY($9::bigint[])"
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
					if f.Subject != "bot_self" || !PublicFeedURL(f.SourceURL) {
						f.SourceURL = ""
					}
					facts = append(facts, f)
				}
			}
		}
		if name == "前置准入过滤" {
			allFacts = append([]memory.Fact{}, facts...)
		}
		for i := range facts {
			facts[i].Score = scoreByID[facts[i].ID]
		}
		if facts == nil {
			facts = []memory.Fact{}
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
	for _, v := range retriever.KeywordScores(query, allFacts) {
		scoreByID[v.ID] = v.Score / (1 + v.Score)
	}
	if err = capture("BM25", started, nonNilIDs(lex)); err != nil {
		return nil, nil, err
	}
	started = time.Now()
	var vector []float32
	var semantic []int64
	if s.Memory.Encoder != nil {
		vector, err = s.queryEmbedding(ctx, a, args, semanticQuery, lex, epoch, diagnostic)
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
	if diagnostic != nil {
		scoreByID = diagnostic.vectorScores
	}
	if err = capture("向量", started, nonNilIDs(semantic)); err != nil {
		return nil, nil, err
	}
	started = time.Now()
	ids := retriever.Fuse(24, lex, semantic)
	scoreByID = map[int64]float64{}
	for _, list := range [][]int64{lex, semantic} {
		for i, id := range list {
			scoreByID[id] += 1 / float64(61+i)
		}
	}
	if err = capture("RRF", started, nonNilIDs(ids)); err != nil {
		return nil, nil, err
	}
	started = time.Now()
	var selected []memory.Fact
	var inputs []string
	if len(ids) > 0 {
		facts, e := s.recallFacts(ctx, append(args, ids), "WHERE id=ANY($9::bigint[])")
		if e != nil {
			return nil, nil, e
		}
		byID := make(map[int64]memory.Fact, len(facts))
		for _, f := range facts {
			byID[f.ID] = f
		}
		for _, id := range ids {
			if f, ok := byID[id]; ok {
				if f.Kind == "episodic" && !episodeAllowed(a, query, f.ValidFrom, f.Key+" "+f.Body, retriever.Cosine(vector, f.Embedding)) {
					continue
				}
				selected = append(selected, f)
				input := f.Key + " " + f.Body
				if a.Kind == "group" && f.SubjectName != "" && f.SubjectName != f.Subject {
					input = f.SubjectName + " " + input
				}
				inputs = append(inputs, input)
			}
		}
	}
	k := len(selected)
	if k > 0 && s.Memory.Reranker != nil && s.MemoryCurrent(ctx, a.Thread, a.Actor, epoch) {
		call, stop := context.WithTimeout(ctx, 1200*time.Millisecond)
		idx, e := s.Memory.Reranker.Rank(call, query, inputs, k)
		stop()
		if e == nil {
			chosen := make([]memory.Fact, 0, k)
			seen := make(map[int]bool, k)
			for _, i := range idx {
				if i >= 0 && i < len(selected) && !seen[i] {
					chosen = append(chosen, selected[i])
					seen[i] = true
				}
			}
			if len(chosen) <= k {
				selected = chosen
			}
		}
	}
	selected = selected[:min(k, len(selected))]
	selected = s.diverseFacts(ctx, a, selected)
	if diagnostic != nil {
		diagnostic.Stages = append(diagnostic.Stages, RecallStage{Name: "Reranker", DurationMS: float64(time.Since(started).Microseconds()) / 1000, Candidates: append([]memory.Fact{}, selected...)})
	}
	if diagnostic != nil {
		used := map[int64]bool{}
		for _, f := range selected {
			used[f.ID] = true
		}
		retrieved := map[int64]bool{}
		for _, id := range ids {
			retrieved[id] = true
		}
		for i := range diagnostic.Stages {
			stage := &diagnostic.Stages[i]
			for j := range stage.Candidates {
				f := &stage.Candidates[j]
				if stage.Name == "前置准入过滤" {
					f.Score = scoreByID[f.ID]
				}
				if used[f.ID] {
					continue
				}
				if !retrieved[f.ID] {
					f.FilterReason = "未达关键词 / 向量相关性门槛"
				} else {
					f.FilterReason = "重排相关性 / 多样性 / 近期重复或本轮配额"
				}
			}
		}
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
	space := ""
	if s.Memory.Encoder != nil {
		space = s.Memory.Encoder.Space()
	}
	spaceParameter := fmt.Sprintf("$%d", len(args)+1)
	args = append(append([]any{}, args...), space)
	rows, err := s.Pool.Query(ctx, authorizedFacts+`SELECT id,revision,fact_key,full_body,CASE WHEN fact_key='称呼' AND subject=$3 THEN 5 ELSE 0 END,note_format,memory_type,visibility_level,valid_from,subject,
 coalesce(
  (SELECT n.full_body FROM permitted n WHERE n.subject=permitted.subject AND n.fact_key='称呼' ORDER BY n.valid_from DESC LIMIT 1),
  (SELECT nullif(btrim(q.sender_name),'') FROM events e JOIN qq_messages q ON q.event_id=e.id
   WHERE e.source_id=$1 AND e.thread_id=$2 AND e.actor_id=permitted.subject AND NOT q.anonymous
   AND nullif(btrim(q.sender_name),'') IS NOT NULL ORDER BY e.seq DESC LIMIT 1),
  subject),(SELECT embedding FROM memory_embeddings v WHERE v.memory_id=permitted.id AND v.revision=permitted.revision AND v.space=`+spaceParameter+`),coalesce(f.feed_url,'') FROM permitted LEFT JOIN LATERAL (SELECT f.url AS feed_url FROM bot_life_feeds f WHERE permitted.subject='bot_self' AND f.source_id=permitted.source_id AND f.promoted_memory_id=permitted.id ORDER BY f.id DESC LIMIT 1) f ON true `+selection, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var facts []memory.Fact
	for rows.Next() {
		var f memory.Fact
		if err = rows.Scan(&f.ID, &f.Revision, &f.Key, &f.Body, &f.Weight, &f.Format, &f.Kind, &f.Visibility, &f.ValidFrom, &f.Subject, &f.SubjectName, &f.Embedding, &f.SourceURL); err != nil {
			return nil, err
		}
		if f.Subject != "bot_self" || !PublicFeedURL(f.SourceURL) {
			f.SourceURL = ""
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
			WHERE (search_text <@> to_bm25query($9,'user_memories_bm25'))<0
			ORDER BY search_text <@> to_bm25query($9,'user_memories_bm25'),id LIMIT 24`, append(args, query)...)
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
		WHERE NOT EXISTS(SELECT FROM memory_embeddings v WHERE v.memory_id=p.id AND v.revision=p.revision AND v.space=$9)
		ORDER BY array_position($10::bigint[],p.id) NULLS LAST,p.valid_from DESC,p.id DESC LIMIT 6`, append(args, space, lex)...)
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
			SELECT id,revision,$11,$12 FROM permitted WHERE id=$9 AND revision=$10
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
		WHERE v.space=$9 AND cardinality(v.embedding)=$10 `
	args = append(args, s.Memory.Encoder.Space(), len(v))
	if native && !(len(diagnostic) > 0 && diagnostic[0] != nil) {
		ids, err := s.rankedIDs(ctx, authorizedFacts+"SELECT p.id"+base+`AND (1-(v.dense <=> $11::vector))>=0.35 ORDER BY v.dense <=> $11::vector,p.id LIMIT 24`, append(args, vectorLiteral(v))...)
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
	if len(diagnostic) > 0 && diagnostic[0] != nil {
		diagnostic[0].vectorScores = map[int64]float64{}
	}
	for rows.Next() {
		var id int64
		var b []float32
		if err = rows.Scan(&id, &b); err != nil {
			return nil, err
		}
		if score := retriever.Cosine(v, b); score >= .35 {
			if len(diagnostic) > 0 && diagnostic[0] != nil {
				diagnostic[0].vectorScores[id] = score
			}
			scored = append(scored, retriever.Scored{ID: id, Score: score})
		}
	}
	if len(diagnostic) > 0 && diagnostic[0] != nil {
		for id, b := range diagnostic[0].pending {
			if score := retriever.Cosine(v, b); score >= .35 {
				if len(diagnostic) > 0 && diagnostic[0] != nil {
					diagnostic[0].vectorScores[id] = score
				}
				scored = append(scored, retriever.Scored{ID: id, Score: score})
			}
		}
	}
	return retriever.Ordered(scored, 24), rows.Err()
}

const validProduct = ` JOIN memory_watermarks w USING(source_id,scope_key)
	WHERE d.source_id=$1 AND cardinality(d.evidence)>0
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

const personaNavigation = authorizedFacts + `SELECT d.body FROM user_persona_nav d` + validProduct + `AND w.compressed>0 ORDER BY
	EXISTS(SELECT FROM permitted p WHERE p.scope_key=d.scope_key AND p.subject=$3 AND p.thread_id=$2) DESC,
	EXISTS(SELECT FROM permitted p WHERE p.scope_key=d.scope_key AND p.subject=$3) DESC,d.scope_key LIMIT 2`

func (s *QQStore) memoryNavigation(ctx context.Context, args []any, query string, vec []float32, seeds []int64) ([]string, error) {
	var summaries, quotes, trees, pathsFound []string

	if err := s.readMemoryLines(ctx, &summaries, authorizedFacts+`SELECT d.body FROM topic_summaries d`+validProduct+`AND w.compressed=d.generation AND w.compressed>0 AND d.evidence && $9::bigint[] ORDER BY d.cluster LIMIT 2`, append(args, seeds), "话题摘要："); err != nil {
		return nil, err
	}
	if hasPhrase(query, "原话", "怎么说的", "消息原文") && len(seeds) > 0 {
		if err := s.readMemoryLines(ctx, &quotes, authorizedFacts+`SELECT left(c.text_body,140) FROM permitted d
			JOIN memory_evidence me ON me.memory_id=d.id JOIN events e ON e.id=me.event_id JOIN conversation_messages_cold c ON c.event_id=e.id
			WHERE d.id=ANY($9) AND e.thread_id=$2 AND e.actor_id=$3 AND `+eligibleMemoryEvent+`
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
		const paths = `, edges AS MATERIALIZED (SELECT d.head,d.relation,d.tail,d.evidence FROM memory_graph_edges d` + validProduct + `AND w.graph=d.generation AND w.graph>0),
  entities AS (SELECT head v FROM edges UNION SELECT tail FROM edges),
  seeds AS (SELECT v FROM entities e WHERE strpos(lower($9),lower(v))>0
   OR EXISTS(SELECT FROM edges x WHERE x.evidence && $10::bigint[] AND (x.head=e.v OR x.tail=e.v))
   OR EXISTS(SELECT FROM unnest($11::text[]) term WHERE length(term)>=2 AND strpos(lower(v),lower(term))>0)
   ORDER BY (strpos(lower($9),lower(v))>0) DESC,length(v) DESC,v LIMIT 6),
  walk(entity,visited,body,depth) AS (
   SELECT v,ARRAY[v],''::text,0 FROM seeds
   UNION ALL SELECT n.v,w.visited||n.v,concat_ws('；',nullif(w.body,''),e.head||' —'||e.relation||'→ '||e.tail),w.depth+1
   FROM walk w CROSS JOIN LATERAL (SELECT * FROM edges x WHERE w.entity=x.head OR w.entity=x.tail ORDER BY x.head,x.tail LIMIT 6) e
   CROSS JOIN LATERAL (SELECT CASE WHEN e.head=w.entity THEN e.tail ELSE e.head END v) n
   WHERE w.depth<3 AND NOT n.v=ANY(w.visited)
  ) SELECT body FROM walk WHERE depth>0 GROUP BY body ORDER BY max(depth) DESC,body LIMIT 4`
		terms := []string{}
		for term := range memory.TopicTerms(query) {
			terms = append(terms, term)
		}
		sort.Strings(terms)
		terms = terms[:min(16, len(terms))]
		if err := s.readMemoryLines(ctx, &pathsFound, strings.Replace(authorizedFacts, "WITH ", "WITH RECURSIVE ", 1)+paths, append(args, query, seeds, terms), "关系线索："); err != nil {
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
	return lines[:min(3, len(lines))], nil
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
