package store

import (
	"testing"
	"time"
)

func TestConversationGapMinutesAndBoundaries(t *testing.T) {
	for _, tc := range []struct {
		gap  time.Duration
		want string
	}{
		{30 * time.Second, "刚聊完 30 秒前"},
		{time.Minute, "间隔 1 分钟"},
		{5 * time.Minute, "间隔 5 分钟"},
		{59*time.Minute + 59*time.Second, "间隔 59 分钟"},
		{time.Hour, "间隔 1 小时 0 分钟"},
		{time.Hour + 5*time.Minute, "间隔 1 小时 5 分钟"},
		{24 * time.Hour, "距上次对话 1 天"},
	} {
		if got := conversationGap(tc.gap); got != tc.want {
			t.Errorf("gap %v: %q want %q", tc.gap, got, tc.want)
		}
	}
}
