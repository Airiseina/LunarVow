package telemetry

import (
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"lunarvow/internal/trace"
)

const (
	recentLimit = 300
	errorLimit  = 100
	spanLimit   = 64
	logLimit    = 20
)

type TraceSummary struct {
	Category     string     `json:"category,omitempty"`
	Operation    string     `json:"operation,omitempty"`
	Role         string     `json:"role,omitempty"`
	Provider     string     `json:"provider,omitempty"`
	Model        string     `json:"model,omitempty"`
	LLMCalls     int        `json:"llm_calls"`
	TraceID      string     `json:"trace_id"`
	RootSpanID   string     `json:"root_span_id"`
	Name         string     `json:"name"`
	Status       string     `json:"status"`
	StartedAt    time.Time  `json:"started_at"`
	EndedAt      *time.Time `json:"ended_at,omitempty"`
	DurationMS   int64      `json:"duration_ms"`
	EventIDs     []string   `json:"event_ids"`
	TurnID       string     `json:"turn_id,omitempty"`
	ActionID     string     `json:"action_id,omitempty"`
	ThreadID     string     `json:"thread_id,omitempty"`
	InputTokens  int64      `json:"input_tokens"`
	OutputTokens int64      `json:"output_tokens"`
	TotalTokens  int64      `json:"total_tokens"`
	SlotWaitMS   int64      `json:"slot_wait_ms"`
	ErrorCode    string     `json:"error_code,omitempty"`
	ErrorSummary string     `json:"error_summary,omitempty"`
	FailedStage  string     `json:"failed_stage,omitempty"`
	SpanCount    int        `json:"span_count"`
	DroppedSpans int        `json:"dropped_spans,omitempty"`
}
type SpanEvent struct {
	Name       string         `json:"name"`
	Time       time.Time      `json:"time"`
	Attributes map[string]any `json:"attributes"`
}
type SpanDetail struct {
	SpanID       string         `json:"span_id"`
	ParentSpanID string         `json:"parent_span_id,omitempty"`
	Name         string         `json:"name"`
	Status       string         `json:"status"`
	StartedAt    time.Time      `json:"started_at"`
	DurationMS   int64          `json:"duration_ms"`
	OffsetMS     int64          `json:"offset_ms"`
	Depth        int            `json:"depth"`
	ErrorCode    string         `json:"error_code,omitempty"`
	ErrorSummary string         `json:"error_summary,omitempty"`
	Attributes   map[string]any `json:"attributes"`
	Events       []SpanEvent    `json:"events,omitempty"`
	Logs         []trace.Event  `json:"logs,omitempty"`
}
type TraceDetail struct {
	TraceSummary
	Spans         []SpanDetail   `json:"spans"`
	RelatedTraces []TraceSummary `json:"related_traces"`
}
type Filter struct {
	Category, Role, Provider, Model                    string
	OnlyLLM                                            bool
	EventID, TurnID, ThreadID, ActionID, Status, Query string
	Limit                                              int
}

type entry struct {
	TraceDetail
	recent, failed         bool
	haveModel, failedModel bool
}
type TraceProjector struct {
	mu               sync.Mutex
	entries          map[string]*entry
	recent, failures []*entry
	index            map[string]map[string]*entry
	subscribers      map[chan Delta]struct{}
	dirty            map[string]bool
	reset            bool
}

func NewTraceProjector() *TraceProjector {
	return &TraceProjector{entries: make(map[string]*entry), index: make(map[string]map[string]*entry), subscribers: make(map[chan Delta]struct{})}
}
func attributes(kvs []attribute.KeyValue) map[string]any {
	fields := make(map[string]any, len(kvs))
	for _, kv := range kvs {
		fields[string(kv.Key)] = kv.Value.AsInterface()
	}
	return fields
}
func field(fields map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := fields[k]; ok && v != nil {
			return fmt.Sprint(v)
		}
	}
	return ""
}
func number(fields map[string]any, key string) int64 {
	switch v := fields[key].(type) {
	case int64:
		return v
	case float64:
		return int64(v)
	}
	return 0
}
func spanDetails(s *safeReadOnlySpan) SpanDetail {
	v := SpanDetail{SpanID: s.sc.SpanID().String(), Name: s.name, StartedAt: s.start, Status: "running", Attributes: attributes(s.attrs)}
	if s.parent.IsValid() {
		v.ParentSpanID = s.parent.SpanID().String()
	}
	for _, e := range s.events {
		v.Events = append(v.Events, SpanEvent{Name: e.Name, Time: e.Time, Attributes: attributes(e.Attributes)})
	}
	if !s.end.IsZero() {
		v.Status = "ok"
		v.DurationMS = s.end.Sub(s.start).Milliseconds()
		v.ErrorCode = field(v.Attributes, "error.code", "error_code")
		if s.status.Code == codes.Error || v.ErrorCode != "" {
			v.Status = "error"
			v.ErrorSummary = field(v.Attributes, "error.summary", "error_summary", "error.detail", "upstream.error_message", "parse.error_reason")
			if v.ErrorSummary == "" {
				v.ErrorSummary = s.status.Description
			}
		}
	}
	return v
}

