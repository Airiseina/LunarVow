package scheduler

import (
	"context"
	"time"
)

// Wake coalesces requests without blocking an HTTP handler or the chat loop.
func Wake(ch chan<- struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}
func firstWake(channels []<-chan struct{}) <-chan struct{} {
	if len(channels) > 0 {
		return channels[0]
	}
	return nil
}
func repeatWake(ctx context.Context, interval time.Duration, wake <-chan struct{}, run func(bool)) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		manual := false
		select {
		case <-ctx.Done():
			return
		case <-wake:
			manual = true
		case <-timer.C:
		}
		if ctx.Err() != nil {
			return
		}
		run(manual)
		timer.Reset(interval)
	}
}
