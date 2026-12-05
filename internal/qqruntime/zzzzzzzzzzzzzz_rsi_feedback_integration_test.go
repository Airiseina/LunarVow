//go:build integration

package qqruntime_test

import (
	"context"
	"lunarvow/internal/model"
	"lunarvow/internal/qq"
	"lunarvow/internal/rsi"
	"testing"
	"time"
)

func TestRSIObjectiveSignalsAndLeaseOutsideModelIO(t *testing.T) {
	f := phaseOneDB(t, "26501")
	g := rsiGateway(f, nil, model.Target{Provider: "mock", Model: "critic"})
	s := rsiService(f, g)
	baseline := func(id int, actor string) string {
		f.receive(id, actor, "", "说说近况吧", false, qq.GroupRoster{}, true)
		turn := f.turn(false, true)
		f.finish(turn, "嗯，你接着说")
		f.confirm()
		return turn.Event
	}
	negative := baseline(1, "26511")
	f.receive(2, "26511", "", "停止回复", false, qq.GroupRoster{}, true)
	reaction := f.turn(false, true)
	f.sql(`INSERT INTO memory_feedback(event_id,kind) VALUES($1,'forget')`, reaction.Event)
	f.finish(reaction, "")
	positive := baseline(3, "26512")
	var anchor string
	if err := f.pool.QueryRow(f.ctx, `SELECT o.platform_message_id FROM outbox o JOIN actions a ON a.id=o.action_id JOIN turns tr ON tr.id=a.turn_id WHERE tr.input_event_id=$1`, positive).Scan(&anchor); err != nil {
		t.Fatal(err)
	}
	f.receive(4, "26512", "", "那还有哪些呢", false, qq.GroupRoster{}, true, anchor)
	turn := f.turn(false, true)
	f.finish(turn, "可以慢慢看")
	f.confirm()
	neutral := baseline(5, "26513")
	// Confirmed input is older; its explicit reaction arrives a minute later.
	f.sql(`UPDATE rsi_deliveries SET confirmed_at=now()-interval '40 minutes' WHERE source_id=$1`, f.s.SourceID)
	f.sql(`UPDATE events SET received_at=now()-interval '39 minutes' WHERE source_id=$1`, f.s.SourceID)
	ready := rsiNight()
	evaluate := s.Evaluate
	calls := 0
	s.Evaluate = func(ctx context.Context, event string, in rsi.Input, active func(context.Context) bool) (rsi.Scorecard, error) {
		calls++
		tx, err := f.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		// A model callback can lock the lease row: claim's short transaction ended.
		if _, err = tx.Exec(ctx, `SELECT source_id FROM rsi_watermarks WHERE source_id=$1 FOR UPDATE NOWAIT`, f.s.SourceID); err != nil {
			t.Fatal("transaction spans model I/O", err)
		}
		if err = tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		if p, err := s.RunBatch(ctx, f.s.SourceID, ready); err != nil || p {
			t.Fatal("lease allowed duplicate worker", p, err)
		}
		return evaluate(ctx, event, in, active)
	}
	if p, err := s.RunBatch(f.ctx, f.s.SourceID, ready); err != nil || !p {
		t.Fatal(p, err)
	}
	for _, tc := range []struct{ event, signal string }{{negative, "negative"}, {positive, "positive"}, {neutral, "neutral"}} {
		if f.n(`SELECT count(*) FROM rsi_evaluations WHERE event_id=$1 AND signal=$2`, tc.event, tc.signal) != 1 {
			t.Fatal("incorrect objective signal", tc.signal)
		}
	}
	if calls > 4 || f.n(`SELECT count(*) FROM rsi_evaluations r JOIN events e ON e.id=r.event_id WHERE e.source_id=$1 AND signal='neutral'`, f.s.SourceID) > 4 {
		t.Fatal("neutral quota or sample selection", calls)
	}
	before := calls
	if p, err := s.RunBatch(f.ctx, f.s.SourceID, ready); err != nil || p {
		t.Fatal("processed slice repeated", p, err)
	}
	if calls != before {
		t.Fatal("duplicate critic calls")
	}
	// Outside the low-traffic window, neither readiness checks nor calls run.
	s.CheckModel = func(context.Context) error { t.Fatal("daytime critic check"); return nil }
	if p, err := s.RunBatch(f.ctx, f.s.SourceID, ready.Add(4*time.Hour)); err != nil || p {
		t.Fatal(p, err)
	}
}
