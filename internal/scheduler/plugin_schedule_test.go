package scheduler

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"lunarvow/internal/store"
	"testing"
	"testing/synctest"
	"time"
)

type scheduledPluginFake struct {
	t        *testing.T
	cancel   context.CancelFunc
	claims   int
	calls    []string
	claimCtx context.Context
}

func (f *scheduledPluginFake) ClaimDuePluginSchedules(ctx context.Context, _ time.Time) ([]store.DuePluginSchedule, error) {
	f.claims++
	f.claimCtx = ctx
	if f.claims > 1 {
		f.cancel()
		return nil, nil
	}
	return []store.DuePluginSchedule{{PluginID: "bad", Options: store.PluginScheduleOptions{ActionID: "custom"}}, {PluginID: "good", Options: store.PluginScheduleOptions{ActionID: "custom"}}}, nil
}
func (f *scheduledPluginFake) TriggerScheduledAction(ctx context.Context, id, kind string, opts store.PluginScheduleOptions) (int64, error) {
	if f.claimCtx.Err() == nil {
		f.t.Error("claim context not released before remote work")
	}
	d, ok := ctx.Deadline()
	if !ok || time.Until(d) != 10*time.Minute || opts.ActionID != "custom" {
		f.t.Error(kind, opts, time.Until(d))
	}
	f.calls = append(f.calls, id)
	if id == "bad" {
		return 1, errors.New("fixture failure")
	}
	return 2, nil
}
func TestPluginSchedulePollsAndContinuesAfterFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f := &scheduledPluginFake{t: t, cancel: cancel}
		RunPluginSchedules(ctx, f, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if f.claims != 2 || len(f.calls) != 2 || f.calls[1] != "good" {
			t.Fatal(f.claims, f.calls)
		}
	})
}
