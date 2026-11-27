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
	download := put(group, "1602", "", "下载速度掉到五兆")
	planTopic, _ := topic(plan)
	downloadTopic, _ := topic(download)
	if planTopic == "" || downloadTopic == "" || planTopic == downloadTopic {
		t.Fatal("independent topics were not created")
	}
	if ok, err := ledger.AcceptChat(ctx, plan, policy, store.ChatIngress{}); ok || err != nil {
		t.Fatalf("topic input replay accepted: %v", err)
	}
	turn, prompt := read()
	if turn.Watermark != 1 || !strings.Contains(prompt, "星露谷联机") || strings.Contains(prompt, "下载速度") {
		t.Fatalf("two topics mixed in first turn: %q", prompt)
	}
	finish(turn, "旧联机回执：改到周四晚上八点", "19611")
	turn, prompt = read()
	if !strings.Contains(prompt, "下载速度") || strings.Contains(prompt, "星露谷") || strings.Contains(prompt, "旧联机回执") {
		t.Fatalf("two topics mixed in second turn: %q", prompt)
	}
	finish(turn, "下载检查已记录", "19612")

	mixed := put(group, "1603", "", "星露谷联机和下载速度一起说说？")
	if id, _ := topic(mixed); id != "" {
		t.Fatal("ambiguous message should be unclassified")
	}
	turn, prompt = read()
	if strings.Contains(prompt, "旧联机回执") || strings.Contains(prompt, "下载检查已记录") {
		t.Fatalf("unclassified turn borrowed context: %q", prompt)
	}
	finish(turn, "", "")

	board := put(group, "1604", "", "桌游聚会需要准备道具")
	more := put(group, "1605", "", "补充一下：带两副骰子")
	if id, basis := topic(more); basis != "supplement" || id == "" {
		t.Fatal("adjacent supplement was not associated")
	} else if want, _ := topic(board); id != want {
		t.Fatal("supplement attached to wrong topic")
	}
	turn, prompt = read()
	if turn.Watermark != 5 || !strings.Contains(prompt, "桌游聚会") || !strings.Contains(prompt, "两副骰子") {
		t.Fatalf("supplement was not merged: %q", prompt)
	}
	finish(turn, "", "")

	if _, err := pool.Exec(ctx, `UPDATE events SET received_at=received_at-interval '1 hour' WHERE source_id=$1 AND dedup_key=$2`,
		ledger.SourceID, plan.DedupKey); err != nil {
		t.Fatal(err)
	}
	resume := put(group, "1606", "19611", "后来改到哪天了？")
	if id, basis := topic(resume); id != planTopic || basis != "reference" {
		t.Fatal("old reply did not recover its topic")
	}
	turn, prompt = read()
	if !strings.Contains(prompt, "较早的同话题摘录") || !strings.Contains(prompt, "旧联机回执：改到周四") ||
		!strings.Contains(prompt, "星露谷联机") || strings.Contains(prompt, "下载检查已记录") {
		t.Fatalf("cold recovery used wrong context: %q", prompt)
	}
	finish(turn, "", "")

	cross := put("19609", "1607", "19611", "后来改到哪天了？")
	if id, _ := topic(cross); id != "" {
		t.Fatal("foreign group reference attached to a topic")
	}
	turn, prompt = read()
	if strings.Contains(prompt, "联机") {
		t.Fatalf("foreign group obtained old context: %q", prompt)
	}
	finish(turn, "", "")

	if _, err := pool.Exec(ctx, `INSERT INTO memory_hidden_events(event_id)
	  SELECT id FROM events WHERE source_id=$1 AND dedup_key=$2`, ledger.SourceID, plan.DedupKey); err != nil {
		t.Fatal(err)
	}
	hidden := put(group, "1608", "19611", "后来改到哪天了？")
	if id, _ := topic(hidden); id != "" {
		t.Fatal("hidden source was used to resolve its reply")
	}
	turn, prompt = read()
	if strings.Contains(prompt, "星露谷联机") || strings.Contains(prompt, "旧联机回执") {
		t.Fatalf("hidden source came back through a reference: %q", prompt)
	}
	finish(turn, "", "")

	old := message(group, "1609", "", "旧版入库的地图关卡记录")
	if ok, err := ledger.Accept(ctx, old, policy); err != nil || !ok {
		t.Fatalf("accept legacy message: %v", err)
	}
	if id, _ := topic(old); id != "" {
		t.Fatal("legacy input should initially have no topic")
	}
	legacyRef := put(group, "1610", "1609", "当时是哪个关卡？")
	if id, _ := topic(old); id == "" {
		t.Fatal("verified legacy message did not seed a topic")
	} else if ref, basis := topic(legacyRef); ref != id || basis != "reference" {
		t.Fatal("legacy reference did not preserve its original thread")
	}
	turn, prompt = read()
	if !strings.Contains(prompt, "旧版入库的地图关卡记录") || strings.Contains(prompt, "下载检查已记录") {
		t.Fatalf("legacy recovery used wrong context: %q", prompt)
	}
	finish(turn, "", "")

	matched := put(group, "1611", "", "下载速度为什么忽然恢复？")
	if id, basis := topic(matched); id != downloadTopic || basis != "term_match" {
		t.Fatal("unique term match did not continue the topic")
	}
	turn, prompt = read()
	if !strings.Contains(prompt, "下载速度掉到五兆") || strings.Contains(prompt, "桌游聚会") {
		t.Fatalf("term match used wrong context: %q", prompt)
	}
	finish(turn, "", "")
}
