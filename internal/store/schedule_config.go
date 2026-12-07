package store

import (
	"context"
	"encoding/json"
	"lunarvow/internal/memory"
	"lunarvow/internal/qq"
	"time"
)

type FestivalConfig struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Enabled       bool   `json:"enabled"`
	AllowMidnight bool   `json:"allow_midnight"`
}
type ScheduleConfig struct {
	SurfInterests        []string         `json:"surf_interests"`
	SurfInterestMode     string           `json:"surf_interest_mode"`
	SurfExcludeTopics    []string         `json:"surf_exclude_topics"`
	FestivalEnabled      bool             `json:"festival_enabled"`
	FestivalDailyLimit   int              `json:"festival_daily_limit"`
	Festivals            []FestivalConfig `json:"festivals"`
	ReminderPendingLimit int              `json:"reminder_pending_limit"`
	SurfEnabled          bool             `json:"surf_enabled"`
	SurfRunsPerDay       int              `json:"surf_runs_per_day"`
	SurfItemsPerRun      int              `json:"surf_items_per_run"`
	SurfWindowStart      int              `json:"surf_window_start"`
	SurfWindowEnd        int              `json:"surf_window_end"`
}
type GroupOpenConfig struct {
	Enabled          bool `json:"enabled"`
	ActiveStartHour  int  `json:"active_start_hour"`
	ActiveEndHour    int  `json:"active_end_hour"`
	DailyLimit       int  `json:"daily_limit"`
	MinIdleMinutes   int  `json:"min_idle_minutes"`
	Cooldown60Hours  int  `json:"cooldown_60_hours"`
	Cooldown80Hours  int  `json:"cooldown_80_hours"`
	Cooldown90Hours  int  `json:"cooldown_90_hours"`
	JitterMinMinutes int  `json:"jitter_min_minutes"`
	JitterMaxMinutes int  `json:"jitter_max_minutes"`
}

