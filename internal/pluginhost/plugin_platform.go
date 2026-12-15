package pluginhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"lunarvow/internal/store"
	"lunarvow/internal/trace"
)

type PlatformRepository interface {
	ExternalRepository
	Plugin(context.Context, string) (store.ExternalPlugin, error)
	AuthenticatePlugin(context.Context, string) (string, error)
	CreatePlugin(context.Context, store.ExternalManifest, string, []string) (string, error)
	RotatePluginToken(context.Context, string) (string, error)
	UpdateManifest(context.Context, store.ExternalManifest, map[string]any, int64) error
	SavePluginConfig(context.Context, string, map[string]any) (int64, error)
	HeartbeatPlugin(context.Context, string, string, string, *[]string) error
	GrantPluginCapabilities(context.Context, string, []string, string) error
	QueuePluginCommand(context.Context, string, string, json.RawMessage) (int64, error)
	ClaimPluginCommands(context.Context, string) ([]store.PluginCommand, error)
	FinishPluginCommand(context.Context, string, int64, string, string) error
	Commands(context.Context, string) ([]store.PluginCommand, error)
}

func (s *ExternalService) Platform(ctx context.Context) (PlatformRepository, error) {
	repo, err := s.Open(ctx)
	if err != nil {
		return nil, err
	}
	p, ok := repo.(PlatformRepository)
	if !ok {
		return nil, errors.New("插件协议 v2 不可用")
	}
	return p, nil
}

type PluginSync struct {
	GrantedCapabilities []string              `json:"granted_capabilities"`
	PluginID            string                `json:"plugin_id"`
	Enabled             bool                  `json:"enabled"`
	ConfigVersion       int64                 `json:"config_version"`
	ConfigValues        map[string]any        `json:"config_values"`
	PendingCommands     []store.PluginCommand `json:"pending_commands"`
}

func (s *ExternalService) Sync(ctx context.Context, id, status, summary string, claim bool, recentLogs ...*[]string) (PluginSync, error) {
	repo, err := s.Platform(ctx)
	if err != nil {
		return PluginSync{}, err
	}
	p, err := repo.Plugin(ctx, id)
	if err != nil {
		return PluginSync{}, err
	}
	if len([]rune(p.EndpointToken)) >= 4 {
		trace.RegisterSecret(p.EndpointToken)
	}
	registerConfigSecrets(p.ConfigSchema, p.ConfigValues)
	if err = repo.HeartbeatPlugin(ctx, id, status, summary, cleanPluginLogs(recentLogs)); err != nil {
		return PluginSync{}, err
	}
	out := PluginSync{GrantedCapabilities: p.GrantedCapabilities, PluginID: id, Enabled: p.Enabled, ConfigVersion: p.ConfigVersion, ConfigValues: p.ConfigValues, PendingCommands: []store.PluginCommand{}}
	if claim && p.Enabled {
		out.PendingCommands, err = repo.ClaimPluginCommands(ctx, id)
	}
	return out, err
}
func (s *ExternalService) RegisterManifest(ctx context.Context, id string, m store.ExternalManifest) (PluginSync, error) {
	repo, err := s.Platform(ctx)
	if err != nil {
		return PluginSync{}, err
	}
	old, err := repo.Plugin(ctx, id)
	if err != nil {
		return PluginSync{}, err
	}
	if m.PluginID != "" && m.PluginID != id {
		return PluginSync{}, store.InputError("插件 ID 与 Token 不匹配")
	}
	m.PluginID = id
	if err = ValidateExternalManifest(m); err != nil {
		return PluginSync{}, err
	}
	if m.ConfigSchema == nil {
		m.ConfigSchema = map[string]store.PluginField{}
	}
	values := MergePluginDefaults(m.ConfigSchema, old.ConfigValues)
	if err = ValidatePluginConfig(m.ConfigSchema, values); err != nil {
		return PluginSync{}, err
	}
	if err = repo.UpdateManifest(ctx, m, values, old.ConfigVersion); err != nil {
		return PluginSync{}, err
	}
	return s.Sync(ctx, id, "", "", false)
}

