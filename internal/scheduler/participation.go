// Package scheduler runs background social tasks independently of chat routing.
package scheduler

import (
	"context"
	"log/slog"
	"time"

	"lunarvow/internal/napcat"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

type Participation struct {
	Ledger    *store.QQStore
	GroupWake <-chan struct{}
	Policy    qq.Policy
	Client    *napcat.Client
	Log       *slog.Logger
}

type GroupParticipationStore interface {
	ScheduleParticipation(context.Context, qq.Policy, ...bool) error
	NextGroupInspection(context.Context, qq.Policy) (time.Duration, error)
}

func (p Participation) Groups(ctx context.Context) {
	p.groups(ctx, p.Ledger)
}

func (p Participation) groups(ctx context.Context, ledger GroupParticipationStore) {
	tick := time.NewTimer(0)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-p.GroupWake:
			if !tick.Stop() {
				select {
				case <-tick.C:
				default:
				}
			}
		}
		db, cancel := context.WithTimeout(ctx, 27*time.Second)
		err := ledger.ScheduleParticipation(db, p.Policy)
		cancel()
		db, cancel = context.WithTimeout(ctx, 2*time.Second)
		delay, readErr := ledger.NextGroupInspection(db, p.Policy)
		if err != nil || readErr != nil {
			delay = 10 * time.Second
		}
		tick.Reset(delay)
		cancel()
		if err != nil && ctx.Err() == nil {
			p.Log.Warn("群聊巡检调度失败", "code", "database_unavailable")
		}
	}
}

func (p Participation) Friends(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			read, cancel := context.WithTimeout(ctx, 3*time.Second)
			friends, err := p.Client.FriendIDs(read)
			cancel()
			if err != nil {
				continue
			}
			db, cancel := context.WithTimeout(ctx, 3*time.Second)
			_, _, err = p.Ledger.SchedulePrivateChat(db, p.Policy, friends, now)
			cancel()
			if err != nil && ctx.Err() == nil {
				p.Log.Warn("主动私聊调度失败", "code", "database_unavailable")
			}
		}
	}
}
