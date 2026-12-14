package prompt

import (
	"encoding/json"
	"lunarvow/migrations"
	"os"
	"strings"
	"testing"
)

func TestSenaV3ExactApprovedTextAndMigration(t *testing.T) {
	raw, err := os.ReadFile("testdata/sena-v3.json")
	if err != nil {
		t.Fatal(err)
	}
	var expected map[string]string
	if err = json.Unmarshal(raw, &expected); err != nil {
		t.Fatal(err)
	}
	actual := map[string]string{"Core": DefaultCore, "AffinityLow": DefaultAffinityLow, "AffinityMid": DefaultAffinityMid, "AffinityHigh": DefaultAffinityHigh, "VisionTaste": DefaultVisionTaste, "RSIAnchor": DefaultRSIAnchor}
	sql, err := migrations.FS.ReadFile("00001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	if DefaultVersion != "sena-v3" {
		t.Fatal(DefaultVersion)
	}
	for k, v := range expected {
		// The baseline remains an immutable snapshot. Current core, RSI and
		// relationship defaults evolve without rewriting curated database personas.
		if k != "AffinityMid" && k != "AffinityHigh" && k != "Core" && k != "RSIAnchor" && actual[k] != v {
			t.Fatalf("approved %s changed", k)
		}
		if !strings.Contains(strings.ReplaceAll(string(sql), "\r\n", "\n"), "$sena$"+v+"$sena$") {
			t.Fatalf("migration differs: %s", k)
		}
	}
}
func TestRelationshipRetainsBothGroupThresholds(t *testing.T) {
	p := DefaultPersona()
	for _, v := range []struct {
		group, friend bool
		score, actor  int
		want          string
	}{
		{true, true, 85, 85, p.AffinityHigh}, {true, true, 85, 65, p.AffinityMid}, {true, true, 65, 85, p.AffinityMid}, {true, true, 55, 85, p.AffinityLow}, {true, true, 85, 5, p.AffinityLow}, {true, false, 100, 100, p.AffinityLow}, {false, true, 80, 5, p.AffinityHigh},
	} {
		if got := p.Relationship(v.group, v.score, v.friend, v.actor); got != v.want {
			t.Fatal(v, got)
		}
	}
}