func (c GroupOpenConfig) dm() DMConfig {
	return DMConfig{Enabled: c.Enabled, ActiveStartHour: c.ActiveStartHour, ActiveEndHour: c.ActiveEndHour, Cooldown60Hours: c.Cooldown60Hours, Cooldown80Hours: c.Cooldown80Hours, Cooldown90Hours: c.Cooldown90Hours, JitterMinMinutes: c.JitterMinMinutes, JitterMaxMinutes: c.JitterMaxMinutes, DailyGlobalLimit: c.DailyLimit}
}
func readScheduleConfig(ctx context.Context, q taskQuery) (c ScheduleConfig, err error) {
	err = q.QueryRow(ctx, `SELECT festival_enabled,festival_daily_limit,festivals,reminder_pending_limit,surf_enabled,surf_runs_per_day,surf_items_per_run,surf_window_start,surf_window_end,surf_interests,surf_interest_mode,surf_exclude_topics FROM schedule_config`).Scan(&c.FestivalEnabled, &c.FestivalDailyLimit, &c.Festivals, &c.ReminderPendingLimit, &c.SurfEnabled, &c.SurfRunsPerDay, &c.SurfItemsPerRun, &c.SurfWindowStart, &c.SurfWindowEnd, &c.SurfInterests, &c.SurfInterestMode, &c.SurfExcludeTopics)
	return
}
func readGroupOpenConfig(ctx context.Context, q taskQuery) (c GroupOpenConfig, err error) {
	err = q.QueryRow(ctx, `SELECT enabled,active_start_hour,active_end_hour,daily_limit,min_idle_minutes,cooldown_60_hours,cooldown_80_hours,cooldown_90_hours,jitter_min_minutes,jitter_max_minutes FROM proactive_group_config`).Scan(&c.Enabled, &c.ActiveStartHour, &c.ActiveEndHour, &c.DailyLimit, &c.MinIdleMinutes, &c.Cooldown60Hours, &c.Cooldown80Hours, &c.Cooldown90Hours, &c.JitterMinMinutes, &c.JitterMaxMinutes)
	return
}
func (s *QQStore) ScheduleConfig(ctx context.Context) (ScheduleConfig, error) {
	return readScheduleConfig(ctx, s.Pool)
}
func (s *QQStore) GroupOpenConfig(ctx context.Context) (GroupOpenConfig, error) {
	return readGroupOpenConfig(ctx, s.Pool)
}
func (s *QQStore) SaveScheduleConfig(ctx context.Context, c ScheduleConfig) error {
	if c.SurfInterestMode == "" {
		c.SurfInterestMode = "mixed"
	}
	if c.SurfInterestMode != "mixed" && c.SurfInterestMode != "custom_only" && c.SurfInterestMode != "persona_auto" {
		return InputError("上网兴趣模式无效")
	}
	if len(c.SurfInterests) > 30 || len(c.SurfExcludeTopics) > 20 {
		return InputError("上网兴趣最多30项，排除话题最多20项")
	}
	for _, list := range [][]string{c.SurfInterests, c.SurfExcludeTopics} {
		for _, v := range list {
			if len([]rune(v)) > 40 {
				return InputError("单项兴趣或排除话题最多40字")
			}
		}
	}
	if c.SurfInterests == nil {
		c.SurfInterests = []string{}
	}
	if c.SurfExcludeTopics == nil {
		c.SurfExcludeTopics = []string{}
	}

	if c.FestivalDailyLimit < 1 || c.FestivalDailyLimit > 300 || c.ReminderPendingLimit < 1 || c.ReminderPendingLimit > 100 || c.SurfRunsPerDay < 1 || c.SurfRunsPerDay > 24 || c.SurfItemsPerRun < 1 || c.SurfItemsPerRun > 10 || c.SurfWindowStart < 0 || c.SurfWindowStart > 23 || c.SurfWindowEnd < 0 || c.SurfWindowEnd > 24 {
		return InputError("日程配置范围无效")
	}
	seen := map[string]bool{}
	for _, f := range c.Festivals {
		if f.ID == "" || seen[f.ID] || len([]rune(f.Name)) > 30 {
			return InputError("节日列表无效")
		}
		seen[f.ID] = true
	}
	raw, err := json.Marshal(c.Festivals)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `UPDATE schedule_config SET festival_enabled=$1,festival_daily_limit=$2,festivals=$3,reminder_pending_limit=$4,surf_enabled=$5,surf_runs_per_day=$6,surf_items_per_run=$7,surf_window_start=$8,surf_window_end=$9,surf_interests=$10,surf_interest_mode=$11,surf_exclude_topics=$12`, c.FestivalEnabled, c.FestivalDailyLimit, raw, c.ReminderPendingLimit, c.SurfEnabled, c.SurfRunsPerDay, c.SurfItemsPerRun, c.SurfWindowStart, c.SurfWindowEnd, c.SurfInterests, c.SurfInterestMode, c.SurfExcludeTopics)
	return err
}
func (s *QQStore) SaveGroupOpenConfig(ctx context.Context, c GroupOpenConfig) error {
	if !c.dm().valid() || c.MinIdleMinutes < 30 || c.MinIdleMinutes > 10080 {
		return InputError("群主动开场配置范围无效")
	}
	_, err := s.Pool.Exec(ctx, `UPDATE proactive_group_config SET enabled=$1,active_start_hour=$2,active_end_hour=$3,daily_limit=$4,min_idle_minutes=$5,cooldown_60_hours=$6,cooldown_80_hours=$7,cooldown_90_hours=$8,jitter_min_minutes=$9,jitter_max_minutes=$10`, c.Enabled, c.ActiveStartHour, c.ActiveEndHour, c.DailyLimit, c.MinIdleMinutes, c.Cooldown60Hours, c.Cooldown80Hours, c.Cooldown90Hours, c.JitterMinMinutes, c.JitterMaxMinutes)
	return err
}

type BotSchedule struct {
	ID          int64     `json:"id"`
	Kind        string    `json:"kind"`
	TargetKind  string    `json:"target_kind"`
	TargetID    string    `json:"target_id"`
	Thread      string    `json:"thread_id"`
	Creator     string    `json:"creator_actor_id"`
	CreatorName string    `json:"creator_name"`
	CreatedBy   string    `json:"created_by"`
	FireAt      time.Time `json:"fire_at"`
	ExpiresAt   time.Time `json:"expires_at"`
	Summary     string    `json:"context_summary"`
	Visibility  string    `json:"visibility_level"`
	OriginEvent string    `json:"origin_event_id"`
	FeedID      int64     `json:"feed_id"`
	MemoryID    int64     `json:"memory_id"`
	State       string    `json:"state"`
	SkipReason  string    `json:"skip_reason"`
	DedupKey    string    `json:"dedup_key"`
}

