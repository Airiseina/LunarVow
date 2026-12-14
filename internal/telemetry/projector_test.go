package telemetry

import (
	"fmt"
	"io"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	oteltrace "go.opentelemetry.io/otel/trace"

	"lunarvow/internal/trace"
)

func TestProjectionRelationshipsAndTiming(t *testing.T) {
	rt := newRuntime(Config{}, nil)
	defer shutdown(t, rt)
	p := rt.Projector
	tr := rt.Provider.Tracer("test")
	for _, key := range []string{"event_id", "turn_id", "thread_id", "action_id"} {
		_, s := tr.Start(t.Context(), "related", oteltrace.WithAttributes(attribute.String(key, key+"-2")))
		s.End()
	}
	start := time.Now().Add(-time.Second)
	ctx, root := tr.Start(t.Context(), "chat", oteltrace.WithTimestamp(start), oteltrace.WithAttributes(attribute.StringSlice("event_ids", []string{"event_id-1", "event_id-2"}), attribute.String("turn_id", "turn_id-2")))
	id := root.SpanContext().TraceID().String()
	childCtx, child := tr.Start(ctx, "llm.call", oteltrace.WithTimestamp(start.Add(time.Millisecond)), oteltrace.WithAttributes(attribute.Int64("slot_wait_ms", 15)))
	attemptCtx, attempt := tr.Start(childCtx, "llm.attempt", oteltrace.WithTimestamp(start.Add(18*time.Millisecond)))
	ring := trace.NewRing()
	ring.SetAttachLog(p.AttachLog)
	log := trace.New(io.Discard, "info", "text", ring)
	for i := range 27 {
		log.InfoContext(attemptCtx, "本地日志", "i", i)
	}
	before, ok := p.Get(id)
	if !ok || before.Status != "running" || len(before.Spans) != 3 || before.Spans[2].Depth != 2 || before.Spans[2].ParentSpanID != child.SpanContext().SpanID().String() || before.Spans[2].OffsetMS != 18 || len(before.Spans[2].Logs) != 20 || before.Spans[2].Logs[0].ID != 8 {
		t.Fatal("running projection")
	}
	before.Spans[0].Attributes["event_ids"].([]string)[0] = "wrong"
	before.EventIDs[1] = "wrong"
	before.Spans[2].Logs[0].Fields["i"] = "wrong"
	attempt.SetAttributes(attribute.String("error.code", "quota"), attribute.Int("input_tokens", 4), attribute.Int("output_tokens", 2))
	attempt.SetStatus(codes.Error, "insufficient quota")
	attempt.End(oteltrace.WithTimestamp(start.Add(35 * time.Millisecond)))
	child.End(oteltrace.WithTimestamp(start.Add(45 * time.Millisecond)))
	root.SetAttributes(attribute.String("thread_id", "thread_id-2"), attribute.String("action_id", "action_id-2"))
	root.SetStatus(codes.Error, "failed")
	root.End(oteltrace.WithTimestamp(start.Add(50 * time.Millisecond)))
	d, _ := p.Get(id)
	if d.Status != "error" || d.DurationMS != 50 || d.SlotWaitMS != 15 || d.TotalTokens != 6 || d.ErrorCode != "quota" || d.FailedStage != "llm.attempt" || d.ErrorSummary != "insufficient quota" || d.Spans[2].DurationMS != 17 || len(d.RelatedTraces) != 4 {
		t.Fatalf("completed projection %+v", d.TraceSummary)
	}
	if d.EventIDs[1] != "event_id-2" || d.Spans[0].Attributes["event_ids"].([]string)[0] != "event_id-1" || d.Spans[2].Logs[0].Fields["i"] != int64(7) {
		t.Fatal("mutable snapshot")
	}
	if rows := p.List(Filter{EventID: "event_id-2", Status: "error", Query: "QUOTA"}); len(rows) != 1 || rows[0].TraceID != id {
		t.Fatal("filtered list")
	}
}

