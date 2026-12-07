//go:build integration

package store

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"lunarvow/internal/task"
	"lunarvow/internal/worker/profile"
	"lunarvow/migrations"
	"os"
	"slices"
	"testing"
	"time"
)

func profileAssetDB(t *testing.T) *QQStore {
	t.Helper()
	port := os.Getenv("LUNARVOW_TEST_DB_PORT")
	if port == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	cfg, e := pgxpool.ParseConfig("host=127.0.0.1 port=" + port + " user=lunarvow dbname=lunarvow sslmode=disable")
	if e != nil {
		t.Fatal(e)
	}
	cfg.ConnConfig.Password = os.Getenv("LUNARVOW_TEST_DB_PASSWORD")
	base, e := pgxpool.NewWithConfig(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	schema := fmt.Sprintf("profile_assets_%d", time.Now().UnixNano())
	if _, e = base.Exec(ctx, "CREATE SCHEMA "+schema); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		defer base.Close()
		clean, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		_, _ = base.Exec(clean, "DROP SCHEMA "+schema+" CASCADE")
	})
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	db := stdlib.OpenDB(*cfg.ConnConfig)
	defer db.Close()
	provider, e := goose.NewProvider(goose.DialectPostgres, db, migrations.FS, goose.WithTableName(schema+".goose_db_version"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = provider.Up(ctx); e != nil {
		t.Fatal(e)
	}
	pool, e := pgxpool.NewWithConfig(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(pool.Close)
	s := &QQStore{Pool: pool}
	if e = pool.QueryRow(ctx, `INSERT INTO sources(kind,account_id) VALUES('qq_onebot11','asset-test') RETURNING id::text`).Scan(&s.SourceID); e != nil {
		t.Fatal(e)
	}
	return s
}
func TestSurfAvatarAdmissionDedupEvictionCleanup(t *testing.T) {
	s := profileAssetDB(t)
	ctx := t.Context()
	cfg, e := s.ProfileConfig(ctx)
	if e != nil {
		t.Fatal(e)
	}
	cfg.AvatarEnabled = true
	cfg.AvatarPoolMax = 2
	if e = s.SaveProfileConfig(ctx, cfg); e != nil {
		t.Fatal(e)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, e := s.Pool.Exec(ctx, q, args...); e != nil {
			t.Fatal(e)
		}
	}
	n := func(q string, args ...any) int {
		t.Helper()
		var count int
		if e := s.Pool.QueryRow(ctx, q, args...).Scan(&count); e != nil {
			t.Fatal(e)
		}
		return count
	}
	exec(`INSERT INTO bot_profile_assets(source_id,data) VALUES($1,'admin')`, s.SourceID)
	calls := 0
	hits := []task.Hit{{Images: []string{"good", "good", "low", "best", "overflow", "ignored"}}}
	review := func(_ context.Context, image string) (profile.Review, error) {
		calls++
		score := 8
		if calls == 2 {
			score = 6
		}
		if calls == 3 {
			score = 10
		}
		return profile.Review{Score: score, Description: "居中人物"}, nil
	}
	download := func(_ context.Context, url string) ([]byte, error) { return []byte(url), nil }
	if e = s.collectSurfAvatars(ctx, hits, review, download); e != nil {
		t.Fatal(e)
	}
	if calls != 4 || n(`SELECT count(*) FROM bot_profile_assets WHERE origin='surf'`) != 2 || n(`SELECT count(*) FROM bot_profile_asset_rejected`) != 2 || n(`SELECT count(*) FROM bot_profile_assets WHERE origin='admin'`) != 1 {
		t.Fatal(calls)
	}
	if e = s.collectSurfAvatars(ctx, hits, review, download); e != nil || calls != 5 {
		t.Fatal(e, calls)
	}
	exec(`UPDATE bot_profile_assets SET used_at=now()-interval '31 days' WHERE origin='surf'`)
	count, e := s.CleanupProfileAssets(ctx, true)
	if e != nil || count != 2 {
		t.Fatal(count, e)
	}
	if n(`SELECT count(*) FROM bot_profile_assets WHERE origin='admin'`) != 1 {
		t.Fatal("admin deleted")
	}
	cfg, e = s.ProfileConfig(ctx)
	if e != nil || cfg.AvatarLastCleanupAt == nil {
		t.Fatal(e, cfg)
	}
}
func TestProfileTestsAreImmediateAndQQProfileIsPlanned(t *testing.T) {
	s := profileAssetDB(t)
	ctx := t.Context()
	cfg, e := s.ProfileConfig(ctx)
	if e != nil {
		t.Fatal(e)
	}
	cfg.QQProfileEnabled = true
	cfg.LikeEnabled = true
	cfg.ActiveStartHour = 0
	cfg.ActiveEndHour = 24
	if e = s.SaveProfileConfig(ctx, cfg); e != nil {
		t.Fatal(e)
	}
	now := time.Now()
	if e = s.PlanProfile(ctx, "profile", now); e != nil {
		t.Fatal(e)
	}
	a, ok, e := s.ClaimProfile(ctx, "profile", now)
	if e != nil || !ok || a.Action != "set_qq_profile" {
		t.Fatal(a, ok, e)
	}
	id, e := s.TestProfile(ctx, profile.Request{Mode: "direct", Action: "like_qzone", Params: json.RawMessage(`{"target_uin":"60","tid":"post","abstime":123}`)})
	if e != nil {
		t.Fatal(e)
	}
	a, ok, e = s.ClaimProfile(ctx, "qzone", time.Now().Add(time.Second))
	if e != nil || !ok || a.ID != id || a.Mode != "direct" || a.PlannedAt.After(time.Now()) {
		t.Fatal(a, ok, e)
	}
}

func TestSurfInterestsAndPublicationPersist(t *testing.T) {
	s := profileAssetDB(t)
	ctx := t.Context()
	cfg, e := s.ScheduleConfig(ctx)
	if e != nil {
		t.Fatal(e)
	}
	cfg.SurfInterestMode = "custom_only"
	cfg.SurfInterests = []string{"动画", "游戏音乐", "摄影", "料理"}
	cfg.SurfExcludeTopics = []string{"硬件榜单"}
	if e = s.SaveScheduleConfig(ctx, cfg); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Pool.Exec(ctx, `INSERT INTO bot_life_feeds(source_id,origin,idempotency_key,kind,tags) VALUES($1,'surf','recent','article',ARRAY['动画'])`, s.SourceID); e != nil {
		t.Fatal(e)
	}
	tags, e := s.SurfTags(ctx)
	if e != nil || tags.Mode != "custom_only" || len(tags.Interests) != 3 || slices.Contains(tags.Interests, "动画") || len(tags.RecentTags) != 1 || len(tags.Exclude) != 1 {
		t.Fatal(tags, e)
	}
	published := time.Date(2020, 10, 1, 0, 0, 0, 0, time.UTC)
	if e = s.FinishSurf(ctx, time.Now(), -1, []task.Hit{{Title: "旧文章", URL: "https://example.com/old", Snippet: "旧推荐", Images: []string{"https://example.com/1.jpg"}, PublishedAt: &published}}, false); e != nil {
		t.Fatal(e)
	}
	var at time.Time
	var images []string
	if e = s.Pool.QueryRow(ctx, `SELECT occurred_at,images FROM bot_life_feeds WHERE source_id=$1 AND url='https://example.com/old'`, s.SourceID).Scan(&at, &images); e != nil || !at.Equal(published) || len(images) != 1 {
		t.Fatal(at, images, e)
	}
	cfg.SurfInterestMode = "wrong"
	if s.SaveScheduleConfig(ctx, cfg) == nil {
		t.Fatal("invalid mode")
	}
	cfg.SurfInterestMode = "mixed"
	cfg.SurfInterests = make([]string, 31)
	if s.SaveScheduleConfig(ctx, cfg) == nil {
		t.Fatal("too many interests")
	}
}
func TestAvatarPoolNeverExceedsTenAndProtectsAdminUploads(t *testing.T) {
	s := profileAssetDB(t)
	ctx := t.Context()
	cfg, e := s.ProfileConfig(ctx)
	if e != nil {
		t.Fatal(e)
	}
	cfg.AvatarEnabled = true
	if e = s.SaveProfileConfig(ctx, cfg); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 11; i++ {
		sha := fmt.Sprint(i)
		if e = s.saveSurfAvatar(ctx, []byte(sha), sha, "https://example.com", profile.Review{Score: 8, Description: "角色"}, cfg); e != nil {
			t.Fatal(e)
		}
	}
	var count int
	if e = s.Pool.QueryRow(ctx, `SELECT count(*) FROM bot_profile_assets WHERE origin='surf'`).Scan(&count); e != nil || count != 10 {
		t.Fatal(count, e)
	}
	cfg.AvatarPoolMax = 1
	if e = s.SaveProfileConfig(ctx, cfg); e != nil {
		t.Fatal(e)
	}
	if e = s.Pool.QueryRow(ctx, `SELECT count(*) FROM bot_profile_assets WHERE origin='surf'`).Scan(&count); e != nil || count != 1 {
		t.Fatal(count, e)
	}
	cfg.AvatarPoolMax = 11
	if cfg.Validate() == nil {
		t.Fatal("capacity >10 accepted")
	}
}
