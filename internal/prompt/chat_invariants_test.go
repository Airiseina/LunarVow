package prompt

import (
	"strings"
	"testing"
)

func TestChatImageAndBrevityInstructions(t *testing.T) {
	for _, want := range []string{"严禁像看图说话", "初音可爱捏", "不要逐条复述原记录", "默认 1 句短话", "10~30 字", "不复述对方原话"} {
		if !strings.Contains(Sources, want) {
			t.Fatal(want)
		}
	}
	if !strings.Contains(Sticker, "不需要每条都发表情，情绪合适或对方要图时再发") {
		t.Fatal("sticker moderation invariant")
	}
	if !strings.Contains(DefaultCore, "10~30 字") || !strings.Contains(DefaultRSIAnchor, "10~30字") {
		t.Fatal("persona brevity drift")
	}
}
