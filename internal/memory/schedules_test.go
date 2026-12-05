package memory

import (
	"testing"
	"time"
)

func TestScheduleOnlyDecisionAndTimeLimits(t *testing.T) {
	now := time.Now()
	raw := `{"action":"none","schedules":[{"kind":"reminder","fire_at":"` + now.Add(2*time.Hour).Format(time.RFC3339) + `","summary":"明早七点起床","target":"dm"}],"anniversaries":[{"kind":"birthday","calendar":"lunar","month":8,"day":15}],"cancel_schedule_ids":[12]}`
	d, e := ParseDecision(raw, Input{Text: "明早叫我"})
	if e != nil || len(d.Schedules) != 1 || len(d.Anniversaries) != 1 || len(d.CancelScheduleIDs) != 1 || !d.Schedules[0].Valid(now, "dm") {
		t.Fatal(d, e)
	}
	for _, duration := range []time.Duration{30 * time.Second, 61 * 24 * time.Hour} {
		s := d.Schedules[0]
		s.FireAt = now.Add(duration)
		if s.Valid(now, "dm") {
			t.Fatal(duration)
		}
	}
	if d.Schedules[0].Valid(now, "group") {
		t.Fatal("cross session")
	}
}
