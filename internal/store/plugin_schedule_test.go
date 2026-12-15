package store

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestPluginScheduleValidationAndNormalization(t *testing.T) {
	var opts PluginScheduleOptions
	if e := json.Unmarshal([]byte(`{"max_items":10,"topics":["old"],"dedup_hours":-1}`), &opts); e != nil {
		t.Fatal(e)
	}
	s, e := normalizePluginSchedule(PluginSchedule{ScheduleEnabled: true, ScheduleTimes: []string{"20:00", "08:30", "20:00"}, ScheduleOptions: opts})
	if e != nil || !reflect.DeepEqual(s.ScheduleTimes, []string{"08:30", "20:00"}) || s.ScheduleOptions.ActionID != "run_now" {
		t.Fatal(s, e)
	}
	for _, clock := range []string{"8:30", "24:00", "12:60", " 08:30", "08:30:00"} {
		if _, e = normalizePluginSchedule(PluginSchedule{ScheduleTimes: []string{clock}}); e == nil {
			t.Fatal(clock)
		}
	}
	for _, raw := range []string{`[]`, `null`, `"text"`} {
		if _, e = normalizePluginSchedule(PluginSchedule{ScheduleOptions: PluginScheduleOptions{Payload: json.RawMessage(raw)}}); e == nil {
			t.Fatal(raw)
		}
	}
	if _, e = normalizePluginSchedule(PluginSchedule{ScheduleOptions: PluginScheduleOptions{ActionID: "custom", Payload: json.RawMessage(`{"value":42}`)}}); e != nil {
		t.Fatal(e)
	}
}
