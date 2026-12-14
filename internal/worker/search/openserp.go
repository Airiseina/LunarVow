package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
	"html"
	"io"
	"lunarvow/internal/telemetry"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"lunarvow/internal/task"
)

type OpenSERP struct {
	Client  *http.Client
	BaseURL string
	Engines string
}

func searchURL(base, suffix string) (*url.URL, error) {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return nil, errors.New("搜索源地址无效")
	}
	if !strings.HasSuffix(strings.TrimRight(u.Path, "/"), suffix) {
		u.Path = strings.TrimRight(u.Path, "/") + suffix
	}
	return u, nil
}
func httpClient(c *http.Client) *http.Client {
	if c != nil {
		return c
	}
	return http.DefaultClient
}

// Transport errors may contain a proxy URL/query token; expose only useful categories.
func requestError(ctx context.Context, source string, err error) error {
	var n net.Error
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.As(err, &n) && n.Timeout():
		return fmt.Errorf("%s 查询超时", source)
	case errors.Is(ctx.Err(), context.Canceled):
		return context.Canceled
	default:
		return fmt.Errorf("%s 网络连接失败（请检查地址、代理与 DNS）", source)
	}
}
func statusError(source string, status int) error {
	return fmt.Errorf("%s 返回 HTTP %d", source, status)
}

func (o OpenSERP) Search(ctx context.Context, query string) (result []task.Hit, searchErr error) {
	ctx, span := telemetry.Start(ctx, "search.openserp")
	defer func() {
		span.SetAttributes(attribute.Int("hits", len(result)))
		if searchErr != nil {
			telemetry.Fail(span, "openserp_failed", searchErr.Error())
		}
		span.End()
	}()
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	u, err := searchURL(o.BaseURL, "/mega/search")
	if err != nil {
		return nil, err
	}
	engines := o.Engines
	if strings.TrimSpace(engines) == "" {
		engines = "bing,baidu,duckduckgo"
	}
	params := u.Query()
	span.SetAttributes(attribute.String("engines", engines))
	params.Set("text", query)
	params.Set("engines", engines)
	params.Set("limit", "5")
	params.Set("extract", "0")
	u.RawQuery = params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("OpenSERP 请求无效")
	}
	req.Header.Set("Accept", "application/json")
	res, err := httpClient(o.Client).Do(req)
	if err != nil {
		return nil, requestError(ctx, "OpenSERP", err)
	}
	defer res.Body.Close()
	span.SetAttributes(attribute.Int("http.status_code", res.StatusCode))
	if res.StatusCode != http.StatusOK {
		return nil, statusError("OpenSERP", res.StatusCode)
	}
	const limit = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, requestError(ctx, "OpenSERP", err)
	}
	if len(raw) > limit {
		return nil, errors.New("OpenSERP 响应过大")
	}
	type row struct{ Title, URL, Description, Snippet, Engine string }
	var rows []row
	if json.Unmarshal(raw, &rows) != nil {
		var envelope struct {
			Results []row `json:"results"`
			Data    []row `json:"data"`
		}
		if json.Unmarshal(raw, &envelope) != nil || envelope.Results == nil && envelope.Data == nil {
			return nil, errors.New("OpenSERP 响应格式无效")
		}
		rows = envelope.Results
		if rows == nil {
			rows = envelope.Data
		}
	}
	var hits []task.Hit
	for _, r := range rows {
		if len(hits) == 5 {
			break
		}
		if r.Description == "" {
			r.Description = r.Snippet
		}
		engine := "openserp"
		if r.Engine != "" {
			engine += "/" + task.Text(r.Engine)
		}
		hits = append(hits, task.Hit{Title: html.UnescapeString(r.Title), URL: r.URL, Snippet: html.UnescapeString(r.Description), Engine: engine})
	}
	return hits, nil
}
