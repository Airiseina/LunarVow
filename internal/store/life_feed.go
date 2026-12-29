package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/memory"
)

type LifeFeed struct {
	VideoBVID         string          `json:"video_bvid,omitempty"`
	VideoAID          string          `json:"video_aid,omitempty"`
	ID                int64           `json:"id"`
	SourceID          string          `json:"source_id"`
	Origin            string          `json:"origin"`
	PluginID          *string         `json:"plugin_id"`
	IdempotencyKey    string          `json:"idempotency_key"`
	Kind              string          `json:"kind"`
	Title             string          `json:"title"`
	URL               string          `json:"url"`
	Text              string          `json:"text"`
	Meta              json.RawMessage `json:"meta"`
	Images            []string        `json:"images"`
	TriggerEvent      bool            `json:"trigger_event"`
	OccurredAt        *time.Time      `json:"occurred_at"`
	State             string          `json:"state"`
	Attempts          int             `json:"attempts"`
	LeaseUntil        *time.Time      `json:"lease_until"`
	InterestScore     *int            `json:"interest_score"`
	Summary           string          `json:"summary"`
	Impression        string          `json:"impression"`
	Tags              []string        `json:"tags"`
	PromotedMemoryID  *int64          `json:"promoted_memory_id"`
	PromotedLibraryAt *time.Time      `json:"promoted_library_at"`
	CreatedAt         time.Time       `json:"created_at"`
	SummarizedAt      *time.Time      `json:"summarized_at"`
}
type LifeFeedConfig struct {
	Enabled                 bool `json:"enabled"`
	PromoteThreshold        int  `json:"promote_threshold"`
	HourlySummaryLimit      int  `json:"hourly_summary_limit"`
	RawRetentionDays        int  `json:"raw_retention_days"`
	ChatContextLimit        int  `json:"chat_context_limit"`
	ProfileContextLimit     int  `json:"profile_context_limit"`
	ExternalEventDailyLimit int  `json:"external_event_daily_limit"`
}
type LifeFeedResult struct {
	InterestScore int      `json:"interest_score"`
	Summary       string   `json:"summary"`
	Impression    string   `json:"impression"`
	Tags          []string `json:"tags"`
	MemoryWorthy  bool     `json:"memory_worthy"`
	MemoryKey     string   `json:"memory_key"`
	MemoryBody    string   `json:"memory_body"`
	MemoryType    string   `json:"memory_type"`
}

const feedColumns = `id,source_id::text,origin,plugin_id,idempotency_key,kind,title,url,raw_text,raw_meta,images,trigger_event,occurred_at,state,attempts,lease_until,interest_score,summary,impression,tags,promoted_memory_id,promoted_library_at,created_at,summarized_at,video_bvid,video_aid`

