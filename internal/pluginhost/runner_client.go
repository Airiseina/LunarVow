package pluginhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"lunarvow/internal/pluginrunner"
	"lunarvow/internal/trace"
)

var ErrRunnerUnavailable = errors.New("插件 Runner 未配置或暂时离线")

type RunnerClient struct {
	BaseURL string
	Token   string
	Client  *http.Client
}

func (r *RunnerClient) Configured() bool { return r != nil && r.BaseURL != "" && r.Token != "" }
func (r *RunnerClient) UpdateCallback(ctx context.Context, id, botURL, token string) error {
	trace.RegisterSecret(token)
	return r.call(ctx, "POST", "runner/v1/plugins/"+url.PathEscape(id)+"/callback", pluginrunner.CallbackRequest{BotBaseURL: botURL, PluginToken: token}, nil)
}
func (r *RunnerClient) call(ctx context.Context, method, path string, in, out any) error {
	if !r.Configured() {
		return ErrRunnerUnavailable
	}
	endpoint, e := pluginURL(r.BaseURL, path)
	if path == "" {
		endpoint = r.BaseURL
	}
	if e != nil {
		return e
	}
	raw, e := json.Marshal(in)
	if e != nil {
		return e
	}
	work, cancel := context.WithTimeout(ctx, 80*time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(work, method, endpoint, bytes.NewReader(raw))
	if e != nil {
		return e
	}
	req.Header.Set("Authorization", "Bearer "+r.Token)
	req.Header.Set("Content-Type", "application/json")
	client := r.Client
	if client == nil {
		client = &http.Client{Timeout: 80 * time.Second}
	}
	res, e := client.Do(req)
	if e != nil {
		return ErrRunnerUnavailable
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return errors.New("Runner 操作失败（HTTP " + strconv.Itoa(res.StatusCode) + "），请查看 Runner 日志")
	}
	if out != nil {
		raw, e = io.ReadAll(io.LimitReader(res.Body, (1<<20)+1))
		if e != nil || len(raw) > 1<<20 || json.Unmarshal(raw, out) != nil {
			return errors.New("Runner 响应无效")
		}
	}
	return nil
}
func (r *RunnerClient) Health(ctx context.Context) (pluginrunner.Health, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var h pluginrunner.Health
	e := r.call(ctx, "GET", "runner/v1/health", nil, &h)
	return h, e
}
func (r *RunnerClient) Endpoint(id string) (string, error) {
	return pluginURL(r.BaseURL, "p/"+url.PathEscape(id))
}
func (r *RunnerClient) Install(ctx context.Context, id string, in pluginrunner.InstallRequest) (pluginrunner.InstallResult, error) {
	var out pluginrunner.InstallResult
	e := r.call(ctx, "POST", "runner/v1/plugins/"+url.PathEscape(id)+"/install", in, &out)
	if e == nil {
		out.EndpointURL, e = r.Endpoint(id)
		trace.RegisterSecret(out.BearerToken)
	}
	return out, e
}
func (r *RunnerClient) Operate(ctx context.Context, id, op string, purge bool) error {
	if !r.Configured() {
		return ErrRunnerUnavailable
	}
	path := "runner/v1/plugins/" + url.PathEscape(id)
	method := "POST"
	switch op {
	case "enable":
		path += "/start"
	case "disable":
		path += "/stop"
	case "delete":
		method = "DELETE"
		endpoint, e := pluginURL(r.BaseURL, path)
		if e != nil {
			return e
		}
		u, _ := url.Parse(endpoint)
		q := u.Query()
		q.Set("purge_data", strconv.FormatBool(purge))
		u.RawQuery = q.Encode()
		// call expects a path and preserves base query, so use a copy for DELETE.
		copy := *r
		copy.BaseURL = u.String()
		return copy.call(ctx, method, "", nil, nil)
	default:
		return errors.New("未知 Runner 操作")
	}
	return r.call(ctx, method, path, nil, nil)
}
func (r *RunnerClient) Logs(ctx context.Context, id string) (pluginrunner.Logs, error) {
	var out pluginrunner.Logs
	e := r.call(ctx, "GET", "runner/v1/plugins/"+url.PathEscape(id)+"/logs", nil, &out)
	return out, e
}
