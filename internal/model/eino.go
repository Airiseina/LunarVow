package model

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"

	eino "github.com/cloudwego/eino-ext/components/model/openai"
	"github.com/cloudwego/eino/schema"
	api "github.com/meguminnnnnnnnn/go-openai"
	"lunarvow/internal/qq"
)

type Provider struct{ BaseURL, Key string }
type Eino struct {
	Client    *http.Client
	Providers map[string]Provider
}

func ValidProvider(p Provider) bool {
	u, err := url.Parse(p.BaseURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(p.BaseURL, "#") {
		return false
	}
	return p.Key != "" && len(p.Key) <= 4096 && strings.IndexFunc(p.Key, func(r rune) bool { return r <= 32 || r >= 127 }) < 0
}
func (a Eino) Generate(ctx context.Context, t Target, messages []Message, maxTokens int) (Result, error) {
	if t.Provider == "mock" {
		return Result{Text: qq.FixedReply}, nil
	}
	p, ok := a.Providers[t.Provider]
	if !ok {
		return Result{}, Failure{Code: "provider_unavailable"}
	}
	cm, err := eino.NewChatModel(ctx, &eino.ChatModelConfig{APIKey: p.Key, BaseURL: strings.TrimRight(p.BaseURL, "/"), Model: t.Model, MaxTokens: &maxTokens, HTTPClient: a.Client})
	if err != nil {
		return Result{}, Failure{Code: "provider_config"}
	}
	input := make([]*schema.Message, 0, len(messages))
	for _, m := range messages {
		input = append(input, &schema.Message{Role: schema.RoleType(m.Role), Content: m.Text})
	}
	out, err := cm.Generate(ctx, input)
	if err != nil {
		return Result{}, classify(ctx, err)
	}
	if out == nil {
		return Result{}, Failure{Code: "empty_response"}
	}
	result := Result{Text: out.Content}
	if out.ResponseMeta != nil && out.ResponseMeta.Usage != nil {
		u := out.ResponseMeta.Usage
		// Some compatible APIs omit usage; the SDK decodes missing counts as zero.
		if u.TotalTokens > 0 && u.PromptTokens >= 0 && u.CompletionTokens >= 0 {
			result.Usage = &Usage{u.PromptTokens, u.CompletionTokens, u.TotalTokens}
		}
	}
	return result, nil
}
func classify(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var a *eino.APIError
	var r *api.RequestError
	code := 0
	if errors.As(err, &a) {
		code = a.HTTPStatusCode
	} else if errors.As(err, &r) {
		code = r.HTTPStatusCode
	}
	switch {
	case code == 401 || code == 403:
		return Failure{Code: "provider_auth"}
	case code == 429:
		return Failure{Code: "rate_limited", Retry: true}
	case code >= 500:
		return Failure{Code: "provider_unavailable", Retry: true}
	case code >= 300:
		return Failure{Code: "provider_request"}
	}
	var n net.Error
	if errors.As(err, &n) && n.Timeout() {
		return Failure{Code: "timeout"}
	}
	return Failure{Code: "provider_error"}
}
