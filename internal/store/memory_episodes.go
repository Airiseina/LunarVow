package store

import (
	"context"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"
	"lunarvow/internal/telemetry"
	"math"
	"sort"
	"strings"
	"time"

	"lunarvow/internal/memory"
	"lunarvow/internal/memory/retriever"
)

type Episode struct {
	ID           int64   `json:"id"`
	Summary      string  `json:"summary"`
	Label        string  `json:"label"`
	Score        float64 `json:"score"`
	Similarity   float64 `json:"similarity"`
	CrossGroup   bool    `json:"cross_group"`
	Participant  bool    `json:"participant"`
	FilterReason string  `json:"filter_reason,omitempty"`
	ended        time.Time
	topic        string
	vector       []float32
}

// Used for both production and the sandbox. Cross-group material can never
// include private conversations, hidden events, or either low-affinity group.
const permittedEpisodes = `SELECT p.id,p.summary,p.ended_at,coalesce(p.topic_id::text,''),p.embedding,
 p.thread_id<>$2,p.participant_ids @> ARRAY[$3]::text[]` + permittedEpisodeScope + ` ORDER BY p.ended_at DESC LIMIT 128`
const permittedEpisodeScope = ` FROM memory_episodes p
 WHERE p.source_id=$1 AND EXISTS(SELECT FROM qq_relations r WHERE r.source_id=$1 AND r.actor_id=$3 AND r.score>=60)
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=ANY(p.source_event_ids))
 AND NOT EXISTS(SELECT FROM events e JOIN qq_messages q ON q.event_id=e.id LEFT JOIN qq_relations r ON r.source_id=e.source_id AND r.actor_id=e.actor_id
  WHERE e.id=ANY(p.source_event_ids) AND (q.anonymous OR NOT q.memory_eligible OR coalesce(r.score,0)<60))
 AND (($4='dm' AND p.subject=$3 AND p.thread_id=$2)
 OR ($4='group' AND p.visibility='GROUP_ONLY' AND p.visibility_level='chat_shareable'
 AND EXISTS(SELECT FROM qq_group_activity g WHERE g.thread_id=$2 AND g.score>=60)
 AND EXISTS(SELECT FROM qq_group_activity g WHERE g.thread_id=p.thread_id AND g.score>=60)))`

func (s *QQStore) recallEpisodes(ctx context.Context, a AccessScope, query string, vector []float32, diagnostic ...*RecallDiagnostic) ([]Episode, error) {
	rows, err := s.Pool.Query(ctx, permittedEpisodes, a.Source, a.Thread, a.Actor, a.Kind)
	if err != nil {
		return nil, err
	}
	var all []Episode
	var docs []memory.Fact
	for rows.Next() {
		var p Episode
		if err = rows.Scan(&p.ID, &p.Summary, &p.ended, &p.topic, &p.vector, &p.CrossGroup, &p.Participant); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, p)
		docs = append(docs, memory.Fact{ID: p.ID, Body: p.Summary})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if len(all) > 0 && len(vector) == 0 && s.Memory.Encoder != nil {
		call, stop := context.WithTimeout(ctx, 8*time.Second)
		semanticQuery := query
		if a.current != "" {
			semanticQuery = a.current
		}
		v, e := s.Memory.Encoder.Embed(call, []string{semanticQuery})
		stop()
		if e == nil && len(v) == 1 {
			vector = v[0]
		}
	}
	scores := map[int64]float64{}
	for _, v := range retriever.KeywordScores(query, docs) {
		scores[v.ID] = v.Score / (1 + v.Score)
	}
	for i := range all {
		p := &all[i]
		lex := scores[p.ID]
		sim := retriever.Cosine(vector, p.vector)
		p.Similarity = lex
		if sim >= 0 {
			p.Similarity = max(lex, sim)
		}
		p.Score = .55*p.Similarity + .25*math.Exp(-max(0, time.Since(p.ended).Hours())/(14*24))
		if p.Participant {
			p.Score += .20
		}
	}
	eligible := make([]Episode, 0, len(all))
	for _, p := range all {
		if episodeAllowed(a, query, p.ended, p.Summary, retriever.Cosine(vector, p.vector)) {
			eligible = append(eligible, p)
		}
	}
	selected := selectEpisodes(eligible)
	if len(diagnostic) > 0 && diagnostic[0] != nil {
		used := map[int64]bool{}
		for _, p := range selected {
			used[p.ID] = true
		}
		for i := range all {
			p := &all[i]
			if used[p.ID] {
				continue
			}
			threshold := .35
			if p.CrossGroup {
				threshold = .58
				if p.Participant {
					threshold = .40
				}
			}
			if p.Similarity < threshold {
				p.FilterReason = "语义相关性低于门槛"
			} else {
				p.FilterReason = "同群优先 / 跨群与本轮配额"
			}
		}
		diagnostic[0].L0Candidates = all
	}
	return selected, nil
}
func selectEpisodes(all []Episode) []Episode {
	sort.SliceStable(all, func(i, j int) bool {
		a, b := all[i], all[j]
		if a.CrossGroup != b.CrossGroup {
			return !a.CrossGroup
		}
		if a.CrossGroup && a.Participant != b.Participant {
			return a.Participant
		}
		return a.Score > b.Score
	})
	var selected []Episode
	cross := 0
	for _, p := range all {
		threshold := .35
		p.Label = "[之前的同会话情景]"
		if p.CrossGroup {
			threshold = .58
			p.Label = "[之前在别的群听人聊过类似话题（当前发言人未参与）]"
			if p.Participant {
				threshold = .40
				p.Label = "[之前和你在别的群聊过]"
			}
			if cross >= 1 {
				continue
			}
		}
		if p.Similarity < threshold {
			continue
		}
		if p.CrossGroup {
			cross++
		}
		selected = append(selected, p)
		if len(selected) == 3 {
			break
		}
	}
	return selected
}

