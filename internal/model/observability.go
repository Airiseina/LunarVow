package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	oteltrace "go.opentelemetry.io/otel/trace"

	"lunarvow/internal/jsonobject"
	"lunarvow/internal/telemetry"
	"lunarvow/internal/trace"
)

func modelFields(c Call) []attribute.KeyValue {
	return []attribute.KeyValue{
		attribute.String("operation", c.Operation), attribute.String("provider", c.Target.Provider),
		attribute.String("model", c.Target.Model), attribute.String("role", c.Role),
	}
}

func startCall(ctx context.Context, c Call, in []Message, maxTokens int, timeout time.Duration) (context.Context, oteltrace.Span) {
	chars, images := 0, 0
	for _, m := range in {
		chars += utf8.RuneCountInString(m.Text)
		images += len(m.Images)
		if m.ImageData != "" {
			images++
		}
	}
	return telemetry.Start(ctx, "llm.call", append(modelFields(c),
		attribute.String("purpose", c.Purpose), attribute.String("lane", c.Lane),
		attribute.Int("max_tokens", maxTokens), attribute.Int64("timeout_ms", timeout.Milliseconds()),
		attribute.Int("message_count", len(in)), attribute.Int("prompt_chars", chars), attribute.Int("image_count", images),
		attribute.String("turn_id", c.TurnID), attribute.String("event_id", c.EventID))...)
}

// Never include the invalid model output or a decoder's input fragment.
func parseReason(err error) string {
	if reason := jsonobject.Reason(err); reason != "" {
		return reason
	}
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		return fmt.Sprintf("invalid JSON at byte %d", syntax.Offset)
	}
	var mismatch *json.UnmarshalTypeError
	if errors.As(err, &mismatch) {
		return fmt.Sprintf("unexpected type at byte %d", mismatch.Offset)
	}
	return "invalid response schema"
}

func observeAttempt(s oteltrace.Span, res Result, err error, parse string) CallOutcome {
	out := CallOutcome{Code: Code(err), Usage: res.Usage, HTTPStatus: res.HTTPStatus}
	var d DiagnosticError
	if errors.As(err, &d) {
		out.HTTPStatus = d.HTTPStatus
		out.ErrorDetail = trace.SafeText(d.Detail, 300)
		if out.ErrorDetail == "" {
			out.ErrorDetail = trace.SafeText(d.UpstreamMsg, 300)
		}
		if d.FinishReason != "" {
			res.FinishReason = d.FinishReason
		}
		if d.ReasoningChars > 0 {
			res.ReasoningChars = d.ReasoningChars
		}
		s.SetAttributes(attribute.String("upstream.error_type", d.UpstreamType), attribute.String("upstream.error_message", d.UpstreamMsg))
	}
	if parse != "" {
		if out.Code == "unavailable" {
			out.Code = "invalid_response"
		}
		out.ErrorDetail = trace.SafeText(parse, 300)
		s.SetAttributes(attribute.String("parse.error_reason", out.ErrorDetail))
	}
	if u := res.Usage; u != nil {
		s.SetAttributes(attribute.Int("input_tokens", u.Input), attribute.Int("output_tokens", u.Output), attribute.Int("total_tokens", u.Total))
	}
	s.SetAttributes(attribute.String("finish_reason", res.FinishReason), attribute.Int("reasoning_chars", res.ReasoningChars), attribute.Int("output_chars", utf8.RuneCountInString(res.Text)))
	if out.HTTPStatus != 0 {
		s.SetAttributes(attribute.Int("http.status_code", out.HTTPStatus))
	}
	if err != nil {
		if out.ErrorDetail == "" {
			out.ErrorDetail = out.Code
		}
		s.SetAttributes(attribute.String("error.detail", out.ErrorDetail))
		telemetry.Fail(s, out.Code, out.ErrorDetail)
	}
	return out
}
