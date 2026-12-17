package gateway

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

func (r *Runtime) wake(id string) {
	if ch, ok := r.wakes.Load(id); ok {
		signal(ch.(chan struct{}))
	}
}
func (r *Runtime) senders(ctx context.Context) {
	type sender struct {
		s    PlatformSession
		stop context.CancelFunc
	}
	active := map[string]sender{}
	var wg sync.WaitGroup
	defer wg.Wait()
	signal(r.online)
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.online:
		}
		r.hub.mu.RLock()
		for id, a := range active {
			e := r.hub.sessions[id]
			if !e.online || e.session != a.s {
				a.stop()
				delete(active, id)
				r.wakes.Delete(id)
			}
		}
		for id, e := range r.hub.sessions {
			if !e.online || active[id].s != nil {
				continue
			}
			sessionCtx, cancel := context.WithCancel(ctx)
			active[id] = sender{e.session, cancel}
			wake := make(chan struct{}, 1)
			r.wakes.Store(id, wake)
			r.ingress.push(id)
			wg.Go(func() { r.sender(sessionCtx, id, wake) })
		}
		r.hub.mu.RUnlock()
	}
}
func (r *Runtime) sender(ctx context.Context, id string, wake chan struct{}) {
	poll := time.NewTicker(2 * time.Second)
	defer poll.Stop()
	check := time.NewTicker(30 * time.Second)
	defer check.Stop()
	reconcile := true
	for ctx.Err() == nil {
		if reconcile && r.reconcile(ctx, id) != nil && ctx.Err() == nil {
			slog.Warn("gateway reconciliation failed", "source", id)
		}
		if r.send(ctx, id) != nil && ctx.Err() == nil {
			slog.Warn("gateway send failed", "source", id)
		}
		reconcile = false
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
		case <-wake:
		case <-check.C:
			reconcile = true
		}
	}
}
