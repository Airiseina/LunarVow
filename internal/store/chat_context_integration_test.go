//go:build integration

package store

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestAssistantHistoryBodyNormalizesEmptyAndStickerReplies(t *testing.T) {
	s := profileAssetDB(t)
	for _, tc := range []struct {
		name, text, tag string
		tags            []string
		attached, empty bool
		want            string
	}{
		{name: "pure sticker", tag: "无语", attached: true, want: "[[sticker:无语]]"},
		{name: "tag array fallback", tags: []string{"哈哈"}, attached: true, want: "[[sticker:哈哈]]"},
		{name: "generic sticker", attached: true, want: "[[sticker:表情]]"},
		{name: "text and sticker", text: "笑死", tag: "哈哈", attached: true, want: "笑死 [[sticker:哈哈]]"},
		{name: "empty reply", empty: true},
		{name: "blank reply", text: "   ", empty: true},
		{name: "text reply", text: "普通回复", want: "普通回复"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := json.Marshal(map[string]any{"message": []map[string]any{{"type": "text", "data": map[string]string{"text": tc.text}}}})
			if err != nil {
				t.Fatal(err)
			}
			var body *string
			err = s.Pool.QueryRow(t.Context(), `WITH a(qq_media_attached) AS (VALUES($1::boolean)),m(tag,tags) AS (VALUES($2::text,$3::text[])),o(payload) AS (VALUES($4::jsonb)),c(segments) AS (VALUES(NULL::jsonb)) SELECT `+assistantHistoryBody+` FROM a,m,o,c`, tc.attached, tc.tag, tc.tags, payload).Scan(&body)
			if err != nil {
				t.Fatal(err)
			}
			if tc.empty {
				if body != nil {
					t.Fatal("empty assistant reply retained", *body)
				}
			} else if body == nil || *body != tc.want {
				t.Fatalf("got %v, want %q", body, tc.want)
			}
		})
	}
}

func TestScheduledGroupBackgroundSkipsEvictedEmptyMessages(t *testing.T) {
	s := profileAssetDB(t)
	s.Account = "10001"
	var thread string
	if err := s.Pool.QueryRow(t.Context(), `INSERT INTO threads(logical_key,kind,group_id) VALUES('scheduled-group-context','group','30001') RETURNING id::text`).Scan(&thread); err != nil {
		t.Fatal(err)
	}
	for i, text := range []string{"旧话题", "", "今晚吃什么"} {
		var event string
		if err := s.Pool.QueryRow(t.Context(), `INSERT INTO events(source_id,dedup_key,thread_id,seq,kind,actor_id,occurred_at,received_at) VALUES($1,$2,$3,$4,'qq_message','20001',now(),now()-CASE WHEN $4::bigint=1 THEN interval '25 hours' ELSE interval '1 minute' END) RETURNING id::text`, s.SourceID, fmt.Sprint(i), thread, i+1).Scan(&event); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Pool.Exec(t.Context(), `INSERT INTO qq_messages(event_id,platform_message_id,text_body,segments,sender_name) VALUES($1,$2,$3,'[]','张三')`, event, fmt.Sprint(i), text); err != nil {
			t.Fatal(err)
		}
	}
	background, err := s.scheduledGroupBackground(t.Context(), &Turn{Thread: thread, Watermark: 4})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(background, "[张三 ") != 1 || !strings.HasSuffix(background, "今晚吃什么") {
		t.Fatal("evicted message produced an empty line", background)
	}
}
