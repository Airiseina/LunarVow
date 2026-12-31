package store

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5"
	"lunarvow/internal/memory"
	"lunarvow/internal/memory/compression"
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
	var available bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM bot_life_feeds f WHERE f.source_id=$1 AND f.id=$2 AND `+availableFeed+`)`, s.SourceID, f.ID).Scan(&available); err != nil {
		return err
	}
	if !available || count >= dailyLimit {
		return nil
	}
	// Local BM25 sees only shareable, admitted memories of familiar friends. No remote vectors or private text.
	rows, err := tx.Query(ctx, `SELECT m.subject,r.score,m.fact_key,m.full_body FROM memory_fact_contents m JOIN qq_relations r ON r.source_id=m.source_id AND r.actor_id=m.subject WHERE m.source_id=$1 AND m.active AND m.external_allowed AND m.visibility_level='chat_shareable' AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=m.source_event_id) AND r.score>=60 AND NOT r.proactive_optout AND NOT r.proactive_suspended AND `+admittedMemoryFact, s.SourceID)
	if err != nil {
		return err
	}
	var candidates []feedGroup
	for rows.Next() {
		var g feedGroup
		var key, body string
		if err = rows.Scan(&g.ID, &g.Affinity, &key, &body); err != nil {
			rows.Close()
			return err
		}
		g.Kind = "dm"
		g.Text = key + "：" + body
		candidates = append(candidates, g)
	}
	rows.Close()
	if rows.Err() != nil {
		return rows.Err()
	}
	groups, err := feedGroupCandidates(ctx, tx, s.SourceID, f.ID)
	if err != nil {
		return err
	}
	// Use one BM25 corpus so DM and group scores are comparable.
	for _, t := range rankFeedGroups(strings.Join(r.Tags, " "), append(candidates, groups...)) {
		key := fmt.Sprintf("external:%s:%s:%s", day.Format("2006-01-02"), t.Kind, t.ID)
		visibility := "private_only"
		if t.Kind == "group" {
			visibility = "chat_shareable"
		}
		var owner string
		e := tx.QueryRow(ctx, `INSERT INTO bot_schedules(source_id,kind,target_kind,target_id,created_by,fire_at,expires_at,context_summary,visibility_level,feed_id,dedup_key) VALUES($1,'external_event',$2,$3,'plugin',$4,$5,$6,$7,$8,$9) ON CONFLICT(source_id,dedup_key) DO NOTHING RETURNING id::text`, s.SourceID, t.Kind, t.ID, now.Add(time.Duration(120+rand.IntN(1081))*time.Second), now.Add(24*time.Hour), string([]rune(r.Summary)[:min(300, len([]rune(r.Summary)))]), visibility, f.ID, key).Scan(&owner)
		if e == pgx.ErrNoRows {
			continue
		}
		if e != nil {
			return e
		}
		ok, e := claimFeed(ctx, tx, s.SourceID, f.ID, "schedule", owner)
		if e != nil {
			return e
		}
		if !ok {
			_, e = tx.Exec(ctx, "DELETE FROM bot_schedules WHERE id=$1::text::bigint", owner)
		}
		return e
	}
	return nil
}

type feedGroup struct {
	ID, Text, Kind string
	Affinity       int
	Relevance      float64
}

// SQL removes private, anonymous, blocked and previously delivered material before BM25.
func feedGroupCandidates(ctx context.Context, tx pgx.Tx, source string, feedID int64) ([]feedGroup, error) {
	rows, err := tx.Query(ctx, `SELECT t.group_id,g.score,coalesce((
 SELECT string_agg(body,E'\n') FROM (
 SELECT left(coalesce(c.text_body,q.text_body),500) body FROM events e JOIN qq_messages q ON q.event_id=e.id LEFT JOIN conversation_messages_cold c ON c.event_id=e.id
 WHERE e.source_id=$1 AND e.thread_id=t.id AND e.received_at>=now()-interval '48 hours' AND NOT q.anonymous
 AND NOT EXISTS(SELECT FROM qq_relations r WHERE r.source_id=e.source_id AND r.actor_id=e.actor_id AND r.score<0)
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id) ORDER BY e.seq DESC LIMIT 50
 ) recent),'')||E'\n'||coalesce((SELECT string_agg(body,E'\n') FROM (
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
 AND EXISTS(SELECT FROM bot_life_feeds f WHERE f.source_id=$1 AND f.id=$2 AND `+availableFeed+`) ORDER BY t.id`, source, feedID)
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
		g.Kind = "group"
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
		facts[i] = memory.Fact{ID: int64(i + 1), Body: compression.ActivePreferences(g.Text)}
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
	n := 0
	for n < len(groups) && groups[n].Relevance > 0 {
		n++
	}
	return groups[:n]
}

func feedDedupKey(feedID int64, bvid, aid, canonicalURL string) string {
	switch {
	case bvid != "":
		return "bvid:" + bvid
	case aid != "":
		return "aid:" + aid
	case canonicalURL != "":
		return "url:" + canonicalURL
	default:
		return fmt.Sprintf("feed:%d", feedID)
	}
}

// Also cover legacy deliveries and schedules written independently of the claim path.
const availableFeed = ` NOT EXISTS(SELECT FROM bot_feed_claims c WHERE c.source_id=f.source_id AND c.feed_key=bot_feed_key(f))
 AND NOT EXISTS(SELECT FROM bot_life_feeds x WHERE x.source_id=f.source_id AND bot_feed_key(x)=bot_feed_key(f)
 AND (EXISTS(SELECT FROM bot_feed_deliveries d WHERE d.source_id=x.source_id AND d.feed_id=x.id)
 OR EXISTS(SELECT FROM bot_schedules b WHERE b.source_id=x.source_id AND b.feed_id=x.id AND b.state IN ('pending','firing','fired'))))`

func claimFeed(ctx context.Context, tx pgx.Tx, source string, id int64, kind, owner string) (bool, error) {
	var bvid, aid, canonical string
	err := tx.QueryRow(ctx, `SELECT video_bvid,video_aid,canonical_url FROM bot_life_feeds WHERE source_id=$1 AND id=$2`, source, id).Scan(&bvid, &aid, &canonical)
	if err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO bot_feed_claims(source_id,feed_key,feed_id,owner_kind,owner_id) VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, source, feedDedupKey(id, bvid, aid, canonical), id, kind, owner)
	return tag.RowsAffected() == 1, err
}
