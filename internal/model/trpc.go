package model

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	oai "github.com/openai/openai-go"
	"github.com/openai/openai-go/option"
	"github.com/openai/openai-go/packages/param"
	tmodel "trpc.group/trpc-go/trpc-agent-go/model"
	topenai "trpc.group/trpc-go/trpc-agent-go/model/openai"

	"lunarvow/internal/qq"
)

type Provider struct{ BaseURL, Key string }

type TRPC struct {
	Client    *http.Client
	Providers map[string]Provider
	Source    ProviderSource
}

func ValidProvider(p Provider) bool {
	u, err := url.Parse(p.BaseURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
		return false
	}
	return p.Key != "" && len(p.Key) <= 4096 && strings.IndexFunc(p.Key, func(r rune) bool { return r <= 32 || r >= 127 }) < 0
}

func (a TRPC) Generate(ctx context.Context, t Target, messages []Message, maxTokens int) (Result, error) {
	return a.GenerateWithOptions(ctx, t, messages, maxTokens, Sampling{})
}

func (a TRPC) GenerateWithOptions(ctx context.Context, t Target, messages []Message, maxTokens int, sampling Sampling) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if t.Provider == "mock" {
		return Result{Text: qq.FixedReply}, nil
	}
	p, ok := a.Providers[t.Provider]
	if a.Source != nil {
		var err error
		p, err = a.Source.Resolve(ctx, t.Provider)
		ok = err == nil
	}
	if !ok {
		return Result{}, Failure{Code: "provider_unavailable"}
	}
	if p.Key == "" {
		return Result{}, Failure{Code: "provider_config"}
	}
	baseURL := p.BaseURL
	if baseURL == "" {
		// Match the default endpoint of existing openai_compatible configurations.
		baseURL = "https://api.openai.com/v1"
	}
	endpoint, err := url.Parse(baseURL)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") {
		return Result{}, Failure{Code: "provider_config"}
	}
	query := endpoint.Query()
	endpoint.RawQuery = ""
	endpoint.Fragment = ""
	endpoint.Path = strings.TrimRight(endpoint.Path, "/") + "/"
	baseURL = endpoint.String()
	client := a.Client
	if client == nil {
		client = http.DefaultClient
	}
	attempt := &providerAttempt{ctx: ctx}
	cm := topenai.New(t.Model,
		topenai.WithAPIKey(p.Key),
		topenai.WithBaseURL(baseURL),
		topenai.WithVariant(topenai.VariantOpenAI),
		topenai.WithOptimizeForCache(false),
		topenai.WithOpenAIOptions(option.WithHTTPClient(client), option.WithMaxRetries(0), option.WithMiddleware(attempt.observe)),
		topenai.WithChatRequestCallback(func(_ context.Context, req *oai.ChatCompletionNewParams) {
			// Existing compatible endpoints expect their output budget in max_tokens.
			req.MaxTokens = req.MaxCompletionTokens
			req.MaxCompletionTokens = param.Opt[int64]{}
		}),
		topenai.WithOpenAIOptions(option.WithMiddleware(func(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
			values := req.URL.Query()
			for key, items := range query {
				values[key] = items
			}
			req.URL.RawQuery = values.Encode()
			return next(req)
		})),
	)
	input := make([]tmodel.Message, 0, len(messages))
	for _, m := range messages {
		if m.Role == "user" && m.Kind != "context" && m.Speaker != "" && !strings.HasPrefix(m.Text, "["+qq.CleanName(m.Speaker)+"]: ") {
			m.Text = "[" + qq.CleanName(m.Speaker) + "]: " + m.Text
		}
		message := tmodel.Message{Role: tmodel.Role(m.Role), Content: m.Text}
		if m.ImageData != "" || len(m.Images) > 0 {
			message.Content = ""
			message.ContentParts = []tmodel.ContentPart{{Type: tmodel.ContentTypeText, Text: &m.Text}}
			if m.ImageData != "" {
				message.AddImageURL(m.ImageData, "")
			}
			for _, data := range m.Images {
				message.AddImageURL(data, "")
			}
		}
		input = append(input, message)
	}
	responses, err := cm.GenerateContent(ctx, &tmodel.Request{
		Messages:         input,
		GenerationConfig: tmodel.GenerationConfig{MaxTokens: &maxTokens, Stream: false, Temperature: sampling.Temperature, PresencePenalty: sampling.PresencePenalty, FrequencyPenalty: sampling.FrequencyPenalty},
	})
	if err != nil {
		return Result{}, classify(ctx, err, 0)
	}
	var out *tmodel.Response
	for response := range responses {
		if response != nil {
			out = response
		}
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if attempt.err != nil {
		return Result{}, attempt.err
	}
	if out != nil && out.Error != nil {
		var status int
		if out.Error.Code != nil {
			status, _ = strconv.Atoi(*out.Error.Code)
		}
		return Result{}, classify(ctx, nil, status)
	}
	if out == nil || len(out.Choices) == 0 {
		return Result{}, Failure{Code: "empty_response"}
	}
	result := Result{Text: out.Choices[0].Message.Content}
	if u := out.Usage; u != nil && u.TotalTokens > 0 && u.PromptTokens >= 0 && u.CompletionTokens >= 0 {
		result.Usage = &Usage{Input: u.PromptTokens, Output: u.CompletionTokens, Total: u.TotalTokens}
	}
	if strings.TrimSpace(result.Text) == "" {
		return Result{Usage: result.Usage}, Failure{Code: "empty_response"}
	}
	return result, nil
}

// The model channel flattens SDK errors to strings. Preserve the HTTP status and
// body-read timeouts for this one request, before the SDK constructs an event.
type providerAttempt struct {
	ctx context.Context
	err error
}

func (a *providerAttempt) observe(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	resp, err := next(req)
	switch {
	case err != nil:
		a.err = classify(a.ctx, err, 0)
	case resp.StatusCode >= 300:
		resp.Body.Close()
		a.err = classify(a.ctx, nil, resp.StatusCode)
	default:
		resp.Body = providerBody{ReadCloser: resp.Body, attempt: a}
		return resp, nil
	}
	return nil, a.err
}

type providerBody struct {
	io.ReadCloser
	attempt *providerAttempt
}

func (b providerBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF {
		b.attempt.err = classify(b.attempt.ctx, err, 0)
		return n, b.attempt.err
	}
	return n, err
}

func classify(ctx context.Context, err error, code int) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var a *oai.Error
	if errors.As(err, &a) {
		code = a.StatusCode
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