type PluginConnect struct {
	store.ExternalManifest
	GrantedCapabilities *[]string `json:"granted_capabilities"`
	BearerToken         string    `json:"bearer_token"`
}

func (s *ExternalService) Connect(ctx context.Context, in PluginConnect, reservedIDs ...string) (string, PluginSync, error) {
	if in.Mode == "" {
		in.Mode = "pull"
	}
	if in.Mode != "pull" && in.Mode != "http" {
		return "", PluginSync{}, store.InputError("模式须为 pull/http")
	}
	if in.Mode == "http" {
		var m store.ExternalManifest
		if err := s.httpPlugin(ctx, in.EndpointURL, in.BearerToken, http.MethodGet, "manifest", nil, &m); err != nil {
			return "", PluginSync{}, err
		}
		if in.PluginID != "" && m.PluginID != in.PluginID {
			return "", PluginSync{}, store.InputError("插件 Manifest ID 与接入 ID 不一致")
		}
		m.Mode, m.EndpointURL = in.Mode, in.EndpointURL
		in.ExternalManifest = m
	}
	if !ValidPluginID(in.PluginID) || strings.TrimSpace(in.Name) == "" {
		return "", PluginSync{}, store.InputError("请填写插件 ID 和名称")
	}
	for _, id := range reservedIDs {
		if in.PluginID == id {
			return "", PluginSync{}, store.ErrPluginBuiltin
		}
	}
	if in.Version == "" {
		in.Version = "pending"
	}
	if err := ValidateExternalManifest(in.ExternalManifest); err != nil {
		return "", PluginSync{}, err
	}
	if err := ValidatePluginConfig(in.ConfigSchema, MergePluginDefaults(in.ConfigSchema, nil)); err != nil {
		return "", PluginSync{}, err
	}
	repo, err := s.Platform(ctx)
	if err != nil {
		return "", PluginSync{}, err
	}
	granted := []string{"push_forward"}
	if in.GrantedCapabilities != nil {
		granted = *in.GrantedCapabilities
	}
	if err = ValidateCapabilities(granted); err != nil {
		return "", PluginSync{}, err
	}
	token, err := repo.CreatePlugin(ctx, in.ExternalManifest, in.BearerToken, granted)
	if err != nil {
		return "", PluginSync{}, err
	}
	trace.RegisterSecret(token)
	if len([]rune(in.BearerToken)) >= 4 {
		trace.RegisterSecret(in.BearerToken)
	}
	if in.Mode == "http" {
		sync, err := s.RegisterManifest(ctx, in.PluginID, in.ExternalManifest)
		if err == nil {
			err = s.SyncControl(ctx, in.PluginID)
		}
		return token, sync, err
	}
	p, err := repo.Plugin(ctx, in.PluginID)
	return token, PluginSync{GrantedCapabilities: p.GrantedCapabilities, PluginID: in.PluginID, Enabled: p.Enabled, ConfigVersion: p.ConfigVersion, ConfigValues: p.ConfigValues}, err
}
func (s *ExternalService) Configure(ctx context.Context, id string, values map[string]any) (int64, error) {
	repo, err := s.Platform(ctx)
	if err != nil {
		return 0, err
	}
	p, err := repo.Plugin(ctx, id)
	if err != nil {
		return 0, err
	}
	values = MergePluginDefaults(p.ConfigSchema, values)
	if fields := ValidatePluginConfigAll(p.ConfigSchema, values); len(fields) > 0 {
		return 0, ConfigErrors(fields)
	}
	version, err := repo.SavePluginConfig(ctx, id, values)
	if err != nil {
		return 0, err
	}
	if p.Mode == "http" {
		err = s.httpPlugin(ctx, p.EndpointURL, p.EndpointToken, http.MethodPut, "config", PluginSync{PluginID: id, Enabled: p.Enabled, ConfigVersion: version, ConfigValues: values, GrantedCapabilities: p.GrantedCapabilities}, nil)
	}
	return version, err
}

