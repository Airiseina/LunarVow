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
	Ledger *store.QQStore
	Policy qq.Policy
	Client *napcat.Client
	Log    *slog.Logger
}

func (p Participation) Groups(ctx context.Context) {
	tick := time.NewTimer(0)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			db, cancel := context.WithTimeout(ctx, 2*time.Second)
			err := p.Ledger.ScheduleParticipation(db, p.Policy)
			delay, readErr := p.Ledger.NextGroupInspection(db, p.Policy)
			if err != nil || readErr != nil {
				delay = 10 * time.Second
			}
			tick.Reset(delay)
			cancel()
			if err != nil && ctx.Err() == nil {
				p.Log.Warn("group participation scheduling failed", "code", "database_unavailable")
			}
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
			err = p.Ledger.SchedulePrivateChat(db, p.Policy, friends, now)
			cancel()
			if err != nil && ctx.Err() == nil {
				p.Log.Warn("private chat scheduling failed", "code", "database_unavailable")
			}
		}
	}
}
