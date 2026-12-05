package scheduler

import (
	"context"
	"time"
)

func (p Participation) Schedules(ctx context.Context) {
	repeat(ctx, 30*time.Second, func() {
		work, stop := context.WithTimeout(ctx, 8*time.Second)
		defer stop()
		friends, err := p.Client.FriendIDs(work)
		if err != nil {
			return
		}
		for range 16 {
			progress, e := p.Ledger.FireDueSchedule(work, p.Policy, friends, time.Now())
			if e != nil {
				if ctx.Err() == nil {
					p.Log.Warn("日程到期消费延后", "code", "schedule_consume_failed")
				}
				return
			}
			if !progress {
				return
			}
		}
	})
}
func repeat(ctx context.Context, interval time.Duration, run func()) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			run()
			timer.Reset(interval)
		}
	}
}
