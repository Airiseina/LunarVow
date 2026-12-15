package store

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

type PluginScheduleOptions struct {
	ActionID string          `json:"action_id"`
	Payload  json.RawMessage `json:"payload,omitempty"`
}
type PluginSchedule struct {
	ScheduleEnabled bool                  `json:"schedule_enabled"`
	ScheduleTimes   []string              `json:"schedule_times"`
	ScheduleOptions PluginScheduleOptions `json:"schedule_options"`
}
type DuePluginSchedule struct {
	PluginID string
	Options  PluginScheduleOptions
	Slot     string
}

func normalizePluginSchedule(s PluginSchedule) (PluginSchedule, error) {
	if len(s.ScheduleTimes) > 6 {
		return s, InputError("每日最多6个定时时刻")
	}
	seen := map[string]bool{}
	times := []string{}
	for _, v := range s.ScheduleTimes {
		t, e := time.Parse("15:04", v)
		if e != nil || t.Format("15:04") != v {
			return s, InputError("定时时刻须为北京时间 HH:MM（00:00–23:59）")
		}
		if !seen[v] {
			times = append(times, v)
			seen[v] = true
		}
	}
	sort.Strings(times)
	s.ScheduleTimes = times
	s.ScheduleOptions.ActionID = strings.TrimSpace(s.ScheduleOptions.ActionID)
	if s.ScheduleOptions.ActionID == "" {
		s.ScheduleOptions.ActionID = "run_now"
	}
	if len(s.ScheduleOptions.Payload) > 0 {
		var obj map[string]json.RawMessage
		if json.Unmarshal(s.ScheduleOptions.Payload, &obj) != nil || obj == nil {
			return s, InputError("定时动作 payload 须为 JSON 对象")
		}
	}
	return s, nil
}
func (s ExternalPlugins) SavePluginSchedule(ctx context.Context, id string, in PluginSchedule) error {
	in, e := normalizePluginSchedule(in)
	if e != nil {
		return e
	}
	raw, e := json.Marshal(in.ScheduleOptions)
	if e != nil {
		return e
	}
	tag, e := s.Pool.Exec(ctx, `UPDATE external_plugins SET schedule_enabled=$2,schedule_times=$3,schedule_options=$4,updated_at=now() WHERE plugin_id=$1 AND (NOT $2 OR EXISTS (SELECT 1 FROM jsonb_array_elements(actions) a WHERE a->>'id'=$5))`, id, in.ScheduleEnabled, in.ScheduleTimes, raw, in.ScheduleOptions.ActionID)
	if e == nil && tag.RowsAffected() == 0 {
		return InputError("插件不存在或未声明所选动作")
	}
	return e
}
func (s ExternalPlugins) ClaimDuePluginSchedules(ctx context.Context, now time.Time) ([]DuePluginSchedule, error) {
	local := now.In(time.FixedZone("Asia/Shanghai", 8*3600))
	slot := local.Format("2006-01-02 15:04")
	tx, e := s.Pool.Begin(ctx)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback(ctx)
	rows, e := tx.Query(ctx, `WITH due AS(SELECT plugin_id FROM external_plugins WHERE enabled AND schedule_enabled AND $1=ANY(schedule_times) AND last_scheduled_slot<>$2 FOR UPDATE SKIP LOCKED) UPDATE external_plugins p SET last_scheduled_slot=$2 FROM due WHERE p.plugin_id=due.plugin_id RETURNING p.plugin_id,p.schedule_options,p.last_scheduled_slot`, local.Format("15:04"), slot)
	if e != nil {
		return nil, e
	}
	items := []DuePluginSchedule{}
	for rows.Next() {
		var item DuePluginSchedule
		if e = rows.Scan(&item.PluginID, &item.Options, &item.Slot); e != nil {
			break
		}
		items = append(items, item)
	}
	if e == nil {
		e = rows.Err()
	}
	rows.Close()
	if e != nil {
		return nil, e
	}
	return items, tx.Commit(ctx)
}
