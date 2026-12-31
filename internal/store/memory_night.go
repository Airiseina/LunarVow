package store

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"
	"lunarvow/internal/memory"
	"lunarvow/internal/memory/compression"
	"lunarvow/internal/memory/retriever"
	"lunarvow/internal/model"
	"lunarvow/internal/telemetry"
)

type memoryJob struct {
	scope, kind, space string
	generation, fence  int64
	retryKey, revision string
	failures           int
	compressed         bool
}

// RunNightRSIBatch executes one RSI evaluation/generalization/style-mining batch
// independently of memory compression so slow RSI never delays memory passes.
func (s *QQStore) RunNightRSIBatch(ctx context.Context, now time.Time) (bool, error) {
	if s.RSI == nil {
		return false, nil
	}
	if _, inside := memory.NightWindow(now); !inside {
		return false, nil
	}
	return s.RSI.RunBatch(ctx, s.SourceID, now, false)
}

// RunMemoryOnlyBatch executes only the memory compression pipeline without waiting on RSI.
func (s *QQStore) RunMemoryOnlyBatch(ctx context.Context, now time.Time, ignoreWindow ...bool) (bool, error) {
	manual := len(ignoreWindow) > 0 && ignoreWindow[0]
	daytime := len(ignoreWindow) > 1 && ignoreWindow[1]
	return s.runMemoryBatch(ctx, now, manual, daytime, false)
}

// RunMemoryBatch processes a bounded slice. The scheduler also supplies a deadline at 05:00.
// Scope generations track edits and late commits independently of event arrival order.
func (s *QQStore) RunMemoryBatch(ctx context.Context, now time.Time, ignoreWindow ...bool) (bool, error) {
	manual := len(ignoreWindow) > 0 && ignoreWindow[0]
	daytime := len(ignoreWindow) > 1 && ignoreWindow[1]
	return s.runMemoryBatch(ctx, now, manual, daytime, !daytime)
}

