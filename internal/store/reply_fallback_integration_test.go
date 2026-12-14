//go:build integration

package store

import (
	"testing"

	"lunarvow/internal/qq"
)

func TestEvictedQuoteUsesSnapshotUntilReadableLocalContentExists(t *testing.T) {
	s := profileAssetDB(t)
	s.Account = "10001"
	ctx := t.Context()
	thread := batchThread(t, s, "group")
	original := batchEvent(t, s, thread, 1, "20001", "qq_message", "42", "", nil)
	quoted := batchEvent(t, s, thread, 2, "20002", "qq_message", "43", "42", []qq.Segment{{Type: "reply", Data: map[string]string{
		"id": "42", "quoted_sender_id": "20099", "quoted_sender_name": "远端名字", "quoted_text": "NapCat fallback snapshot",
	}}})
	var key string
	if err := s.Pool.QueryRow(ctx, `SELECT logical_key FROM threads WHERE id=$1`, thread).Scan(&key); err != nil {
		t.Fatal(err)
	}
	check := func(found bool, actor, text string) {
		t.Helper()
		got, bot, err := s.ResolveReplyTarget(ctx, key, "42")
		if err != nil || got != found || bot {
			t.Fatal(got, bot, err)
		}
		social, err := loadSocialContext(ctx, s.Pool, s.SourceID, thread, s.Account, []string{quoted}, nil)
		if err != nil {
			t.Fatal(err)
		}
		c := social[quoted]
		if !c.Quoted || c.QuoteBot || c.QuoteActor != actor || c.QuoteText != text {
			t.Fatal(c)
		}
	}
	// Queue eviction retains this row and idempotency key, but no readable body.
	check(false, "20099", "NapCat fallback snapshot")
	if _, err := s.Pool.Exec(ctx, `UPDATE qq_messages SET text_body='hot original' WHERE event_id=$1`, original); err != nil {
		t.Fatal(err)
	}
	check(true, "20001", "hot original")
	if _, err := s.Pool.Exec(ctx, `UPDATE qq_messages SET text_body='',segments='[{"type":"image","data":{}}]' WHERE event_id=$1`, original); err != nil {
		t.Fatal(err)
	}
	check(true, "20001", "")
	if _, err := s.Pool.Exec(ctx, `UPDATE qq_messages SET segments='[]' WHERE event_id=$1`, original); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `INSERT INTO conversation_messages_cold(event_id,text_body,segments) VALUES($1,'cold original','[]')`, original); err != nil {
		t.Fatal(err)
	}
	check(true, "20001", "cold original")
	if _, err := s.Pool.Exec(ctx, `UPDATE conversation_messages_cold SET text_body='',segments='[{"type":"image","data":{}}]' WHERE event_id=$1`, original); err != nil {
		t.Fatal(err)
	}
	check(true, "20001", "")
	if _, err := s.Pool.Exec(ctx, `UPDATE conversation_messages_cold SET segments='[]' WHERE event_id=$1`, original); err != nil {
		t.Fatal(err)
	}
	check(false, "20099", "NapCat fallback snapshot")
}

func TestAssistantHistoryNonArraySegments(t *testing.T) {
	s := profileAssetDB(t)
	for _, tc := range []struct {
		name, payload string
		cold          any
	}{
		{"missing", `{}`, nil},
		{"string payload", `{"message":"legacy text"}`, nil},
		{"object payload", `{"message":{"type":"text"}}`, nil},
		{"null payload", `{"message":null}`, nil},
		{"object cold", `{"message":[]}`, `{}`},
		{"string cold", `{"message":[]}`, `"legacy text"`},
		{"null cold", `{"message":[]}`, `null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body *string
			err := s.Pool.QueryRow(t.Context(), `WITH a(qq_media_attached) AS (VALUES(false)),m(tag,tags) AS (VALUES(''::text,'{}'::text[])),o(payload) AS (VALUES($1::jsonb)),c(segments) AS (VALUES($2::jsonb)) SELECT `+assistantHistoryBody+` FROM a,m,o,c`, tc.payload, tc.cold).Scan(&body)
			if err != nil || body != nil {
				t.Fatal(body, err)
			}
		})
	}
}