// record receives only detached snapshots. The lock never covers any SDK
// operation, export, or encoding of responses.
func (p *TraceProjector) record(s *safeReadOnlySpan) {
	id := s.sc.TraceID().String()
	span := spanDetails(s)
	p.mu.Lock()
	defer p.mu.Unlock()
	e := p.entries[id]
	if e == nil {
		e = &entry{recent: true}
		e.TraceSummary = TraceSummary{TraceID: id, RootSpanID: span.SpanID, Name: span.Name, StartedAt: s.start, Status: "running"}
		p.entries[id] = e
		p.recent = p.retain(p.recent, e, recentLimit, false)
	}
	pos := slices.IndexFunc(e.Spans, func(v SpanDetail) bool { return v.SpanID == span.SpanID })
	if pos < 0 && len(e.Spans) == spanLimit {
		if span.Status == "running" {
			e.aggregate(span)
			p.changed(id)
			return
		}
		e.DroppedSpans++
		// Keep a late failure visible even when a large batch filled the view.
		if span.Status == "error" {
			pos = slices.IndexFunc(e.Spans, func(v SpanDetail) bool { return v.SpanID != e.RootSpanID && v.Status == "ok" })
		}
	}
	if pos >= 0 {
		if e.Spans[pos].SpanID == span.SpanID {
			span.Logs = e.Spans[pos].Logs
		}
		e.Spans[pos] = span
	} else if len(e.Spans) < spanLimit {
		e.Spans = append(e.Spans, span)
	}
	e.SpanCount = len(e.Spans)
	if span.ParentSpanID == "" {
		e.RootSpanID, e.Name = span.SpanID, span.Name
	}
	if s.start.Before(e.StartedAt) {
		e.StartedAt = s.start
	}
	p.associate(e, span.Attributes)
	e.aggregate(span)
	if !s.end.IsZero() {
		if e.RootSpanID == span.SpanID {
			end := s.end
			e.EndedAt = &end
			e.DurationMS = end.Sub(e.StartedAt).Milliseconds()
			e.Status = span.Status
		}
		// Usage belongs on the attempt span, wait time on the logical call.
		e.InputTokens += number(span.Attributes, "input_tokens")
		e.OutputTokens += number(span.Attributes, "output_tokens")
		total := number(span.Attributes, "total_tokens")
		if total == 0 {
			total = number(span.Attributes, "input_tokens") + number(span.Attributes, "output_tokens")
		}
		e.TotalTokens += total
		e.SlotWaitMS += number(span.Attributes, "slot_wait_ms")
		if span.Status == "error" && e.FailedStage == "" {
			e.FailedStage, e.ErrorCode, e.ErrorSummary = span.Name, span.ErrorCode, span.ErrorSummary
			e.failed = true
			p.failures = p.retain(p.failures, e, errorLimit, true)
		}
		if e.Status == "ok" && e.FailedStage != "" {
			e.Status = "degraded"
		}
	}
	p.changed(id)
}

