// Package retriever provides bounded hybrid recall after the caller has established the audience.
package retriever

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	oteltrace "go.opentelemetry.io/otel/trace"
	"lunarvow/internal/trace"
)

type Encoder interface {
	Space() string
	Embed(context.Context, []string) ([][]float32, error)
}
type Reranker interface {
	Rank(context.Context, string, []string, int) ([]int, error)
}
type Endpoint struct {
	URL   string `json:"url"`
	Model string `json:"model"`
}
type Remote struct {
	Endpoint
	Provider string
	Client   *http.Client
	Key      string
	Audit    func(context.Context, string, time.Time, error)
}

var ErrProvider = errors.New("模型返回的向量或重排数据格式无效")

type ProviderError struct {
	Status int
	Reason string
}

func (e ProviderError) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("HTTP %d：%s", e.Status, e.Reason)
	}
	return e.Reason
}
func (e ProviderError) Unwrap() error { return ErrProvider }

func (r Remote) start(ctx context.Context, op, role string, items int) (context.Context, oteltrace.Span) {
	return otel.Tracer("lunarvow/retriever").Start(ctx, op, oteltrace.WithAttributes(
		attribute.String("operation", op), attribute.String("role", role), attribute.String("provider", r.Provider),
		attribute.String("model", r.Model), attribute.Int("items", items)))
}

func (r Remote) observe(ctx context.Context, role string, count int, dim *int, started time.Time, err *error) {
	span := oteltrace.SpanFromContext(ctx)
	name := "向量模型"
	if role == "reranker" {
		name = "重排模型"
	}
	args := []any{"model", r.Model, "items", count, "duration_ms", time.Since(started).Milliseconds()}
	if *err != nil {
		status := 0
		code := "invalid_retrieval_response"
		var failure ProviderError
		if errors.As(*err, &failure) {
			status = failure.Status
			code = "retrieval_provider_error"
			span.SetAttributes(attribute.Int("http.status_code", status), attribute.String("upstream.error_message", failure.Reason))
		}
		span.SetAttributes(attribute.String("error.code", code))
		span.SetStatus(codes.Error, trace.SafeText((*err).Error(), 300))
		slog.WarnContext(ctx, name+"调用失败", append(args, "status", status, "reason", (*err).Error())...)
	} else {
		if dim != nil {
			span.SetAttributes(attribute.Int("dim", *dim))
			args = append(args, "dim", *dim)
		}
		slog.InfoContext(ctx, name+"调用完成", args...)
	}
	if r.Audit != nil {
		r.Audit(ctx, role, started, *err)
	}
}

func (r Remote) Space() string {
	sum := sha256.Sum256([]byte(r.URL + "\n" + r.Model))
	return hex.EncodeToString(sum[:])
}
func (r Remote) post(ctx context.Context, body, out any, inputs []string) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.URL, bytes.NewReader(b))
	if err != nil {
		return ProviderError{Reason: "模型接口地址无效"}
	}
	req.Header.Set("Content-Type", "application/json")
	if r.Key != "" {
		req.Header.Set("Authorization", "Bearer "+r.Key)
	}
	resp, err := r.Client.Do(req)
	if err != nil {
		var timeout net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
			return ProviderError{Reason: "请求超时"}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ProviderError{Reason: "无法连接服务，请检查地址和网络"}
	}
	defer resp.Body.Close()
	oteltrace.SpanFromContext(ctx).SetAttributes(attribute.Int("http.status_code", resp.StatusCode))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		kind, reason := trace.UpstreamError(resp.Body, r.Key, inputs...)
		if kind != "" {
			oteltrace.SpanFromContext(ctx).SetAttributes(attribute.String("upstream.error_type", kind))
		}
		if reason == "" {
			reason = kind
		}
		if reason == "" {
			reason = "服务返回错误状态"
		}
		return ProviderError{Status: resp.StatusCode, Reason: reason}
	}
	const limit = 4 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		if ctx.Err() != nil {
			return ProviderError{Reason: "读取响应超时或已取消"}
		}
		return ProviderError{Status: resp.StatusCode, Reason: "读取模型响应失败"}
	}
	if len(data) > limit || json.Unmarshal(data, out) != nil {
		return ProviderError{Status: resp.StatusCode, Reason: "模型响应不是有效 JSON 或超出大小限制"}
	}
	return nil
}
func (r Remote) Embed(ctx context.Context, texts []string) (out [][]float32, err error) {
	ctx, span := r.start(ctx, "retrieval.embed", "embedding", len(texts))
	defer span.End()
	started, dim := time.Now(), 0
	slog.InfoContext(ctx, "向量模型调用开始", "model", r.Model, "items", len(texts))
	defer r.observe(ctx, "embedding", len(texts), &dim, started, &err)
	if len(texts) == 0 || len(texts) > 32 {
		return nil, ErrProvider
	}
	var reply struct {
		Data []struct {
			Index     *int
			Embedding []float32
		}
	}
	err = r.post(ctx, map[string]any{"model": r.Model, "input": texts}, &reply, texts)
	if err != nil {
		return nil, err
	}
	if len(reply.Data) != len(texts) {
		return nil, ErrProvider
	}
	out = make([][]float32, len(texts))
	dim = len(reply.Data[0].Embedding)
	for _, item := range reply.Data {
		if item.Index == nil || *item.Index < 0 || *item.Index >= len(out) || out[*item.Index] != nil || len(item.Embedding) != dim || !ValidVector(item.Embedding) {
			return nil, ErrProvider
		}
		out[*item.Index] = item.Embedding
	}
	return out, nil
}
func ValidVector(v []float32) bool {
	if len(v) == 0 || len(v) > 4096 {
		return false
	}
	var n float64
	for _, x := range v {
		a := float64(x)
		n += a * a
	}
	return n > 0 && !math.IsNaN(n) && !math.IsInf(n, 0)
}
func (r Remote) Rank(ctx context.Context, query string, docs []string, k int) (out []int, err error) {
	ctx, span := r.start(ctx, "retrieval.rerank", "reranker", len(docs))
	defer span.End()
	started := time.Now()
	slog.InfoContext(ctx, "重排模型调用开始", "model", r.Model, "items", len(docs))
	defer r.observe(ctx, "reranker", len(docs), nil, started, &err)
	if k < 1 || k > len(docs) || len(docs) > 32 {
		return nil, ErrProvider
	}
	var reply struct {
		Results []struct {
			Index          *int
			RelevanceScore *float64 `json:"relevance_score"`
		}
	}
	err = r.post(ctx, map[string]any{"model": r.Model, "query": query, "documents": docs, "top_n": k}, &reply, append([]string{query}, docs...))
	if err != nil {
		return nil, err
	}
	if len(reply.Results) != k {
		return nil, ErrProvider
	}
	seen := make(map[int]bool, k)
	out = make([]int, 0, k)
	for _, v := range reply.Results {
		if v.Index == nil || *v.Index < 0 || *v.Index >= len(docs) || seen[*v.Index] {
			return nil, ErrProvider
		}
		seen[*v.Index] = true
		if v.RelevanceScore != nil && *v.RelevanceScore < .20 {
			continue
		}
		out = append(out, *v.Index)
	}
	return out, nil
}
