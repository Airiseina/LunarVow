package store

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5"
	"lunarvow/internal/memory"
	"lunarvow/internal/memory/retriever"
	"math/rand/v2"
	"sort"
	"strings"
	"time"
)

func (s ExternalPlugins) scheduleFeedEvents(ctx context.Context, tx pgx.Tx, f LifeFeed, r LifeFeedResult) error {
	if !f.TriggerEvent || r.InterestScore < 8 || len(r.Tags) == 0 || memory.HardSensitive(r.Summary) {
		return nil
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,739))`, s.SourceID); err != nil {
		return err
	}
	var dailyLimit int
	if err := tx.QueryRow(ctx, `SELECT external_event_daily_limit FROM life_feed_config`).Scan(&dailyLimit); err != nil {
		return err
	}
	if dailyLimit <= 0 {
		return nil
	}
	now := time.Now()
	day := dayStart(now)
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM bot_schedules WHERE source_id=$1 AND kind='external_event' AND created_at>=$2 AND created_at<$3`, s.SourceID, day, day.AddDate(0, 0, 1)).Scan(&count); err != nil {
		return err
	}
	if count >= dailyLimit {
		return nil
	}
	// Local BM25 sees only shareable, admitted memories of familiar friends. No remote vectors or private text.
	rows, err := tx.Query(ctx, `SELECT m.id,m.subject,m.fact_key,m.full_body FROM memory_fact_contents m JOIN qq_relations r ON r.source_id=m.source_id AND r.actor_id=m.subject WHERE m.source_id=$1 AND m.active AND m.visibility_level='chat_shareable' AND r.score>=60 AND NOT r.proactive_optout AND NOT r.proactive_suspended AND `+admittedMemoryFact, s.SourceID)
	if err != nil {
		return err
	}
	var facts []memory.Fact
	actors := map[int64]string{}
	for rows.Next() {
		var v memory.Fact
		var actor string
		if err = rows.Scan(&v.ID, &actor, &v.Key, &v.Body); err != nil {
			rows.Close()
			return err
		}
		facts = append(facts, v)
		actors[v.ID] = actor
	}
	rows.Close()
	if rows.Err() != nil {
		return rows.Err()
	}
	type target struct{ kind, id string }
	targets := []target{}
	seen := map[string]bool{}
	scores := retriever.KeywordScores(strings.Join(r.Tags, " "), facts)
	sort.SliceStable(scores, func(i, j int) bool { return scores[i].Score > scores[j].Score })
	for _, hit := range scores {
		if hit.Score <= 0 || seen[actors[hit.ID]] {
			continue
		}
		actor := actors[hit.ID]
		seen[actor] = true
		targets = append(targets, target{"dm", actor})
		if len(targets) == 3 {
			break
		}
	}

	groups, err := feedGroupCandidates(ctx, tx, s.SourceID, f.ID)
	if err != nil {
		return err
	}
	for _, g := range rankFeedGroups(strings.Join(r.Tags, " ")+" "+r.Summary, groups) {
		targets = append(targets, target{"group", g.ID})
	}

	for _, t := range targets {
		if count >= dailyLimit {
			break
		}
		key := fmt.Sprintf("external:%s:%s:%s", day.Format("2006-01-02"), t.kind, t.id)
		visibility := "private_only"
		if t.kind == "group" {
			visibility = "chat_shareable"
		}
		tag, e := tx.Exec(ctx, `INSERT INTO bot_schedules(source_id,kind,target_kind,target_id,created_by,fire_at,expires_at,context_summary,visibility_level,feed_id,dedup_key) VALUES($1,'external_event',$2,$3,'plugin',$4,$5,$6,$7,$8,$9) ON CONFLICT(source_id,dedup_key) DO NOTHING`, s.SourceID, t.kind, t.id, now.Add(time.Duration(120+rand.IntN(1081))*time.Second), now.Add(24*time.Hour), string([]rune(r.Summary)[:min(300, len([]rune(r.Summary)))]), visibility, f.ID, key)
		if e != nil {
			return e
		}
		count += int(tag.RowsAffected())
	}
	return nil
}

