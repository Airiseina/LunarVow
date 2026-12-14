package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	oteltrace "go.opentelemetry.io/otel/trace"
	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"

	"lunarvow/internal/trace"
)

func shutdown(t *testing.T, rt *Runtime) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestCollectorSuccessBodies(t *testing.T) {
	for _, tc := range []struct {
		content, body string
		rejected      bool
	}{
		{"application/json; charset=utf-8", "{}", false}, {"text/plain", "ok", false},
		{"application/x-protobuf", "", false},
		{"application/json", `{"partialSuccess":{"rejectedSpans":"1"}}`, true},
		{"application/json", `{"partialSuccess":{"rejectedSpans":2}}`, true},
		{"application/x-protobuf", "\x0a\x02\x08\x01", true},
	} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", tc.content)
			_, _ = io.WriteString(w, tc.body)
		}))
		u, _ := url.Parse(s.URL)
		err := newHTTPClient(u, nil).UploadTraces(t.Context(), nil)
		s.Close()
		if (err != nil) != tc.rejected {
			t.Errorf("%+v, err=%v", tc, err)
		}
	}
}

func TestSafeProjectionAndHTTPExport(t *testing.T) {
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "unexpected=ENV_SENTINEL")
	received := make(chan []byte, 2)
	const path = "/collector/v1/traces?tenant=abc%2Bdef&sig=QUERY_SENTINEL&v=1"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.RequestURI != path || r.Header.Get("X-Client") != "HEADER_SENTINEL" || r.Header.Get("Content-Type") != "application/x-protobuf" {
			t.Error("OTLP request contract")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		received <- body
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	rt, err := Setup(t.Context(), Config{OTLPEndpoint: server.URL + path, OTLPHeaders: map[string]string{"X-Client": "HEADER_SENTINEL"}, ServiceName: "lv-test", ServiceVersion: "1.2.3"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	state, err := oteltrace.ParseTraceState("vendor=STATE_SENTINEL")
	if err != nil {
		t.Fatal(err)
	}
	link := oteltrace.NewSpanContext(oteltrace.SpanContextConfig{TraceID: oteltrace.TraceID{9}, SpanID: oteltrace.SpanID{3}, TraceState: state})
	tr := otel.Tracer("test", oteltrace.WithInstrumentationAttributes(attribute.String("content", "SCOPE_SENTINEL")))
	ctx, span := tr.Start(t.Context(), "llm.attempt HEADER_SENTINEL", oteltrace.WithAttributes(
		attribute.String("provider", "fixture"), attribute.String("model", "glm"), attribute.String("operation", "chat.generate"),
		attribute.String("role", "chat"), attribute.Int("http.status_code", 429), attribute.String("error.code", "rate_limited"),
		attribute.String("upstream.error_type", "quota"), attribute.String("upstream.error_message", "quota exhausted at https://alice:USER_SENTINEL@host/gateway?key=KEY_SENTINEL&api-version=2026"),
		attribute.String("parse.error_reason", "invalid_json"), attribute.String("finish_reason", "length"),
		attribute.String("visibility", "private_only"), attribute.String("body", "PRIVATE_SENTINEL"), attribute.String("prompt", "PROMPT_SENTINEL"),
		attribute.String("phone", "13800138000"), attribute.String("raw_body", "CHAT_SENTINEL"),
		attribute.String("image_data", "IMAGE_SENTINEL"), attribute.String("description", "data:image/png;base64,BASE64SENTINEL"),
		attribute.String("cookie", "COOKIE_SENTINEL"), attribute.String("api_key", "API_SENTINEL"),
		attribute.String("diagnostic", "HEADER_SENTINEL QUERY_SENTINEL Basic BASIC_SENTINEL"),
		attribute.StringSlice("event_ids", []string{"ev-1", "ev-2"}),
		attribute.StringSlice("labels", []string{"Bearer SLICE_SENTINEL", "good"}),
	), oteltrace.WithLinks(oteltrace.Link{SpanContext: link, Attributes: []attribute.KeyValue{attribute.String("token", "LINK_SENTINEL")}}))
	id := span.SpanContext().TraceID().String()
	check := func(s string) {
		t.Helper()
		if strings.Contains(s, "SENTINEL") || strings.Contains(s, "13800138000") {
			t.Fatal("sensitive field survived redaction")
		}
		for _, expected := range []string{"fixture", "glm", "chat.generate", "quota exhausted", "api-version=2026", "invalid_json", "length", "rate_limited", "ev-2", "good"} {
			if !strings.Contains(s, expected) {
				t.Errorf("missing diagnostic %q", expected)
			}
		}
	}
	local := func() TraceDetail {
		detail, ok := rt.Projector.Get(id)
		if !ok {
			t.Fatal("missing detail")
		}
		b, err := json.Marshal(detail)
		if err != nil {
			t.Fatal(err)
		}
		check(string(b))
		return detail
	}
	if d := local(); d.Status != "running" {
		t.Fatal(d.Status)
	}
	ring := trace.NewRing()
	ring.SetAttachLog(rt.Projector.AttachLog)
	trace.New(io.Discard, "info", "text", ring).InfoContext(ctx, "诊断", "prompt", "LOG_SENTINEL", "status", 429,
		slog.Group("request_meta", "content", "GROUP_SENTINEL", "provider", "fixture"))
	span.AddEvent("failure QUERY_SENTINEL", oteltrace.WithAttributes(attribute.String("raw_body", "EVENT_SENTINEL"), attribute.String("session_secret", "SECRET_SENTINEL")))
	span.RecordError(errors.New("invalid request Bearer EXCEPTION_SENTINEL"), oteltrace.WithStackTrace(true))
	span.SetStatus(codes.Error, "upstream quota Bearer STATUS_SENTINEL")
	span.End()
	if d := local(); d.Status != "error" || d.ErrorCode != "rate_limited" || len(d.Spans[0].Logs) != 1 ||
		d.Spans[0].Logs[0].Fields["request_meta.provider"] != "fixture" || len(d.Spans[0].Events) != 2 {
		t.Fatal("error/log projection")
	}
	shutdown(t, rt)
	select {
	case body := <-received:
		check(string(body))
		var req collector.ExportTraceServiceRequest
		if err := proto.Unmarshal(body, &req); err != nil {
			t.Fatal(err)
		}
		if len(req.ResourceSpans) != 1 || len(req.ResourceSpans[0].Resource.Attributes) != 2 || !bytes.Contains(body, []byte("lv-test")) || !bytes.Contains(body, []byte("1.2.3")) {
			t.Fatal("unsafe resource")
		}
		if len(req.ResourceSpans[0].ScopeSpans[0].Spans) != 1 {
			t.Fatal("duplicated export")
		}
	default:
		t.Fatal("shutdown did not flush OTLP")
	}
}

type memoryExporter struct{ spans []sdktrace.ReadOnlySpan }

func (e *memoryExporter) ExportSpans(_ context.Context, spans []sdktrace.ReadOnlySpan) error {
	e.spans = append(e.spans, spans...)
	return nil
}
func (*memoryExporter) Shutdown(context.Context) error { return nil }

func TestBatchOnlyGetsSafeSnapshots(t *testing.T) {
	dest := &memoryExporter{}
	rt := newRuntime(Config{}, dest)
	attrs := []string{"one", "Bearer NOT_EXPORTED"}
	original := attribute.StringSlice("items", attrs)
	_, s := rt.Provider.Tracer("fixture").Start(t.Context(), "a", oteltrace.WithAttributes(original, attribute.String("error.summary", strings.Repeat("错", 310)), attribute.String("label", strings.Repeat("文", 530))))
	s.End()
	if err := rt.Provider.ForceFlush(t.Context()); err != nil {
		t.Fatal(err)
	}
	shutdown(t, rt)
	if len(dest.spans) != 1 {
		t.Fatal("expected one export")
	}
	safe, ok := dest.spans[0].(*safeReadOnlySpan)
	if !ok || safe.ReadOnlySpan != nil {
		t.Fatal("original span retained")
	}
	a := attributes(safe.Attributes())
	if strings.Contains(fmt.Sprint(a), "NOT_EXPORTED") || original.Value.AsStringSlice()[1] != attrs[1] || len([]rune(a["error.summary"].(string))) != 300 || len([]rune(a["label"].(string))) != 512 {
		t.Fatal("snapshot redaction or limits")
	}
}

func TestNoEndpointAndBoundedErrorLog(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://unused.invalid")
	var out bytes.Buffer
	log := slog.New(slog.NewTextHandler(&out, nil))
	rt, err := Setup(t.Context(), Config{}, log)
	if err != nil {
		t.Fatal(err)
	}
	_, span := otel.Tracer("test").Start(t.Context(), "local")
	span.End()
	for range 10 {
		otel.Handle(errors.New("response SENTINEL https://user:pw@collector/v1/traces?token=secret"))
	}
	shutdown(t, rt)
	if len(rt.Projector.List(Filter{})) != 1 || strings.Count(out.String(), "遥测上报异常") != 1 || strings.Contains(out.String(), "SENTINEL") || strings.Contains(out.String(), "collector") {
		t.Fatal("local projection/error throttling")
	}
}

type testCollector struct {
	collector.UnimplementedTraceServiceServer
	got chan bool
}

func (c *testCollector) Export(ctx context.Context, r *collector.ExportTraceServiceRequest) (*collector.ExportTraceServiceResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	c.got <- len(r.ResourceSpans) == 1 && !strings.Contains(r.String(), "SENTINEL") && strings.Join(md.Get("x-client"), "") == "bot-fixture"
	return &collector.ExportTraceServiceResponse{}, nil
}

func TestGRPCCollector(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	fixture := &testCollector{got: make(chan bool, 1)}
	collector.RegisterTraceServiceServer(server, fixture)
	go server.Serve(ln)
	defer server.Stop()
	rt, err := Setup(t.Context(), Config{OTLPProtocol: "grpc", OTLPEndpoint: "http://" + ln.Addr().String(), OTLPHeaders: map[string]string{"x-client": "bot-fixture"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, span := rt.Provider.Tracer("grpc-test").Start(t.Context(), "probe", oteltrace.WithAttributes(attribute.String("token", "SENTINEL")))
	span.End()
	shutdown(t, rt)
	select {
	case ok := <-fixture.got:
		if !ok {
			t.Fatal("gRPC metadata or redaction")
		}
	default:
		t.Fatal("no export")
	}
}
