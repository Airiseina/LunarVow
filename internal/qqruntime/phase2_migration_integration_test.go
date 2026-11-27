//go:build integration

package qqruntime_test

import (
	"crypto/rand"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"lunarvow/migrations"
)

func TestPhaseTwoMigrationRoundTrip(t *testing.T) {
	f := phaseOneDB(t, "24801")
	name := "memory_upgrade_" + strings.ToLower(rand.Text())
	schema := pgx.Identifier{name}.Sanitize()
	f.sql("CREATE SCHEMA " + schema)
	defer f.sql("DROP SCHEMA " + schema + " CASCADE")
	cfg := f.pool.Config().ConnConfig.Copy()
	cfg.RuntimeParams["search_path"] = schema + ",public"
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS, goose.WithTableName(name+".goose_db_version"))
	if err != nil {
		t.Fatal(err)
	}
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(f.ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	check := func(query string) {
		t.Helper()
		var good bool
		if err := db.QueryRowContext(f.ctx, query).Scan(&good); err != nil || !good {
			t.Fatal("migration invariant", query, err)
		}
	}
	if _, err = provider.UpTo(f.ctx, 13); err != nil {
		t.Fatal(err)
	}
	exec(`WITH src AS (INSERT INTO sources(kind,account_id) VALUES('qq_onebot11','24801') RETURNING id),
		th AS (INSERT INTO threads(logical_key,kind,owner_id) VALUES('legacy-dm','dm','24802') RETURNING id),
		ev AS (INSERT INTO events(source_id,dedup_key,thread_id,seq,kind,actor_id,occurred_at)
			SELECT src.id,'old-note',th.id,1,'qq_message','24802',now() FROM src,th RETURNING id,source_id,thread_id),
		msg AS (INSERT INTO qq_messages(event_id,platform_message_id,text_body,segments,sender_is_friend,memory_eligible)
			SELECT id,'1','旧的原文','[{"type":"text","data":{"text":"旧的原文"}}]',true,true FROM ev),
		fact AS (INSERT INTO memories(source_id,thread_id,subject,fact_key,body,visibility,external_allowed,revision,source_event_id,visibility_level)
			SELECT source_id,thread_id,'24802','约定','周日见','PRIVATE',true,23,id,'private_only' FROM ev RETURNING id,source_event_id)
		INSERT INTO memory_evidence SELECT id,source_event_id FROM fact`)
	if _, err = provider.UpTo(f.ctx, migrations.Version); err != nil {
		t.Fatal(err)
	}
	check(`SELECT count(*)=1 FROM user_memories m JOIN memory_evidence e ON e.memory_id=m.id AND e.event_id=m.source_event_id
		WHERE m.revision=23 AND body='周日见' AND visibility_level='private_only' AND note_format='simple_note'`)
	exec(`WITH moved AS (INSERT INTO conversation_messages_cold(event_id,text_body,segments)
		SELECT event_id,text_body,segments FROM qq_messages RETURNING event_id)
		UPDATE qq_messages q SET text_body='',segments='[]' FROM moved WHERE q.event_id=moved.event_id`)
	check(`SELECT count(*)=1 FROM conversation_messages WHERE role='user' AND archived AND text_body='旧的原文'`)
	exec(`UPDATE user_memories SET trajectory_state='consolidated' WHERE revision=23`)
	check(`SELECT count(*)=1 FROM memory_fact_contents WHERE revision=23 AND full_body='周日见' AND trajectory_state='consolidated'`)
	if _, err = provider.DownTo(f.ctx, 13); err != nil {
		t.Fatal(err)
	}
	check(`SELECT count(*)=1 FROM memories m JOIN qq_messages q ON q.event_id=m.source_event_id
		WHERE m.body='周日见' AND m.revision=23 AND m.visibility_level='private_only'
		AND q.text_body='旧的原文' AND q.segments#>>'{0,data,text}'='旧的原文'`)
	if _, err = provider.UpTo(f.ctx, migrations.Version); err != nil {
		t.Fatal(err)
	}
	check(`SELECT count(*)=1 FROM user_memories WHERE active AND body='周日见' AND revision=23`)
}
