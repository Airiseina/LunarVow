package model

import (
	"testing"

	"lunarvow/internal/prompt"
)

func TestGroupTranscriptStartingWithAssistantBecomesUserBlock(t *testing.T) {
	input := []Message{
		{Role: "assistant", Kind: "group_transcript", Speaker: "星奈(你)", Text: "[星奈(你) 10:00]: 好呀"},
		{Role: "user", Kind: "group_transcript", Speaker: "小南", Text: "[小南 10:01]: @小北 你先来", ImageData: "current-image"},
	}
	for _, count := range []int{1, 2} {
		got := AssembleChat(prompt.DefaultPersona(), "", input[:count])
		if len(got) != 2 || got[1].Role != "user" || got[1].Speaker != "" {
			t.Fatal("first observed bot message retained assistant ownership", got)
		}
		want := input[0].Text
		if count == 2 {
			want += "\n" + input[1].Text
			if len(got[1].Images) != 1 || got[1].Images[0] != "current-image" {
				t.Fatal("candidate image lost", got[1])
			}
		}
		if got[1].Text != want || input[0].Role != "assistant" {
			t.Fatal("transcript text or source role changed", got, input)
		}
	}
}
