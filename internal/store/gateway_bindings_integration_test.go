//go:build integration

package store

import (
	"fmt"
	"lunarvow/internal/memory"
	"lunarvow/internal/qq"
	"strings"
	"testing"
	"time"
)

func TestGatewayBindingMemory(t *testing.T) {
	q := profileAssetDB(t)
	q.Account = "asset-test"
	c := Console{Pool: q.Pool, Account: q.Account}
	s := Store{Pool: q.Pool}
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	p, err := s.CreateGatewayPlatform(ctx, GatewayPlatform{Platform: "bilibili", Protocol: "bilicat.v1", AccountID: "77"}, "fixture")
	check(err)
	msg := func(id string) ChannelInboxResult {
		v, e := s.RecordChannelInboxEvent(ctx, ChannelInboxEvent{SourceID: p.SourceID, WireEventID: id, PlatformMessageID: id, PeerID: "42", SenderName: "B友", Kind: "im.message", Text: "我喜欢露营" + id})
		check(e)
		return v
	}
	m := msg("1")
	timeline := func(subject, platform string, n int) []map[string]any {
		rows, e := c.SourceMemories(ctx, "L0", subject, "", platform)
		check(e)
		if len(rows) != n {
			t.Fatalf("timeline %v", rows)
		}
		return rows
	}
	if timeline("", "", 1)[0]["binding_status"] != "unbound" {
		t.Fatal("unbound")
	}
	for _, layer := range []string{"L1", "L2", "L3"} {
		rows, e := c.Memories(ctx, layer, "")
		check(e)
		if len(rows) != 0 {
			t.Fatal(layer)
		}
	}
	if batch2Count(t, q, "SELECT count(*) FROM jobs WHERE kind='a5_extract'") != 0 {
		t.Fatal("unbound job")
	}
	in := BindingInput{Source: p.SourceID, Peer: "42", Actor: "77777"}
	batch2Exec(t, q, "INSERT INTO qq_relations(source_id,actor_id,score) VALUES($1,'77777',59)", q.SourceID)
	id := ""
	change := func(op string) error { return c.ChangeGatewayBinding(ctx, id, op, "admin:test", in) }
	if change("create") == nil {
		t.Fatal("score")
	}
	request := func() {
		ok, e := s.RequestGatewayBinding(ctx, PlatformBinding{GatewaySourceID: p.SourceID, Platform: p.Platform, ExternalUserID: in.Peer, QQSourceID: q.SourceID, QQActorID: in.Actor})
		check(e)
		if !ok {
			t.Fatal("pending")
		}
		check(q.Pool.QueryRow(ctx, "SELECT id::text FROM platform_identity_bindings WHERE status='pending'").Scan(&id))
	}
	videoAllowed := func(want bool) {
		t.Helper()
		got, e := s.VideoBinding(ctx, p.SourceID, q.SourceID, in.Actor)
		check(e)
		if (got != nil) != want {
			t.Fatal("video binding", got, want)
		}
	}
	videoAllowed(false)
	request()
	videoAllowed(false)
	if change("approve") == nil {
		t.Fatal("score")
	}
	check(change("reject"))
	request()
	batch2Exec(t, q, "UPDATE qq_relations SET score=60")
	check(change("approve"))
	videoAllowed(true)
	in.Target = "qq"
	check(change("settings"))
	if change("create") == nil {
		t.Fatal("conflict")
	}
	_, err = c.GatewayBindings(ctx, "approved", "bilibili", "77777")
	check(err)
	b, err := s.ApprovedGatewayBinding(ctx, p.SourceID, in.Peer)
	check(err)
	if b == nil || b.VideoForwardTarget != "qq" {
		t.Fatal(b)
	}
	check(s.EnqueueGatewayExtraction(ctx, *b, m.EventID))
	x, err := q.ClaimExtraction(ctx, "test")
	check(err)
	if x == nil || !q.ExtractionActive(ctx, x) || x.Input.Text != "我喜欢露营1" {
		t.Fatal(x)
	}
	x.Decision = memory.Decision{Action: "upsert", Key: "兴趣", Value: "喜欢露营", Visibility: "private_only"}
	check(q.CompleteExtraction(ctx, x, true, nil))
	facts, e := c.SourceMemories(ctx, "L1", in.Actor, p.SourceID, "bilibili")
	check(e)
	if len(facts) != 1 || facts[0]["source_event_id"] != m.EventID || facts[0]["thread_id"] != x.Scope.Thread {
		t.Fatal(facts)
	}
	batch2Exec(t, q, `INSERT INTO user_persona_nav(source_id,scope_key,generation,body,evidence) SELECT source_id,scope_key,1,'露营达人',ARRAY[id] FROM user_memories`)
	batch2Exec(t, q, "UPDATE memory_watermarks SET compressed=1")
	batch2Exec(t, q, `INSERT INTO memory_graph_edges SELECT source_id,scope_key,1,'朋友','喜欢','露营',ARRAY[id] FROM user_memories`)
	for _, layer := range []string{"L2", "L3"} {
		rows, e := c.SourceMemories(ctx, layer, in.Actor, p.SourceID, "bilibili")
		check(e)
		if len(rows) != 1 || rows[0]["platform"] != "bilibili" {
			t.Fatalf("%s %v", layer, rows)
		}
	}
	var event string
	check(q.Pool.QueryRow(ctx, `INSERT INTO events(source_id,dedup_key,thread_id,seq,kind,actor_id,occurred_at) VALUES($1,'qq1',$2,1,'qq_message','77777',now()) RETURNING id::text`, q.SourceID, x.Scope.Thread).Scan(&event))
	batch2Exec(t, q, `UPDATE threads SET next_seq=2 WHERE id=$1`, x.Scope.Thread)
	batch2Exec(t, q, `INSERT INTO qq_messages(event_id,platform_message_id,text_body,segments,sender_is_friend,memory_eligible) VALUES($1,'qq1','QQ露营装备','[]',true,true)`, event)
	tr := &Turn{ID: event, Thread: x.Scope.Thread, Event: event, Message: qq.Message{Actor: in.Actor, Kind: "dm", Text: "露营"}, Watermark: 1, received: time.Now()}
	input, e := q.PrepareContext(ctx, tr)
	check(e)
	if !strings.Contains(fmt.Sprint(input), "我喜欢露营1") || strings.Contains(fmt.Sprint(input), "[B站]") || !strings.Contains(input[0].Context.Navigation, "露营达人") || !strings.Contains(fmt.Sprint(input), "兴趣：喜欢露营") {
		t.Fatal(input)
	}
	_, err = s.EnqueueGatewayOutboundAction(ctx, GatewayAction{SourceID: p.SourceID, EventID: m.EventID, ThreadID: m.ThreadID, Operation: "send_dm", IdempotencyKey: "reply", Payload: []byte(`{"text":"好啊"}`), ExpiresAt: time.Now().Add(time.Minute)})
	check(err)
	batch2Exec(t, q, "UPDATE actions SET status='confirmed'")
	batch2Exec(t, q, "UPDATE outbox SET status='confirmed'")
	timeline(in.Actor, "", 3)
	timeline("", "qq", 1)
	timeline("", "bilibili", 2)
	batch2Exec(t, q, `UPDATE actions SET operation='send_dm_video'`)
	batch2Exec(t, q, `UPDATE outbox SET payload='{"video":{"bvid":"BV1234567890"},"text":"推荐"}'`)
	if !strings.Contains(fmt.Sprint(timeline("", "bilibili", 2)), "[视频] BV1234567890") {
		t.Fatal("missing card")
	}
	batch2Exec(t, q, `UPDATE outbox SET payload='{"text":"好啊"}'`)
	batch2Exec(t, q, `UPDATE actions SET operation='send_dm'`)
	next := msg("2")
	var epoch int64
	shared := func(want bool) {
		v, e := q.GatewayContext(ctx, *b, next.EventID, "露营")
		check(e)
		if !want && len(v) > 0 {
			t.Fatal("leak")
		}
		if want {
			epoch = v[0].Context.MemoryEpoch
			current, err := s.GatewayContextCurrent(ctx, p.SourceID, "42", b.ID, epoch+1)
			check(err)
			if current {
				t.Fatal("accepted mismatched memory epoch")
			}
			seen := map[string]string{}
			for _, message := range v {
				if message.Kind != "dialogue" {
					continue
				}
				if message.Text != message.OriginalText || strings.HasPrefix(message.Text, "[B站]") || strings.HasPrefix(message.Text, "[QQ]") {
					t.Fatal("platform leaked into dialogue", message)
				}
				seen[message.Text] = message.Channel
			}
			if seen["我喜欢露营1"] != "bilibili" || seen["好啊"] != "bilibili" || seen["QQ露营装备"] != "qq" {
				t.Fatal(seen)
			}
			for _, word := range []string{"露营达人", "喜欢露营"} {
				if !strings.Contains(fmt.Sprint(v)+v[0].Context.Navigation, word) {
					t.Fatal(word, v)
				}
			}
		}
		current, err := s.GatewayContextCurrent(ctx, p.SourceID, "42", b.ID, epoch)
		check(err)
		if current != want {
			t.Fatalf("outbound binding current = %v, want %v", current, want)
		}
	}
	shared(true)
	check(s.EnqueueGatewayExtraction(ctx, *b, next.EventID))
	batch2Exec(t, q, "UPDATE qq_relations SET score=59")
	videoAllowed(false)
	shared(false)
	x, err = q.ClaimExtraction(ctx, "test")
	check(err)
	if x != nil {
		t.Fatal("low score job")
	}
	batch2Exec(t, q, "UPDATE qq_relations SET score=60")
	last := msg("3")
	check(s.EnqueueGatewayExtraction(ctx, *b, last.EventID))
	running, e := q.ClaimExtraction(ctx, "in-flight")
	check(e)
	if running == nil {
		t.Fatal("missing job")
	}
	for range 2 {
		check(q.EnqueueBoundVideo(ctx, *b, qq.VideoShare{URL: "https://www.bilibili.com/video/av123", Title: "视频"}, "request"))
	}
	if batch2Count(t, q, "SELECT count(*) FROM events WHERE kind='qq_video_forward'") != 1 {
		t.Fatal("duplicate video")
	}
	delivery, e := q.Claim(ctx, "video-test", qq.NewPolicy(q.Account, nil))
	check(e)
	if delivery == nil || !strings.Contains(string(delivery.Payload), "qq_video") || delivery.VideoBindingID != b.ID || delivery.Owner != in.Actor {
		t.Fatal(delivery)
	}
	active, e := q.TaskDeliveryActive(ctx, delivery)
	check(e)
	if !active {
		t.Fatal("approved video blocked")
	}
	check(change("revoke"))
	active, e = q.TaskDeliveryActive(ctx, delivery)
	check(e)
	if active {
		t.Fatal("revoked video still active")
	}
	videoAllowed(false)
	if q.ExtractionActive(ctx, running) {
		t.Fatal("revoked lease still active")
	}
	running.Decision = memory.Decision{Action: "upsert", Key: "禁止写入", Value: "已解绑"}
	check(q.CompleteExtraction(ctx, running, true, nil))
	if batch2Count(t, q, "SELECT count(*) FROM user_memories") != 1 {
		t.Fatal("revoked extraction wrote a fact")
	}
	shared(false)
	timeline(in.Actor, "", 1)
	check(change("create"))
}

