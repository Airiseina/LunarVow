package scheduler

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"lunarvow/internal/qq"
)

type groupWakeLedger struct{ calls chan struct{} }

func (s groupWakeLedger) ScheduleParticipation(context.Context, qq.Policy, ...bool) error {
	s.calls <- struct{}{}
	return nil
}
func (s groupWakeLedger) NextGroupInspection(context.Context, qq.Policy) (time.Duration, error) {
	return time.Hour, nil
}

func TestGroupWakeInterruptsLongInspectionTimer(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	wake := make(chan struct{}, 1)
	store := groupWakeLedger{calls: make(chan struct{}, 8)}
	p := Participation{GroupWake: wake, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	done := make(chan struct{})
	go func() { defer close(done); p.groups(ctx, store) }()
	await := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(time.Second):
			t.Fatal("scheduler waited for long timer")
		}
	}
	await(store.calls)
	for range 2 {
		Wake(wake)
		await(store.calls)
	}
	cancel()
	await(done)
}
