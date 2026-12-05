// Package trace keeps the same sanitized events in the console and admin stream.
package trace

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"lunarvow/internal/memory"
)

type Event struct {
	ID      uint64         `json:"id"`
	Time    string         `json:"time"`
	Level   string         `json:"level"`
	Message string         `json:"message"`
	Fields  map[string]any `json:"fields"`
}
type Ring struct {
	mu     sync.Mutex
	events []Event
	next   uint64
	subs   map[chan Event]bool
}

func NewRing() *Ring { return &Ring{subs: map[chan Event]bool{}} }
func (r *Ring) Snapshot() []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Event{}, r.events...)
}
func (r *Ring) Subscribe() (<-chan Event, func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := make(chan Event, 64)
	r.subs[c] = true
	return c, func() { r.mu.Lock(); delete(r.subs, c); r.mu.Unlock() }
}
func (r *Ring) add(e Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.next++
	e.ID = r.next
	if len(r.events) == 200 {
		copy(r.events, r.events[1:])
		r.events[199] = e
	} else {
		r.events = append(r.events, e)
	}
	for c := range r.subs {
		select {
		case c <- e:
		default:
		}
	}
}

var beijing = time.FixedZone("Asia/Shanghai", 8*3600)

type handler struct {
	base    slog.Handler
	ring    *Ring
	attrs   []slog.Attr
	groups  []string
	secrets []string
}

func New(out io.Writer, level, format string, ring *Ring, secrets ...string) *slog.Logger {
	var l slog.Level
	_ = l.UnmarshalText([]byte(level))
	opts := &slog.HandlerOptions{Level: l, ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey {
			a.Value = slog.StringValue(a.Value.Time().In(beijing).Format("2006-01-02 15:04:05.000 -07:00"))
		}
		return a
	}}
	var base slog.Handler = slog.NewTextHandler(out, opts)
	if format == "json" {
		base = slog.NewJSONHandler(out, opts)
	}
	return slog.New(&handler{base: base, ring: ring, secrets: secrets})
}
func (h *handler) Enabled(ctx context.Context, l slog.Level) bool { return h.base.Enabled(ctx, l) }
func (h *handler) WithAttrs(a []slog.Attr) slog.Handler {
	c := *h
	c.attrs = append(append([]slog.Attr{}, h.attrs...), a...)
	return &c
}
func (h *handler) WithGroup(s string) slog.Handler {
	c := *h
	c.groups = append(append([]string{}, h.groups...), s)
	return &c
}
func hidden(s string) string {
	return fmt.Sprintf("[私密正文已隐藏, 长度=%d]", utf8.RuneCountInString(s))
}

// MemoryFields also protects callers using a plain slog logger in tests or tools.
func MemoryFields(key, body, format, kind, visibility string) []any {
	privateBody := visibility == "private_only" || memory.HardSensitive(body) || memory.HardSensitive(key+"="+body)
	if memory.HardSensitive(key) {
		key = hidden(key)
	}
	if privateBody {
		body = hidden(body)
	}
	return []any{"fact_key", key, "body", body, "format", format, "memory_type", kind, "visibility", visibility}
}

var registeredSecrets = struct {
	sync.RWMutex
	values map[string]bool
}{values: map[string]bool{}}

func RegisterSecret(secret string) {
	if secret == "" {
		return
	}
	registeredSecrets.Lock()
	registeredSecrets.values[secret] = true
	registeredSecrets.Unlock()
}
func (h *handler) text(s string) string {
	for _, secret := range h.secrets {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "[凭据已隐藏]")
		}
	}
	registeredSecrets.RLock()
	defer registeredSecrets.RUnlock()
	for secret := range registeredSecrets.values {
		s = strings.ReplaceAll(s, secret, "[凭据已隐藏]")
	}
	return s
}
func (h *handler) Handle(ctx context.Context, rec slog.Record) error {
	attrs := append([]slog.Attr{}, h.attrs...)
	rec.Attrs(func(a slog.Attr) bool { attrs = append(attrs, a); return true })
	private := false
	for _, a := range attrs {
		if (a.Key == "visibility" || a.Key == "visibility_level") && a.Value.String() == "private_only" {
			private = true
		}
	}
	fields := map[string]any{}
	out := slog.NewRecord(rec.Time, rec.Level, h.text(rec.Message), rec.PC)
	var clean func(slog.Attr) slog.Attr
	clean = func(a slog.Attr) slog.Attr {
		a.Value = a.Value.Resolve()
		key := strings.ToLower(a.Key)
		if a.Value.Kind() == slog.KindGroup {
			group := a.Value.Group()
			for i := range group {
				group[i] = clean(group[i])
			}
			return slog.Attr{Key: a.Key, Value: slog.GroupValue(group...)}
		}
		s := h.text(a.Value.String())
		switch {
		case key == "password" || key == "api_key" || key == "token" || key == "authorization" || strings.HasSuffix(key, "_password") || strings.HasSuffix(key, "_api_key") || strings.HasSuffix(key, "_token"):
			a.Value = slog.StringValue("[凭据已隐藏]")
		case (key == "body" || key == "value") && (private || memory.HardSensitive(s)):
			if !strings.HasPrefix(s, "[私密正文已隐藏, 长度=") {
				a.Value = slog.StringValue(hidden(s))
			}
		case (key == "key" || key == "fact_key") && memory.HardSensitive(s):
			a.Value = slog.StringValue(hidden(s))
		case a.Value.Kind() == slog.KindString:
			a.Value = slog.StringValue(s)
		}
		return a
	}
	for _, a := range attrs {
		a = clean(a)
		out.AddAttrs(a)
		fields[a.Key] = a.Value.Any()
	}
	if h.ring != nil {
		h.ring.add(Event{Time: rec.Time.In(beijing).Format("2006-01-02 15:04:05.000"), Level: rec.Level.String(), Message: out.Message, Fields: fields})
	}
	base := h.base
	for _, g := range h.groups {
		base = base.WithGroup(g)
	}
	return base.Handle(ctx, out)
}

// Redact applies the same registered-secret masking used by trace logs.
func Redact(text string) string {
	return bearerLog.ReplaceAllString((&handler{}).text(text), "Bearer [凭据已隐藏]")
}

var bearerLog = regexp.MustCompile(`(?i)Bearer\s+[^\s"']+`)