func TestGatewayRetryAndSweep(t *testing.T) {
	q := profileAssetDB(t)
	s := Store{Pool: q.Pool}
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	p, err := s.CreateGatewayPlatform(ctx, GatewayPlatform{Platform: "bilibili", Protocol: "bilicat.v1", AccountID: "77"}, "fixture")
	check(err)
	m, err := s.RecordChannelInboxEvent(ctx, ChannelInboxEvent{SourceID: p.SourceID, WireEventID: "1", PlatformMessageID: "1", PeerID: "42", Kind: "im.message", Attachments: []byte(`[{"kind":"share","id":"16","title":"第一集","author":"作者"}]`)})
	check(err)
	h, err := s.ListChannelL0History(ctx, p.SourceID, m.ThreadID, 5)
	check(err)
	if len(h) != 1 || h[0].Text != "[分享：第一集 · 作者]" {
		t.Fatal(h)
	}
	_, err = s.EnqueueGatewayOutboundAction(ctx, GatewayAction{SourceID: p.SourceID, EventID: m.EventID, ThreadID: m.ThreadID, Operation: "send_dm", IdempotencyKey: "reply", Payload: []byte(`{"text":"好啊"}`), ExpiresAt: time.Now().Add(time.Minute)})
	check(err)
	a, err := s.ClaimGatewayOutbox(ctx, p.SourceID)
	check(err)
	if a == nil {
		t.Fatal("missing claim")
	}
	check(s.RetryGatewayAction(ctx, *a, "BUSY", 10000))
	if batch2Count(t, q, "SELECT count(*) FROM outbox WHERE status='pending' AND retry_count=1 AND next_attempt_at>now()") != 1 {
		t.Fatal("missing backoff")
	}
	batch2Exec(t, q, "UPDATE channel_messages SET revoked=true")
	check(s.SweepGatewayActions(ctx))
	if batch2Count(t, q, "SELECT count(*) FROM outbox o JOIN actions a ON a.id=o.action_id WHERE o.status='cancelled' AND a.status='not_sent'") != 1 {
		t.Fatal("revoked action not cancelled")
	}
	_, err = s.ListUnresolvedGatewayActions(ctx, p.SourceID)
	check(err)
}