// SyncControl runs only after the administrator's short state update commits.
func (s *ExternalService) SyncControl(ctx context.Context, id string) error {
	repo, err := s.Platform(ctx)
	if err != nil {
		return err
	}
	p, err := repo.Plugin(ctx, id)
	if err != nil {
		return err
	}
	if p.Mode != "http" {
		return nil
	}
	return s.httpPlugin(ctx, p.EndpointURL, p.EndpointToken, http.MethodPut, "config", PluginSync{GrantedCapabilities: p.GrantedCapabilities, PluginID: id, Enabled: p.Enabled, ConfigVersion: p.ConfigVersion, ConfigValues: p.ConfigValues}, nil)
}
func (s *ExternalService) PluginAction(ctx context.Context, id, action string, payload json.RawMessage) (int64, error) {
	repo, err := s.Platform(ctx)
	if err != nil {
		return 0, err
	}
	p, err := repo.Plugin(ctx, id)
	if err != nil {
		return 0, err
	}
	if !p.Enabled {
		return 0, store.ErrPluginDisabled
	}
	declared := false
	for _, a := range p.Actions {
		declared = declared || a.ID == action
	}
	if !declared || !ValidPluginID(action) {
		return 0, store.InputError("插件未声明此动作")
	}
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	cid, err := repo.QueuePluginCommand(ctx, id, action, payload)
	if err != nil {
		return 0, err
	}
	if p.Mode == "http" {
		var reply struct {
			State  string `json:"state"`
			Result string `json:"result"`
		}
		callErr := s.httpPlugin(ctx, p.EndpointURL, p.EndpointToken, http.MethodPost, "actions/"+url.PathEscape(action), map[string]any{"command_id": cid, "payload": payload}, &reply)
		state, result := "completed", pluginDiagnostic(reply.Result)
		if callErr != nil {
			state, result = "failed", pluginDiagnostic(callErr.Error())
		}
		if reply.State == "failed" {
			state = "failed"
			if callErr == nil {
				message := result
				if message == "" {
					message = "插件动作执行失败"
				}
				callErr = &PluginHTTPError{Message: message}
			}
		}
		save, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		if err = repo.FinishPluginCommand(save, id, cid, state, result); err != nil {
			return cid, err
		}
		if state == "completed" {
			_ = repo.HeartbeatPlugin(save, id, "动作完成", pullText(result, 120), nil)
		}
		return cid, callErr
	}
	return cid, nil
}
func pluginURL(base, path string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return "", store.InputError("插件地址须为无内嵌凭据的 HTTP(S) URL")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/" + path
	return u.String(), nil
}
func (s *ExternalService) httpPlugin(ctx context.Context, base, token, method, path string, input, output any) error {
	endpoint, err := pluginURL(base, path)
	if err != nil {
		return err
	}
	var body []byte
	if input != nil {
		body, err = json.Marshal(input)
		if err != nil {
			return err
		}
	}
	timeout := 20 * time.Second
	if path == "pull" || strings.HasPrefix(path, "actions/") {
		timeout = 5 * time.Minute
	}
	if strings.HasPrefix(path, "chat-tools/") {
		timeout = 180 * time.Second
	}
	work, stop := context.WithTimeout(ctx, timeout)
	defer stop()
	req, err := http.NewRequestWithContext(work, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return store.InputError("插件地址无效")
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := s.HTTPClient
	if client == nil {
		client = &http.Client{}
	}
	if token != "" {
		trace.RegisterSecret(token)
	}
	if strings.HasPrefix(path, "chat-tools/") || strings.HasPrefix(path, "actions/") || path == "pull" {
		// Retain the configured transport but let this call's context own its deadline.
		copyClient := *client
		copyClient.Timeout = 0
		client = &copyClient
	}
	response, err := client.Do(req)
	if err != nil {
		return pluginNetworkError(work, err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		raw, e := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		if e != nil {
			return pluginNetworkError(work, e)
		}
		message := "插件服务返回 HTTP " + strconv.Itoa(response.StatusCode)
		detail := ""
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) == nil {
			for _, key := range []string{"error", "message", "result"} {
				var value string
				if json.Unmarshal(fields[key], &value) != nil {
					var nested struct {
						Message string `json:"message"`
					}
					_ = json.Unmarshal(fields[key], &nested)
					value = nested.Message
				}
				if strings.TrimSpace(value) != "" {
					detail = pluginDiagnostic(value)
					break
				}
			}
		} else if trimmed := strings.TrimSpace(string(raw)); trimmed != "" && !strings.HasPrefix(trimmed, "<") {
			detail = pluginDiagnostic(trimmed)
		}
		if detail != "" {
			message += "：" + detail
		}
		return &PluginHTTPError{Message: message}
	}
	if output != nil {
		raw, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
		if err != nil {
			return pluginNetworkError(work, err)
		}
		if len(raw) > 1<<20 || json.Unmarshal(raw, output) != nil {
			return &PluginHTTPError{Message: "插件响应不是有效 JSON 或超过 1 MiB"}
		}
	}
	return nil
}

func ValidateCapabilities(caps []string) error {
	for _, v := range caps {
		switch v {
		case "push_forward", "life_feed", "profile_write", "chat_tool", "pull_read", "llm_digest":
		default:
			return store.InputError("未知能力：" + v)
		}
	}
	return nil
}
func cleanPluginLogs(input []*[]string) *[]string {
	if len(input) == 0 || input[0] == nil {
		return nil
	}
	lines := *input[0]
	if len(lines) > 15 {
		lines = lines[len(lines)-15:]
	}
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		r := []rune(trace.Redact(line))
		if len(r) > 300 {
			r = r[:300]
		}
		out = append(out, string(r))
	}
	return &out
}