func (s *QQStore) runMemoryBatch(ctx context.Context, now time.Time, manual, daytime, runRSI bool) (advanced bool, batchErr error) {
	if s.Memory.Resolve != nil {
		services, err := s.Memory.Resolve(ctx)
		if err != nil {
			return false, err
		}
		copy := *s
		copy.Memory = services
		return copy.runMemoryBatch(ctx, now, manual, daytime, runRSI)
	}

	if _, inside := memory.NightWindow(now); !inside && !manual {
		return false, nil
	}
	rsiDone := make(chan bool, 1)
	if s.RSI != nil && runRSI {
		go func(ctx context.Context) {
			ok, rsiErr := s.RSI.RunBatch(ctx, s.SourceID, now, manual)
			if rsiErr != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "夜间回复评判延后", "code", "rsi_batch_incomplete")
			}
			rsiDone <- ok
		}(ctx)
	} else {
		rsiDone <- false
	}
	waitRSI := func(base bool) bool {
		return (<-rsiDone) || base
	}
	progress, err := false, error(nil)
	if !daytime {
		progress, err = s.stageTrajectories(ctx, now)
	}
	if err != nil {
		return waitRSI(false), err
	}
	if s.Memory.Transform == nil {
		return waitRSI(progress), nil
	}
	// Revisit decay in bounded batches even if a quiet scope receives no new facts.
	if !daytime {
		if _, err = s.Pool.Exec(ctx, `WITH due AS (
		SELECT w.scope_key FROM memory_watermarks w WHERE w.source_id=$1 AND w.next_review_at<=$2 AND w.compressed=w.generation
		AND EXISTS(SELECT FROM user_memories m WHERE m.source_id=w.source_id AND m.scope_key=w.scope_key AND m.active AND m.external_allowed)
		ORDER BY w.next_review_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		UPDATE memory_watermarks w SET generation=generation+1,next_review_at='infinity' FROM due WHERE w.source_id=$1 AND w.scope_key=due.scope_key`, s.SourceID, now); err != nil {
			return waitRSI(progress), err
		}
	}
	j := memoryJob{}
	if s.Memory.Encoder != nil {
		j.space = s.Memory.Encoder.Space()
	}
	// The watermark leases the scope. Independent retry rows let graph proceed
	// while tree is backing off (and vice versa). A new generation, model
	// revision or embedding space invalidates the old failure count.
	err = s.Pool.QueryRow(ctx, `WITH pick AS (
		SELECT w.source_id,w.scope_key,k.kind,d.retry_key,d.revision,coalesce(r.attempt,0) AS failures
		FROM memory_watermarks w
		CROSS JOIN LATERAL (VALUES
			('base', w.compressed<>w.generation OR w.vector_space<>$2),
			('tree', $3 AND w.compressed=w.generation AND w.vector_space=$2 AND w.raptor<>w.generation),
			('graph',$4 AND w.compressed=w.generation AND w.vector_space=$2 AND w.graph<>w.generation)
		) k(kind,due)
		CROSS JOIN LATERAL (SELECT 'memory-retry:'||w.source_id::text||':'||k.kind||':'||w.scope_key AS retry_key,
			concat_ws(':',w.generation,coalesce((SELECT revision_id FROM model_active),0),$2::text,$3::boolean,$4::boolean) AS revision) d
		LEFT JOIN jobs r ON r.dedup_key=d.retry_key AND r.memory_key=d.revision
		WHERE w.source_id=$1 AND (w.lease_until IS NULL OR w.lease_until<=clock_timestamp()) AND k.due
		AND (r.id IS NULL OR (CASE WHEN k.kind='base' THEN w.retry_at ELSE r.run_after END)<=clock_timestamp())
 AND (NOT $5 OR (dirty_count>=5 AND coalesce(last_compressed_at,'-infinity')<=now()-interval '2 hours')
 OR (compressed=generation AND last_compressed_at>=now()-interval '10 minutes')
 OR (compressed<>generation AND NOT EXISTS(SELECT FROM user_persona_nav n WHERE n.source_id=w.source_id AND n.scope_key=w.scope_key)))
		AND NOT EXISTS(SELECT FROM user_memories m LEFT JOIN qq_relations r ON r.source_id=m.source_id AND r.actor_id=m.subject
		  WHERE m.source_id=w.source_id AND m.scope_key=w.scope_key AND m.active AND m.external_allowed AND m.visibility<>'BOT_PUBLIC'
		  AND (coalesce(r.score,0)<60 OR EXISTS(SELECT FROM qq_group_activity g WHERE g.thread_id=m.thread_id AND g.score<0)))
		ORDER BY w.updated_at,w.scope_key,k.kind DESC FOR UPDATE OF w SKIP LOCKED LIMIT 1
	), claimed AS (UPDATE memory_watermarks w SET lease_until=clock_timestamp()+interval '6 minutes',fence=fence+1
		FROM pick p WHERE w.source_id=p.source_id AND w.scope_key=p.scope_key
		RETURNING w.scope_key,w.generation,w.fence,p.kind,p.retry_key,p.revision,p.failures,w.compressed=w.generation)
	SELECT * FROM claimed`,
		s.SourceID, j.space, s.Memory.Raptor && j.space != "", s.Memory.Graph && j.space != "", daytime).
		Scan(&j.scope, &j.generation, &j.fence, &j.kind, &j.retryKey, &j.revision, &j.failures, &j.compressed)
	if errors.Is(err, pgx.ErrNoRows) {
		return waitRSI(progress), nil
	}
	if err != nil {
		return waitRSI(progress), err
	}
	name := "scheduler.memory_night"
	if daytime {
		name = "scheduler.memory_day"
	}
	ctx, span := telemetry.Root(ctx, name, "memory", attribute.String("operation", "memory."+j.kind))
	defer func() { telemetry.End(span, batchErr, "memory_batch_failed") }()
	work, stop := context.WithTimeout(ctx, 5*time.Minute)
	defer stop()
	if s.Memory.CheckModel != nil {
		err = s.Memory.CheckModel(work, j.kind)
	}
	if err == nil {
		err = s.buildMemory(work, now, j)
	}
	if err != nil {
		slog.WarnContext(ctx, "夜间记忆整理失败", "kind", j.kind, "reason", model.Code(err))
		release, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		deferred, releaseErr := s.deferMemoryJob(release, s.Pool, j, err)
		if releaseErr != nil {
			slog.WarnContext(release, "记忆整理租约释放失败", "kind", j.kind, "fence", j.fence, "code", "memory_release_failed", "error", releaseErr)
			return waitRSI(false), errors.Join(err, releaseErr)
		}
		return waitRSI(progress || deferred), err
	}
	slog.InfoContext(ctx, "夜间记忆整理完成", "scope", j.scope, "kind", j.kind, "generation", j.generation)
	return waitRSI(true), nil
}

