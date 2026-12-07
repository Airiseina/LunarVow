package store

import (
	"reflect"
	"testing"
)

func TestPluginScheduleValidationAndNormalization(t *testing.T) {
	s, e := normalizePluginSchedule(PluginSchedule{ScheduleEnabled: true, ScheduleTimes: []string{"20:00", "08:30", "20:00"}, ScheduleOptions: PluginForwardOptions{MaxItems: 10, DedupHours: -1}})
	if e != nil || !reflect.DeepEqual(s.ScheduleTimes, []string{"08:30", "20:00"}) || s.ScheduleOptions.DedupHours != -1 {
		t.Fatal(s, e)
	}
	for _, clock := range []string{"8:30", "24:00", "12:60", " 08:30", "08:30:00"} {
		if _, e = normalizePluginSchedule(PluginSchedule{ScheduleTimes: []string{clock}}); e == nil {
			t.Fatal(clock)
		}
	}
	for _, opts := range []PluginForwardOptions{{MaxItems: 2}, {MaxItems: 21}, {MaxItems: 10, DedupHours: -2}} {
		if _, e = normalizePluginSchedule(PluginSchedule{ScheduleOptions: opts}); e == nil {
			t.Fatal(opts)
		}
	}
	s, e = normalizePluginSchedule(PluginSchedule{})
	if e != nil || s.ScheduleOptions.MaxItems != 10 || s.ScheduleOptions.DedupHours != 24 || s.ScheduleTimes == nil {
		t.Fatal(s, e)
	}
}
