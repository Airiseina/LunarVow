package scheduler

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"lunarvow/internal/pluginhost"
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
	return []store.DuePluginSchedule{{PluginID: "bad", Options: store.PluginForwardOptions{MaxItems: 12, DedupHours: 6}}, {PluginID: "good", Options: store.PluginForwardOptions{MaxItems: 12, DedupHours: 6}}}, nil
}
func (f *scheduledPluginFake) PullAndForward(ctx context.Context, id, kind string, opts ...pluginhost.PullForwardOptions) (store.ExternalRun, error) {
	if f.claimCtx.Err() == nil {
		f.t.Error("claim context not released before remote work")
	}
	d, ok := ctx.Deadline()
	if !ok || time.Until(d) != 180*time.Second || kind != "scheduled" || len(opts) != 1 || opts[0].MaxItems != 12 {
		f.t.Error(kind, opts, time.Until(d))
	}
	f.calls = append(f.calls, id)
	if id == "bad" {
		return store.ExternalRun{ID: 1, State: "failed"}, errors.New("fixture failure")
	}
	return store.ExternalRun{ID: 2, State: "completed"}, nil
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