func registerConfigSecrets(schema map[string]store.PluginField, values map[string]any) {
	for key, f := range schema {
		v := values[key]
		if f.Type == "secret" {
			if text, ok := v.(string); ok && len([]rune(text)) >= 4 {
				trace.RegisterSecret(text)
			}
		}
		if m, ok := v.(map[string]any); ok {
			registerConfigSecrets(f.Items, m)
		}
		if items, ok := v.([]any); ok {
			for _, item := range items {
				if m, ok := item.(map[string]any); ok {
					registerConfigSecrets(f.Items, m)
				} else if f.ItemType == "secret" {
					if text, ok := item.(string); ok && len([]rune(text)) >= 4 {
						trace.RegisterSecret(text)
					}
				}
			}
		}
	}
}

type PluginHTTPError struct {
	Message string
	Cause   error
}

func (e *PluginHTTPError) Error() string { return e.Message }
func (e *PluginHTTPError) Unwrap() error { return e.Cause }
func pluginNetworkError(ctx context.Context, cause error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || os.IsTimeout(cause) {
		return &PluginHTTPError{Message: "插件响应超时", Cause: cause}
	}
	return &PluginHTTPError{Message: "无法连接插件服务", Cause: cause}
}

var pluginCookieHeader = regexp.MustCompile(`(?i)(\b(?:cookie|set-cookie|authorization)\s*[:=]\s*)[^\r\n]+`)
var pluginCredentialValue = regexp.MustCompile(`(?i)(\b(?:cookie|set-cookie|authorization|api_key|access_token|token|password|secret)\s*[:=]\s*)(?:"[^"]*"|'[^']*'|[^\s,;]+)`)

func pluginDiagnostic(text string) string {
	text = trace.Redact(text)
	text = pluginCookieHeader.ReplaceAllString(text, "${1}[凭据已隐藏]")
	text = pluginCredentialValue.ReplaceAllString(text, "${1}[凭据已隐藏]")
	return pullText(text, 300)
}
