package migrations

import (
	"fmt"
	"io/fs"
	"strings"
	"testing"
)

func TestMigrationTenPreservesObservabilityAndUniqueVersions(t *testing.T) {
	if Version != 10 {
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
	if seen[9] != "00009_model_call_observability.sql" || seen[10] != "00010_poke_and_chat_avatars.sql" {
		t.Fatal(seen)
	}
	raw, _ := FS.ReadFile(seen[10])
	up, down, ok := strings.Cut(string(raw), "-- +goose Down")
	if !ok || !strings.Contains(up, "ADD COLUMN qq_poke_target") || !strings.Contains(up, "'admin', 'surf', 'chat'") || !strings.Contains(down, "DELETE FROM bot_profile_assets WHERE origin = 'chat'") || !strings.Contains(down, "DROP COLUMN IF EXISTS qq_poke_target") {
		t.Fatal(string(raw))
	}
}
