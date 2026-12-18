//go:build integration

package store

import (
	"context"
	"fmt"
	"sync"
	"testing"
)

func TestGatewayTurnsClaimsAndBindings(t *testing.T) {
	q := profileAssetDB(t)
	s := Store{Pool: q.Pool}
	ctx := t.Context()
	p, err := s.CreateGatewayPlatform(ctx, GatewayPlatform{Platform: "douyin", Protocol: "channel.v1", AccountID: "123"}, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if p.Settings.VideoForwardTarget != "auto" || p.Settings.MaxConcurrentTurns != 2 {
		t.Fatal(p.Settings)
	}
	p.Settings.DMEnabled = true
	if err = s.UpdateGatewayPlatformSettings(ctx, p.SourceID, p.Settings, nil); err != nil {
		t.Fatal(err)
	}
	for i, peer := range []string{"a", "a", "b", "c"} {
		id := fmt.Sprint(i)
		_, err = s.RecordChannelInboxEvent(ctx, ChannelInboxEvent{SourceID: p.SourceID, WireEventID: id, PlatformMessageID: id, PeerID: peer, Kind: "im.message", Text: "hi"})
		if err != nil {
			t.Fatal(err)
		}
	}
	claim := func() *GatewayTurn {
		v, e := s.ClaimGatewayTurn(ctx, p.SourceID)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	a, b := claim(), claim()
	if a == nil || b == nil || a.ThreadID == b.ThreadID || claim() != nil {
		t.Fatal(a, b)
	}
	batch2Exec(t, q, "UPDATE gateway_turns SET lease_until=now()-interval '1 second' WHERE id=$1", a.ID)
	if _, err = s.SweepGatewayTurns(ctx); err != nil {
		t.Fatal(err)
	}
	retry := claim()
	if retry == nil || retry.ID != a.ID || retry.Fence <= a.Fence || s.TransitionGatewayTurn(ctx, *a, "completed", "") == nil {
		t.Fatal(retry)
	}
	retry.RouteKind = "chat"
	if err = s.TransitionGatewayTurn(ctx, *retry, "completed", ""); err != nil {
		t.Fatal(err)
	}
	if next := claim(); next == nil || next.ThreadID != a.ThreadID {
		t.Fatal(next)
	}
	batch2Exec(t, q, "UPDATE gateway_turns SET deadline_at=now()-interval '1 second' WHERE status='queued'")
	if _, err = s.SweepGatewayTurns(ctx); err != nil || batch2Count(t, q, "SELECT count(*) FROM gateway_turns WHERE status='expired'") != 1 {
		t.Fatal("expiration", err)
	}
	binding := PlatformBinding{GatewaySourceID: p.SourceID, ExternalUserID: "a", Platform: p.Platform, QQSourceID: q.SourceID, QQActorID: "77777"}
	batch2Exec(t, q, "INSERT INTO qq_relations(source_id,actor_id,score) VALUES($1,'77777',60)", q.SourceID)
	if ok, e := s.RequestGatewayBinding(ctx, binding); e != nil || !ok {
		t.Fatal(e)
	}
	if err = q.Pool.QueryRow(ctx, "SELECT id::text FROM platform_identity_bindings").Scan(&binding.ID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		status string
		score  int
		ok     bool
	}{{"pending", 60, false}, {"approved", 59, false}, {"revoked", 60, false}, {"approved", 60, true}} {
		batch2Exec(t, q, "UPDATE platform_identity_bindings SET status=$1", tc.status)
		batch2Exec(t, q, "UPDATE qq_relations SET score=$1", tc.score)
		v, e := s.ApprovedGatewayBinding(ctx, p.SourceID, "a")
		if e != nil || (v != nil) != tc.ok {
			t.Fatal(tc, e)
		}
		if v != nil {
			binding = *v
		}
		if err = s.EnqueueGatewayExtraction(ctx, binding, a.EventID); err != nil {
			t.Fatal(err)
		}
		if !tc.ok && batch2Count(t, q, "SELECT count(*) FROM jobs WHERE kind='a5_extract'") != 0 {
			t.Fatal(tc)
		}
	}
	if batch2Count(t, q, "SELECT count(*) FROM jobs WHERE kind='a5_extract'") != 1 {
		t.Fatal("extraction")
	}
}

func TestGatewayWindowAndConcurrentClaim(t *testing.T) {
	q := profileAssetDB(t)
	s := Store{Pool: q.Pool}
	ctx := t.Context()
	p, err := s.CreateGatewayPlatform(ctx, GatewayPlatform{Platform: "bilibili", Protocol: "bilicat.v1", AccountID: "77"}, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	p.Settings.DMEnabled = true
	p.Settings.MaxConcurrentTurns = 1
	if err = s.UpdateGatewayPlatformSettings(ctx, p.SourceID, p.Settings, nil); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		peer := fmt.Sprint(i + 1)
		window := "11111111-1111-4111-8111-11111111111" + peer
		for j := 1; j <= 2; j++ {
			key := fmt.Sprint(i*10 + j)
			if _, err = s.RecordChannelInboxEvent(ctx, ChannelInboxEvent{SourceID: p.SourceID, WindowID: &window, Ordinal: int64(j), Seq: key, PlatformMessageID: key, WireEventID: "wire" + key, PeerID: peer, Kind: "dm.message", Text: "hi"}); err != nil {
				t.Fatal(err)
			}
		}
		if got := batch2Count(t, q, "SELECT count(*) FROM gateway_turns"); got != i {
			t.Fatal("open window scheduled", got)
		}
		end := ChannelWindowEnd{SourceID: p.SourceID, WindowID: window, PeerID: peer, RecordCount: 2, Coverage: "complete"}
		for range 2 {
			if _, err = s.CloseChannelWindow(ctx, end); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := batch2Count(t, q, "SELECT count(*) FROM gateway_turns"); got != 2 {
		t.Fatal(got)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, e := s.ClaimGatewayTurn(ctx, p.SourceID); e != nil {
				t.Error(e)
			}
		})
	}
	wg.Wait()
	if got := batch2Count(t, q, "SELECT count(*) FROM gateway_turns WHERE status='routing'"); got != 1 {
		t.Fatal(got)
	}
}

func TestLifeFeedVideoHarvest(t *testing.T) {
	q := profileAssetDB(t)
	ctx := t.Context()
	s := Store{Pool: q.Pool}
	v := LifeFeed{Kind: "video", VideoBVID: "BV1234567890", URL: "https://www.bilibili.com/video/BV1234567890", Images: []string{"invalid://stored"}}
	id, _, err := s.EnqueueGatewayLifeFeed(ctx, q.SourceID, v)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	inspect := func(_ context.Context, bvid string) ([]string, error) {
		if bvid != v.VideoBVID {
			t.Fatal(bvid)
		}
		calls++
		return []string{"invalid://comment"}, nil
	}
	for i, want := range []string{"invalid://stored", "invalid://comment", "invalid://comment"} {
		if i == 1 {
			batch2Exec(t, q, "UPDATE bot_life_feeds SET images='[]' WHERE id=$1", id)
		}
		r, err := q.HarvestLifeFeedImages(ctx, id, nil, nil, inspect)
		if err != nil || len(r.Items) != 1 || r.Items[0].URL != want || calls != min(i, 1) {
			t.Fatal(r, err, calls)
		}
	}
	batch2Exec(t, q, "UPDATE bot_life_feeds SET images='[]',video_bvid='' WHERE id=$1", id)
	r, err := q.HarvestLifeFeedImages(ctx, id, nil, nil, inspect)
	if err != nil || calls != 2 || len(r.Items) != 1 || r.Items[0].URL != "invalid://comment" {
		t.Fatal(r, err, calls)
	}
}

func TestGatewayVideoFeedPromotion(t *testing.T) {
	q := profileAssetDB(t)
	ctx := t.Context()
	s := Store{Pool: q.Pool}
	life := ExternalPlugins{Pool: q.Pool, SourceID: q.SourceID}
	batch2Exec(t, q, `UPDATE life_feed_config SET enabled=true,external_event_daily_limit=5,raw_retention_days=1`)
	batch2Exec(t, q, `INSERT INTO qq_relations(source_id,actor_id,score) VALUES($1,'77777',60),($1,'88888',59)`, q.SourceID)
	if !s.CanShareQQVideo(ctx, q.SourceID, "77777") || s.CanShareQQVideo(ctx, q.SourceID, "88888") {
		t.Fatal("QQ affinity gate")
	}
	batch2Exec(t, q, `INSERT INTO threads(logical_key,kind,group_id) VALUES('qq:asset-test:group:123','group','123')`)
	batch2Exec(t, q, `INSERT INTO qq_group_activity(thread_id,score) SELECT id,85 FROM threads`)
	batch2Exec(t, q, `WITH e AS (INSERT INTO events(source_id,dedup_key,thread_id,seq,kind,actor_id,occurred_at) SELECT $1,'video',id,1,'qq_message','77777',now() FROM threads RETURNING id)
 INSERT INTO qq_messages(event_id,platform_message_id,text_body,segments) SELECT id,'1','camping','[]' FROM e`, q.SourceID)
	batch2Exec(t, q, `INSERT INTO user_memories(source_id,subject,fact_key,body,visibility,visibility_level,thread_id,admin_curated,external_allowed,revision)
 SELECT $1,'77777','camping','camping','GROUP_ONLY','chat_shareable',id,true,true,nextval('memory_version_seq') FROM threads`, q.SourceID)
	v := LifeFeed{Kind: "video", Title: "camping", VideoBVID: "BV1234567890", VideoAID: "42", URL: "https://www.bilibili.com/video/BV1234567890", TriggerEvent: true, Meta: []byte(`{"platform":"bilibili"}`)}
	id, dup, err := s.EnqueueGatewayLifeFeed(ctx, q.SourceID, v)
	if err != nil || dup {
		t.Fatal(err)
	}
	seen, err := s.SeenVideos(ctx, q.SourceID, []string{v.VideoBVID}, []string{v.URL})
	if err != nil || !seen[v.VideoBVID] || !seen[v.URL] {
		t.Fatal(seen, err)
	}
	f, ok, err := life.ClaimLifeFeed(ctx)
	if err != nil || !ok || !f.TriggerEvent {
		t.Fatal(f, err)
	}
	if err = life.FinishLifeFeed(ctx, f, LifeFeedResult{InterestScore: 9, Summary: "camping", Tags: []string{"camping"}, MemoryWorthy: true, MemoryKey: "camping", MemoryBody: "camping"}, nil); err != nil {
		t.Fatal(err)
	}
	if n := batch2Count(t, q, `SELECT count(*) FROM bot_schedules WHERE feed_id=$1 AND kind='external_event'`, id); n != 2 {
		t.Fatal("expected DM and group", n)
	}
	batch2Exec(t, q, `UPDATE bot_life_feeds SET created_at=now()-interval '2 days'`)
	if err = life.CleanupLifeFeeds(ctx); err != nil {
		t.Fatal(err)
	}
	f, err = life.LifeFeed(ctx, id)
	if err != nil || string(f.Meta) != "{}" || f.VideoBVID != v.VideoBVID || f.VideoAID != "42" || f.PromotedMemoryID == nil {
		t.Fatal(f, err)
	}
	title, url, err := s.RecentPublicVideo(ctx)
	if err != nil || title != v.Title || url != v.URL {
		t.Fatal(title, url, err)
	}
}
