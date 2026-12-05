//go:build integration

package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
	"lunarvow/migrations"
)

// This narrow regression needs plain PostgreSQL only; the existing schema is
// represented by the three tables migration 30 actually references.
func TestExternalPluginMigrationAndLifecycle(t *testing.T) {
	port := os.Getenv("LUNARVOW_TEST_DB_PORT")
	if port == "" {
		t.Skip("use disposable PostgreSQL")
	}
	ctx, stop := context.WithTimeout(t.Context(), 30*time.Second)
	defer stop()
	cfg, err := pgxpool.ParseConfig("host=127.0.0.1 port=" + port + " user=lunarvow dbname=lunarvow sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Password = os.Getenv("LUNARVOW_TEST_DB_PASSWORD")
	base, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	schema := fmt.Sprintf("external_plugin_test_%d", time.Now().UnixNano())
	if _, err = base.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = base.Exec(cleanup, "DROP SCHEMA "+schema+" CASCADE")
	}()
	local := cfg.Copy()
	local.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, local)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	_, err = pool.Exec(ctx, `CREATE TABLE sources(id uuid PRIMARY KEY); CREATE TABLE user_memories(id bigint PRIMARY KEY);
 CREATE TABLE audit_log(actor_id text,operation text,object_kind text,object_key text,reason text);
 CREATE TABLE legacy_business_state(singleton boolean PRIMARY KEY,value text NOT NULL DEFAULT 'unchanged');
 INSERT INTO legacy_business_state VALUES(true,'unchanged');
 INSERT INTO sources VALUES('00000000-0000-0000-0000-000000000001'),('00000000-0000-0000-0000-000000000002')`)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := migrations.FS.ReadFile("00030_external_plugins.sql")
	if err != nil {
		t.Fatal(err)
	}
	sqlDB := stdlib.OpenDB(*local.ConnConfig)
	defer sqlDB.Close()
	v2, _ := migrations.FS.ReadFile("00034_external_plugin_platform_v2.sql")
	polish, _ := migrations.FS.ReadFile("00035_polish_and_fulfills.sql")
	life, _ := migrations.FS.ReadFile("00036_plugin_v21_life_feed.sql")
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, fstest.MapFS{"00030_external_plugins.sql": &fstest.MapFile{Data: raw}, "00034_external_plugin_platform_v2.sql": &fstest.MapFile{Data: v2}, "00035_polish_and_fulfills.sql": &fstest.MapFile{Data: polish}, "00036_plugin_v21_life_feed.sql": &fstest.MapFile{Data: life}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = provider.UpTo(ctx, 35); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO external_plugins(plugin_id,name,version,capabilities) VALUES('legacy-v35','legacy','1','["life_feed"]')`); err != nil {
		t.Fatal(err)
	}
	if _, err = provider.Up(ctx); err != nil {
		t.Fatal(err)
	}
	var grants []string
	if err = pool.QueryRow(ctx, `SELECT granted_capabilities FROM external_plugins WHERE plugin_id='legacy-v35'`).Scan(&grants); err != nil || len(grants) != 1 || grants[0] != "push_forward" {
		t.Fatal(grants, err)
	}
	if _, err = pool.Exec(ctx, `DELETE FROM external_plugins WHERE plugin_id='legacy-v35'`); err != nil {
		t.Fatal(err)
	}
	s := store.ExternalPlugins{Pool: pool, SourceID: "00000000-0000-0000-0000-000000000001", AdminID: "10001"}
	m := store.ExternalManifest{PluginID: "external-demo", Name: "外部插件", Version: "1.0.0", Capabilities: []string{"push_forward"}}
	if err = s.Operate(ctx, "missing-plugin", "delete", "admin:test"); !errors.Is(err, store.ErrPluginMissing) {
		t.Fatal("missing delete must be 404", err)
	}
	if err = s.SaveRecipient(ctx, "missing-plugin", qq.PushRecipient{Kind: "group", TargetID: "20001", Enabled: true}); !errors.Is(err, store.ErrPluginMissing) {
		t.Fatal("missing recipient plugin must be 404", err)
	}
	if enabled, err := s.Register(ctx, m); err != nil || !enabled {
		t.Fatal(enabled, err)
	}
	if err = s.Operate(ctx, m.PluginID, "disable", "admin:test"); err != nil {
		t.Fatal(err)
	}
	m.Version = "1.0.1"
	if enabled, err := s.Register(ctx, m); err != nil || enabled {
		t.Fatal("heartbeat overwrote switch", enabled, err)
	}
	in := store.ExternalRun{TriggerKind: "scheduled", IdempotencyKey: "today", Title: "今日", Summary: json.RawMessage(`{"title":"今日"}`)}
	if _, _, err = s.Begin(ctx, m.PluginID, in); !errors.Is(err, store.ErrPluginDisabled) {
		t.Fatal(err)
	}
	if err = s.Operate(ctx, m.PluginID, "enable", "admin:test"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	firsts := 0
	var run store.ExternalRun
	for range 4 {
		wg.Go(func() {
			r, duplicate, e := s.Begin(ctx, m.PluginID, in)
			mu.Lock()
			defer mu.Unlock()
			if e != nil {
				t.Error(e)
			}
			if !duplicate {
				firsts++
				run = r
			}
		})
	}
	wg.Wait()
	if firsts != 1 {
		t.Fatal("database idempotency", firsts)
	}
	if err = s.SaveRecipient(ctx, m.PluginID, qq.PushRecipient{Kind: "group", TargetID: "20001", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	other := s
	other.SourceID = "00000000-0000-0000-0000-000000000002"
	if recipients, err := other.Recipients(ctx, m.PluginID); err != nil || len(recipients) != 0 {
		t.Fatal("recipient source isolation", recipients, err)
	}
	run.State = "completed"
	run.Report = []store.PluginDelivery{{Kind: "dm", TargetID: "10001", State: "confirmed"}}
	if err = s.Finish(ctx, m.PluginID, run); err != nil {
		t.Fatal(err)
	}
	var day string
	if err = pool.QueryRow(ctx, `SELECT value FROM legacy_business_state`).Scan(&day); err != nil || day != "unchanged" {
		t.Fatal("external plugin must not mutate unrelated business state", day, err)
	}
	list, err := s.List(ctx)
	if err != nil || len(list) != 1 || !list[0].Online || len(list[0].Recipients) != 1 || len(list[0].RecentRuns) != 1 || list[0].RecentRuns[0].Report[0].State != "confirmed" {
		t.Fatal(list, err)
	}

	// Fulfills is metadata only; completing a push never executes business code.
	extension := store.ExternalManifest{PluginID: "another-report", Name: "外部能力", Version: "1", Fulfills: []string{"daily_report"}}
	if _, err = s.Register(ctx, extension); err != nil {
		t.Fatal(err)
	}
	if got, e := s.Plugin(ctx, extension.PluginID); e != nil || len(got.Fulfills) != 1 || got.Fulfills[0] != "daily_report" {
		t.Fatal(got, e)
	}
	for _, trigger := range []string{"scheduled", "manual"} {
		run, _, e := s.Begin(ctx, extension.PluginID, store.ExternalRun{TriggerKind: trigger, IdempotencyKey: trigger, Summary: json.RawMessage(`{}`)})
		if e != nil {
			t.Fatal(e)
		}
		run.State = "completed"
		run.Report = []store.PluginDelivery{{Kind: "dm", TargetID: "10001", State: "confirmed"}}
		if e = s.Finish(ctx, extension.PluginID, run); e != nil {
			t.Fatal(e)
		}
		var value string
		if e = pool.QueryRow(ctx, `SELECT value FROM legacy_business_state`).Scan(&value); e != nil || value != "unchanged" {
			t.Fatal(value, e)
		}
	}
	if err = s.Operate(ctx, m.PluginID, "delete", "admin:test"); !errors.Is(err, store.ErrPluginOnline) {
		t.Fatal("deleted online plugin", err)
	}
	if _, err = pool.Exec(ctx, `UPDATE external_plugins SET last_heartbeat_at=now()-interval '11 minutes'`); err != nil {
		t.Fatal(err)
	}
	if err = s.Operate(ctx, m.PluginID, "delete", "admin:test"); err != nil {
		t.Fatal(err)
	}
	if runs, err := s.Runs(ctx, m.PluginID); err != nil || len(runs) != 0 {
		t.Fatal("cascade runs", runs, err)
	}
	platform := pluginhost.ExternalService{Open: func(context.Context) (pluginhost.ExternalRepository, error) { return s, nil }}
	token, syncState, err := platform.Connect(ctx, pluginhost.PluginConnect{ExternalManifest: store.ExternalManifest{PluginID: "pull-demo", Name: "拉取测试", Mode: "pull"}})
	if err != nil || token == "" || syncState.PluginID != "pull-demo" {
		t.Fatal(syncState, err)
	}
	if _, _, err := platform.Connect(ctx, pluginhost.PluginConnect{ExternalManifest: store.ExternalManifest{PluginID: "pull-demo", Name: "重复", Mode: "pull"}}); !errors.Is(err, store.ErrPluginConflict) {
		t.Fatal("duplicate create", err)
	}
	if id, err := s.AuthenticatePlugin(ctx, token); err != nil || id != "pull-demo" {
		t.Fatal(id, err)
	}
	manifest := store.ExternalManifest{PluginID: "pull-demo", Name: "拉取测试", Version: "2", Fulfills: []string{"daily_report"}, ConfigSchema: map[string]store.PluginField{"clock": {Type: "time", Default: "21:00"}}, Actions: []store.PluginAction{{ID: "run", Label: "执行"}}}
	registered, err := platform.RegisterManifest(ctx, "pull-demo", manifest)
	if err != nil || registered.ConfigValues["clock"] != "21:00" {
		t.Fatal(registered, err)
	}
	if p, e := s.Plugin(ctx, "pull-demo"); e != nil || len(p.Fulfills) != 1 {
		t.Fatal("UpdateManifest lost fulfills", p, e)
	}
	list, e := s.List(ctx)
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, p := range list {
		if p.PluginID == "pull-demo" && len(p.Fulfills) == 1 {
			found = true
		}
	}
	if !found {
		t.Fatal("List lost fulfills")
	}
	version, err := platform.Configure(ctx, "pull-demo", map[string]any{"clock": "22:00"})
	if err != nil || version <= registered.ConfigVersion {
		t.Fatal(version, err)
	}
	cid, err := platform.PluginAction(ctx, "pull-demo", "run", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	state, err := platform.Sync(ctx, "pull-demo", "online", "ready", true)
	if err != nil || state.ConfigVersion != version || len(state.PendingCommands) != 1 || state.PendingCommands[0].ID != cid || state.PendingCommands[0].State != "running" {
		t.Fatal(state, err)
	}
	if commands, err := other.ClaimPluginCommands(ctx, "pull-demo"); err != nil || len(commands) != 0 {
		t.Fatal("foreign source claimed command", commands, err)
	}
	if err := s.FinishPluginCommand(ctx, "pull-demo", cid, "completed", "ok"); err != nil {
		t.Fatal(err)
	}
	commands, err := s.Commands(ctx, "pull-demo")
	if err != nil || len(commands) != 1 || commands[0].Result != "ok" {
		t.Fatal(commands, err)
	}
	rotated, err := s.RotatePluginToken(ctx, "pull-demo")
	if err != nil || rotated == token {
		t.Fatal(err)
	}
	if _, err := s.AuthenticatePlugin(ctx, token); err == nil {
		t.Fatal("rotated token still authenticates")
	}
	if _, err = provider.Down(ctx); err != nil {
		t.Fatal("down migration", err)
	}
	if _, err = provider.Up(ctx); err != nil {
		t.Fatal("reapply migration", err)
	}
}