func (e *entry) aggregate(s SpanDetail) {
	a := s.Attributes
	if category := field(a, "lunarvow.category", "category"); category != "" && (e.Category == "" || s.SpanID == e.RootSpanID) {
		e.Category = category
	}
	op := field(a, "operation")
	if op != "" && (e.Operation == "" || e.FailedStage == "" && (s.Status == "error" || s.Name == "llm.call" && strings.HasPrefix(op, "chat."))) {
		e.Operation = op
	}
	switch s.Name {
	case "llm.call", "retrieval.embed", "retrieval.rerank":
		if s.Status == "running" {
			e.LLMCalls++
		}
	case "llm.attempt":
	default:
		return
	}
	role, provider, model := field(a, "role"), field(a, "provider"), field(a, "model")
	if (!e.haveModel || s.Status == "error" && !e.failedModel) && (role != "" || provider != "" || model != "") {
		e.haveModel, e.failedModel = true, s.Status == "error"
		e.Role, e.Provider, e.Model = role, provider, model
		if op != "" {
			e.Operation = op
		}
	}
}

func (p *TraceProjector) retain(queue []*entry, e *entry, limit int, failures bool) []*entry {
	if len(queue) == limit {
		old := queue[0]
		queue = slices.Delete(queue, 0, 1)
		if failures {
			old.failed = false
		} else {
			old.recent = false
		}
		if !old.recent && !old.failed {
			delete(p.entries, old.TraceID)
			for _, k := range old.keys() {
				delete(p.index[k], old.TraceID)
				if len(p.index[k]) == 0 {
					delete(p.index, k)
				}
			}
			p.changed(old.TraceID)
		}
	}
	return append(queue, e)
}

func (e *entry) keys() []string {
	var keys []string
	for _, id := range e.EventIDs {
		keys = append(keys, "event:"+id)
	}
	if e.TurnID != "" {
		keys = append(keys, "turn:"+e.TurnID)
	}
	if e.ActionID != "" {
		keys = append(keys, "action:"+e.ActionID)
	}
	if e.ThreadID != "" {
		keys = append(keys, "thread:"+e.ThreadID)
	}
	return keys
}
func (p *TraceProjector) associate(e *entry, a map[string]any) {
	add := func(k string) {
		if p.index[k] == nil {
			p.index[k] = make(map[string]*entry)
		}
		p.index[k][e.TraceID] = e
	}
	bind := func(key string, ptr *string, prefix string) {
		if *ptr == "" {
			if v := field(a, key); v != "" {
				*ptr = v
				add(prefix + v)
			}
		}
	}
	bind("turn_id", &e.TurnID, "turn:")
	bind("action_id", &e.ActionID, "action:")
	bind("thread_id", &e.ThreadID, "thread:")
	event := func(id string) {
		if id != "" && len(e.EventIDs) < spanLimit && !slices.Contains(e.EventIDs, id) {
			e.EventIDs = append(e.EventIDs, id)
			add("event:" + id)
		}
	}
	event(field(a, "event_id"))
	if ids, ok := a["event_ids"].([]string); ok {
		for _, id := range ids {
			event(id)
		}
	} else if ids, ok := a["event_ids"].(string); ok {
		for id := range strings.SplitSeq(ids, ",") {
			event(strings.TrimSpace(id))
		}
	}
}

func (p *TraceProjector) AttachLog(traceID, spanID string, ev trace.Event) {
	// The console ring may contain locally readable public memory. Do not
	// duplicate text payloads in the execution view.
	fields := make(map[string]any, len(ev.Fields))
	var add func(string, any)
	add = func(k string, v any) {
		if payloadKey(strings.ToLower(k)) || trace.SecretKey(k) {
			return
		}
		k = trace.SafeText(k, 128)
		switch value := v.(type) {
		case []slog.Attr:
			for _, a := range value {
				add(k+"."+a.Key, a.Value.Any())
			}
		case int, int64, uint64, float64, bool:
			fields[k] = v
		default:
			fields[k] = trace.SafeText(fmt.Sprint(v), 512)
		}
	}
	for k, v := range ev.Fields {
		add(k, v)
	}
	ev.Fields = fields
	ev.Message = trace.SafeText(ev.Message, 300)
	p.mu.Lock()
	defer p.mu.Unlock()
	e := p.entries[traceID]
	if e == nil {
		return
	}
	for i := range e.Spans {
		span := &e.Spans[i]
		if span.SpanID != spanID {
			continue
		}
		if len(span.Logs) == logLimit {
			span.Logs = slices.Delete(span.Logs, 0, 1)
		}
		span.Logs = append(span.Logs, ev)
		p.changed(traceID)
		return
	}
}

