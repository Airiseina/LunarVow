package scheduler

import (
	"context"
	"time"
)

func (p Participation) GroupOpen(ctx context.Context) {
	repeat(ctx, time.Minute, func() {
		work, stop := context.WithTimeout(ctx, 3*time.Second)
		defer stop()
		if _, _, err := p.Ledger.ScheduleGroupOpen(work, p.Policy, time.Now(), false, ""); err != nil && ctx.Err() == nil {
			p.Log.Warn("群主动开场调度延后", "code", "group_open_failed")
		}
	})
}
