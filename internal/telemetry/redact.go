package telemetry

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/instrumentation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	oteltrace "go.opentelemetry.io/otel/trace"

	"lunarvow/internal/trace"
)

// The SDK seals ReadOnlySpan with a private method. Embed the interface only
// for that method and leave it nil: the batch queue must never retain the source.
type safeReadOnlySpan struct {
	sdktrace.ReadOnlySpan
	name                                                string
	sc, parent                                          oteltrace.SpanContext
	kind                                                oteltrace.SpanKind
	start, end                                          time.Time
	attrs                                               []attribute.KeyValue
	events                                              []sdktrace.Event
	links                                               []sdktrace.Link
	status                                              sdktrace.Status
	res                                                 *resource.Resource
	scope                                               instrumentation.Scope
	droppedAttrs, droppedLinks, droppedEvents, children int
}

func (s *safeReadOnlySpan) Name() string                                    { return s.name }
func (s *safeReadOnlySpan) SpanContext() oteltrace.SpanContext              { return s.sc }
func (s *safeReadOnlySpan) Parent() oteltrace.SpanContext                   { return s.parent }
func (s *safeReadOnlySpan) SpanKind() oteltrace.SpanKind                    { return s.kind }
func (s *safeReadOnlySpan) StartTime() time.Time                            { return s.start }
func (s *safeReadOnlySpan) EndTime() time.Time                              { return s.end }
func (s *safeReadOnlySpan) Attributes() []attribute.KeyValue                { return s.attrs }
func (s *safeReadOnlySpan) Events() []sdktrace.Event                        { return s.events }
func (s *safeReadOnlySpan) Links() []sdktrace.Link                          { return s.links }
func (s *safeReadOnlySpan) Status() sdktrace.Status                         { return s.status }
func (s *safeReadOnlySpan) Resource() *resource.Resource                    { return s.res }
func (s *safeReadOnlySpan) InstrumentationScope() instrumentation.Scope     { return s.scope }
func (s *safeReadOnlySpan) InstrumentationLibrary() instrumentation.Library { return s.scope }
func (s *safeReadOnlySpan) DroppedAttributes() int                          { return s.droppedAttrs }
func (s *safeReadOnlySpan) DroppedEvents() int                              { return s.droppedEvents }
func (s *safeReadOnlySpan) DroppedLinks() int                               { return s.droppedLinks }
func (s *safeReadOnlySpan) ChildSpanCount() int                             { return s.children }

func sanitized(s sdktrace.ReadOnlySpan, res *resource.Resource) *safeReadOnlySpan {
	scope := s.InstrumentationScope()
	out := &safeReadOnlySpan{
		name: trace.SafeText(s.Name(), 128), sc: withoutState(s.SpanContext()), parent: withoutState(s.Parent()),
		kind: s.SpanKind(), start: s.StartTime(), end: s.EndTime(), status: s.Status(), res: res,
		scope: instrumentation.Scope{Name: trace.SafeText(scope.Name, 128), Version: trace.SafeText(scope.Version, 64)},
		attrs: safeAttrs(s.Attributes()), children: s.ChildSpanCount(),
		droppedAttrs: s.DroppedAttributes(), droppedEvents: s.DroppedEvents(), droppedLinks: s.DroppedLinks(),
	}
	out.status.Description = trace.SafeText(out.status.Description, 300)
	for _, e := range s.Events() {
		e.Name = trace.SafeText(e.Name, 128)
		e.Attributes = safeAttrs(e.Attributes)
		out.events = append(out.events, e)
	}
	for _, l := range s.Links() {
		l.SpanContext = withoutState(l.SpanContext)
		l.Attributes = safeAttrs(l.Attributes)
		out.links = append(out.links, l)
	}
	return out
}

func withoutState(sc oteltrace.SpanContext) oteltrace.SpanContext {
	return sc.WithTraceState(oteltrace.TraceState{})
}

// Text payloads are never telemetry. Keep lengths, counters and typed
// upstream diagnostics separate from the fields that carry user content.
func payloadKey(key string) bool {
	leaf := key[strings.LastIndexByte(key, '.')+1:]
	if strings.HasPrefix(leaf, "private_") || strings.HasSuffix(leaf, "_body") ||
		strings.HasSuffix(leaf, "_messages") || strings.HasSuffix(leaf, "_content") ||
		strings.HasSuffix(leaf, "_prompt") || strings.HasSuffix(leaf, "_text") ||
		strings.HasSuffix(leaf, "_base64") || strings.HasSuffix(leaf, "_payload") {
		return true
	}
	switch leaf {
	case "body", "value", "prompt", "content", "text", "query", "messages", "message", "chat_message",
		"input", "output", "completion", "response", "request", "payload", "reasoning", "image",
		"images", "image_data", "base64", "stacktrace":
		return key != "error.message" && key != "exception.message"
	}
	return false
}

func safeAttrs(in []attribute.KeyValue) []attribute.KeyValue {
	out := make([]attribute.KeyValue, 0, len(in))
	for _, kv := range in {
		key := strings.ToLower(string(kv.Key))
		kv.Key = attribute.Key(trace.SafeText(string(kv.Key), 128))
		limit := 512
		if strings.Contains(key, "error") || strings.HasPrefix(key, "exception.") {
			limit = 300
		}
		v := kv.Value
		switch {
		case trace.SecretKey(key):
			kv.Value = attribute.StringValue("[凭据已隐藏]")
		case payloadKey(key):
			kv.Value = attribute.StringValue(fmt.Sprintf("[私密正文已隐藏, 长度=%d]", utf8.RuneCountInString(v.AsString())))
		default:
			switch v.Type() {
			case attribute.STRING:
				kv.Value = attribute.StringValue(trace.SafeText(v.AsString(), limit))
			case attribute.STRINGSLICE:
				items := v.AsStringSlice()
				items = slices.Clone(items[:min(len(items), spanLimit)])
				for i, item := range items {
					items[i] = trace.SafeText(item, limit)
				}
				kv.Value = attribute.StringSliceValue(items)
			case attribute.INT64, attribute.BOOL, attribute.FLOAT64:
			default:
				// Raw bytes and nested arbitrary values cannot carry diagnostic metadata.
				continue
			}
		}
		out = append(out, kv)
	}
	return out
}
