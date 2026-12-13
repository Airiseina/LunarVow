package prompt

import (
	"strings"
	"testing"
)

func TestStyleInstructionsHaveOnePersonaAuthority(t *testing.T) {
	for _, text := range []string{Sources, DefaultAffinityMid, DefaultAffinityHigh, FormatFewShot(DefaultFewShotSamples)} {
		for _, duplicate := range []string{"坏学生", "蠢蛋", "翘课", "忘带钥匙"} {
			if strings.Contains(text, duplicate) {
				t.Fatalf("duplicated persona example %q", duplicate)
			}
		}
	}
	if len(DefaultFewShotSamples) != 2 {
		t.Fatal("default sample count", len(DefaultFewShotSamples))
	}
	if !strings.Contains(Sticker, "不需要每条都发表情，情绪合适或对方要图时再发") {
		t.Fatal("sticker restraint lost")
	}
	if !strings.Contains(DefaultCore, "坏学生") || !strings.Contains(DefaultCore, "蠢蛋") {
		t.Fatal("core persona voice lost")
	}
}
