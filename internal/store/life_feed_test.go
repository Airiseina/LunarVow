package store

import "testing"

func TestLifeFeedConfigValidation(t *testing.T) {
	s := ExternalPlugins{}
	base := LifeFeedConfig{
		Enabled:                 true,
		PromoteThreshold:        7,
		HourlySummaryLimit:      20,
		RawRetentionDays:        14,
		ChatContextLimit:        3,
		ProfileContextLimit:     8,
		ExternalEventDailyLimit: 6,
	}
	for _, tc := range []struct {
		name   string
		mutate func(*LifeFeedConfig)
	}{
		{"negative_chat_limit", func(c *LifeFeedConfig) { c.ChatContextLimit = -1 }},
		{"excessive_chat_limit", func(c *LifeFeedConfig) { c.ChatContextLimit = 21 }},
		{"negative_profile_limit", func(c *LifeFeedConfig) { c.ProfileContextLimit = -1 }},
		{"excessive_profile_limit", func(c *LifeFeedConfig) { c.ProfileContextLimit = 21 }},
		{"negative_external_limit", func(c *LifeFeedConfig) { c.ExternalEventDailyLimit = -1 }},
		{"excessive_external_limit", func(c *LifeFeedConfig) { c.ExternalEventDailyLimit = 51 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.mutate(&cfg)
			if err := s.SaveLifeConfig(t.Context(), cfg); err == nil {
				t.Fatalf("expected validation error for %+v", cfg)
			}
		})
	}
}

func TestScheduleConfigSurfItemsValidation(t *testing.T) {
	s := &QQStore{}
	base := ScheduleConfig{
		FestivalEnabled:      true,
		FestivalDailyLimit:   30,
		ReminderPendingLimit: 5,
		SurfEnabled:          true,
		SurfRunsPerDay:       3,
		SurfItemsPerRun:      2,
		SurfWindowStart:      10,
		SurfWindowEnd:        22,
	}
	for _, bad := range []int{0, -1, 11} {
		cfg := base
		cfg.SurfItemsPerRun = bad
		if err := s.SaveScheduleConfig(t.Context(), cfg); err == nil {
			t.Fatalf("expected validation error for surf_items_per_run=%d", bad)
		}
	}
}
