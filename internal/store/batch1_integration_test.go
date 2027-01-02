//go:build integration

package store

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"lunarvow/internal/qq"
	"lunarvow/migrations"
)

func batchThread(t *testing.T, s *QQStore, kind string) string {
	t.Helper()
	var id string
	err := s.Pool.QueryRow(t.Context(), `INSERT INTO threads(logical_key,kind,owner_id,group_id) VALUES($1||gen_random_uuid()::text,$1,'20001',CASE WHEN $1='group' THEN '30001' END) RETURNING id::text`, kind).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func batchEvent(t *testing.T, s *QQStore, thread string, seq int, actor, kind, id, reply string, segments []qq.Segment) string {
	t.Helper()
	var event string
	err := s.Pool.QueryRow(t.Context(), `INSERT INTO events(source_id,thread_id,dedup_key,seq,kind,actor_id,occurred_at) VALUES($1,$2,$3,$4,$5,$6,now()) RETURNING id::text`, s.SourceID, thread, fmt.Sprintf("%s-%d", thread, seq), seq, kind, actor).Scan(&event)
	if err != nil {
		t.Fatal(err)
	}
	if kind == "qq_message" {
		raw, _ := json.Marshal(segments)
		if segments == nil {
			raw = []byte("[]")
		}
		_, err = s.Pool.Exec(t.Context(), `INSERT INTO qq_messages(event_id,platform_message_id,text_body,segments,reply_to_message_id) VALUES($1,$2,'',$3,NULLIF($4,''))`, event, id, raw, reply)
		if err != nil {
			t.Fatal(err)
		}
	}
	return event
}

func TestBatchMigrationTenRoundTrip(t *testing.T) {
	s := profileAssetDB(t)
	ctx := t.Context()
	if migrations.Version < 10 {
		t.Fatal(migrations.Version)
	}
	cfg := s.Pool.Config().ConnConfig.Copy()
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	var schema string
	if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS, goose.WithTableName(schema+".goose_db_version"))
	if err != nil {
		t.Fatal(err)
	}
	for _, origin := range []string{"admin", "surf", "chat"} {
		if _, err = db.ExecContext(ctx, `INSERT INTO bot_profile_assets(source_id,data,origin) VALUES($1,'asset',$2)`, s.SourceID, origin); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = provider.DownTo(ctx, 9); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM bot_profile_assets WHERE origin='chat'`).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO bot_profile_assets(source_id,data,origin) VALUES($1,'asset','chat')`, s.SourceID); err == nil {
		t.Fatal("down still permits chat")
	}
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_schema=current_schema() AND table_name='actions' AND column_name='qq_poke_target'`).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	if _, err = provider.UpTo(ctx, migrations.Version); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO bot_profile_assets(source_id,data,origin) VALUES($1,'asset','chat')`, s.SourceID); err != nil {
		t.Fatal(err)
	}
}

func TestDeliveryReplyWatermarkAndThresholds(t *testing.T) {
	s := profileAssetDB(t)
	ctx := t.Context()
	for _, kind := range []string{"group", "dm"} {
		thread := batchThread(t, s, kind)
		event := batchEvent(t, s, thread, 1, "20001", "qq_message", "42", "", nil)
		d := &QQDelivery{EventID: event, ThreadID: thread, Kind: kind}
		check := func(want string) {
			t.Helper()
			got, err := s.DeliveryReplyTarget(ctx, d)
			if err != nil || got != want {
				t.Fatal(kind, got, want, err)
			}
		}
		check("")
		batchEvent(t, s, thread, 2, "20001", "qq_message", "43", "", nil)
		check("")
		batchEvent(t, s, thread, 3, "20001", "qq_message", "44", "", nil)
		check("42")
		if err := s.Pool.QueryRow(ctx, `INSERT INTO turns(thread_id,input_event_id,input_watermark,status) VALUES($1,$2,3,'completed') RETURNING id::text`, thread, event).Scan(&d.TurnID); err != nil {
			t.Fatal(err)
		}
		check("")
		batchEvent(t, s, thread, 4, "20002", "qq_message", "45", "", nil)
		if kind == "group" {
			check("42")
		} else {
			check("")
		}
		batchEvent(t, s, thread, 5, "20002", "qq_message", "46", "", nil)
		check("42")
		d.ScheduleKind = "reminder"
		check("")
		d.ScheduleKind = ""
		d.Proactive = "dm"
		check("")
		d.Proactive = ""
		if _, err := s.Pool.Exec(ctx, `UPDATE qq_messages SET platform_message_id='poke:42' WHERE event_id=$1`, event); err != nil {
			t.Fatal(err)
		}
		check("")
		d.EventID = batchEvent(t, s, thread, 6, "10001", "qq_group_open", "", "", nil)
		check("")
	}
}

