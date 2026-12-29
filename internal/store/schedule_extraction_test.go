package store

import (
	"testing"
	"time"

	"lunarvow/internal/memory"
)

func TestUnsupportedScheduleExtractionSkipsQQWrites(t *testing.T) {
	s := &QQStore{}
	for _, x := range []Extraction{
		{BindingID: "gateway", Scope: AccessScope{Kind: "dm"}},
		{Scope: AccessScope{Kind: "gateway_dm"}},
	} {
		x.Decision = memory.Decision{Action: "none", CancelScheduleIDs: []int64{7},
			Schedules:     []memory.Schedule{{Kind: "reminder", Target: "dm", Summary: "喝水", FireAt: time.Now().Add(time.Hour)}},
			Anniversaries: []memory.Anniversary{{Kind: "birthday", Calendar: "solar", Month: 1, Day: 1}}}
		if saved, err := s.saveExtractedSchedules(t.Context(), nil, &x); len(saved) != 0 || err != nil {
			t.Fatal(saved, err)
		}
	}
}
