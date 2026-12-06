package memory

import (
	"encoding/json"
	"strings"
	"time"

	"lunarvow/internal/jsonobject"
)

func decisionString(fields map[string]json.RawMessage, key string) string {
	var value string
	_ = json.Unmarshal(fields[key], &value)
	return strings.TrimSpace(value)
}
func decisionItems(raw json.RawMessage) []map[string]json.RawMessage {
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	out := []map[string]json.RawMessage{}
	for _, item := range items {
		var fields map[string]json.RawMessage
		if json.Unmarshal(item, &fields) == nil && fields != nil {
			out = append(out, fields)
		}
	}
	return out
}
func decisionTime(value string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t, nil
	}
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, value, time.FixedZone("Asia/Shanghai", 8*3600)); err == nil {
			return t, nil
		}
	}
	return time.Time{}, jsonobject.ParseError("invalid_schedule_time")
}
func parseDecisionExtras(fields map[string]json.RawMessage, in Input, d *Decision) {
	for _, f := range decisionItems(fields["schedules"]) {
		s := Schedule{Kind: decisionString(f, "kind"), Summary: decisionString(f, "summary"), Target: decisionString(f, "target")}
		if s.Kind == "" {
			s.Kind = "reminder"
		}
		if s.Target == "" {
			s.Target = in.Kind
		}
		t, err := decisionTime(decisionString(f, "fire_at"))
		if err != nil || (s.Kind != "reminder" && s.Kind != "self_timer") || (s.Target != "dm" && s.Target != "group") || s.Summary == "" || len([]rune(s.Summary)) > 300 || HardSensitive(s.Summary) {
			d.ParseWarning = "invalid_schedule"
			continue
		}
		if in.Kind != "" && s.Target != in.Kind {
			d.ParseWarning = "cross_session_schedule"
			continue
		}
		s.FireAt = t
		d.Schedules = append(d.Schedules, s)
	}
	for _, f := range decisionItems(fields["anniversaries"]) {
		a := Anniversary{Kind: decisionString(f, "kind"), Calendar: decisionString(f, "calendar")}
		month, e1 := jsonobject.Integer(f["month"])
		day, e2 := jsonobject.Integer(f["day"])
		if (a.Kind != "birthday" && a.Kind != "anniversary") || (a.Calendar != "solar" && a.Calendar != "lunar") || e1 != nil || e2 != nil || month < 1 || month > 12 || day < 1 || day > 31 {
			d.ParseWarning = "invalid_anniversary"
			continue
		}
		a.Month, a.Day = int(month), int(day)
		a.Leap, _ = jsonobject.Boolean(f["leap"])
		d.Anniversaries = append(d.Anniversaries, a)
	}
	var ids []json.RawMessage
	if json.Unmarshal(fields["cancel_schedule_ids"], &ids) == nil {
		for _, raw := range ids {
			id, err := jsonobject.Integer(raw)
			if err == nil && id > 0 {
				d.CancelScheduleIDs = append(d.CancelScheduleIDs, id)
			} else {
				d.ParseWarning = "invalid_cancel_schedule_id"
			}
		}
	}
	var follow map[string]json.RawMessage
	if json.Unmarshal(fields["followup"], &follow) == nil && follow != nil {
		f := Followup{Topic: Normalize(decisionString(follow, "topic")), Summary: decisionString(follow, "summary")}
		var delay float64
		var err error
		if raw := follow["delay_hours"]; len(raw) > 0 && string(raw) != "null" {
			delay, err = jsonobject.Number(raw)
		}
		f.DelayHours = delay
		f.GroupSpillover, _ = jsonobject.Boolean(follow["group_spillover"])
		if err == nil && f.Topic != "" && len([]rune(f.Topic)) <= 60 && f.Summary != "" && len([]rune(f.Summary)) <= 240 && delay >= 0 && delay <= 120 && !HardSensitive(f.Topic+" "+f.Summary) {
			d.Followup = &f
		} else {
			d.ParseWarning = "invalid_followup"
		}
	}
}