func TestBotQuoteMultisegmentAndProactiveReference(t *testing.T) {
	s := profileAssetDB(t)
	s.Account = "10001"
	ctx := t.Context()
	for _, kind := range []string{"qq_group_open", "qq_dm_open", "qq_schedule_fire"} {
		thread := batchThread(t, s, "group")
		origin := batchEvent(t, s, thread, 1, "10001", kind, "", "", nil)
		var turn, action string
		if err := s.Pool.QueryRow(ctx, `INSERT INTO turns(thread_id,input_event_id,input_watermark,status) VALUES($1,$2,1,'completed') RETURNING id::text`, thread, origin).Scan(&turn); err != nil {
			t.Fatal(err)
		}
		if err := s.Pool.QueryRow(ctx, `INSERT INTO actions(source_id,turn_id,event_id,thread_id,actor_account,operation,destination,payload_hash,idempotency_key,policy_revision,status) VALUES($1,$2,$3,$4,'10001','send_group_msg','group','hash','batch:'||$2::uuid::text,0,'confirmed') RETURNING id::text`, s.SourceID, turn, origin, thread).Scan(&action); err != nil {
			t.Fatal(err)
		}
		payload := `{"message":[{"type":"at","data":{"qq":"20001"}},{"type":"reply","data":{"id":"10"}},{"type":"text","data":{"text":"前半"}},{"type":"image","data":{}},{"type":"text","data":{"text":"后半"}}]}`
		if _, err := s.Pool.Exec(ctx, `INSERT INTO outbox(action_id,payload_ref,payload,status,platform_message_id) VALUES($1,'payload',$2,'confirmed','99');`, action, []byte(payload)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Pool.Exec(ctx, `INSERT INTO message_anchors(source_id,thread_id,platform_message_id,turn_id,reply_kind,action_id) VALUES($1,$2,'99',$3,'chat',$4)`, s.SourceID, thread, turn, action); err != nil {
			t.Fatal(err)
		}
		quoted := batchEvent(t, s, thread, 2, "20001", "qq_message", "100", "99", []qq.Segment{{Type: "reply", Data: map[string]string{"id": "99"}}})
		var key string
		if err := s.Pool.QueryRow(ctx, `SELECT logical_key FROM threads WHERE id=$1`, thread).Scan(&key); err != nil {
			t.Fatal(err)
		}
		found, bot, err := s.ResolveReplyTarget(ctx, key, "99")
		if err != nil || !found || !bot {
			t.Fatal(found, bot, err)
		}
		found, bot, err = s.ResolveReplyTarget(ctx, key, "100")
		if err != nil || !found || bot {
			t.Fatal(found, bot, err)
		}
		tx, err := s.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		ref, err := s.resolveTopicReference(ctx, tx, quoted, thread, "99")
		_ = tx.Rollback(ctx)
		if err != nil || ref.actionID != action || ref.eventID != origin {
			t.Fatal(kind, ref, err)
		}
		social, err := loadSocialContext(ctx, s.Pool, s.SourceID, thread, s.Account, []string{quoted}, nil)
		if err != nil || !social[quoted].QuoteBot || social[quoted].QuoteText != "前半后半" {
			t.Fatal(social, err)
		}
		var body string
		err = s.Pool.QueryRow(ctx, `SELECT `+assistantHistoryBody+` FROM actions a JOIN outbox o ON o.action_id=a.id LEFT JOIN conversation_replies_cold c ON c.action_id=a.id LEFT JOIN qq_media_items m ON m.id=a.qq_media_id WHERE a.id=$1`, action).Scan(&body)
		if err != nil || !strings.HasPrefix(body, "前半后半") {
			t.Fatal(body, err)
		}
		if _, err = s.Pool.Exec(ctx, `INSERT INTO conversation_replies_cold(action_id,event_id,segments) SELECT $1,$2,payload->'message' FROM outbox WHERE action_id=$1`, action, origin); err != nil {
			t.Fatal(err)
		}
		if _, err = s.Pool.Exec(ctx, `UPDATE outbox SET payload='{"message":[]}' WHERE action_id=$1`, action); err != nil {
			t.Fatal(err)
		}
		social, err = loadSocialContext(ctx, s.Pool, s.SourceID, thread, s.Account, []string{quoted}, nil)
		if err != nil || social[quoted].QuoteText != "前半后半" {
			t.Fatal(social, err)
		}
		for _, segments := range []string{`{}`, `"legacy text"`, `null`} {
			if _, err = s.Pool.Exec(ctx, `UPDATE conversation_replies_cold SET segments=$2::jsonb WHERE action_id=$1`, action, segments); err != nil {
				t.Fatal(err)
			}
			social, err = loadSocialContext(ctx, s.Pool, s.SourceID, thread, s.Account, []string{quoted}, nil)
			if err != nil || !social[quoted].QuoteBot || social[quoted].QuoteText != "" {
				t.Fatal(social, err)
			}
		}
		if _, err = s.Pool.Exec(ctx, `DELETE FROM conversation_replies_cold WHERE action_id=$1`, action); err != nil {
			t.Fatal(err)
		}
		if _, err = s.Pool.Exec(ctx, `UPDATE outbox SET payload='{"message":"legacy text"}' WHERE action_id=$1`, action); err != nil {
			t.Fatal(err)
		}
		social, err = loadSocialContext(ctx, s.Pool, s.SourceID, thread, s.Account, []string{quoted}, nil)
		if err != nil || !social[quoted].QuoteBot || social[quoted].QuoteText != "" {
			t.Fatal(social, err)
		}
	}
}
