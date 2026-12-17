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
	if seen[12] != "00012_group_mind_and_freshness.sql" || seen[9] != "00009_model_call_observability.sql" || seen[10] != "00010_poke_and_chat_avatars.sql" || seen[11] != "00011_plugin_chat_tools.sql" {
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
