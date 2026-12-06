//go:build integration

package store_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"lunarvow/migrations"
)

func TestProfileMigrationUpDown(t *testing.T) {
	port := os.Getenv("LUNARVOW_TEST_DB_PORT")
	if port == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	cfg, e := pgxpool.ParseConfig("host=127.0.0.1 port=" + port + " user=lunarvow dbname=lunarvow sslmode=disable")
	if e != nil {
		t.Fatal(e)
	}
	cfg.ConnConfig.Password = os.Getenv("LUNARVOW_TEST_DB_PASSWORD")
	base, e := pgxpool.NewWithConfig(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer base.Close()
	schema := fmt.Sprintf("profile_migration_%d", time.Now().UnixNano())
	if _, e = base.Exec(ctx, "CREATE SCHEMA "+schema); e != nil {
		t.Fatal(e)
	}
	defer func() {
		clean, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = base.Exec(clean, "DROP SCHEMA "+schema+" CASCADE")
	}()
	local := cfg.Copy()
	local.ConnConfig.RuntimeParams["search_path"] = schema
	pool, e := pgxpool.NewWithConfig(ctx, local)
	if e != nil {
		t.Fatal(e)
	}
	defer pool.Close()
	if _, e = pool.Exec(ctx, `CREATE TABLE sources(id uuid PRIMARY KEY);CREATE TABLE external_plugins(plugin_id text PRIMARY KEY);INSERT INTO sources VALUES('00000000-0000-0000-0000-000000000001')`); e != nil {
		t.Fatal(e)
	}
	raw, e := migrations.FS.ReadFile("00038_profile_and_qzone.sql")
	if e != nil {
		t.Fatal(e)
	}
	db := stdlib.OpenDB(*local.ConnConfig)
	defer db.Close()
	p, e := goose.NewProvider(goose.DialectPostgres, db, fstest.MapFS{"00038_profile_and_qzone.sql": &fstest.MapFile{Data: raw}})
	if e != nil {
		t.Fatal(e)
	}
	for range 2 {
		if _, e = p.Up(ctx); e != nil {
			t.Fatal(e)
		}
		var disabled bool
		if e = pool.QueryRow(ctx, `SELECT NOT(avatar_enabled OR longnick_enabled OR post_enabled OR browse_enabled OR like_enabled OR comment_enabled) FROM profile_config`).Scan(&disabled); e != nil || !disabled {
			t.Fatal(disabled, e)
		}
		for _, module := range []string{"profile", "qzone"} {
			if _, e = pool.Exec(ctx, `INSERT INTO bot_circuit_breakers(source_id,module) VALUES('00000000-0000-0000-0000-000000000001',$1)`, module); e != nil {
				t.Fatal(e)
			}
		}
		if _, e = p.Down(ctx); e != nil {
			t.Fatal(e)
		}
		var count int
		if e = pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema=$1 AND table_name IN ('bot_profile_actions','bot_circuit_breakers','qzone_seen','profile_config','bot_profile_assets')`, schema).Scan(&count); e != nil || count != 0 {
			t.Fatal(count, e)
		}
	}
}
