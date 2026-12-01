package store

import (
	"context"
	"math/rand/v2"
	"time"
)

type DMConfig struct {
	Enabled          bool `json:"enabled"`
	ActiveStartHour  int  `json:"active_start_hour"`
	ActiveEndHour    int  `json:"active_end_hour"`
	MinIdleHours     int  `json:"min_idle_hours"`
	Cooldown60Hours  int  `json:"cooldown_60_hours"`
	Cooldown80Hours  int  `json:"cooldown_80_hours"`
	Cooldown90Hours  int  `json:"cooldown_90_hours"`
	JitterMinMinutes int  `json:"jitter_min_minutes"`
	JitterMaxMinutes int  `json:"jitter_max_minutes"`
	DailyGlobalLimit int  `json:"daily_global_limit"`
}

func readDMConfig(ctx context.Context, q taskQuery) (DMConfig, error) {
	var c DMConfig
	err := q.QueryRow(ctx, `SELECT enabled,active_start_hour,active_end_hour,min_idle_hours,cooldown_60_hours,cooldown_80_hours,cooldown_90_hours,jitter_min_minutes,jitter_max_minutes,daily_global_limit FROM proactive_dm_config`).Scan(&c.Enabled, &c.ActiveStartHour, &c.ActiveEndHour, &c.MinIdleHours, &c.Cooldown60Hours, &c.Cooldown80Hours, &c.Cooldown90Hours, &c.JitterMinMinutes, &c.JitterMaxMinutes, &c.DailyGlobalLimit)
	return c, err
}
func (c DMConfig) valid() bool {
	return c.ActiveStartHour >= 0 && c.ActiveStartHour <= 23 && c.ActiveEndHour >= 0 && c.ActiveEndHour <= 24 && c.MinIdleHours >= 0 && c.MinIdleHours <= 168 && c.Cooldown60Hours >= 1 && c.Cooldown60Hours <= 720 && c.Cooldown80Hours >= 1 && c.Cooldown80Hours <= 720 && c.Cooldown90Hours >= 1 && c.Cooldown90Hours <= 720 && c.JitterMinMinutes >= 0 && c.JitterMinMinutes <= 180 && c.JitterMaxMinutes >= c.JitterMinMinutes && c.JitterMaxMinutes <= 360 && c.DailyGlobalLimit >= 1 && c.DailyGlobalLimit <= 50
}
func (c DMConfig) base(score int) time.Duration {
	hours := c.Cooldown60Hours
	if score >= 90 {
		hours = c.Cooldown90Hours
	} else if score >= 80 {
		hours = c.Cooldown80Hours
	}
	return time.Duration(hours) * time.Hour
}
func (c DMConfig) jitter() time.Duration {
	seconds := c.JitterMinMinutes*60 + rand.IntN((c.JitterMaxMinutes-c.JitterMinMinutes)*60+1)
	return time.Duration(seconds) * time.Second
}

var beijing = time.FixedZone("Beijing", 8*60*60)

// End is exclusive. Equal hours mean a full-day window.
func (c DMConfig) window(now time.Time) (time.Time, bool) {
	local := now.In(beijing)
	hour := local.Hour()
	start, end := c.ActiveStartHour, c.ActiveEndHour
	if start == end || start == 0 && end == 24 {
		return now.Add(24 * time.Hour), true
	}
	inside := start == end || start < end && hour >= start && hour < end || start > end && (hour >= start || hour < end)
	if !inside {
		return time.Time{}, false
	}
	finish := time.Date(local.Year(), local.Month(), local.Day(), end, 0, 0, 0, beijing)
	if start == end || start > end && hour >= start {
		finish = finish.AddDate(0, 0, 1)
	}
	return finish, true
}
func (r Relations) DMConfig(ctx context.Context) (DMConfig, error) { return readDMConfig(ctx, r.Pool) }
func (r Relations) SaveDMConfig(ctx context.Context, c DMConfig) error {
	if !c.valid() {
		return InputError("请检查作息小时、静默/冷却、随机延迟范围和每日上限")
	}
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `UPDATE proactive_dm_config SET enabled=$1,active_start_hour=$2,active_end_hour=$3,min_idle_hours=$4,cooldown_60_hours=$5,cooldown_80_hours=$6,cooldown_90_hours=$7,jitter_min_minutes=$8,jitter_max_minutes=$9,daily_global_limit=$10,updated_at=now()`, c.Enabled, c.ActiveStartHour, c.ActiveEndHour, c.MinIdleHours, c.Cooldown60Hours, c.Cooldown80Hours, c.Cooldown90Hours, c.JitterMinMinutes, c.JitterMaxMinutes, c.DailyGlobalLimit)
	if err != nil {
		return err
	}
	// Shrinking a cooldown must not leave friends waiting for the old persisted date.
	// Keep the unanswered backoff and all optout/suspension boundaries intact.
	_, err = tx.Exec(ctx, `UPDATE qq_relations r SET next_proactive_after=LEAST(r.next_proactive_after,
 GREATEST(now(),COALESCE(r.last_interaction_at,now()-interval '30 days')+
 (CASE WHEN r.score>=90 THEN $2::int WHEN r.score>=80 THEN $3::int ELSE $4::int END)*
 (CASE WHEN r.unanswered_proactive_count>0 THEN 2 ELSE 1 END)*interval '1 hour'+
 ($5::int+random()*($6::int-$5::int))*interval '1 minute'))
 FROM sources s WHERE r.source_id=s.id AND s.account_id=$1 AND s.kind='qq_onebot11'
 AND r.score>=60 AND NOT r.proactive_suspended AND NOT r.proactive_optout`, r.Account, c.Cooldown90Hours, c.Cooldown80Hours, c.Cooldown60Hours, c.JitterMinMinutes, c.JitterMaxMinutes)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (r Relations) ResetProactive(ctx context.Context, actor string) error {
	_, err := r.Pool.Exec(ctx, `UPDATE qq_relations r SET unanswered_proactive_count=0,proactive_suspended=false,next_proactive_after=NULL FROM sources s WHERE r.source_id=s.id AND s.account_id=$1 AND s.kind='qq_onebot11' AND r.actor_id=$2`, r.Account, actor)
	return err
}
