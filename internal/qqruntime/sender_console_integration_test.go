//go:build integration

package qqruntime

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"lunarvow/internal/napcat"
	"lunarvow/internal/store"
)

type submissionLedger struct {
	*pokeDeliveryLedger
	checks   int
	cancel   context.CancelFunc
	finished bool
}

func (l *submissionLedger) TaskDeliveryActive(context.Context, *store.QQDelivery) (bool, error) {
	l.checks++
	return true, nil
}
func (l *submissionLedger) MarkStickerAttached(context.Context, *store.QQDelivery, bool) error {
	l.cancel()
	return context.DeadlineExceeded
}
func (l *submissionLedger) Finish(ctx context.Context, _ string, _ int64, state, code, _ string, _ ...string) error {
	_, bounded := ctx.Deadline()
	l.finished = bounded && ctx.Err() == nil
	l.state, l.code = state, code
	return nil
}

func TestDeliveryBeforeSubmission(t *testing.T) {
	for _, kind := range []string{"media", "ark"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			l := &submissionLedger{pokeDeliveryLedger: &pokeDeliveryLedger{traceFixture: &traceFixture{}}, cancel: cancel}
			expires := time.Now().Add(time.Minute)
			d := &store.QQDelivery{Kind: "group", Operation: "send_group_msg", Text: "推荐", ExpiresAt: &expires, Payload: []byte(`{"qq_video":{},"message":[]}`)}
			r := Runtime{Log: slog.Default(), Client: &napcat.Client{}}
			if kind == "media" {
				d.MediaID = 1
				d.Payload = []byte(`{}`)
				r.Client = nil
			}
			r.deliver(ctx, l, d)
			if !l.finished || l.state != "not_sent" || l.code != "not_submitted" || l.checks != 1 || (kind == "media" && ctx.Err() == nil) {
				t.Fatal(l.finished, l.state, l.code, l.checks)
			}
		})
	}
}