type feedGroup struct {
	ID, Text  string
	Affinity  int
	Relevance float64
}

// SQL removes private, anonymous, blocked and previously delivered material before BM25.
func feedGroupCandidates(ctx context.Context, tx pgx.Tx, source string, feedID int64) ([]feedGroup, error) {
	rows, err := tx.Query(ctx, `SELECT t.group_id,g.score,coalesce((
 SELECT string_agg(body,' ') FROM (
 SELECT left(coalesce(c.text_body,q.text_body),500) body FROM events e JOIN qq_messages q ON q.event_id=e.id LEFT JOIN conversation_messages_cold c ON c.event_id=e.id
 WHERE e.source_id=$1 AND e.thread_id=t.id AND e.received_at>=now()-interval '48 hours' AND NOT q.anonymous
 AND NOT EXISTS(SELECT FROM qq_relations r WHERE r.source_id=e.source_id AND r.actor_id=e.actor_id AND r.score<0)
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id) ORDER BY e.seq DESC LIMIT 50
 ) recent),'')||' '||coalesce((SELECT string_agg(body,' ') FROM (
 SELECT left(m.fact_key||' '||m.full_body,500) body FROM memory_fact_contents m
 WHERE m.source_id=$1 AND m.thread_id=t.id AND m.active AND m.external_allowed AND m.visibility_level='chat_shareable'
 AND m.visibility='GROUP_ONLY' AND `+admittedMemoryFact+`
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=m.source_event_id)
 AND EXISTS(SELECT FROM qq_relations r WHERE r.source_id=m.source_id AND r.actor_id=m.subject AND r.score>=60)
 ORDER BY m.valid_from DESC LIMIT 10) topics),'')
 FROM threads t JOIN qq_group_activity g ON g.thread_id=t.id JOIN sources s ON s.id=$1 AND t.logical_key='qq:'||s.account_id||':group:'||t.group_id
 WHERE g.score>=60 AND NOT g.proactive_optout AND coalesce(g.muted_until<=now(),true)
 AND EXISTS(SELECT FROM events e JOIN qq_messages q ON q.event_id=e.id WHERE e.source_id=$1 AND e.thread_id=t.id AND e.received_at>=now()-interval '48 hours' AND NOT q.anonymous
 AND NOT EXISTS(SELECT FROM qq_relations r WHERE r.source_id=e.source_id AND r.actor_id=e.actor_id AND r.score<0))
 AND NOT EXISTS(SELECT FROM bot_feed_deliveries d WHERE d.source_id=$1 AND d.feed_id=$2 AND d.target_id=t.group_id AND d.channel_kind IN ('group_open','external_event')) ORDER BY t.id`, source, feedID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var groups []feedGroup
	for rows.Next() {
		var g feedGroup
		if err = rows.Scan(&g.ID, &g.Affinity, &g.Text); err != nil {
			return nil, err
		}
		groups = append(groups, g)
	}
	return groups, rows.Err()
}
func rankFeedGroups(query string, groups []feedGroup) []feedGroup {
	groups = append([]feedGroup(nil), groups...)
	for i := range groups {
		groups[i].Relevance = 0
	}
	facts := make([]memory.Fact, len(groups))
	for i, g := range groups {
		facts[i] = memory.Fact{ID: int64(i + 1), Body: g.Text}
	}
	for _, hit := range retriever.KeywordScores(query, facts) {
		groups[hit.ID-1].Relevance = hit.Score
	}
	sort.SliceStable(groups, func(i, j int) bool {
		if groups[i].Relevance != groups[j].Relevance {
			return groups[i].Relevance > groups[j].Relevance
		}
		return groups[i].Affinity > groups[j].Affinity
	})
	if len(groups) > 0 && groups[0].Relevance > 0 {
		n := 0
		for n < len(groups) && groups[n].Relevance > 0 {
			n++
		}
		groups = groups[:n]
	}
	return groups[:min(2, len(groups))]
}
