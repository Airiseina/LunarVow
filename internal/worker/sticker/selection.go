// Package sticker selects a matching sticker from the words in this turn.
package sticker

import "strings"

func Emotion(user, reply string) string {
	for _, mood := range []struct {
		tag     string
		phrases []string
	}{
		{"安慰", []string{"抱抱", "辛苦了", "心疼", "别难过", "不要难过", "慢慢来", "陪着你"}},
		{"无语", []string{"无语", "离谱", "哭笑不得", "蚌埠住了", "我服了"}},
		{"庆祝", []string{"恭喜", "太棒了", "祝贺", "做到了", "庆祝一下", "真为你高兴"}},
	} {
		for _, phrase := range mood.phrases {
			if strings.Contains(reply, phrase) {
				return mood.tag
			}
		}
	}
	return ""
}
