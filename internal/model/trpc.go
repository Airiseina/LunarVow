package model

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	oai "github.com/openai/openai-go"
	"github.com/openai/openai-go/option"
	"github.com/openai/openai-go/packages/param"
	tmodel "trpc.group/trpc-go/trpc-agent-go/model"
	topenai "trpc.group/trpc-go/trpc-agent-go/model/openai"

	"lunarvow/internal/qq"
	"lunarvow/internal/trace"
)

type Provider struct{ BaseURL, Key string }

// DiagnosticError keeps errors.As(..., *Failure) and public error codes stable.
type DiagnosticError struct {
	Failure                                 Failure
	HTTPStatus                              int
	UpstreamType, UpstreamMsg, FinishReason string
	ReasoningChars                          int
	Detail                                  string
}

func (d DiagnosticError) Unwrap() error { return d.Failure }
func (d DiagnosticError) Error() string { return d.Failure.Code }

func (d DiagnosticError) wrap(err error) error {
	if !errors.As(err, &d.Failure) {
		return err
	}
	return d
}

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
	attempt := &providerAttempt{ctx: ctx, key: p.Key, messages: messages}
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
		if m.Role == "user" && m.Kind != "context" && m.Speaker != "" && !HasSpeakerPrefix(m.Text, m.Speaker) {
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
		return Result{}, attempt.network(err)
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
		d := DiagnosticError{HTTPStatus: attempt.status, UpstreamType: trace.SafeDiagnostic(out.Error.Type, p.Key, 128),
			UpstreamMsg: trace.SafeDiagnostic(out.Error.Message, p.Key, 300, attempt.inputs()...)}
		if status > 0 {
			d.HTTPStatus = status
		}
		d.Detail = trace.SafeText(fmt.Sprintf("HTTP %d embedded error %s: %s", attempt.status, d.UpstreamType, d.UpstreamMsg), 300)
		return Result{}, d.wrap(classify(ctx, nil, status))
	}
	if out == nil || len(out.Choices) == 0 {
		return Result{}, DiagnosticError{Failure: Failure{Code: "empty_response"}, HTTPStatus: attempt.status, Detail: "response has no choices"}
	}
	choice := out.Choices[0]
	result := Result{Text: choice.Message.Content, HTTPStatus: attempt.status, ReasoningChars: utf8.RuneCountInString(choice.Message.ReasoningContent)}
	if choice.FinishReason != nil {
		result.FinishReason = trace.SafeDiagnostic(*choice.FinishReason, p.Key, 64)
	}
	if u := out.Usage; u != nil && u.TotalTokens > 0 && u.PromptTokens >= 0 && u.CompletionTokens >= 0 {
		result.Usage = &Usage{Input: u.PromptTokens, Output: u.CompletionTokens, Total: u.TotalTokens}
	}
	if strings.TrimSpace(result.Text) == "" {
		result.Text = ""
		reason := "empty response"
		if result.FinishReason == "length" && result.ReasoningChars > 0 {
			reason = "reasoning exhausted output budget"
		}
		if result.FinishReason == "content_filter" {
			reason = "content filtered"
		}
		return result, DiagnosticError{Failure: Failure{Code: "empty_response"}, HTTPStatus: attempt.status,
			FinishReason: result.FinishReason, ReasoningChars: result.ReasoningChars,
			Detail: fmt.Sprintf("%s (finish_reason=%s, reasoning_chars=%d)", reason, result.FinishReason, result.ReasoningChars)}
	}
	return result, nil
}

// The model channel flattens SDK errors to strings. Preserve the HTTP status and
// body-read timeouts for this one request, before the SDK constructs an event.
type providerAttempt struct {
	ctx      context.Context
	err      error
	key      string
	status   int
	messages []Message
}

func (a *providerAttempt) inputs() []string {
	var inputs []string
	for _, m := range a.messages {
		inputs = append(inputs, m.Text, m.OriginalText)
	}
	return inputs
}

func (a *providerAttempt) network(err error) error {
	failure := classify(a.ctx, err, 0)
	var u *url.Error
	if errors.As(err, &u) {
		err = u.Err
	}
	return DiagnosticError{HTTPStatus: a.status, Detail: trace.SafeDiagnostic(err.Error(), a.key, 300)}.wrap(failure)
}

func (a *providerAttempt) observe(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	resp, err := next(req)
	switch {
	case err != nil:
		a.err = a.network(err)
	case resp.StatusCode >= 300:
		kind, message := trace.UpstreamError(resp.Body, a.key, a.inputs()...)
		resp.Body.Close()
		detail := strings.TrimSpace(kind + " " + message)
		if detail == "" {
			detail = http.StatusText(resp.StatusCode)
		}
		a.err = DiagnosticError{HTTPStatus: resp.StatusCode, UpstreamType: kind, UpstreamMsg: message,
			Detail: trace.SafeText(detail, 300)}.wrap(classify(a.ctx, nil, resp.StatusCode))
	default:
		a.status = resp.StatusCode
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
		b.attempt.err = b.attempt.network(err)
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