func memoryRetryDelay(failures int, cause error) time.Duration {
	delays := [...]time.Duration{2, 5, 15, 30}
	var provider retriever.ProviderError
	if model.Code(cause) == "provider_unavailable" || errors.As(cause, &provider) && provider.Status >= 500 {
		delays = [...]time.Duration{10, 15, 30, 30}
	}
	return delays[min(failures, len(delays)-1)] * time.Minute
}

// Release and record the retry atomically. A superseded worker may release its
// own lease but must never delay a newer generation or replace its retry.
func (s *QQStore) deferMemoryJob(ctx context.Context, q taskQuery, j memoryJob, cause error) (bool, error) {
	var deferred bool
	err := q.QueryRow(ctx, `WITH released AS (
		UPDATE memory_watermarks SET lease_until=NULL,updated_at=now(),
			retry_at=CASE WHEN generation=$4 THEN now()+make_interval(secs=>$5) ELSE '-infinity' END
		WHERE source_id=$1 AND scope_key=$2 AND fence=$3 RETURNING generation,retry_at
	), retry AS (
		INSERT INTO jobs(kind,owner_kind,owner_id,status,run_after,attempt,max_attempts,fence,dedup_key,memory_key)
		SELECT 'memory_'||$6,'source',$1,'queued',retry_at,$7,4,$3,$8,$9 FROM released WHERE generation=$4
		ON CONFLICT(dedup_key) DO UPDATE SET run_after=excluded.run_after,attempt=excluded.attempt,
			fence=excluded.fence,memory_key=excluded.memory_key
		RETURNING id
	) SELECT EXISTS(SELECT FROM retry)`, s.SourceID, j.scope, j.fence, j.generation, memoryRetryDelay(j.failures, cause).Seconds(),
		j.kind, min(j.failures+1, 4), j.retryKey, j.revision).Scan(&deferred)
	return deferred, err
}

