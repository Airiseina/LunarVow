//go:build integration

package qqruntime_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/config"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

func TestA6GroupTopicsAndContext(t *testing.T) {
	port, err := strconv.Atoi(os.Getenv("LUNARVOW_TEST_DB_PORT"))
	if err != nil {
		t.Skip("use disposable integration database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db := config.Database{Host: "127.0.0.1", Port: port, Name: "lunarvow", User: "lunarvow", SSLMode: "disable", MaxConnections: 8}
	password := os.Getenv("LUNARVOW_TEST_DB_PASSWORD")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := store.Migrate(ctx, db, password, "up", log); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, db, password)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ledger, err := store.OpenQQ(ctx, pool, "19601")
	if err != nil {
		t.Fatal(err)
	}
	policy := qq.NewPolicy("19601", nil)
	const group = "19602"
	const actor = "19603"
	scores := store.Relations{Pool: pool, Account: policy.Account}
	if err := scores.SetScore(ctx, "friend", actor, 60, "fixture"); err != nil {
		t.Fatal(err)
	}
	message := func(group, id, ref, body string) qq.Message {
		t.Helper()
		segments := []qq.Segment{
			{Type: "at", Data: map[string]string{"qq": "19601"}},
			{Type: "text", Data: map[string]string{"text": body}},
		}
		if ref != "" {
			segments = append(segments, qq.Segment{Type: "reply", Data: map[string]string{"id": ref}})
		}
		raw, err := json.Marshal(map[string]any{
			"post_type": "message", "message_type": "group", "sub_type": "normal",
			"self_id": "19601", "group_id": group, "user_id": actor, "message_id": id,
			"time": time.Now().Unix(), "message": segments,
		})
		if err != nil {
			t.Fatal(err)
		}
		m, reason := policy.Normalize(raw)
		if reason != "" {
			t.Fatalf("normalize %s: %s", id, reason)
		}
		return m
	}
	put := func(group, id, ref, text string) qq.Message {
		t.Helper()
		m := message(group, id, ref, text)
		if ok, err := ledger.AcceptChat(ctx, m, policy, store.ChatIngress{Roster: qq.GroupRoster{SenderIsFriend: true}}); !ok || err != nil {
			t.Fatalf("accept %s: %v", id, err)
		}
		return m
	}
	topic := func(m qq.Message) (id, basis string) {
		t.Helper()
		err := pool.QueryRow(ctx, `SELECT COALESCE(tm.topic_id::text,''),COALESCE(tm.basis,'')
          FROM events e LEFT JOIN qq_topic_members tm ON tm.event_id=e.id
          WHERE e.source_id=$1 AND e.dedup_key=$2`, ledger.SourceID, m.DedupKey).Scan(&id, &basis)
		if err != nil {
			t.Fatal(err)
		}
		return id, basis
	}
	read := func() (*store.Turn, string) {
		t.Helper()
		turn, err := ledger.ClaimTurn(ctx, "a6-chat")
		if err != nil || turn == nil {
			t.Fatalf("missing turn: %v", err)
		}
		history, err := ledger.PrepareContext(ctx, turn)
		if err != nil {
			t.Fatal(err)
		}
		var prompt strings.Builder
		for _, line := range history {
			prompt.WriteString(line.Text)
			prompt.WriteByte('\n')
		}
		return turn, prompt.String()
	}
	finish := func(turn *store.Turn, text, receipt string) {
		t.Helper()
		if err := ledger.FinishTurn(ctx, turn, text, "", policy); err != nil {
			t.Fatal(err)
		}
		if receipt == "" {
			return
		}
		out, err := ledger.Claim(ctx, "a6-send", policy)
		if err != nil || out == nil {
			t.Fatalf("missing delivery: %v", err)
		}
		if err := ledger.Finish(ctx, out.ActionID, out.Fence, "confirmed", "receipt", receipt); err != nil {
			t.Fatal(err)
		}
	}

	plan := put(group, "1601", "", "计划星露谷联机，周三晚上八点")
	planTopic, _ := topic(plan)
	turn, body := read()
	if !strings.Contains(body, "星露谷联机") {
		t.Fatal(body)
	}
	finish(turn, "旧联机回执：周四晚上八点", "19611")
	next := put(group, "1602", "", "下载速度掉到五兆")
	if id, basis := topic(next); id != planTopic || basis != "continuity" {
		t.Fatalf("same actor continuity %s %s", id, basis)
	}
	turn, body = read()
	if !strings.Contains(body, "星露谷联机") || !strings.Contains(body, "下载速度") {
		t.Fatal("hot ping-pong lost history", body)
	}
	finish(turn, "", "")
	// Archive both sides of the exchange; the hot query must read the cold bot reply.
	_, err = pool.Exec(ctx, `INSERT INTO conversation_replies_cold(action_id,event_id,segments) SELECT a.id,a.event_id,o.payload->'message' FROM actions a JOIN outbox o ON o.action_id=a.id WHERE a.source_id=$1 AND o.platform_message_id='19611'`, ledger.SourceID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `UPDATE outbox o SET payload=jsonb_set(payload,'{message}','[]') FROM actions a WHERE a.id=o.action_id AND a.source_id=$1 AND o.platform_message_id='19611'`, ledger.SourceID)
	if err != nil {
		t.Fatal(err)
	}
	// Age the original text into cold storage; an explicit quote still resolves it.
	_, err = pool.Exec(ctx, `INSERT INTO conversation_messages_cold(event_id,text_body,segments) SELECT event_id,text_body,segments FROM qq_messages WHERE event_id=(SELECT id FROM events WHERE source_id=$1 AND dedup_key=$2) ON CONFLICT DO NOTHING`, ledger.SourceID, plan.DedupKey)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `UPDATE qq_messages SET text_body='',segments='[]' WHERE event_id=(SELECT id FROM events WHERE source_id=$1 AND dedup_key=$2)`, ledger.SourceID, plan.DedupKey)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `UPDATE events SET received_at=received_at-interval '1 hour' WHERE source_id=$1`, ledger.SourceID)
	if err != nil {
		t.Fatal(err)
	}
	resume := put(group, "1603", "19611", "后来改到哪天了？")
	if id, basis := topic(resume); id != planTopic || basis != "reference" {
		t.Fatal("confirmed bot reference", id, basis)
	}
	turn, body = read()
	if !strings.Contains(body, "星露谷联机") || !strings.Contains(body, "旧联机回执") {
		t.Fatal("cold topology lost original", body)
	}
	finish(turn, "", "")
	cross := put("19609", "1604", "19611", "后来改到哪天了？")
	if id, basis := topic(cross); id == "" || id == planTopic || basis != "start" {
		t.Fatal("foreign quote should seed its own topic", id, basis)
	}
	turn, body = read()
	if strings.Contains(body, "星露谷") {
		t.Fatal("cross-thread history", body)
	}
	finish(turn, "", "")
	_, err = pool.Exec(ctx, `INSERT INTO memory_hidden_events(event_id) SELECT id FROM events WHERE source_id=$1 AND dedup_key=$2`, ledger.SourceID, plan.DedupKey)
	if err != nil {
		t.Fatal(err)
	}
	put(group, "1605", "19611", "后来改到哪天了？")
	turn, body = read()
	if strings.Contains(body, "星露谷联机") || strings.Contains(body, "旧联机回执") {
		t.Fatal("forgotten quoted source", body)
	}
	finish(turn, "", "")
}
