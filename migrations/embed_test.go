package migrations

import (
	"fmt"
	"io/fs"
	"strings"
	"testing"
)

func TestMigrationsPreserveObservabilityAndUniqueVersions(t *testing.T) {
	if Version != 18 {
		t.Fatal(Version)
	}
	seen := map[int]string{}
	files, err := fs.Glob(FS, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		var n int
		if _, err := fmt.Sscanf(name, "%d_", &n); err != nil {
			t.Fatal(err)
		}
		if seen[n] != "" {
			t.Fatal("duplicate migration", name, seen[n])
		}
		seen[n] = name
	}
	if seen[12] != "00012_group_mind_and_freshness.sql" || seen[9] != "00009_model_call_observability.sql" || seen[10] != "00010_poke_and_chat_avatars.sql" || seen[11] != "00011_plugin_chat_tools.sql" {
		t.Fatal(seen)
	}
	v18, err := FS.ReadFile(seen[18])
	if err != nil || seen[18] != "00018_quote_action_only_topics.sql" || !strings.Contains(string(v18), "quoted_event_id IS NOT NULL OR quoted_action_id IS NOT NULL") {
		t.Fatal("missing action-only quote migration")
	}
	v17, err := FS.ReadFile(seen[17])
	if err != nil || seen[17] != "00017_mood_control_mode.sql" || !strings.Contains(string(v17), "control_mode") || !strings.Contains(string(v17), "bilibili_style_progress") {
		t.Fatal("missing mood control migration")
	}
	v16, err := FS.ReadFile(seen[16])
	if err != nil || seen[16] != "00016_dedup_and_profile_isolation.sql" || !strings.Contains(string(v16), "CREATE TABLE bot_feed_claims") || !strings.Contains(string(v16), "DROP TABLE bot_recent_openings;") {
		t.Fatal("missing dedup migration")
	}
	v15, err := FS.ReadFile(seen[15])
	if err != nil || seen[15] != "00015_video_feed_refs.sql" || !strings.Contains(string(v15), "video_bvid") {
		t.Fatal("missing video references")
	}
	v14, err := FS.ReadFile(seen[14])
	if err != nil || seen[14] != "00014_gateway_bindings_and_queues.sql" {
		t.Fatal(seen, err)
	}
	for _, name := range []string{"idx_platform_bindings_ext_active", "idx_platform_bindings_qq_active", "idx_platform_bindings_qq_lookup", "idx_gateway_turns_claim", "idx_gateway_turns_thread_active", "max_concurrent_turns BETWEEN 1 AND 8", "DROP TABLE gateway_turns;", "DROP TABLE platform_identity_bindings;"} {
		if !strings.Contains(string(v14), name) {
			t.Fatal(name)
		}
	}
	raw, _ := FS.ReadFile(seen[10])
	up, down, ok := strings.Cut(string(raw), "-- +goose Down")
	if !ok || !strings.Contains(up, "ADD COLUMN qq_poke_target") || !strings.Contains(up, "'admin', 'surf', 'chat'") || !strings.Contains(down, "DELETE FROM bot_profile_assets WHERE origin = 'chat'") || !strings.Contains(down, "DROP COLUMN IF EXISTS qq_poke_target") {
		t.Fatal(string(raw))
	}
	raw11, _ := FS.ReadFile(seen[11])
	up11, down11, ok11 := strings.Cut(string(raw11), "-- +goose Down")
	if !ok11 || !strings.Contains(up11, "CREATE TABLE plugin_chat_jobs") || !strings.Contains(down11, "DROP TABLE plugin_chat_jobs") {
		t.Fatal(string(raw11))
	}
}

func TestGatewayMigration(t *testing.T) {
	raw, err := FS.ReadFile("00013_multi_platform_gateway.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, down, ok := strings.Cut(strings.ReplaceAll(string(raw), "\r\n", "\n"), "-- +goose Down")
	if !ok || !strings.HasPrefix(up, "-- +goose Up") || !strings.Contains(up, "origin IN ('plugin', 'surf', 'gateway')") || !strings.Contains(down, "DELETE FROM bot_life_feeds WHERE origin = 'gateway'") || !strings.Contains(down, "origin IN ('plugin', 'surf')") {
		t.Fatal("gateway origin migration")
	}
	for _, table := range []string{"gateway_platforms", "gateway_platform_settings", "channel_windows", "channel_inbox", "channel_messages", "channel_send_state"} {
		if !strings.Contains(up, "CREATE TABLE "+table+" (") || !strings.Contains(down, "DROP TABLE "+table+";") {
			t.Fatal(table)
		}
	}
	for _, sql := range []string{up, down} {
		if !strings.Contains(sql, "-- +goose StatementBegin\nCREATE OR REPLACE FUNCTION capture_rsi_delivery()") || !strings.Contains(sql, "-- +goose StatementEnd") {
			t.Fatal("missing RSI function")
		}
	}
	if !strings.Contains(up, "s.kind='qq_onebot11'") || !strings.Contains(down, "SELECT source_id,id FROM actions WHERE id=NEW.action_id AND turn_id IS NOT NULL") {
		t.Fatal("RSI isolation or rollback")
	}
}
