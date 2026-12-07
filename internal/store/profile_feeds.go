package store

import (
	"context"
	"encoding/json"
	mathrand "math/rand/v2"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/memory"
	"lunarvow/internal/napcat"
	"lunarvow/internal/worker/profile"
)

type SeenQzoneFeed struct {
	AffinityScore int       `json:"affinity_score"`
	Target        string    `json:"target_uin"`
	TID           string    `json:"tid"`
	Content       string    `json:"content_excerpt"`
	Abstime       int64     `json:"abstime"`
	ImagesCount   int       `json:"images_count"`
	SeenAt        time.Time `json:"seen_at"`
}

func (s *QQStore) RecentQzoneFeeds(ctx context.Context) ([]SeenQzoneFeed, error) {
	rows, e := s.Pool.Query(ctx, `SELECT r.score,q.target_uin,q.tid,q.content_excerpt,q.abstime,q.images_count,q.seen_at FROM qzone_seen q JOIN qq_relations r ON r.source_id=q.source_id AND r.actor_id=q.target_uin WHERE q.source_id=$1 AND r.score>=60 ORDER BY q.seen_at DESC LIMIT 30`, s.SourceID)
	if e != nil {
		return nil, e
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[SeenQzoneFeed])
}
func (s *QQStore) RecentQzoneFeed(ctx context.Context, target, tid string) (f napcat.QzoneFeed, ok bool, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT target_uin,tid,content_excerpt,abstime,images FROM qzone_seen q WHERE source_id=$1 AND ($2='' OR target_uin=$2) AND ($3='' OR tid=$3) AND EXISTS(SELECT FROM qq_relations r WHERE r.source_id=q.source_id AND r.actor_id=q.target_uin AND r.score>=60) ORDER BY seen_at DESC LIMIT 1`, s.SourceID, target, tid).Scan(&f.Uin, &f.TID, &f.Content, &f.Abstime, &f.Images)
	if err == pgx.ErrNoRows {
		return f, false, nil
	}
	return f, err == nil, err
}
func mustJSONImages(images []string) []byte {
	if images == nil {
		images = []string{}
	}
	b, _ := json.Marshal(images)
	return b
}

func validQzoneFollowup(a profile.Action, now time.Time) bool {
	f := a.DMFollowup
	return f != nil && f.Trigger && strings.TrimSpace(f.Topic) != "" && strings.TrimSpace(f.Summary) != "" &&
		len([]rune(f.Topic)) <= 120 && len([]rune(f.Summary)) <= 500 && !memory.HardSensitive(f.Topic+" "+f.Summary) &&
		a.FeedTime > 0 && now.Unix() >= a.FeedTime && now.Unix()-a.FeedTime <= 86400 && a.RefTID != "" && a.TargetUin != ""
}
func (s *QQStore) saveQzoneFollowup(ctx context.Context, tx pgx.Tx, a profile.Action, now time.Time) error {
	if !validQzoneFollowup(a, now) {
		return nil
	}
	// Share the same per-friend lock as conversation followups for atomic topic deduplication.
	if _, e := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,709))`, s.SourceID+":"+a.TargetUin); e != nil {
		return e
	}
	due := now.Add(time.Duration(120+mathrand.IntN(481)) * time.Second)
	if a.Origin == "admin" && a.Mode == "ai" {
		due = now
	}
	_, e := tx.Exec(ctx, `INSERT INTO proactive_followups(source_id,actor_id,source_kind,topic,context_summary,due_after,expires_at,ref_tid)
 SELECT $1,$2,'qzone_feed',$3,$4,$5,$6,$7 WHERE (SELECT browse_enabled FROM profile_config)
 AND (SELECT enabled FROM proactive_dm_config) AND EXISTS(SELECT FROM qq_dm_mode WHERE source_id=$1 AND enabled)
 AND EXISTS(SELECT FROM qq_relations WHERE source_id=$1 AND actor_id=$2 AND score>=60 AND NOT proactive_optout)
 AND NOT EXISTS(SELECT FROM proactive_followups WHERE source_id=$1 AND actor_id=$2 AND topic=$3 AND created_at>$8::timestamptz-interval '48 hours' AND state<>'cancelled') ON CONFLICT DO NOTHING`, s.SourceID, a.TargetUin, a.DMFollowup.Topic, a.DMFollowup.Summary, due, now.Add(12*time.Hour), a.RefTID, now)
	return e
}

func (s *QQStore) ProfileFamiliarFriends(ctx context.Context, limit int) ([]string, error) {
	rows, e := s.Pool.Query(ctx, `SELECT actor_id FROM qq_relations WHERE source_id=$1 AND score>=60 ORDER BY last_interaction_at DESC NULLS LAST,score DESC,actor_id LIMIT $2`, s.SourceID, limit)
	if e != nil {
		return nil, e
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