func (s *QQStore) memoryJobActive(ctx context.Context, q taskQuery, j memoryJob) bool {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS(SELECT FROM memory_watermarks w
		WHERE w.source_id=$1 AND scope_key=$2 AND generation=$3 AND fence=$4 AND lease_until>clock_timestamp()
		AND NOT EXISTS(SELECT FROM user_memories m LEFT JOIN qq_relations r ON r.source_id=m.source_id AND r.actor_id=m.subject
			WHERE m.source_id=w.source_id AND m.scope_key=w.scope_key AND m.active AND m.external_allowed AND m.visibility<>'BOT_PUBLIC'
			AND (coalesce(r.score,0)<60 OR EXISTS(SELECT FROM qq_group_activity g WHERE g.thread_id=m.thread_id AND g.score<0))))`,
		s.SourceID, j.scope, j.generation, j.fence).Scan(&ok)
	return err == nil && ok
}

func (s *QQStore) buildMemory(ctx context.Context, now time.Time, j memoryJob) error {
	active := func(ctx context.Context) bool { return s.memoryJobActive(ctx, s.Pool, j) }
	analyze := func(ctx context.Context, kind, input string) (string, error) {
		if !active(ctx) {
			return "", context.Canceled
		}
		return s.Memory.Transform(ctx, kind, input, active)
	}
	embed := func(ctx context.Context, texts []string) ([][]float32, error) {
		if !active(ctx) {
			return nil, context.Canceled
		}
		call, stop := context.WithTimeout(ctx, 8*time.Second)
		defer stop()
		return s.Memory.Encoder.Embed(call, texts)
	}
	var items []compression.Item
	var reviewed []int64
	var discarded []int64
	var leaves, nodes []compression.Node
	var nav compression.Node
	var edges []compression.Edge
	var err error
	var vectorErr error
	fallback := false
	if j.kind == "base" {
		items, err = s.scopeItems(ctx, j, now)
		if err == nil {
			for _, item := range items {
				reviewed = append(reviewed, item.ID)
			}
			items, discarded = compression.Select(items, now)
			if s.Memory.Encoder == nil {
				fallback = true
			} else {
				vectorErr = fillEmbeddings(ctx, items, embed)
				if vectorErr != nil {
					if ctx.Err() != nil || !active(ctx) {
						return context.Canceled
					}
					if j.compressed {
						// This generation already has navigation. Retry only the
						// missing vectors without republishing the same L3 product.
						return vectorErr
					}
					fallback = true
				}
			}
			if fallback {
				slog.WarnContext(ctx, "向量模型不可用，本次记忆整理跳过聚类并直接刷新 L3 画像")
				j.space = ""
				var recent []compression.Item
				recent, err = s.navigationItems(ctx, j, now, discarded)
				if err == nil && len(recent) > 0 {
					var input []compression.Node
					for _, i := range recent {
						input = append(input, compression.Node{Body: i.Key + "：" + i.Body, Evidence: []int64{i.ID}, Topics: []string{i.Topic}})
					}
					nav, err = compression.Navigation(ctx, input, analyze)
				}
			}
		}
		if err == nil && !fallback {
			leaves, err = compression.Leaves(ctx, items, analyze)
		}
		if err == nil && !fallback {
			var previous []compression.Node
			previous, err = s.untouchedSummaries(ctx, j, reviewed, 16-len(leaves))
			if err == nil && len(leaves)+len(previous) > 0 {
				nav, err = compression.Navigation(ctx, append(previous, leaves...), analyze)
			}
		}
	} else {
		leaves, err = s.scopeSummaries(ctx, j)
		if err == nil && j.kind == "tree" {
			nodes, err = compression.Tree(ctx, leaves, analyze, embed)
		}
		if err == nil && j.kind == "graph" {
			edges, err = compression.Graph(ctx, leaves, analyze)
		}
	}
	if err != nil {
		return err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if !s.memoryJobActive(ctx, tx, j) {
		return context.Canceled
	}
	var generation int64
	err = tx.QueryRow(ctx, `SELECT generation FROM memory_watermarks WHERE source_id=$1 AND scope_key=$2 AND fence=$3 AND lease_until>clock_timestamp() FOR UPDATE`,
		s.SourceID, j.scope, j.fence).Scan(&generation)
	if err != nil {
		return err
	}
	if generation != j.generation {
		return context.Canceled
	}
	switch j.kind {
	case "base":
		var merged []int64
		for _, leaf := range leaves {
			merged = append(merged, leaf.Evidence...)
		}
		// Publish the products, archive their originals and release quota in one transaction.
		if _, err = tx.Exec(ctx, `UPDATE user_memories SET trajectory_state='consolidated',review_after=$4 WHERE source_id=$1 AND scope_key=$2 AND id=ANY($3::bigint[])`, s.SourceID, j.scope, merged, now.AddDate(0, 0, 7)); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `WITH cold AS (UPDATE user_memories SET trajectory_state='cold'
			WHERE source_id=$1 AND scope_key=$2 AND id=ANY($3::bigint[]) RETURNING id)
			DELETE FROM memory_embeddings v USING cold WHERE v.memory_id=cold.id`, s.SourceID, j.scope, discarded); err != nil {
			return err
		}
		// Rebuild only clusters touched by this batch. A remaining member of a
		// replaced cluster will be selected again until it has a current summary.
		if _, err = tx.Exec(ctx, `DELETE FROM topic_summaries d WHERE source_id=$1 AND scope_key=$2
			AND (evidence && coalesce($3::bigint[],'{}') OR NOT (`+nightSummaryAllowed+`))`, s.SourceID, j.scope, func() []int64 {
			if fallback {
				return nil
			}
			return reviewed
		}()); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE topic_summaries SET generation=$3 WHERE source_id=$1 AND scope_key=$2 AND generation<>$3`, s.SourceID, j.scope, generation); err != nil {
			return err
		}
		for _, t := range []string{"user_persona_nav", "raptor_summary_nodes", "memory_graph_edges"} {
			if _, err = tx.Exec(ctx, "DELETE FROM "+t+" WHERE source_id=$1 AND scope_key=$2", s.SourceID, j.scope); err != nil {
				return err
			}
		}
		for _, i := range items {
			if fallback {
				break
			}
			if _, err = tx.Exec(ctx, `INSERT INTO memory_embeddings(memory_id,revision,space,embedding) VALUES($1,$2,$3,$4) ON CONFLICT(memory_id) DO UPDATE
				SET revision=excluded.revision,space=excluded.space,embedding=excluded.embedding`, i.ID, i.Revision, j.space, i.Vector); err != nil {
				return err
			}
		}
		for _, n := range leaves {
			if _, err = tx.Exec(ctx, `INSERT INTO topic_summaries
				SELECT $1,$2,$3,coalesce(max(cluster),0)+1,$4,$5,coalesce($6::text[]::uuid[],'{}') FROM topic_summaries WHERE source_id=$1 AND scope_key=$2`, s.SourceID, j.scope, generation, n.Body, n.Evidence, n.Topics); err != nil {
				return err
			}
		}
		if nav.Body != "" {
			if _, err = tx.Exec(ctx, `INSERT INTO user_persona_nav VALUES($1,$2,$3,$4,$5)`, s.SourceID, j.scope, generation, nav.Body, nav.Evidence); err != nil {
				return err
			}
		}
	case "tree":
		if _, err = tx.Exec(ctx, `DELETE FROM raptor_summary_nodes WHERE source_id=$1 AND scope_key=$2`, s.SourceID, j.scope); err != nil {
			return err
		}
		for _, n := range nodes {
			if _, err = tx.Exec(ctx, `INSERT INTO raptor_summary_nodes(source_id,scope_key,generation,node,parent,level,body,embedding,evidence) VALUES($1,$2,$3,$4,nullif($5::int,0),$6,$7,$8,$9)`, s.SourceID, j.scope, generation, n.ID, n.Parent, n.Level, n.Body, n.Vector, n.Evidence); err != nil {
				return err
			}
		}
	case "graph":
		if _, err = tx.Exec(ctx, `DELETE FROM memory_graph_edges WHERE source_id=$1 AND scope_key=$2`, s.SourceID, j.scope); err != nil {
			return err
		}
		for _, e := range edges {
			if _, err = tx.Exec(ctx, `INSERT INTO memory_graph_edges VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(source_id,scope_key,head,relation,tail) DO NOTHING`, s.SourceID, j.scope, generation, e.Head, e.Relation, e.Tail, e.Evidence); err != nil {
				return err
			}
		}
	}
	if j.kind == "base" {
		if _, err = tx.Exec(ctx, `UPDATE memory_watermarks SET dirty_count=0,last_compressed_at=now() WHERE source_id=$1 AND scope_key=$2`, s.SourceID, j.scope); err != nil {
			return err
		}
	}
	update := map[string]string{"base": `compressed=generation,raptor=0,graph=0,vector_space=$3,
		next_review_at=CASE WHEN EXISTS(SELECT 1 ` + pendingNightFacts + `) THEN $4 ELSE coalesce(
			(SELECT min(m.review_after) FROM user_memories m WHERE ` + nightEligible + `), 'infinity') END`, "tree": "raptor=generation", "graph": "graph=generation"}[j.kind]
	if j.kind == "base" && fallback {
		update = "compressed=generation,raptor=0,graph=0,vector_space=$3,next_review_at=$4"
	}
	args := []any{s.SourceID, j.scope}
	if j.kind == "base" {
		reviewAt := now
		if fallback {
			reviewAt = now.AddDate(0, 0, 7)
		}
		args = append(args, j.space, reviewAt)
	}
	if _, err = tx.Exec(ctx, "UPDATE memory_watermarks SET "+update+",lease_until=NULL,updated_at=now(),retry_at='-infinity' WHERE source_id=$1 AND scope_key=$2", args...); err != nil {
		return err
	}
	if vectorErr != nil {
		if _, err = s.deferMemoryJob(ctx, tx, j, vectorErr); err != nil {
			return err
		}
	} else if _, err = tx.Exec(ctx, `DELETE FROM jobs WHERE dedup_key=$1`, j.retryKey); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

