package qqruntime

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace"
	"lunarvow/internal/memory"
	"lunarvow/internal/model"
	"lunarvow/internal/qq"
	"lunarvow/internal/redline"
	"lunarvow/internal/store"
	"lunarvow/internal/telemetry"
	"lunarvow/internal/worker/chat"
)

// Exercise the actual worker, gateway, send finalization and polling code without
// a live QQ connection or a database. Unused repository methods must not run.
type traceFixture struct {
	*store.QQStore
	cancel                            context.CancelFunc
	extracted                         bool
	calls                             []model.Call
	reply, finishTrace, deliveryTrace string
}

func (f *traceFixture) ClaimRoute(context.Context, string) (*store.RouteRun, error) {
	f.cancel()
	return nil, nil
}
func (*traceFixture) ReplyAllowed(context.Context, string, string, string, string, redline.Level) (bool, error) {
	return true, nil
}
func (*traceFixture) ChatImages(context.Context, *store.Turn) ([]store.ChatImage, error) {
	return []store.ChatImage{{Event: "e1"}}, nil
}
func (*traceFixture) ChatFiles(context.Context, *store.Turn) ([]store.ChatImage, error) {
	return []store.ChatImage{{Event: "e2"}}, nil
}
func (*traceFixture) ChatForwards(context.Context, *store.Turn) ([]store.ChatImage, error) {
	return nil, nil
}
func (*traceFixture) TurnRunning(context.Context, *store.Turn) bool            { return true }
func (*traceFixture) TurnExtractionRunning(context.Context, *store.Turn) bool  { return false }
func (*traceFixture) ExtractionActive(context.Context, *store.Extraction) bool { return true }
func (*traceFixture) CompleteExtraction(context.Context, *store.Extraction, bool, error) error {
	return nil
}
func (f *traceFixture) ClaimTurnExtraction(context.Context, string, *store.Turn, ...time.Duration) (*store.Extraction, error) {
	if f.extracted {
		return nil, nil
	}
	f.extracted = true
	return &store.Extraction{Event: "e2", Input: memory.Input{Text: "我周末去爬山 SENTINEL"}}, nil
}
func (*traceFixture) PrepareContext(context.Context, *store.Turn) ([]model.Message, error) {
	return []model.Message{{Context: &model.ChatContext{EventID: "e1", EventKind: "qq_message"}}, {Role: "user", Text: "我周末去爬山 SENTINEL", EventID: "e2"}}, nil
}
func (f *traceFixture) FinishTurn(ctx context.Context, t *store.Turn, text, code string, p qq.Policy) error {
	f.reply = text
	f.finishTrace = trace.SpanContextFromContext(ctx).TraceID().String()
	return ctx.Err()
}
func (*traceFixture) Active(context.Context) (model.Revision, error) { return model.Revision{}, nil }
func (f *traceFixture) StartCall(_ context.Context, c model.Call) (int64, error) {
	f.calls = append(f.calls, c)
	return int64(len(f.calls)), nil
}
func (*traceFixture) FinishCall(context.Context, int64, model.CallOutcome) error { return nil }
func (f *traceFixture) Generate(context.Context, model.Target, []model.Message, int) (model.Result, error) {
	if f.calls[len(f.calls)-1].Operation == "memory.extract" {
		return model.Result{Text: `{"action":"none"}`}, nil
	}
	return model.Result{Text: "玩得开心"}, nil
}
func (*traceFixture) TaskDeliveryActive(context.Context, *store.QQDelivery) (bool, error) {
	return false, nil
}
func (*traceFixture) DeliveryReplyTarget(context.Context, *store.QQDelivery) (string, error) {
	return "", nil
}
func (f *traceFixture) Finish(ctx context.Context, id string, fence int64, state, code, receipt string, others ...string) error {
	if _, ok := ctx.Deadline(); ok && ctx.Err() == nil {
		f.deliveryTrace = trace.SpanContextFromContext(ctx).TraceID().String()
	}
	return ctx.Err()
}

func TestChatAndDeliveryTraces(t *testing.T) {
	rt, err := telemetry.Setup(t.Context(), telemetry.Config{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(t.Context())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := &traceFixture{cancel: cancel}
	r := Runtime{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	r.routeLoop(ctx, f)
	if len(rt.Projector.List(telemetry.Filter{})) != 0 {
		t.Fatal("empty poll traced")
	}
	g := model.New(f, f, model.Uniform(model.Target{Provider: "fixture", Model: "test"}), map[string]bool{"fixture": true})
	w := chat.Worker{Gateway: g, Log: r.Log, ReadFile: func(context.Context, qq.Message, qq.Segment) (string, error) { return "SENTINEL", nil }}
	turn := &store.Turn{ID: "turn", Thread: "thread", Event: "e1", EventIDs: []string{"e1", "e2"}, Message: qq.Message{Kind: "dm", Actor: "101"}}
	w.Run(t.Context(), f, turn)
	d, ok := rt.Projector.Get(f.finishTrace)
	if !ok || f.reply != "玩得开心" || d.Name != "chat.turn" || d.Status != "ok" || d.LLMCalls != 2 || !slices.Equal(d.EventIDs, turn.EventIDs) || len(f.calls) != 2 {
		t.Fatal("chat turn", d.TraceSummary, f.calls)
	}
	var names []string
	for _, s := range d.Spans {
		names = append(names, s.Name)
	}
	if !slices.Equal(names, []string{"chat.turn", "chat.read_files", "chat.analyze_memory", "llm.call", "llm.attempt", "chat.prepare_context", "chat.prepare_images", "llm.call", "llm.attempt", "chat.finish_turn"}) {
		t.Fatal(names)
	}
	if d.Operation != "chat.reply" || f.calls[1].EventID != "e1" || d.Spans[3].ParentSpanID != d.Spans[2].SpanID || d.Spans[4].ParentSpanID != d.Spans[3].SpanID || f.calls[0].TraceID != d.TraceID || f.calls[1].TraceID != d.TraceID {
		t.Fatal("broken lineage")
	}
	raw, _ := json.Marshal(d)
	if strings.Contains(string(raw), "SENTINEL") {
		t.Fatal("raw data in trace")
	}
	// Finalization deliberately runs after cancellation, and still needs the delivery span.
	r.deliver(ctx, f, &store.QQDelivery{ActionID: "action", TurnID: turn.ID, ThreadID: turn.Thread, EventID: "e1"})
	sent, ok := rt.Projector.Get(f.deliveryTrace)
	if !ok || sent.ActionID != "action" || sent.TurnID != turn.ID || sent.ErrorCode != "delivery_expired" || len(sent.RelatedTraces) != 1 || sent.RelatedTraces[0].TraceID != d.TraceID || sent.Spans[0].Attributes["delivery_state"] != "not_sent" {
		t.Fatal("delivery association", sent.TraceSummary)
	}
}
