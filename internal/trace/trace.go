// Package trace keeps the same sanitized events in the console and admin stream.
package trace

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	oteltrace "go.opentelemetry.io/otel/trace"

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
	attach func(string, string, Event)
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

// SetAttachLog connects the local execution view without a package dependency.
func (r *Ring) SetAttachLog(attach func(string, string, Event)) {
	r.mu.Lock()
	r.attach = attach
	r.mu.Unlock()
}
func (r *Ring) add(e Event) {
	r.mu.Lock()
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
	attach := r.attach
	r.mu.Unlock()
	if attach != nil {
		if id, ok := e.Fields["trace_id"].(string); ok {
			span, _ := e.Fields["span_id"].(string)
			attach(id, span, e)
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
	values   map[string]bool
	replacer *strings.Replacer
}{values: map[string]bool{}}

func RegisterSecret(secret string) {
	if secret == "" {
		return
	}
	registeredSecrets.Lock()
	defer registeredSecrets.Unlock()
	if registeredSecrets.values[secret] {
		return
	}
	registeredSecrets.values[secret] = true
	// Match the full credential before a shorter one with the same prefix.
	// Rebuild only on registration, outside the normal logging path.
	keys := make([]string, 0, len(registeredSecrets.values))
	for key := range registeredSecrets.values {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b string) int { return len(b) - len(a) })
	pairs := make([]string, 0, len(keys)*2)
	for _, key := range keys {
		pairs = append(pairs, key, masked)
	}
	registeredSecrets.replacer = strings.NewReplacer(pairs...)
}
func (h *handler) text(s string) string {
	for _, secret := range h.secrets {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "[凭据已隐藏]")
		}
	}
	return Redact(s)
}
func privateFields(attrs []slog.Attr) bool {
	for _, a := range attrs {
		v := a.Value.Resolve()
		if (a.Key == "visibility" || a.Key == "visibility_level") && v.String() == "private_only" {
			return true
		}
		if v.Kind() == slog.KindGroup && privateFields(v.Group()) {
			return true
		}
	}
	return false
}
func (h *handler) Handle(ctx context.Context, rec slog.Record) error {
	attrs := append([]slog.Attr{}, h.attrs...)
	rec.Attrs(func(a slog.Attr) bool { attrs = append(attrs, a); return true })
	private := privateFields(attrs)
	sc := oteltrace.SpanContextFromContext(ctx)
	fields := map[string]any{}
	out := slog.NewRecord(rec.Time, rec.Level, protect(h.text(rec.Message)), rec.PC)
	var clean func(slog.Attr) slog.Attr
	clean = func(a slog.Attr) slog.Attr {
		a.Value = a.Value.Resolve()
		key := strings.ToLower(a.Key)
		if SecretKey(key) {
			return slog.String(a.Key, masked)
		}
		if a.Value.Kind() == slog.KindGroup {
			group := slices.Clone(a.Value.Group())
			for i := range group {
				group[i] = clean(group[i])
			}
			return slog.Attr{Key: a.Key, Value: slog.GroupValue(group...)}
		}
		s := protect(h.text(a.Value.String()))
		switch {
		case strings.HasPrefix(key, "private_") || key == "prompt" || key == "raw_body" || key == "chat_message" ||
			private && (key == "body" || key == "value" || key == "content" || key == "text"):
			if !strings.HasPrefix(s, "[私密正文已隐藏, 长度=") {
				s = hidden(s)
			}
			a.Value = slog.StringValue(s)
		case a.Value.Kind() == slog.KindString || a.Value.Kind() == slog.KindAny || s != a.Value.String():
			a.Value = slog.StringValue(s)
		}
		return a
	}
	for _, a := range attrs {
		if sc.IsValid() && (a.Key == "trace_id" || a.Key == "span_id") {
			continue
		}
		a = clean(a)
		out.AddAttrs(a)
		fields[a.Key] = a.Value.Any()
	}
	if sc.IsValid() {
		fields["trace_id"], fields["span_id"] = sc.TraceID().String(), sc.SpanID().String()
		out.AddAttrs(slog.String("trace_id", sc.TraceID().String()), slog.String("span_id", sc.SpanID().String()))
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

const masked = "[凭据已隐藏]"

func SecretKey(key string) bool {
	key = strings.ReplaceAll(strings.ToLower(key), "-", "_")
	key = key[strings.LastIndexByte(key, '.')+1:]
	switch key {
	case "password", "api_key", "token", "authorization", "cookie", "secret", "signature", "set_cookie":
		return true
	}
	return strings.HasSuffix(key, "_password") || strings.HasSuffix(key, "_api_key") ||
		strings.HasSuffix(key, "_token") || strings.HasSuffix(key, "_secret") || strings.HasSuffix(key, "_signature")
}

func SensitiveQuery(key string) bool {
	switch strings.ToLower(key) {
	case "key", "sig", "auth", "apikey", "access_key", "x-amz-credential", "x-goog-credential":
		return true
	}
	return SecretKey(key)
}

var (
	authLog  = regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+[^\s"',;]+`)
	userInfo = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^/\s?#"']+@`)
	queryKey = regexp.MustCompile(`[?&][^=&?#\s"']+=`)
	dataURI  = regexp.MustCompile(`(?i)data:image/[^,\s]+;base64,[A-Za-z0-9+/=_-]+`)
)

func redactQuery(text string) string {
	// A '?' can occur inside a query value, including nested URLs. Only '&'
	// starts a sibling parameter. Keep the original escaping and order.
	var out strings.Builder
	last := 0
	for _, pair := range queryKey.FindAllStringIndex(text, -1) {
		if pair[0] < last {
			continue
		}
		key, _ := url.QueryUnescape(text[pair[0]+1 : pair[1]-1])
		if !SensitiveQuery(key) {
			continue
		}
		out.WriteString(text[last:pair[1]])
		out.WriteString(masked)
		last = len(text)
		if n := strings.IndexAny(text[pair[1]:], "&# \t\r\n\f\"'"); n >= 0 {
			last = pair[1] + n
		}
	}
	if last == 0 {
		return text
	}
	out.WriteString(text[last:])
	return out.String()
}

// Redact preserves non-sensitive URL components, including query order and encoding.
func Redact(text string) string {
	if strings.ContainsAny(text, " \t\r\n\f") {
		text = authLog.ReplaceAllString(text, "$1 "+masked)
	}
	if strings.Contains(text, "://") {
		text = userInfo.ReplaceAllString(text, "$1"+masked+"@")
	}
	if strings.ContainsAny(text, "?&") {
		text = redactQuery(text)
	}
	if strings.Contains(text, ";") {
		text = dataURI.ReplaceAllString(text, "[图片已隐藏]")
	}
	registeredSecrets.RLock()
	replacer := registeredSecrets.replacer
	registeredSecrets.RUnlock()
	if replacer != nil {
		text = replacer.Replace(text)
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
}

func protect(s string) string {
	// A masked ?token=... should not hide the rest of a useful diagnostic.
	if memory.HardSensitive(strings.ReplaceAll(s, "="+masked, "")) {
		return hidden(s)
	}
	return s
}

// SafeText is shared by span fields and the durable diagnostic ledger.
func SafeText(text string, limit int) string {
	s := protect(Redact(text))
	for i := range s {
		if limit == 0 {
			return strings.Clone(s[:i])
		}
		limit--
	}
	return s
}
