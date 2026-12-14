package telemetry

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	oteltrace "go.opentelemetry.io/otel/trace"
)

// Root starts a separately claimed unit of work. Its business IDs link it
// to earlier executions without keeping a parent span open across the queue.
func Root(ctx context.Context, name, category string, fields ...attribute.KeyValue) (context.Context, oteltrace.Span) {
	return otel.Tracer("lunarvow").Start(ctx, name, oteltrace.WithNewRoot(), oteltrace.WithAttributes(attribute.String("lunarvow.category", category)), oteltrace.WithAttributes(fields...))
}

func Start(ctx context.Context, name string, fields ...attribute.KeyValue) (context.Context, oteltrace.Span) {
	return otel.Tracer("lunarvow").Start(ctx, name, oteltrace.WithAttributes(fields...))
}

func Fail(s oteltrace.Span, code, detail string) {
	if code == "" {
		return
	}
	if detail == "" {
		detail = code
	}
	s.SetAttributes(attribute.String("error.code", code))
	s.SetStatus(codes.Error, detail)
}

func End(s oteltrace.Span, err error, code string) {
	if err != nil {
		Fail(s, code, "")
	}
	s.End()
}
