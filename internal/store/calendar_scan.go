package store

import (
	"context"
	"fmt"
	"lunarvow/internal/calendar"
	"lunarvow/internal/qq"
	"math/rand/v2"
	"slices"
	"time"
)

func festivalKey(now time.Time, id, kind, target string) string {
	return fmt.Sprintf("festival:%s:%s:%s:%s", now.In(beijing).Format("2006-01-02"), id, kind, target)
}
func calendarFire(now, after time.Time, c DMConfig, midnight bool) (time.Time, bool) {
	start := maxTime(now, after).Add(time.Duration(10+rand.IntN(81)) * time.Second)
	end := dayStart(now).AddDate(0, 0, 1)
	if midnight && now.In(beijing).Hour() == 0 && now.In(beijing).Minute() < 30 && start.Before(dayStart(now).Add(30*time.Minute)) {
		return start, true
	}
	// Select within the remaining part of today's window, including either side of midnight.
	intervals := [][2]int{{c.ActiveStartHour, c.ActiveEndHour}}
	if c.ActiveStartHour == c.ActiveEndHour {
		intervals = [][2]int{{0, 24}}
	} else if c.ActiveStartHour > c.ActiveEndHour {
		intervals = [][2]int{{0, c.ActiveEndHour}, {c.ActiveStartHour, 24}}
	}
	for _, w := range intervals {
		a := maxTime(start, dayStart(now).Add(time.Duration(w[0])*time.Hour))
		b := dayStart(now).Add(time.Duration(w[1]) * time.Hour)
		b = minTime(b, end)
		if a.Before(b) {
			budget := min(int(b.Sub(a)/time.Second), 1800)
			if budget > 0 && after.Equal(now) {
				a = a.Add(time.Duration(rand.IntN(budget)) * time.Second)
			}
			return a, true
		}
	}
	return time.Time{}, false
}
func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
func (s *QQStore) ScanCalendar(ctx context.Context, p qq.Policy, friends []string, now time.Time) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,738))`, s.SourceID); err != nil {
		return err
	}
	cfg, err := readScheduleConfig(ctx, tx)
	if err != nil || !cfg.FestivalEnabled {
		return err
	}
	dm, err := readDMConfig(ctx, tx)
	if err != nil {
		return err
	}
	group, err := readGroupOpenConfig(ctx, tx)
	if err != nil {
		return err
	}
	type target struct {
		kind, id string
		score    int
	}
	targets := []target{}
	rows, err := tx.Query(ctx, `SELECT 'dm',actor_id,score FROM qq_relations WHERE source_id=$1 AND actor_id=ANY($2::text[]) AND score>=60 AND NOT proactive_optout AND NOT proactive_suspended UNION ALL SELECT 'group',t.group_id,g.score FROM qq_group_activity g JOIN threads t ON t.id=g.thread_id WHERE t.logical_key='qq:'||$3||':group:'||t.group_id AND g.score>=60 AND NOT g.proactive_optout AND coalesce(g.muted_until<=now(),true) ORDER BY 3 DESC,1,2`, s.SourceID, friends, s.Account)
	if err != nil {
		return err
	}
	for rows.Next() {
		var v target
		if err = rows.Scan(&v.kind, &v.id, &v.score); err != nil {
			rows.Close()
			return err
		}
		if p.CanSend(v.kind, v.id) {
			targets = append(targets, v)
		}
	}
	rows.Close()
	if rows.Err() != nil {
		return rows.Err()
	}
	var count int
	day := dayStart(now)
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM bot_schedules WHERE source_id=$1 AND kind IN ('festival','birthday') AND fire_at>=$2 AND fire_at<$3`, s.SourceID, day, day.AddDate(0, 0, 1)).Scan(&count); err != nil {
		return err
	}
	afterWindow, afterMidnight := now, now
	add := func(kind, targetKind, id, creator, summary, key, origin string, mid int64, midnight bool) error {
		var exists bool
		if e := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM bot_schedules WHERE source_id=$1 AND dedup_key=$2)`, s.SourceID, key).Scan(&exists); e != nil {
			return e
		}
		if exists || count >= cfg.FestivalDailyLimit {
			return nil
		}
		window := dm
		if targetKind == "group" {
			window = group.dm()
		}
		after := &afterWindow
		if midnight && now.In(beijing).Hour() == 0 && now.In(beijing).Minute() < 30 {
			after = &afterMidnight
		}
		fire, ok := calendarFire(now, *after, window, midnight)
		if !ok {
			return nil
		}
		visibility := "private_only"
		if targetKind == "group" {
			visibility = "chat_shareable"
		}
		by := "calendar"
		if kind == "birthday" {
			by = "memory"
		}
		var idOut int64
		e := tx.QueryRow(ctx, insertSchedule, s.SourceID, kind, targetKind, id, nil, creator, "", by, fire, day.AddDate(0, 0, 1), summary, visibility, emptyUUID(origin), int64(0), mid, key).Scan(&idOut)
		if e == nil {
			count++
			*after = fire
		}
		return e
	}
	// Birthdays/anniversaries use structured rows only and are always private.
	rows, err = tx.Query(ctx, `SELECT a.actor_id,a.kind,a.calendar,a.month,a.day,a.leap,coalesce(a.memory_id,0),coalesce(a.source_event_id::text,'') FROM memory_anniversaries a JOIN qq_relations r USING(source_id,actor_id) WHERE a.source_id=$1 AND r.score>=60 AND NOT r.proactive_optout AND NOT r.proactive_suspended AND a.actor_id=ANY($2::text[]) ORDER BY r.score DESC,a.actor_id`, s.SourceID, friends)
	if err != nil {
		return err
	}
	type anniversary struct {
		actor, kind, cal string
		m, d             int
		leap             bool
		mid              int64
		origin           string
	}
	births := []anniversary{}
	for rows.Next() {
		var a anniversary
		if err = rows.Scan(&a.actor, &a.kind, &a.cal, &a.m, &a.d, &a.leap, &a.mid, &a.origin); err != nil {
			rows.Close()
			return err
		}
		births = append(births, a)
	}
	rows.Close()
	if rows.Err() != nil {
		return rows.Err()
	}
	for _, a := range births {
		date := time.Date(now.In(beijing).Year(), time.Month(a.m), a.d, 0, 0, 0, 0, beijing)
		if a.cal == "lunar" {
			date = time.Time{}
			for y := now.In(beijing).Year() - 1; y <= now.In(beijing).Year(); y++ {
				solar, e := calendar.LunarToSolar(y, a.m, a.d, a.leap)
				if e == nil && solar.In(beijing).Format("2006-01-02") == day.Format("2006-01-02") {
					date = solar
					break
				}
			}
		}
		if date.Format("2006-01-02") != day.Format("2006-01-02") {
			continue
		}
		name := "生日"
		if a.kind == "anniversary" {
			name = "纪念日"
		}
		if err = add("birthday", "dm", a.actor, a.actor, "今天是对方本人的"+name, "birthday:"+day.Format("2006-01-02")+":"+a.kind+":"+a.actor, a.origin, a.mid, false); err != nil {
			return err
		}
	}
	for _, f := range calendar.Festivals(now) {
		index := slices.IndexFunc(cfg.Festivals, func(c FestivalConfig) bool { return c.ID == f.ID && c.Enabled })
		if index < 0 {
			continue
		}
		for _, target := range targets {
			if err = add("festival", target.kind, target.id, "", "今天是"+f.Name, festivalKey(now, f.ID, target.kind, target.id), "", 0, cfg.Festivals[index].AllowMidnight); err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}