func TestModelSummaryFilters(t *testing.T) {
	rt := newRuntime(Config{}, nil)
	defer shutdown(t, rt)
	tr := rt.Provider.Tracer("test")
	ctx, root := tr.Start(t.Context(), "chat.turn", oteltrace.WithAttributes(attribute.String("lunarvow.category", "chat")))
	_, first := tr.Start(ctx, "llm.call", oteltrace.WithAttributes(attribute.String("operation", "memory.extract")))
	first.End()
	_, failure := tr.Start(ctx, "retrieval.embed", oteltrace.WithAttributes(attribute.String("operation", "retrieval.embed"), attribute.String("provider", "cloud"), attribute.String("role", "embedding"), attribute.String("model", "vec")))
	failure.SetStatus(codes.Error, "bad")
	failure.End()
	root.End()
	_, other := tr.Start(t.Context(), "job")
	other.SetStatus(codes.Error, "failed")
	other.End()
	p := rt.Projector
	r := p.List(Filter{Category: "chat", Status: "failed", OnlyLLM: true, Role: "embedding", Model: "vec", Provider: "cloud", Query: "RETRIEVAL"})
	if len(r) != 1 || r[0].LLMCalls != 2 || r[0].Status != "degraded" || len(p.List(Filter{Status: "failed"})) != 2 || len(p.List(Filter{OnlyLLM: true})) != 1 || len(p.List(Filter{Status: "error"})) != 1 {
		t.Fatal("summary filters", r)
	}
}

func TestBoundedRetention(t *testing.T) {
	rt := newRuntime(Config{}, nil)
	defer shutdown(t, rt)
	tr := rt.Provider.Tracer("retention")
	p := rt.Projector
	var ids []string
	for i := range 105 {
		_, s := tr.Start(t.Context(), "failed", oteltrace.WithAttributes(attribute.String("event_id", fmt.Sprint(i))))
		ids = append(ids, s.SpanContext().TraceID().String())
		s.SetStatus(codes.Error, "bad gateway")
		s.End()
	}
	for range 330 {
		_, s := tr.Start(t.Context(), "heartbeat")
		s.End()
	}
	if len(p.List(Filter{})) != 400 || len(p.List(Filter{Status: "error"})) != 100 || len(p.index) != 100 {
		t.Fatal("bounded retention/index cleanup")
	}
	if _, ok := p.Get(ids[4]); ok {
		t.Fatal("old failure survived")
	}
	if _, ok := p.Get(ids[5]); !ok {
		t.Fatal("failure evicted by heartbeat")
	}
	ctx, root := tr.Start(t.Context(), "large")
	events := make([]string, 50)
	for i := range events {
		events[i] = fmt.Sprintf("group-message-%d", i)
	}
	root.SetAttributes(attribute.StringSlice("event_ids", events))
	for i := range 80 {
		_, s := tr.Start(ctx, "part")
		if i == 79 {
			s.SetStatus(codes.Error, "failed late")
		}
		s.End()
	}
	root.End()
	d, _ := p.Get(root.SpanContext().TraceID().String())
	if d.SpanCount != 64 || d.DroppedSpans != 17 || len(d.EventIDs) != len(events) || d.ErrorSummary != "failed late" || d.Status != "degraded" {
		t.Fatal("large trace bound", d.TraceSummary)
	}
}

func TestMergedUpdatesAndConcurrentReads(t *testing.T) {
	rt := newRuntime(Config{}, nil)
	defer shutdown(t, rt)
	p := rt.Projector
	updates, stop := p.Subscribe()
	defer stop()
	slow, unsubscribe := p.Subscribe()
	defer unsubscribe()
	tr := rt.Provider.Tracer("concurrency")
	ctx, root := tr.Start(t.Context(), "root")
	id, sid := root.SpanContext().TraceID().String(), root.SpanContext().SpanID().String()
	for i := range 50 {
		p.AttachLog(id, sid, trace.Event{ID: uint64(i), Message: "ok"})
	}
	select {
	case delta := <-updates:
		if len(delta.Upserts) != 1 || delta.Upserts[0].Status != "running" {
			t.Fatal("merge failed")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no increment")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for i := range 25 {
				_, s := tr.Start(ctx, "child")
				p.AttachLog(id, sid, trace.Event{Message: "ok", Fields: map[string]any{"index": i}})
				snapshot, _ := p.Get(id)
				if len(snapshot.Spans) > 64 || len(snapshot.Spans[0].Logs) > 20 {
					t.Error("bounds")
				}
				s.End()
				_ = p.List(Filter{})
			}
		})
	}
	wg.Wait()
	root.End()
	select {
	case <-updates:
	case <-time.After(3 * time.Second):
		t.Fatal("slow subscriber blocked others")
	}
	// Wait for the publisher to finish sending to both subscribers.
	_ = p.List(Filter{})
	if d := <-slow; !d.Reset {
		t.Fatal("slow subscriber was not told to refresh")
	}
}
