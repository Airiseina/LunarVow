package scheduler

import (
	"context"
	"lunarvow/internal/calendar"
	"time"
)

func (p Participation) CalendarScan(ctx context.Context) {
	scanned := ""
	first := true
	repeat(ctx, time.Minute, func() {
		now := time.Now().In(calendar.Beijing)
		day := now.Format("2006-01-02")
		if scanned == day || !first && now.Hour() == 0 && now.Minute() < 5 {
			return
		}
		work, stop := context.WithTimeout(ctx, 10*time.Second)
		defer stop()
		friends, err := p.Client.FriendIDs(work)
		if err == nil {
			err = p.Ledger.ScanCalendar(work, p.Policy, friends, now)
		}
		if err == nil {
			if now.Hour() != 0 || now.Minute() >= 5 {
				scanned = day
			}
			first = false
		} else if ctx.Err() == nil {
			p.Log.Warn("日历补扫延后", "code", "calendar_scan_failed")
		}
	})
}
