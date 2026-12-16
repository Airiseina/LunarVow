package migrations

import (
	"fmt"
	"io/fs"
	"strings"
	"testing"
)

func TestMigrationsPreserveObservabilityAndUniqueVersions(t *testing.T) {
	if Version != 12 {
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
	if seen[9] != "00009_model_call_observability.sql" || seen[10] != "00010_poke_and_chat_avatars.sql" || seen[11] != "00011_plugin_chat_tools.sql" {
		t.Fatal(seen)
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
	raw, err := FS.ReadFile("00012_multi_platform_gateway.sql")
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