func (e *entry) summary(now time.Time) TraceSummary {
	v := e.TraceSummary
	v.EventIDs = slices.Clone(v.EventIDs)
	if v.EndedAt == nil {
		v.DurationMS = now.Sub(v.StartedAt).Milliseconds()
	} else {
		end := *v.EndedAt
		v.EndedAt = &end
	}
	return v
}
func newest(list []TraceSummary) {
	slices.SortFunc(list, func(a, b TraceSummary) int { return b.StartedAt.Compare(a.StartedAt) })
}
func (p *TraceProjector) List(f Filter) []TraceSummary {
	p.mu.Lock()
	now := time.Now()
	out := make([]TraceSummary, 0, len(p.entries))
	for _, e := range p.entries {
		if f.Status != "" && f.Status != e.Status && !(f.Status == "failed" && (e.Status == "error" || e.Status == "degraded")) {
			continue
		}
		if f.EventID != "" && !slices.Contains(e.EventIDs, f.EventID) || f.TurnID != "" && e.TurnID != f.TurnID ||
			f.ActionID != "" && e.ActionID != f.ActionID || f.ThreadID != "" && e.ThreadID != f.ThreadID ||
			f.Category != "" && e.Category != f.Category || f.Role != "" && e.Role != f.Role ||
			f.Provider != "" && e.Provider != f.Provider || f.Model != "" && e.Model != f.Model ||
			f.OnlyLLM && e.LLMCalls == 0 {
			continue
		}
		out = append(out, e.summary(now))
	}
	p.mu.Unlock()
	if q := strings.ToLower(strings.TrimSpace(f.Query)); q != "" {
		out = slices.DeleteFunc(out, func(s TraceSummary) bool {
			return !strings.Contains(strings.ToLower(strings.Join([]string{s.Name, s.Category, s.Operation, s.Role, s.Provider, s.Model, s.TraceID, s.TurnID, s.ActionID, s.ThreadID, strings.Join(s.EventIDs, " "), s.ErrorCode, s.ErrorSummary}, " ")), q)
		})
	}
	newest(out)
	if f.Limit > 0 && f.Limit < len(out) {
		out = out[:f.Limit]
	}
	return out
}

func cloneFields(a map[string]any) map[string]any {
	b := maps.Clone(a)
	for k, v := range b {
		if s, ok := v.([]string); ok {
			b[k] = slices.Clone(s)
		}
	}
	return b
}

func (p *TraceProjector) Get(id string) (TraceDetail, bool) {
	p.mu.Lock()
	e := p.entries[id]
	if e == nil {
		p.mu.Unlock()
		return TraceDetail{}, false
	}
	now := time.Now()
	d := TraceDetail{TraceSummary: e.summary(now), Spans: slices.Clone(e.Spans), RelatedTraces: []TraceSummary{}}
	for i := range d.Spans {
		d.Spans[i].Logs = slices.Clone(d.Spans[i].Logs)
	}
	seen := map[string]bool{id: true}
	for _, key := range e.keys() {
		for other, v := range p.index[key] {
			if !seen[other] {
				seen[other] = true
				d.RelatedTraces = append(d.RelatedTraces, v.summary(now))
			}
		}
	}
	p.mu.Unlock()
	newest(d.RelatedTraces)
	parents := make(map[string]string, len(d.Spans))
	for _, v := range d.Spans {
		parents[v.SpanID] = v.ParentSpanID
	}
	for i := range d.Spans {
		v := &d.Spans[i]
		v.OffsetMS = v.StartedAt.Sub(d.StartedAt).Milliseconds()
		if v.Status == "running" {
			v.DurationMS = now.Sub(v.StartedAt).Milliseconds()
		}
		for parent := v.ParentSpanID; parent != "" && v.Depth < len(d.Spans); parent = parents[parent] {
			if _, ok := parents[parent]; !ok {
				break
			}
			v.Depth++
		}
		v.Attributes = cloneFields(v.Attributes)
		v.Events = slices.Clone(v.Events)
		for j := range v.Events {
			v.Events[j].Attributes = cloneFields(v.Events[j].Attributes)
		}
		for j := range v.Logs {
			v.Logs[j].Fields = maps.Clone(v.Logs[j].Fields)
		}
	}
	return d, true
}
