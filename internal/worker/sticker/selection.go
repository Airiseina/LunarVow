// Package sticker selects a matching sticker from the words in this turn.
package sticker

import "strings"

func Celebration(user, reply string) bool {
	if !(strings.HasPrefix(user, "好消息") || strings.HasPrefix(user, "我通过了") || strings.HasPrefix(user, "我们赢了")) {
		return false
	}
	for _, word := range []string{"但是", "不过", "去世", "讽刺", "没有", "不想", "病", "救命", "隐私", "密码"} {
		if strings.Contains(user, word) || strings.Contains(reply, word) {
			return false
		}
	}
	return strings.Contains(reply, "恭喜") || strings.Contains(reply, "太棒了")
}