func scanFeed(row pgx.Row) (f LifeFeed, err error) {
	err = row.Scan(&f.ID, &f.SourceID, &f.Origin, &f.PluginID, &f.IdempotencyKey, &f.Kind, &f.Title, &f.URL, &f.Text, &f.Meta, &f.Images, &f.TriggerEvent, &f.OccurredAt, &f.State, &f.Attempts, &f.LeaseUntil, &f.InterestScore, &f.Summary, &f.Impression, &f.Tags, &f.PromotedMemoryID, &f.PromotedLibraryAt, &f.CreatedAt, &f.SummarizedAt, &f.VideoBVID, &f.VideoAID)
	return
}
func (s ExternalPlugins) LifeConfig(ctx context.Context) (c LifeFeedConfig, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT enabled,promote_threshold,hourly_summary_limit,raw_retention_days,chat_context_limit,profile_context_limit,external_event_daily_limit FROM life_feed_config`).Scan(&c.Enabled, &c.PromoteThreshold, &c.HourlySummaryLimit, &c.RawRetentionDays, &c.ChatContextLimit, &c.ProfileContextLimit, &c.ExternalEventDailyLimit)
	return
}
func (s ExternalPlugins) SaveLifeConfig(ctx context.Context, c LifeFeedConfig) error {
	if c.PromoteThreshold < 1 || c.PromoteThreshold > 10 || c.HourlySummaryLimit < 1 || c.RawRetentionDays < 1 || c.ChatContextLimit < 0 || c.ChatContextLimit > 20 || c.ProfileContextLimit < 0 || c.ProfileContextLimit > 20 || c.ExternalEventDailyLimit < 0 || c.ExternalEventDailyLimit > 50 {
		return InputError("见闻配置范围无效")
	}
	_, err := s.Pool.Exec(ctx, `UPDATE life_feed_config SET enabled=$1,promote_threshold=$2,hourly_summary_limit=$3,raw_retention_days=$4,chat_context_limit=$5,profile_context_limit=$6,external_event_daily_limit=$7`, c.Enabled, c.PromoteThreshold, c.HourlySummaryLimit, c.RawRetentionDays, c.ChatContextLimit, c.ProfileContextLimit, c.ExternalEventDailyLimit)
	return err
}
func (s ExternalPlugins) AddLifeFeed(ctx context.Context, id string, f LifeFeed) (int64, bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback(ctx)
	var allowed bool
	if err = tx.QueryRow(ctx, `SELECT p.enabled AND c.enabled FROM external_plugins p CROSS JOIN life_feed_config c WHERE p.plugin_id=$1 FOR SHARE OF p,c`, id).Scan(&allowed); err != nil {
		return 0, false, err
	}
	if !allowed {
		return 0, false, ErrPluginDisabled
	}
	var fid int64
	err = tx.QueryRow(ctx, `INSERT INTO bot_life_feeds(source_id,origin,plugin_id,idempotency_key,kind,title,url,raw_text,raw_meta,images,trigger_event,occurred_at,canonical_url) VALUES($1,'plugin',$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) ON CONFLICT DO NOTHING RETURNING id`, s.SourceID, id, f.IdempotencyKey, f.Kind, f.Title, f.URL, f.Text, f.Meta, f.Images, f.TriggerEvent, f.OccurredAt, CanonicalFeedURL(f.URL)).Scan(&fid)
	duplicate := errors.Is(err, pgx.ErrNoRows)
	if duplicate {
		err = tx.QueryRow(ctx, `SELECT id FROM bot_life_feeds WHERE source_id=$1 AND ((plugin_id=$2 AND origin='plugin' AND idempotency_key=$3) OR (canonical_url=$4 AND $4<>'')) ORDER BY id LIMIT 1`, s.SourceID, id, f.IdempotencyKey, CanonicalFeedURL(f.URL)).Scan(&fid)
	}
	if err != nil {
		return 0, false, err
	}
	return fid, duplicate, tx.Commit(ctx)
}
func (s ExternalPlugins) LifeFeeds(ctx context.Context) ([]LifeFeed, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+feedColumns+` FROM bot_life_feeds WHERE source_id=$1 ORDER BY id DESC LIMIT 100`, s.SourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LifeFeed{}
	for rows.Next() {
		f, e := scanFeed(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
func (s ExternalPlugins) LifeFeed(ctx context.Context, id int64) (LifeFeed, error) {
	return scanFeed(s.Pool.QueryRow(ctx, `SELECT `+feedColumns+` FROM bot_life_feeds WHERE source_id=$1 AND id=$2`, s.SourceID, id))
}
func (s ExternalPlugins) LifeFeedAction(ctx context.Context, id int64, action string) error {
	state := "discarded"
	if action == "retry" {
		state = "pending"
	} else if action != "discard" {
		return InputError("未知见闻操作")
	}
	tag, err := s.Pool.Exec(ctx, `UPDATE bot_life_feeds SET state=$3,attempts=0,lease_until=NULL WHERE source_id=$1 AND id=$2 AND state<>'summarizing'`, s.SourceID, id, state)
	if err == nil && tag.RowsAffected() == 0 {
		return InputError("见闻不存在或正在总结")
	}
	return err
}
func (s ExternalPlugins) ClaimLifeFeed(ctx context.Context) (LifeFeed, bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return LifeFeed{}, false, err
	}
	defer tx.Rollback(ctx)
	var enabled bool
	var limit, count int
	if err = tx.QueryRow(ctx, `SELECT enabled,hourly_summary_limit,CASE WHEN summary_hour=date_trunc('hour',now()) THEN summary_count ELSE 0 END FROM life_feed_config FOR UPDATE`).Scan(&enabled, &limit, &count); err != nil {
		return LifeFeed{}, false, err
	}
	recovered, err := tx.Exec(ctx, `UPDATE bot_life_feeds SET state=CASE WHEN attempts>=3 THEN 'failed' ELSE 'pending' END,lease_until=NULL WHERE state='summarizing' AND lease_until<=now()`)
	if err != nil {
		return LifeFeed{}, false, err
	}
	noWork := func() (LifeFeed, bool, error) {
		if recovered.RowsAffected() > 0 {
			return LifeFeed{}, false, tx.Commit(ctx)
		}
		return LifeFeed{}, false, nil
	}
	if !enabled || count >= limit {
		return noWork()
	}
	f, err := scanFeed(tx.QueryRow(ctx, `SELECT `+feedColumns+` FROM bot_life_feeds WHERE source_id=$1 AND state='pending'
		AND (lease_until IS NULL OR lease_until<=now()) ORDER BY id FOR UPDATE SKIP LOCKED LIMIT 1`, s.SourceID))
	if errors.Is(err, pgx.ErrNoRows) {
		return noWork()
	}
	if err != nil {
		return f, false, err
	}
	if err = tx.QueryRow(ctx, `UPDATE bot_life_feeds SET state='summarizing',lease_until=now()+interval '3 minutes',attempts=attempts+1
		WHERE id=$1 RETURNING state,lease_until,attempts`, f.ID).Scan(&f.State, &f.LeaseUntil, &f.Attempts); err != nil {
		return f, false, err
	}
	if _, err = tx.Exec(ctx, `UPDATE life_feed_config SET summary_hour=date_trunc('hour',now()),summary_count=$1`, count+1); err != nil {
		return f, false, err
	}
	return f, true, tx.Commit(ctx)
}
func (s ExternalPlugins) RecentSelfTitles(ctx context.Context) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT fact_key FROM user_memories WHERE source_id=$1 AND subject='bot_self' AND active ORDER BY id DESC LIMIT 10`, s.SourceID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
func (s ExternalPlugins) FinishLifeFeed(ctx context.Context, f LifeFeed, r LifeFeedResult, callErr error) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var attempts int
	err = tx.QueryRow(ctx, `SELECT attempts FROM bot_life_feeds WHERE source_id=$1 AND id=$2 AND state='summarizing'
		AND lease_until>now() AND ($3::timestamptz IS NULL OR lease_until=$3) FOR UPDATE`, s.SourceID, f.ID, f.LeaseUntil).Scan(&attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if attempts != f.Attempts {
		return nil
	}
	if callErr != nil {
		// A pending row uses lease_until as the earliest retry time across all consumers.
		_, err = tx.Exec(ctx, `UPDATE bot_life_feeds SET state=CASE WHEN attempts>=3 THEN 'failed' ELSE 'pending' END,
			lease_until=CASE attempts WHEN 1 THEN now()+interval '2 minutes' WHEN 2 THEN now()+interval '10 minutes' END
			WHERE id=$1`, f.ID)
		if err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	var threshold int
	if err = tx.QueryRow(ctx, `SELECT promote_threshold FROM life_feed_config`).Scan(&threshold); err != nil {
		return err
	}
	var mid *int64
	if r.MemoryWorthy && r.InterestScore >= 4 && r.InterestScore >= threshold && strings.TrimSpace(r.MemoryBody) != "" && memory.Normalize(r.MemoryKey) != "" {
		keyRunes := []rune(memory.Normalize(r.MemoryKey))
		key := string(keyRunes[:min(50, len(keyRunes))])
		body := strings.TrimSpace(r.MemoryBody)
		if len(body) > 1200 {
			body = body[:1200]
			for !utf8.ValidString(body) {
				body = body[:len(body)-1]
			}
		}
		if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, s.SourceID+"/bot_self/"+key); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE user_memories SET active=false,valid_to=now() WHERE source_id=$1 AND subject='bot_self' AND fact_key=$2 AND active`, s.SourceID, key); err != nil {
			return err
		}
		kind := r.MemoryType
		if kind != "episodic" && kind != "procedural" {
			kind = "semantic"
		}
		var id int64
		err = tx.QueryRow(ctx, `INSERT INTO user_memories(source_id,subject,fact_key,body,visibility,visibility_level,thread_id,admin_curated,external_allowed,source_event_id,revision,memory_type) VALUES($1,'bot_self',$2,$3,'BOT_PUBLIC','chat_shareable',NULL,false,true,NULL,nextval('memory_version_seq'),$4) RETURNING id`, s.SourceID, key, body, kind).Scan(&id)
		if err != nil {
			return err
		}
		mid = &id
	}
	state := "ready"
	if r.InterestScore < 4 {
		state = "discarded"
	}
	if r.Tags == nil {
		r.Tags = []string{}
	}
	_, err = tx.Exec(ctx, `UPDATE bot_life_feeds SET state=$2,interest_score=$3,summary=$4,impression=$5,tags=$6,promoted_memory_id=coalesce($7,promoted_memory_id),summarized_at=now(),lease_until=NULL WHERE id=$1`, f.ID, state, r.InterestScore, r.Summary, r.Impression, r.Tags, mid)
	if err != nil {
		return err
	}
	if err = s.scheduleFeedEvents(ctx, tx, f, r); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if state == "ready" {
		(&QQStore{Pool: s.Pool, SourceID: s.SourceID}).NudgeMood(ctx, 0.06, 0.04, 0.02, "刚刷到点新鲜事")
	}
	return nil
}
func (s ExternalPlugins) CleanupLifeFeeds(ctx context.Context) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var due bool
	err = tx.QueryRow(ctx, `SELECT cleaned_at IS NULL OR cleaned_at<now()-interval '1 day' FROM life_feed_config FOR UPDATE`).Scan(&due)
	if err != nil || !due {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE bot_life_feeds SET raw_text='',raw_meta='{}' FROM life_feed_config c WHERE state IN ('ready','discarded') AND created_at<now()-make_interval(days=>c.raw_retention_days)`); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE life_feed_config SET cleaned_at=now()`); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
