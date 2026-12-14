package telemetry

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/url"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"lunarvow/internal/trace"
)

type Runtime struct {
	Provider  *sdktrace.TracerProvider
	Projector *TraceProjector
}

func Setup(ctx context.Context, cfg Config, log *slog.Logger) (*Runtime, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.Default()
	}
	otel.SetErrorHandler(&errorHandler{log: log})
	for _, v := range cfg.OTLPHeaders {
		trace.RegisterSecret(v)
		if scheme, credential, ok := strings.Cut(v, " "); ok && (strings.EqualFold(scheme, "Bearer") || strings.EqualFold(scheme, "Basic")) {
			trace.RegisterSecret(strings.TrimSpace(credential))
		}
	}
	var exporter sdktrace.SpanExporter
	if cfg.OTLPEndpoint != "" {
		endpoint, _ := url.Parse(cfg.OTLPEndpoint)
		headers := maps.Clone(cfg.OTLPHeaders)
		for key, vs := range endpoint.Query() {
			if trace.SensitiveQuery(key) {
				for _, v := range vs {
					trace.RegisterSecret(v)
				}
			}
		}
		var err error
		if cfg.OTLPProtocol == "grpc" {
			options := []otlptracegrpc.Option{otlptracegrpc.WithEndpoint(endpoint.Host), otlptracegrpc.WithHeaders(headers), otlptracegrpc.WithTimeout(exportTimeout)}
			if endpoint.Scheme == "http" {
				options = append(options, otlptracegrpc.WithInsecure())
			} else {
				options = append(options, otlptracegrpc.WithTLSCredentials(credentials.NewTLS(nil)))
			}
			exporter, err = otlptracegrpc.New(ctx, options...)
		} else {
			exporter, err = otlptrace.New(ctx, newHTTPClient(endpoint, headers))
		}
		if err != nil {
			return nil, errors.New("cannot initialize OTLP exporter")
		}
	}
	rt := newRuntime(cfg, exporter)
	otel.SetTracerProvider(rt.Provider)
	return rt, nil
}

const exportTimeout = 3 * time.Second

func newRuntime(cfg Config, exporter sdktrace.SpanExporter) *Runtime {
	if cfg.ServiceName == "" {
		cfg.ServiceName = "lunarvow"
	}
	if cfg.ServiceVersion == "" {
		cfg.ServiceVersion = "dev"
	}
	res := resource.NewSchemaless(
		attribute.String("service.name", trace.SafeText(cfg.ServiceName, 128)),
		attribute.String("service.version", trace.SafeText(cfg.ServiceVersion, 64)),
	)
	p := &sanitizingProcessor{projector: NewTraceProjector(), res: res}
	if exporter != nil {
		p.batch = sdktrace.NewBatchSpanProcessor(exporter,
			sdktrace.WithMaxQueueSize(512), sdktrace.WithMaxExportBatchSize(64),
			sdktrace.WithBatchTimeout(2*time.Second), sdktrace.WithExportTimeout(exportTimeout))
	}
	// Attribute lengths are capped AFTER redaction to avoid cutting a credential in half.
	tp := sdktrace.NewTracerProvider(sdktrace.WithResource(res), sdktrace.WithSampler(sdktrace.AlwaysSample()),
		sdktrace.WithRawSpanLimits(sdktrace.SpanLimits{
			AttributeCountLimit: 48, AttributeValueLengthLimit: -1,
			EventCountLimit: 16, AttributePerEventCountLimit: 12,
			LinkCountLimit: 12, AttributePerLinkCountLimit: 4,
		}),
		sdktrace.WithSpanProcessor(p))
	return &Runtime{Provider: tp, Projector: p.projector}
}

func (r *Runtime) Shutdown(ctx context.Context) error {
	// Provider shutdown drains the nested batch processor before closing its exporter.
	return r.Provider.Shutdown(ctx)
}

type sanitizingProcessor struct {
	res       *resource.Resource
	projector *TraceProjector
	batch     sdktrace.SpanProcessor
}

func (p *sanitizingProcessor) OnStart(_ context.Context, s sdktrace.ReadWriteSpan) {
	p.projector.record(sanitized(s, p.res))
}
func (p *sanitizingProcessor) OnEnd(s sdktrace.ReadOnlySpan) {
	safe := sanitized(s, p.res)
	p.projector.record(safe)
	if p.batch != nil {
		p.batch.OnEnd(safe)
	}
}
func (p *sanitizingProcessor) ForceFlush(ctx context.Context) error {
	if p.batch != nil {
		return p.batch.ForceFlush(ctx)
	}
	return nil
}
func (p *sanitizingProcessor) Shutdown(ctx context.Context) error {
	if p.batch != nil {
		return p.batch.Shutdown(ctx)
	}
	return nil
}

// Collector error messages may contain arbitrary response bodies or request
// metadata. Log only the transport category and status outside any active span.
type errorHandler struct {
	mu   sync.Mutex
	next time.Time
	log  *slog.Logger
}

func (h *errorHandler) Handle(err error) {
	h.mu.Lock()
	if time.Now().Before(h.next) {
		h.mu.Unlock()
		return
	}
	h.next = time.Now().Add(30 * time.Second)
	h.mu.Unlock()
	reason := "export_failed"
	var httpErr collectorError
	switch {
	case errors.As(err, &httpErr):
		reason = httpErr.Error()
	case errors.Is(err, context.DeadlineExceeded):
		reason = "timeout"
	case errors.Is(err, context.Canceled):
		reason = "cancelled"
	default:
		if s, ok := status.FromError(err); ok {
			reason = "grpc " + s.Code().String()
		}
	}
	h.log.Warn("遥测上报异常", "reason", trace.Redact(reason))
}
