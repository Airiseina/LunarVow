// Package sticker selects a matching sticker from the words in this turn.
package sticker

import (
	"slices"
	"strings"
)

var Tags = []string{"庆祝", "安慰", "无语", "搞笑", "疑惑", "赞同", "摸鱼", "晚安", "惊讶", "感谢", "问候"}

func ValidTag(tag string) bool { return slices.Contains(Tags, tag) }

func Emotion(user, reply string) string {
	if tag := emotion(reply); tag != "" {
		return tag
	}
	return emotion(user)
}
func emotion(text string) string {
	text = strings.NewReplacer("？", "?", "！", "!").Replace(text)
	for _, mood := range []struct {
		tag     string
		phrases []string
	}{
		{"安慰", []string{"抱抱", "摸摸", "辛苦了", "心疼", "别难过", "不要难过", "慢慢来", "陪着你"}},
		{"晚安", []string{"晚安", "睡个好觉", "好梦"}},
		{"无语", []string{"无语", "离谱", "哭笑不得", "蚌埠住了", "我服了"}},
		{"搞笑", []string{"哈哈", "笑死", "笑不活", "绷不住", "笑哭"}},
		{"庆祝", []string{"恭喜", "太棒了", "祝贺", "做到了", "庆祝一下", "真为你高兴", "牛啊", "太强了"}},
		{"疑惑", []string{"??", "没看懂", "怎么回事", "搞不懂"}},
		{"赞同", []string{"赞", "同意", "确实", "有道理", "没错", "说得对"}},
		{"摸鱼", []string{"摸鱼", "划水", "下班", "躺平"}},
		{"惊讶", []string{"好家伙", "居然", "震惊"}},
		{"感谢", []string{"谢谢", "感谢"}},
		{"问候", []string{"早安", "你好", "早上好"}},
	} {
		for _, phrase := range mood.phrases {
			if strings.Contains(text, phrase) {
				return mood.tag
			}
		}
	}
	return ""
}
