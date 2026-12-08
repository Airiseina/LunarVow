package store

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestDecayMoodHalfLife(t *testing.T) {
	now := time.Date(2026, 12, 8, 8, 0, 0, 0, time.UTC) // 16:00 CST (baseline valence=0.25, energy=0.70, snark=0.52)
	initial := MoodState{
		Label:           "有点无语、懒得哄人",
		Valence:         -0.75,
		Energy:          0.30,
		Snark:           0.92,
		Reason:          "刚被刷屏吵到",
		HalfLifeMinutes: 120,
		UpdatedAt:       now.Add(-2 * time.Hour), // exactly 1 half-life
	}
	decayed := DecayMood(initial, now)
	if math.Abs(decayed.Valence-(-0.25)) > 0.01 {
		t.Fatalf("expected valence ~ -0.25 after 1 half-life, got %.4f", decayed.Valence)
	}
	if math.Abs(decayed.Energy-0.50) > 0.01 {
		t.Fatalf("expected energy ~ 0.50 after 1 half-life, got %.4f", decayed.Energy)
	}
	if math.Abs(decayed.Snark-0.72) > 0.01 {
		t.Fatalf("expected snark ~ 0.72 after 1 half-life, got %.4f", decayed.Snark)
	}
	if decayed.Reason != "刚被刷屏吵到" {
		t.Fatalf("expected fresh reason kept at 0.5 factor, got %q", decayed.Reason)
	}

	// After 4 half-lives (8h), factor = 0.0625 < 0.25, reason expires and mood returns near baseline.
	expired := DecayMood(initial, initial.UpdatedAt.Add(8*time.Hour))
	if expired.Reason != "" {
		t.Fatalf("expected expired reason cleared, got %q", expired.Reason)
	}
	line := FormatMoodLine(MoodState{}, now, "刚刷到点新鲜事")
	if !strings.Contains(line, "此刻状态：") || !strings.Contains(line, "刚刷到点新鲜事") {
		t.Fatalf("unexpected mood line: %q", line)
	}
}