const scheduleColumns = `id,kind,target_kind,target_id,coalesce(thread_id::text,''),creator_actor_id,creator_name,created_by,fire_at,expires_at,context_summary,visibility_level,coalesce(origin_event_id::text,''),coalesce(feed_id,0),coalesce(memory_id,0),state,skip_reason,dedup_key`

func scanSchedule(row interface{ Scan(...any) error }) (b BotSchedule, err error) {
	err = row.Scan(&b.ID, &b.Kind, &b.TargetKind, &b.TargetID, &b.Thread, &b.Creator, &b.CreatorName, &b.CreatedBy, &b.FireAt, &b.ExpiresAt, &b.Summary, &b.Visibility, &b.OriginEvent, &b.FeedID, &b.MemoryID, &b.State, &b.SkipReason, &b.DedupKey)
	return
}
func (s *QQStore) Schedules(ctx context.Context, kind, state string) ([]BotSchedule, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+scheduleColumns+` FROM bot_schedules WHERE source_id=$1 AND ($2='' OR kind=$2) AND ($3='' OR state=$3) ORDER BY fire_at DESC,id DESC LIMIT 200`, s.SourceID, kind, state)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []BotSchedule{}
	for rows.Next() {
		v, e := scanSchedule(rows)
		if e != nil {
			return nil, e
		}
		all = append(all, v)
	}
	return all, rows.Err()
}
func (s *QQStore) AddSchedule(ctx context.Context, b BotSchedule) (int64, error) {
	if !qq.ID(b.TargetID).Positive() || (b.TargetKind != "dm" && b.TargetKind != "group") || !scheduleKind(b.Kind) || b.Summary == "" || len([]rune(b.Summary)) > 300 || memory.HardSensitive(b.Summary) || !b.FireAt.After(time.Now()) || b.FireAt.After(time.Now().Add(60*24*time.Hour)) {
		return 0, InputError("请检查日程目标、时间及摘要（300字以内，不含凭据）")
	}
	if b.TargetKind == "group" && b.Kind == "birthday" {
		return 0, InputError("生日只在本人私聊发送")
	}
	if b.TargetKind == "dm" && b.Creator == "" {
		b.Creator = b.TargetID
	}
	b.CreatedBy = "admin"
	b.Visibility = "private_only"
	if b.TargetKind == "group" {
		b.Visibility = "chat_shareable"
		if b.Kind == "reminder" && !qq.ID(b.Creator).Positive() {
			return 0, InputError("群提醒需要发起人 QQ")
		}
	}
	b.ExpiresAt = b.FireAt.Add(24 * time.Hour)
	b.DedupKey = "admin:" + time.Now().Format("20060102150405.000000000")
	var id int64
	err := s.Pool.QueryRow(ctx, insertSchedule, s.SourceID, b.Kind, b.TargetKind, b.TargetID, emptyUUID(b.Thread), b.Creator, b.CreatorName, b.CreatedBy, b.FireAt, b.ExpiresAt, b.Summary, b.Visibility, emptyUUID(b.OriginEvent), b.FeedID, b.MemoryID, b.DedupKey).Scan(&id)
	return id, err
}

const insertSchedule = `INSERT INTO bot_schedules(source_id,kind,target_kind,target_id,thread_id,creator_actor_id,creator_name,created_by,fire_at,expires_at,context_summary,visibility_level,origin_event_id,feed_id,memory_id,dedup_key) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,NULLIF($14::bigint,0),NULLIF($15::bigint,0),$16) ON CONFLICT(source_id,dedup_key) DO UPDATE SET dedup_key=excluded.dedup_key RETURNING id`

func scheduleKind(k string) bool {
	return k == "reminder" || k == "festival" || k == "birthday" || k == "self_timer" || k == "external_event"
}
func (s *QQStore) ScheduleAction(ctx context.Context, id int64, action string) error {
	var query string
	switch action {
	case "cancel":
		query = `UPDATE bot_schedules SET state='cancelled',skip_reason='admin',updated_at=now() WHERE source_id=$1 AND id=$2 AND state IN ('pending','firing')`
	case "fire":
		query = `UPDATE bot_schedules SET fire_at=now(),expires_at=greatest(expires_at,now()+interval '1 hour'),updated_at=now() WHERE source_id=$1 AND id=$2 AND state='pending'`
	default:
		return InputError("未知日程操作")
	}
	tag, err := s.Pool.Exec(ctx, query, s.SourceID, id)
	if err == nil && tag.RowsAffected() == 0 {
		return InputError("日程不存在或已结束")
	}
	return err
}
