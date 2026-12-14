package trace

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"

	oteltrace "go.opentelemetry.io/otel/trace"
)

func TestRedactAuthAndSignedURL(t *testing.T) {
	RegisterSecret("registered-fixture")
	RegisterSecret("registered-fixture-longer")
	if s := Redact("registered-fixture-longer https://host?sig=a?b=c&url=https://api?token=nested&v=2"); s != "[凭据已隐藏] https://host?sig=[凭据已隐藏]&url=https://api?token=[凭据已隐藏]&v=2" {
		t.Fatal("overlapping credentials or nested URL", s)
	}
	s := Redact("https://alice:fixture@one-api:3000/v1?key=K000&api-version=2026&token=T000&sig=S000&auth=A000&ACCESS_TOKEN=AT000&api_key=AK000&password=P000&secret=Z000&%73ig=ENC000&X-Amz-Signature=AWS000\r\nBearer bear-fixture Basic basic-fixture registered-fixture")
	for _, secret := range []string{"alice", "fixture", "K000", "T000", "S000", "A000", "AT000", "AK000", "P000", "Z000", "ENC000", "AWS000", "\r", "\n"} {
		if strings.Contains(s, secret) {
			t.Fatal("credential leak", secret)
		}
	}
	if !strings.Contains(s, "one-api:3000/v1") || !strings.Contains(s, "api-version=2026") || !strings.Contains(s, "Bearer [凭据已隐藏]") {
		t.Fatal("diagnostic lost", s)
	}
	if s := SafeText("HTTP 429 https://api/path?token=fixture&v=1", 300); !strings.Contains(s, "HTTP 429") || !strings.Contains(s, "v=1") {
		t.Fatal(s)
	}
	if s := SafeText(strings.Repeat("错", 350), 300); len([]rune(s)) != 300 {
		t.Fatal("rune bound")
	}
}

func TestLogCorrelationAndNestedRedaction(t *testing.T) {
	r := NewRing()
	var out bytes.Buffer
	log := New(&out, "info", "json", r)
	log.Info("历史诊断", "trace_id", "history")
	if r.Snapshot()[0].Fields["trace_id"] != "history" || !strings.Contains(out.String(), "history") {
		t.Fatal("explicit historical trace ID lost")
	}
	sc := oteltrace.NewSpanContext(oteltrace.SpanContextConfig{TraceID: oteltrace.TraceID{1}, SpanID: oteltrace.SpanID{2}})
	ctx := oteltrace.ContextWithSpanContext(t.Context(), sc)
	var attached Event
	r.SetAttachLog(func(tid, sid string, e Event) {
		if tid != sc.TraceID().String() || sid != sc.SpanID().String() {
			t.Fatal("ids")
		}
		attached = e
		_ = r.Snapshot()
	})
	log.InfoContext(ctx, "请求失败", "err", errors.New("Basic hidden-any"), "trace_id", "forged",
		slog.Group("memory", "visibility", "private_only", "body", "hidden-private", "session_secret", "hidden-key"))
	if attached.ID == 0 || attached.Fields["trace_id"] != sc.TraceID().String() || attached.Fields["span_id"] != sc.SpanID().String() || !strings.Contains(out.String(), sc.TraceID().String()) {
		t.Fatal("missing correlation")
	}
	if strings.Contains(out.String()+fmt.Sprint(attached), "hidden-") || strings.Contains(out.String(), "forged") {
		t.Fatal("unsanitized attachment")
	}
}

func TestBoundedUpstreamError(t *testing.T) {
	body := strings.NewReader(strings.Repeat("a", 5000))
	_, message := UpstreamError(body, "")
	if body.Len() != 5000-4096 || len(message) != 300 {
		t.Fatal("error body bounds")
	}
	kind, message := UpstreamError(strings.NewReader(`{"error":{"code":400,"message":"invalid input INPUT_SENTINEL Bearer SECRET_SENTINEL"},"request":"DATA_SENTINEL"}`), "", "INPUT_SENTINEL")
	if kind != "400" || !strings.Contains(message, "invalid input") || strings.Contains(message, "SENTINEL") {
		t.Fatal("response redaction")
	}
}

func TestReadableMemoryKeysAndPrivateBodiesShareSanitizedSinks(t *testing.T) {
	var console bytes.Buffer
	ring := NewRing()
	log := New(&console, "info", "text", ring, "test-api-secret")
	log.Info("记忆保存", "fact_key", "周末爱好", "id", 42, "format", "simple_note", "memory_type", "semantic", "visibility", "private_only", "body", "PRIVATE_SENTINEL")
	log.Info("记忆保存", "fact_key", "公开兴趣", "visibility", "chat_shareable", "body", "周末喜欢打羽毛球")
	log.Info("凭据检查", "api_key", "test-api-secret", "fact_key", "手机号13800138000", "body", "密码：p4ss-word")
	if s := console.String(); !strings.Contains(s, "周末爱好") || !strings.Contains(s, "公开兴趣") || !strings.Contains(s, "打羽毛球") || !strings.Contains(s, "私密正文已隐藏") || strings.Contains(s, "PRIVATE_SENTINEL") || strings.Contains(s, "test-api-secret") || strings.Contains(s, "13800138000") || strings.Contains(s, "p4ss-word") {
		t.Fatal("console sanitization or readability", s)
	}
	for _, event := range ring.Snapshot() {
		if s := fmt.Sprint(event); strings.Contains(s, "PRIVATE_SENTINEL") || strings.Contains(s, "test-api-secret") || strings.Contains(s, "13800138000") || strings.Contains(s, "p4ss-word") {
			t.Fatal("unsanitized trace", s)
		}
	}
}
func TestRingBoundedAndSlowSubscriberDoesNotBlock(t *testing.T) {
	ring := NewRing()
	_, stop := ring.Subscribe()
	defer stop()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 100 {
				ring.add(Event{Message: "并发事件"})
			}
		})
	}
	wg.Wait()
	events := ring.Snapshot()
	if len(events) != 200 || events[0].ID != 201 || events[199].ID != 400 {
		t.Fatal("bounded ordering", len(events))
	}
}