const nightEligible = `m.source_id=$1 AND m.scope_key=$2 AND m.active AND m.external_allowed
		AND m.trajectory_state IS DISTINCT FROM 'cold'
		AND ` + admittedMemoryFact + ` AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=m.source_event_id)`

const nightSummaryAllowed = `d.evidence <@ ARRAY(SELECT m.id FROM user_memories m WHERE ` + nightEligible + `)`

const pendingNightFacts = `FROM memory_fact_contents m
		LEFT JOIN qq_topic_members tm ON tm.event_id=m.source_event_id
		LEFT JOIN memory_embeddings v ON v.memory_id=m.id AND v.revision=m.revision AND v.space=$3
		WHERE ` + nightEligible + ` AND (m.trajectory_state IS DISTINCT FROM 'consolidated' OR m.review_after<=$4
		OR v.memory_id IS NULL OR NOT EXISTS(SELECT FROM topic_summaries d WHERE d.source_id=$1 AND d.scope_key=$2 AND m.id=ANY(d.evidence)))`

func (s *QQStore) scopeItems(ctx context.Context, j memoryJob, now time.Time) ([]compression.Item, error) {
	rows, err := s.Pool.Query(ctx, `SELECT m.id,m.revision,m.hits,m.fact_key,m.full_body,coalesce(tm.topic_id::text,''),m.valid_from,v.embedding,coalesce(m.trajectory_state,''),m.memory_type,m.note_format `+
		pendingNightFacts+` ORDER BY m.review_after,m.id LIMIT 80`, s.SourceID, j.scope, j.space, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []compression.Item
	for rows.Next() {
		var i compression.Item
		if err = rows.Scan(&i.ID, &i.Revision, &i.Hits, &i.Key, &i.Body, &i.Topic, &i.Created, &i.Vector, &i.TrajectoryState, &i.Kind, &i.Format); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func (s *QQStore) untouchedSummaries(ctx context.Context, j memoryJob, reviewed []int64, limit int) ([]compression.Node, error) {
	rows, err := s.Pool.Query(ctx, `SELECT body,evidence FROM topic_summaries d WHERE source_id=$1 AND scope_key=$2
		AND NOT (evidence && coalesce($3::bigint[],'{}')) AND `+nightSummaryAllowed+` ORDER BY cluster DESC LIMIT $4`,
		s.SourceID, j.scope, reviewed, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var nodes []compression.Node
	for rows.Next() {
		var n compression.Node
		if err = rows.Scan(&n.Body, &n.Evidence); err != nil {
			return nil, err
		}
		nodes = append(nodes, n)
	}
	return nodes, rows.Err()
}
func fillEmbeddings(ctx context.Context, items []compression.Item, embed compression.Embed) error {
	var pending []int
	for idx, i := range items {
		if len(i.Vector) == 0 {
			pending = append(pending, idx)
		}
	}
	for start := 0; start < len(pending); start += 16 {
		batch := pending[start:min(start+16, len(pending))]
		var texts []string
		for _, idx := range batch {
			texts = append(texts, items[idx].Key+"："+items[idx].Body)
		}
		v, err := embed(ctx, texts)
		if err != nil {
			return err
		}
		if len(v) != len(batch) {
			return retriever.ErrProvider
		}
		for i, idx := range batch {
			items[idx].Vector = v[i]
		}
	}
	var dim int
	for _, i := range items {
		if dim == 0 {
			dim = len(i.Vector)
		}
		if len(i.Vector) != dim || !retriever.ValidVector(i.Vector) {
			return retriever.ErrProvider
		}
	}
	return nil
}
func (s *QQStore) scopeSummaries(ctx context.Context, j memoryJob) ([]compression.Node, error) {
	rows, err := s.Pool.Query(ctx, `SELECT row_number() OVER (ORDER BY cluster),body,evidence FROM topic_summaries WHERE source_id=$1 AND scope_key=$2 AND generation=$3 ORDER BY cluster`, s.SourceID, j.scope, j.generation)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []compression.Node
	for rows.Next() {
		var n compression.Node
		if err = rows.Scan(&n.ID, &n.Body, &n.Evidence); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *QQStore) stageTrajectories(ctx context.Context, now time.Time) (bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	// Admission is immutable; group silence, score loss and forgotten inputs are checked again here.
	rows, err := tx.Query(ctx, `SELECT e.id::text,e.thread_id::text,e.actor_id,t.kind,e.seq,e.memory_order,q.text_body,e.received_at
		FROM events e JOIN qq_messages q ON q.event_id=e.id JOIN threads t ON t.id=e.thread_id
		WHERE e.source_id=$1 AND NOT q.night_staged AND NOT q.anonymous AND NOT e.qq_observed AND NOT e.chat_pending
		AND e.received_at<$2 AND q.text_body<>'' AND `+eligibleMemoryEvent+`
		AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id)
		AND EXISTS(SELECT FROM memory_processed p WHERE p.event_id=e.id)
		AND NOT EXISTS(SELECT FROM jobs j WHERE j.kind='a5_extract' AND j.owner_id=e.id AND j.status IN ('queued','running'))
		ORDER BY e.memory_order LIMIT 24 FOR UPDATE OF q SKIP LOCKED`, s.SourceID, now.Add(-12*time.Hour))
	if err != nil {
		return false, err
	}
	type entry struct {
		event, body string
		a           AccessScope
		seq, order  int64
		created     time.Time
	}
	var batch []entry
	for rows.Next() {
		v := entry{a: AccessScope{Source: s.SourceID}}
		if err = rows.Scan(&v.event, &v.a.Thread, &v.a.Actor, &v.a.Kind, &v.seq, &v.order, &v.body, &v.created); err != nil {
			rows.Close()
			return false, err
		}
		batch = append(batch, v)
	}
	rows.Close()
	if rows.Err() != nil {
		return false, rows.Err()
	}
	var watermark int64
	for _, v := range batch {
		_, known := memory.NaturalNote(v.body, v.event)
		if !known {
			// An extraction decision, including a skip, also applies to nightly L1 writes.
			if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM memory_evidence WHERE event_id=$1)
				OR EXISTS(SELECT FROM jobs WHERE owner_id=$1 AND kind='a5_extract')`, v.event).Scan(&known); err != nil {
				return false, err
			}
		}
		_, command := memory.Parse(v.body)
		if !known && !command && !memory.Greeting(v.body) && len([]rune(v.body)) >= 12 && !strings.ContainsAny(v.body, "？?") &&
			compression.Salience(v.body, 0, now.Sub(v.created), 1) >= .4 {
			var permitted bool
			key := "对话片段·" + strconv.FormatInt(v.seq, 10)
			err = tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM user_memories WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND active AND external_allowed AND coalesce(trajectory_state,'candidate')='candidate')<80
				AND NOT EXISTS(SELECT FROM memory_suppressions WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND fact_key=$4 AND restriction='forget')`,
				s.SourceID, v.a.Thread, v.a.Actor, key).Scan(&permitted)
			if err != nil {
				return false, err
			}
			if permitted {
				n := memory.Note{Key: key, Body: memory.Bound(v.body, 1000), Format: "enhanced_note", Kind: "episodic", FromTrajectory: true}
				visibility := "PRIVATE"
				if v.a.Kind == "group" {
					visibility = "GROUP_ONLY"
				}
				if err = insertNote(ctx, tx, v.a, visibility, n, v.event); err != nil {
					return false, err
				}
			}
		}
		if _, err = tx.Exec(ctx, `UPDATE qq_messages SET night_staged=true WHERE event_id=$1`, v.event); err != nil {
			return false, err
		}
		watermark = max(watermark, v.order)
	}
	var archived int64
	err = tx.QueryRow(ctx, `WITH picked AS (
		SELECT q.event_id,q.text_body,q.segments,e.memory_order FROM qq_messages q JOIN events e ON e.id=q.event_id
		WHERE e.source_id=$1 AND (q.night_staged OR (e.qq_observed AND NOT e.chat_pending AND e.received_at<$2)) AND (q.text_body<>'' OR q.segments<>'[]') AND `+eligibleMemoryEvent+`
		AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id)
		AND NOT EXISTS(SELECT FROM user_memories m JOIN memory_watermarks w USING(source_id,scope_key)
			WHERE m.source_event_id=q.event_id AND m.active AND m.external_allowed AND w.compressed<>w.generation)
		ORDER BY e.memory_order LIMIT 48 FOR UPDATE OF q SKIP LOCKED
	), saved AS (INSERT INTO conversation_messages_cold(event_id,text_body,segments) SELECT event_id,text_body,segments FROM picked
		ON CONFLICT DO NOTHING RETURNING event_id), cleared AS (
		UPDATE qq_messages q SET text_body='',segments='[]' FROM saved WHERE q.event_id=saved.event_id RETURNING q.event_id)
		SELECT coalesce(max(p.memory_order),0) FROM picked p JOIN cleared c USING(event_id)`, s.SourceID, now.Add(-12*time.Hour)).Scan(&archived)
	if err != nil {
		return false, err
	}
	replyTag, err := tx.Exec(ctx, `WITH picked AS (
		SELECT a.id,e.id AS event_id,o.payload->'message' AS segments FROM outbox o JOIN actions a ON a.id=o.action_id
		LEFT JOIN turns tr ON tr.id=a.turn_id LEFT JOIN tickets k ON k.id=a.ticket_id
		JOIN events e ON e.id=coalesce(tr.input_event_id,k.origin_event_id) JOIN conversation_messages_cold c ON c.event_id=e.id
		WHERE e.source_id=$1 AND o.status='confirmed' AND o.payload ? 'message' AND `+eligibleMemoryEvent+`
		AND (tr.id IS NOT NULL OR k.workflow='chat.lookup.v1')
		AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id)
		AND NOT EXISTS(SELECT FROM events part JOIN qq_messages part_q ON part_q.event_id=part.id
			WHERE part.thread_id=e.thread_id AND part.seq BETWEEN e.seq AND tr.input_watermark AND (
			NOT part_q.memory_eligible OR EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=part.id)
			OR NOT EXISTS(SELECT FROM qq_relations r WHERE r.source_id=part.source_id AND r.actor_id=part.actor_id AND r.score>=60)))
		ORDER BY e.memory_order LIMIT 48 FOR UPDATE OF o SKIP LOCKED
	), saved AS (INSERT INTO conversation_replies_cold(action_id,event_id,segments) SELECT id,event_id,segments FROM picked ON CONFLICT DO NOTHING RETURNING action_id)
		UPDATE outbox o SET payload=o.payload-'message' FROM saved WHERE o.action_id=saved.action_id`, s.SourceID)
	if err != nil {
		return false, err
	}
	// Ineligible historical conversations have only a temporary hot payload.
	tag, err := tx.Exec(ctx, `WITH expired AS (
		SELECT q.event_id FROM qq_messages q JOIN events e ON e.id=q.event_id WHERE e.source_id=$1 AND NOT q.memory_eligible
		AND NOT e.chat_pending AND e.received_at<$2 AND (q.text_body<>'' OR q.segments<>'[]') ORDER BY e.memory_order LIMIT 48 FOR UPDATE OF q SKIP LOCKED)
		UPDATE qq_messages q SET text_body='',segments='[]' FROM expired WHERE expired.event_id=q.event_id`, s.SourceID, now.Add(-14*24*time.Hour))
	if err != nil {
		return false, err
	}
	expiredReplies, err := tx.Exec(ctx, `WITH picked AS (
		SELECT o.action_id FROM outbox o JOIN actions a ON a.id=o.action_id LEFT JOIN turns tr ON tr.id=a.turn_id
		LEFT JOIN tickets k ON k.id=a.ticket_id JOIN events e ON e.id=coalesce(tr.input_event_id,k.origin_event_id)
		JOIN qq_messages q ON q.event_id=e.id WHERE e.source_id=$1 AND e.received_at<$2 AND NOT q.memory_eligible
		AND (tr.id IS NOT NULL OR k.workflow='chat.lookup.v1') AND o.status='confirmed' AND o.payload ? 'message'
		ORDER BY e.memory_order LIMIT 48 FOR UPDATE OF o SKIP LOCKED)
		UPDATE outbox o SET payload=o.payload-'message' FROM picked WHERE o.action_id=picked.action_id`, s.SourceID, now.Add(-14*24*time.Hour))
	if err != nil {
		return false, err
	}
	if watermark > 0 || archived > 0 {
		_, err = tx.Exec(ctx, `INSERT INTO memory_night_runs VALUES($1,$2,$3) ON CONFLICT(source_id) DO UPDATE SET
			event_cursor=greatest(memory_night_runs.event_cursor,excluded.event_cursor),archive_cursor=greatest(memory_night_runs.archive_cursor,excluded.archive_cursor)`, s.SourceID, watermark, archived)
		if err != nil {
			return false, err
		}
	}
	return len(batch) > 0 || archived > 0 || replyTag.RowsAffected() > 0 || expiredReplies.RowsAffected() > 0 || tag.RowsAffected() > 0, tx.Commit(ctx)
}

// Keep navigation independent of vector availability, with the same SQL admission and scope.
func (s *QQStore) navigationItems(ctx context.Context, j memoryJob, now time.Time, discarded []int64) ([]compression.Item, error) {
	rows, err := s.Pool.Query(ctx, `SELECT m.id,m.fact_key,m.full_body,m.valid_from,m.hits,coalesce(tm.topic_id::text,''),coalesce(m.trajectory_state,''),m.memory_type,m.note_format
  FROM memory_fact_contents m LEFT JOIN qq_topic_members tm ON tm.event_id=m.source_event_id
  WHERE `+nightEligible+` AND NOT(m.id=ANY(coalesce($3::bigint[],'{}'))) ORDER BY m.valid_from DESC,m.id DESC LIMIT 80`, s.SourceID, j.scope, discarded)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []compression.Item
	for rows.Next() {
		var i compression.Item
		if err = rows.Scan(&i.ID, &i.Key, &i.Body, &i.Created, &i.Hits, &i.Topic, &i.TrajectoryState, &i.Kind, &i.Format); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	items = slices.DeleteFunc(items, func(i compression.Item) bool { return compression.ActivePreferences(i.Key+"："+i.Body) == "" })
	kept, _ := compression.Select(items, now)
	kept = kept[:min(20, len(kept))]
	slices.SortStableFunc(kept, func(a, b compression.Item) int {
		if v := strings.Compare(a.Topic, b.Topic); v != 0 {
			return v
		}
		return a.Created.Compare(b.Created)
	})
	return kept, nil
}
