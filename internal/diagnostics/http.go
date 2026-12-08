// Package diagnostics implements the read-only A1 dependency checks.
package diagnostics

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"lunarvow/internal/app"
)

func NewClient() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	return &http.Client{
		Transport:     t,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func NewProxyClient(proxyURL string) (*http.Client, error) {
	u, err := url.Parse(strings.TrimSpace(proxyURL))
	if err != nil || u.Hostname() == "" || u.Fragment != "" {
		return nil, errors.New("invalid proxy url")
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, errors.New("unsupported proxy scheme")
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = http.ProxyURL(u)
	return &http.Client{
		Transport:     t,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

func QQ(client *http.Client, url, token string) app.Probe {
	if url == "" {
		return fixed("disabled")
	}
	return func(ctx context.Context) app.Check {
		var result struct {
			Status  string
			Retcode *int
			Data    struct {
				Online *bool
				Good   *bool
			}
		}
		if code := fetch(ctx, client, url, token, &result); code != "" {
			return unavailable(code)
		}
		if result.Status != "ok" || result.Retcode == nil || *result.Retcode != 0 || result.Data.Online == nil {
			return unavailable("invalid_onebot_status")
		}
		if !*result.Data.Online {
			return app.Check{State: "offline", Code: "onebot_reports_offline"}
		}
		if result.Data.Good != nil && !*result.Data.Good {
			return unavailable("onebot_reports_degraded")
		}
		return app.Check{State: "online"}
	}
}

func Model(client *http.Client, mode, url, token, id string) app.Probe {
	if mode != "openai_compatible" {
		return fixed(mode)
	}
	return func(ctx context.Context) app.Check {
		var result struct {
			Data []struct{ ID string }
		}
		if code := fetch(ctx, client, url, token, &result); code != "" {
			return unavailable(code)
		}
		if result.Data == nil {
			return unavailable("invalid_model_list")
		}
		for _, item := range result.Data {
			if item.ID == id {
				return app.Check{State: "listed"}
			}
		}
		return unavailable("model_not_listed")
	}
}

func fixed(state string) app.Probe {
	return func(context.Context) app.Check { return app.Check{State: state} }
}

func unavailable(code string) app.Check { return app.Check{State: "unavailable", Code: code} }

func fetch(ctx context.Context, client *http.Client, url, token string, dst any) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "invalid_endpoint"
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "probe_timeout"
		}
		return "endpoint_unreachable"
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return "authentication_failed"
	case http.StatusTooManyRequests:
		return "rate_limited"
	default:
		return "unexpected_http_status"
	}
	const maxBody = 1 << 20
	b, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil || len(b) > maxBody || json.Unmarshal(b, dst) != nil {
		return "invalid_response"
	}
	return ""
}