// Package one quiet or sufficiently active topic. Model and vector calls occur
// after reading rows and before the short, revalidated publish statement.
func (s *QQStore) RunEpisodeBatch(ctx context.Context) (advanced bool, batchErr error) {
	if s.Memory.Resolve != nil {
		services, err := s.Memory.Resolve(ctx)
		if err != nil {
			return false, err
		}
		copy := *s
		copy.Memory = services
		return copy.RunEpisodeBatch(ctx)
	}
	if s.Memory.Transform == nil {
		return false, nil
	}
	var topic, thread, kind, subject string
	err := s.Pool.QueryRow(ctx, `SELECT c.topic_id::text,c.thread_id::text,t.kind,coalesce(min(c.actor_id) FILTER(WHERE c.role='user'),'') FROM conversation_messages c JOIN threads t ON t.id=c.thread_id
 JOIN events e ON e.id=c.event_id JOIN qq_messages q ON q.event_id=e.id
 WHERE c.source_id=$1 AND c.topic_id IS NOT NULL AND c.memory_eligible AND NOT q.anonymous AND `+eligibleMemoryEvent+`
 AND (t.kind='dm' OR EXISTS(SELECT FROM qq_group_activity g WHERE g.thread_id=t.id AND g.score>=60))
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=c.event_id)
 AND NOT EXISTS(SELECT FROM memory_episodes p WHERE p.source_id=$1 AND c.event_id=ANY(p.source_event_ids))
 GROUP BY c.topic_id,c.thread_id,t.kind HAVING (count(*)>=8 OR (count(*)>=2 AND max(c.received_at)<now()-interval '10 minutes')) AND count(*) FILTER(WHERE c.role='user')>0
 ORDER BY min(c.received_at) LIMIT 1`, s.SourceID).Scan(&topic, &thread, &kind, &subject)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	rows, err := s.Pool.Query(ctx, `SELECT c.event_id::text,c.actor_id,c.role,c.text_body,c.received_at FROM conversation_messages c JOIN events e ON e.id=c.event_id JOIN qq_messages q ON q.event_id=e.id
 WHERE c.source_id=$1 AND c.thread_id=$2 AND c.topic_id=$3 AND c.memory_eligible AND NOT q.anonymous AND `+eligibleMemoryEvent+`
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=c.event_id)
 AND NOT EXISTS(SELECT FROM memory_episodes p WHERE p.source_id=$1 AND c.event_id=ANY(p.source_event_ids)) ORDER BY c.seq,c.role DESC LIMIT 32`, s.SourceID, thread, topic)
	if err != nil {
		return false, err
	}
	ids, participants, lines := []string{}, []string{}, []string{}
	seen, actors := map[string]bool{}, map[string]bool{}
	var started, ended time.Time
	for rows.Next() {
		var id, actor, role, body string
		var at time.Time
		if err = rows.Scan(&id, &actor, &role, &body, &at); err != nil {
			rows.Close()
			return false, err
		}
		if started.IsZero() {
			started = at
		}
		ended = at
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
		if role == "user" && !actors[actor] {
			participants = append(participants, actor)
			actors[actor] = true
		}
		lines = append(lines, role+" "+actor+": "+memory.Bound(body, 600))
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(ids) == 0 {
		return false, err
	}
	ctx, span := telemetry.Root(ctx, "scheduler.memory_episodes", "memory", attribute.String("thread_id", thread), attribute.StringSlice("event_ids", ids))
	defer func() { telemetry.End(span, batchErr, "episode_batch_failed") }()
	active := func(c context.Context) bool {
		var ok bool
		_ = s.Pool.QueryRow(c, `SELECT NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=ANY($1::uuid[])) AND ($2::text<>'group' OR EXISTS(SELECT FROM qq_group_activity g WHERE g.thread_id=$3 AND g.score>=60)) AND NOT EXISTS(SELECT FROM events e WHERE e.id=ANY($1::uuid[]) AND NOT (`+eligibleMemoryEvent+`))`, ids, kind, thread).Scan(&ok)
		return ok
	}
	summary, err := s.Memory.Transform(ctx, "summary", fmt.Sprintf("情景时间 %s 至 %s。概括参与者和话题，不包含群号或群名，不编造归属。\n%s", started.In(beijing).Format("2006-01-02 15:04"), ended.In(beijing).Format("2006-01-02 15:04"), strings.Join(lines, "\n")), active)
	if err != nil {
		return false, err
	}
	summary = memory.Bound(summary, 1800)
	if strings.TrimSpace(summary) == "" {
		return false, nil
	}
	var vector []float32
	if s.Memory.Encoder != nil {
		call, stop := context.WithTimeout(ctx, 8*time.Second)
		v, e := s.Memory.Encoder.Embed(call, []string{summary})
		stop()
		if e == nil && len(v) == 1 && retriever.ValidVector(v[0]) {
			vector = v[0]
		}
	}
	if !active(ctx) {
		return false, context.Canceled
	}
	visibility, level := "PRIVATE", "private_only"
	if kind == "group" {
		visibility, level = "GROUP_ONLY", "chat_shareable"
	}
	tag, err := s.Pool.Exec(ctx, `INSERT INTO memory_episodes(source_id,thread_id,topic_id,subject,visibility,visibility_level,participant_ids,started_at,ended_at,summary,search_text,embedding,source_event_ids)
 SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$10,$11,$12 WHERE NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=ANY($12::uuid[]))
 AND ($5::text<>'GROUP_ONLY' OR EXISTS(SELECT FROM qq_group_activity g WHERE g.thread_id=$2 AND g.score>=60))
 AND NOT EXISTS(SELECT FROM events e WHERE e.id=ANY($12::uuid[]) AND NOT (`+eligibleMemoryEvent+`))
 AND NOT EXISTS(SELECT FROM memory_episodes p WHERE p.source_id=$1 AND p.source_event_ids && $12::uuid[])`, s.SourceID, thread, topic, subject, visibility, level, participants, started, ended, summary, vector, ids)
	return err == nil && tag.RowsAffected() > 0, err
}

func explicitRecall(q string) bool {
	return hasPhrase(q, "上次", "之前", "前面", "当时", "那次", "还记得", "原话", "那时候", "那天")
}
func episodeAllowed(a AccessScope, query string, at time.Time, body string, sim float64) bool {
	if time.Since(at) <= 48*time.Hour {
		return true
	}
	if a.opener {
		return false
	}
	current := a.current
	if current == "" && a.Event == "" {
		current = query
	}
	if explicitRecall(current) || current != "" && sim >= .62 {
		return true
	}
	hits := retriever.KeywordScores(current, []memory.Fact{{Body: body}})
	return len(hits) > 0 && hits[0].Score >= 1.5
}
