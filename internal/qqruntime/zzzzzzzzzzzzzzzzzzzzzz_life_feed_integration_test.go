//go:build integration

package qqruntime_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/app"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/qq"
	"lunarvow/internal/scheduler"
	"lunarvow/internal/store"
	"lunarvow/internal/transport"
)

func TestPluginV21LifeFeedMemoryRecallAndCompression(t *testing.T) {
	f := phaseOneDB(t, "93601")
	repo := store.ExternalPlugins{Pool: f.pool, SourceID: f.s.SourceID, AdminID: f.admin}
	service := &pluginhost.ExternalService{Open: func(context.Context) (pluginhost.ExternalRepository, error) { return repo, nil }}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = f.pool.Exec(ctx, `UPDATE life_feed_config SET enabled=true,promote_threshold=7,hourly_summary_limit=20,raw_retention_days=14,chat_context_limit=3,profile_context_limit=8,external_event_daily_limit=6,summary_count=0`)
	})
	token, sync, err := service.Connect(f.ctx, pluginhost.PluginConnect{ExternalManifest: store.ExternalManifest{PluginID: "v21-life-fixture", Name: "见闻测试"}})
	if err != nil || len(sync.GrantedCapabilities) != 1 || sync.GrantedCapabilities[0] != "push_forward" {
		t.Fatal(sync, err)
	}
	h := transport.NewHTTP(app.StatusService{}, "admin", "fixture-password", slog.New(slog.NewTextHandler(io.Discard, nil)), transport.Options{ExternalPlugins: service})
	call := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/plugins/v1/"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := call("register", `{"plugin_id":"v21-life-fixture","name":"测试","version":"2.1","capabilities":["life_feed","profile_write"],"granted_capabilities":["life_feed"]}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	p, err := repo.Plugin(f.ctx, "v21-life-fixture")
	if err != nil || len(p.GrantedCapabilities) != 1 || p.GrantedCapabilities[0] != "push_forward" {
		t.Fatal(p, err)
	}
	w = call("heartbeat", `{"recent_logs":["Bearer fixture-secret"]}`)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	p, err = repo.Plugin(f.ctx, p.PluginID)
	if err != nil || len(p.RecentLogs) != 1 || strings.Contains(p.RecentLogs[0], "fixture-secret") {
		t.Fatal(p, err)
	}
	w = call("heartbeat", `{}`)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	p, _ = repo.Plugin(f.ctx, p.PluginID)
	if len(p.RecentLogs) != 1 {
		t.Fatal("nil logs overwrite")
	}
	body := `{"idempotency_key":"one","kind":"video","title":"星河漫展","text":"星河漫展里的原创音乐很有趣"}`
	if w = call("life-feed", body); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if err = repo.GrantPluginCapabilities(f.ctx, p.PluginID, []string{"life_feed"}, "fixture-admin"); err != nil {
		t.Fatal(err)
	}
	var id int64
	for i := 0; i < 2; i++ {
		w = call("life-feed", body)
		if w.Code != 202 {
			t.Fatal(w.Code, w.Body.String())
		}
		var v struct {
			ID        int64 `json:"feed_id"`
			Duplicate bool  `json:"duplicate"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &v)
		if v.Duplicate != (i == 1) || i > 0 && v.ID != id {
			t.Fatal(v)
		}
		id = v.ID
	}
	if f.n(`SELECT count(*) FROM bot_life_feeds WHERE source_id=$1`, f.s.SourceID) != 1 {
		t.Fatal("dedup")
	}
	summary := func(ctx context.Context, input string, images []string) (string, error) {
		tx, e := f.pool.Begin(ctx)
		if e != nil {
			return "", e
		}
		defer tx.Rollback(ctx)
		if _, e = tx.Exec(ctx, `SELECT id FROM bot_life_feeds WHERE id=$1 FOR UPDATE NOWAIT`, id); e != nil {
			return "", e
		}
		if !strings.Contains(input, "星河漫展") {
			t.Fatal(input)
		}
		return "```json\n" + `{"interest_score":8,"summary":"星河漫展原创音乐","impression":"我也想去现场听一听","tags":["音乐"],"memory_worthy":true,"memory_key":"星河漫展","memory_body":"星河漫展里的原创音乐让我很想去现场听一听","memory_type":"episodic"}` + "\n```", nil
	}
	if ok, e := scheduler.ProcessLifeFeed(f.ctx, repo, summary); !ok || e != nil {
		t.Fatal(ok, e)
	}
	feed, err := repo.LifeFeed(f.ctx, id)
	if err != nil || feed.State != "ready" || feed.PromotedMemoryID == nil {
		t.Fatal(feed, err)
	}
	if f.n(`SELECT count(*) FROM user_memories WHERE id=$1 AND subject='bot_self' AND visibility='BOT_PUBLIC' AND visibility_level='chat_shareable' AND thread_id IS NULL AND NOT admin_curated AND external_allowed AND source_event_id IS NULL`, *feed.PromotedMemoryID) != 1 {
		t.Fatal("memory metadata")
	}
	if f.n(`SELECT count(*) FROM memory_collections WHERE source_id=$1`, f.s.SourceID) != 0 {
		t.Fatal("auto imported library")
	}
	const actor, group = "93602", "93603"
	f.set("friend", actor, 75)
	roster := qq.GroupRoster{SenderIsFriend: true}
	f.receive(1, actor, "", "聊聊星河漫展", false, roster, true)
	f.receive(2, actor, group, "星河漫展", true, roster, true)
	for _, kind := range []string{"dm", "group"} {
		var thread string
		if err = f.pool.QueryRow(f.ctx, `SELECT id::text FROM threads WHERE logical_key LIKE 'qq:'||$1||':%' AND kind=$2`, f.s.Account, kind).Scan(&thread); err != nil {
			t.Fatal(err)
		}
		d, e := f.s.DiagnoseRecall(f.ctx, store.AccessScope{Thread: thread, Actor: actor, Kind: kind}, "星河漫展")
		if e != nil {
			t.Fatal(e)
		}
		found := false
		for _, fact := range d.Facts {
			found = found || fact.ID == *feed.PromotedMemoryID
		}
		if !found {
			t.Fatalf("%s recall: %+v", kind, d)
		}
		f.set("friend", actor, 59)
		d, e = f.s.DiagnoseRecall(f.ctx, store.AccessScope{Thread: thread, Actor: actor, Kind: kind}, "星河漫展")
		if e != nil || d.Eligible || len(d.Facts) > 0 {
			t.Fatal(d, e)
		}
		f.set("friend", actor, 75)
	}
	// Explicit promotion uses the existing library slicing transaction.
	library := store.Library{Pool: f.pool, Account: f.s.Account}
	if _, err = library.PromoteLifeFeed(f.ctx, f.s.SourceID, id); err != nil {
		t.Fatal(err)
	}
	if f.n(`SELECT count(*) FROM memory_artifact_chunks c JOIN memory_artifacts a ON a.id=c.artifact_id JOIN memory_collections m ON m.id=a.collection_id WHERE m.source_id=$1`, f.s.SourceID) == 0 {
		t.Fatal("missing promoted slices")
	}
	if _, err = library.PromoteLifeFeed(f.ctx, f.s.SourceID, id); err == nil {
		t.Fatal("duplicate promotion")
	}

	m := &memoryModels{calls: map[string]int{}}
	f.s.Memory = store.MemoryServices{Encoder: m, Transform: m.transform}
	for range 4 {
		progress, e := f.s.RunMemoryBatch(f.ctx, time.Now(), true)
		if e != nil {
			t.Fatal(e)
		}
		if !progress {
			break
		}
	}
	if f.n(`SELECT count(*) FROM memory_watermarks w JOIN user_memories m USING(source_id,scope_key) WHERE m.id=$1 AND w.compressed=w.generation`, *feed.PromotedMemoryID) != 1 {
		t.Fatal("bot_self compression checkpoint")
	}
	var audience string
	if err = f.pool.QueryRow(f.ctx, `SELECT memory_audience(visibility,thread_id,subject) FROM user_memories WHERE id=$1`, *feed.PromotedMemoryID).Scan(&audience); err != nil || audience != "public" {
		t.Fatal(audience, err)
	}
	f.sql(`UPDATE user_memories SET active=false,body='',revision=nextval('memory_version_seq') WHERE id=$1`, *feed.PromotedMemoryID)
	if f.n(`SELECT count(*) FROM user_persona_nav n JOIN user_memories m USING(source_id,scope_key) WHERE m.id=$1`, *feed.PromotedMemoryID) != 0 {
		t.Fatal("stale product survived edit")
	}
	_, _, err = repo.AddLifeFeed(f.ctx, p.PluginID, store.LifeFeed{Kind: "other", Meta: []byte(`{}`), Images: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := repo.ClaimLifeFeed(f.ctx)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, second, e := repo.ClaimLifeFeed(f.ctx); e != nil || second {
		t.Fatal("concurrent lease", second, e)
	}
	if err = repo.FinishLifeFeed(f.ctx, claimed, store.LifeFeedResult{}, errors.New("fake failure")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		f.sql(`UPDATE bot_life_feeds SET lease_until=now()-interval '1 second' WHERE id=$1`, claimed.ID)
		if _, e := scheduler.ProcessLifeFeed(f.ctx, repo, func(context.Context, string, []string) (string, error) { return "", errors.New("fake failure") }); e == nil {
			t.Fatal("failure lost")
		}
	}
	if f.n(`SELECT count(*) FROM bot_life_feeds WHERE source_id=$1 AND state='failed' AND attempts=3`, f.s.SourceID) != 1 {
		t.Fatal("retry ceiling")
	}
	f.sql(`UPDATE bot_life_feeds SET created_at=now()-interval '15 days' WHERE id=$1`, id)
	f.sql(`UPDATE life_feed_config SET cleaned_at=NULL`)
	if err = repo.CleanupLifeFeeds(f.ctx); err != nil {
		t.Fatal(err)
	}
	feed, err = repo.LifeFeed(f.ctx, id)
	if err != nil || feed.Text != "" || feed.Summary == "" {
		t.Fatal(feed, err)
	}
	f.sql(`UPDATE life_feed_config SET summary_hour=date_trunc('hour',now()),summary_count=0,hourly_summary_limit=1`)
	newID, _, e := repo.AddLifeFeed(f.ctx, p.PluginID, store.LifeFeed{Kind: "article", Title: "星河漫展", Meta: []byte(`{}`), Images: []string{}})
	if e != nil {
		t.Fatal(e)
	}
	if ok, e := scheduler.ProcessLifeFeed(f.ctx, repo, summary); !ok || e != nil {
		t.Fatal(ok, e)
	}
	newFeed, e := repo.LifeFeed(f.ctx, newID)
	if e != nil || newFeed.PromotedMemoryID == nil || *newFeed.PromotedMemoryID == *feed.PromotedMemoryID {
		t.Fatal(newFeed, e)
	}
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND subject='bot_self' AND fact_key='星河漫展' AND active`, f.s.SourceID) != 1 {
		t.Fatal("key revision replacement")
	}
	_, _, e = repo.AddLifeFeed(f.ctx, p.PluginID, store.LifeFeed{Kind: "other", Meta: []byte(`{}`), Images: []string{}})
	if e != nil {
		t.Fatal(e)
	}
	if _, ok, e := repo.ClaimLifeFeed(f.ctx); ok || e != nil {
		t.Fatal("hourly quota", ok, e)
	}

}
