package profile

import (
	"strings"
	"testing"
)

func TestConfigAllowsAdministratorTuningAndReportsField(t *testing.T) {
	c := Config{AvatarPoolMax: 10, AvatarMinScore: 8, AvatarCleanupDays: 30, AvatarHours: 1, LongNickHours: 1, OnlineHours: 1, QQProfileHours: 1, QzoneProfileHours: 1,
		PostDailyLimit: 10, LikeDailyLimit: 50, CommentDailyLimit: 20, DelayMinMinutes: 0, DelayMaxMinutes: 120,
		ActiveStartHour: 23, ActiveEndHour: 9}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		edit func(*Config)
	}{
		{"头像间隔", func(c *Config) { c.AvatarHours = 0 }},
		{"每日说说", func(c *Config) { c.PostDailyLimit = 11 }},
		{"每日点赞", func(c *Config) { c.LikeDailyLimit = 51 }},
		{"每日评论", func(c *Config) { c.CommentDailyLimit = 21 }},
		{"延迟下限", func(c *Config) { c.DelayMinMinutes = -1 }},
		{"延迟上限", func(c *Config) { c.DelayMaxMinutes = 121 }},
		{"延迟上限", func(c *Config) { c.DelayMinMinutes, c.DelayMaxMinutes = 5, 4 }},
		{"作息开始", func(c *Config) { c.ActiveStartHour = 24 }},
		{"作息结束", func(c *Config) { c.ActiveEndHour = 25 }},
		{"作息起止", func(c *Config) { c.ActiveEndHour = c.ActiveStartHour }},
	} {
		copy := c
		tc.edit(&copy)
		if err := copy.Validate(); err == nil || !strings.Contains(err.Error(), tc.name) {
			t.Fatal(tc.name, err)
		}
	}
}
