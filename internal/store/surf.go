package store

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"lunarvow/internal/memory"
	"lunarvow/internal/task"
	"math/rand/v2"
	"strings"
	"time"
)

// Negative slots belong to explicit tests; normal daily appointments stay intact.
func (s *QQStore) ClaimManualSurf(ctx context.Context, now time.Time) (int, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,740))`, s.SourceID); err != nil {
		return 0, err
	}
	var slot int
	err = tx.QueryRow(ctx, `INSERT INTO bot_surf_runs(source_id,day,slot,fire_at,state)
 SELECT $1,$2,least(coalesce(min(slot),0),0)-1,$3,'running' FROM bot_surf_runs WHERE source_id=$1 AND day=$2 RETURNING slot`, s.SourceID, dayStart(now).Format("2006-01-02"), now).Scan(&slot)
	if err != nil {
		return 0, err
	}
	return slot, tx.Commit(ctx)
}

func (s *QQStore) ClaimSurf(ctx context.Context, now time.Time) (int, bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback(ctx)
	c, err := readScheduleConfig(ctx, tx)
	if err != nil || !c.SurfEnabled {
		return 0, false, err
	}
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,740))`, s.SourceID); err != nil {
		return 0, false, err
	}
	window := DMConfig{ActiveStartHour: c.SurfWindowStart, ActiveEndHour: c.SurfWindowEnd}
	day := dayStart(now)
	// Persist random appointments over the whole local day, including crossing-midnight windows.
	minutes := []int{}
	for minute := 0; minute < 1440; minute++ {
		if _, inside := window.window(day.Add(time.Duration(minute) * time.Minute)); inside {
			minutes = append(minutes, minute)
		}
	}
	for i := 0; i < c.SurfRunsPerDay; i++ {
		at := day.Add(time.Duration(minutes[rand.IntN(len(minutes))])*time.Minute + time.Duration(rand.IntN(60))*time.Second)
		if _, err = tx.Exec(ctx, `INSERT INTO bot_surf_runs(source_id,day,slot,fire_at) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, s.SourceID, day.Format("2006-01-02"), i, at); err != nil {
			return 0, false, err
		}
	}
	if _, inside := window.window(now); !inside {
		return 0, false, tx.Commit(ctx)
	}
	var slot int
	err = tx.QueryRow(ctx, `WITH pick AS(SELECT slot FROM bot_surf_runs WHERE source_id=$1 AND day=$2 AND slot<$4 AND state='pending' AND fire_at<=$3 ORDER BY fire_at LIMIT 1 FOR UPDATE SKIP LOCKED) UPDATE bot_surf_runs r SET state='running' FROM pick p WHERE r.source_id=$1 AND r.day=$2 AND r.slot=p.slot RETURNING r.slot`, s.SourceID, day.Format("2006-01-02"), now, c.SurfRunsPerDay).Scan(&slot)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, tx.Commit(ctx)
	}
	if err != nil {
		return 0, false, err
	}
	return slot, true, tx.Commit(ctx)
}
func (s *QQStore) SurfTags(ctx context.Context) (task.SurfContext, error) {
	cfg, err := s.ScheduleConfig(ctx)
	if err != nil {
		return task.SurfContext{}, err
	}
	c := task.SurfContext{Mode: cfg.SurfInterestMode, Exclude: cfg.SurfExcludeTopics}
	rows, err := s.Pool.Query(ctx, `SELECT tag FROM (SELECT tags FROM bot_life_feeds WHERE source_id=$1 ORDER BY created_at DESC,id DESC LIMIT 10) f CROSS JOIN LATERAL unnest(tags) tag`, s.SourceID)
	if err != nil {
		return c, err
	}
	c.RecentTags, err = pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return c, err
	}
	c.Interests = rotateSurfInterests(cfg.SurfInterests, c.RecentTags)
	if c.Mode == "persona_auto" {
		c.Interests = nil
	}
	return c, nil
}
func (s *QQStore) FinishSurf(ctx context.Context, now time.Time, slot int, hits []task.Hit, failed bool) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	for _, h := range hits {
		key := fmt.Sprintf("surf:%s:%d:%x", dayStart(now).Format("2006-01-02"), slot, sha256.Sum256([]byte(h.URL)))
		if _, err = tx.Exec(ctx, `INSERT INTO bot_life_feeds(source_id,origin,idempotency_key,kind,title,url,raw_text,images,occurred_at,canonical_url) VALUES($1,'surf',$2,'article',$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING`, s.SourceID, key, h.Title, h.URL, memory.Bound(h.Snippet, 16384), surfImages(h.Images), h.PublishedAt, CanonicalFeedURL(h.URL)); err != nil {
			return err
		}
	}
	state := "done"
	if failed {
		state = "failed"
	}
	_, err = tx.Exec(ctx, `UPDATE bot_surf_runs SET state=$4 WHERE source_id=$1 AND day=$2 AND slot=$3 AND state='running'`, s.SourceID, dayStart(now).Format("2006-01-02"), slot, state)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func surfImages(images []string) []byte {
	if images == nil {
		images = []string{}
	}
	b, _ := json.Marshal(images[:min(6, len(images))])
	return b
}

// Prefer unexplored interests, but shuffle within each group so every configured topic can rotate in.
func rotateSurfInterests(interests, recent []string) []string {
	fresh, repeated := []string{}, []string{}
	for _, interest := range interests {
		needle := strings.ToLower(interest)
		found := false
		for _, tag := range recent {
			tag = strings.ToLower(tag)
			if needle != "" && tag != "" && (strings.Contains(needle, tag) || strings.Contains(tag, needle)) {
				found = true
				break
			}
		}
		if found {
			repeated = append(repeated, interest)
		} else {
			fresh = append(fresh, interest)
		}
	}
	rand.Shuffle(len(fresh), func(i, j int) { fresh[i], fresh[j] = fresh[j], fresh[i] })
	rand.Shuffle(len(repeated), func(i, j int) { repeated[i], repeated[j] = repeated[j], repeated[i] })
	ordered := append(fresh, repeated...)
	return ordered[:min(3, len(ordered))]
}
