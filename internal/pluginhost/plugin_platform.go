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
	"strings"
	"time"

	"lunarvow/internal/store"
	"lunarvow/internal/trace"
)

type PlatformRepository interface {
	ExternalRepository
	Plugin(context.Context, string) (store.ExternalPlugin, error)
	AuthenticatePlugin(context.Context, string) (string, error)
	CreatePlugin(context.Context, store.ExternalManifest, string) (string, error)
	RotatePluginToken(context.Context, string) (string, error)
	UpdateManifest(context.Context, store.ExternalManifest, map[string]any, int64) error
	SavePluginConfig(context.Context, string, map[string]any) (int64, error)
	HeartbeatPlugin(context.Context, string, string, string) error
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
	PluginID        string                `json:"plugin_id"`
	Enabled         bool                  `json:"enabled"`
	ConfigVersion   int64                 `json:"config_version"`
	ConfigValues    map[string]any        `json:"config_values"`
	PendingCommands []store.PluginCommand `json:"pending_commands"`
}

func (s *ExternalService) Sync(ctx context.Context, id, status, summary string, claim bool) (PluginSync, error) {
	repo, err := s.Platform(ctx)
	if err != nil {
		return PluginSync{}, err
	}
	if err = repo.HeartbeatPlugin(ctx, id, status, summary); err != nil {
		return PluginSync{}, err
	}
	p, err := repo.Plugin(ctx, id)
	if err != nil {
		return PluginSync{}, err
	}
	out := PluginSync{PluginID: id, Enabled: p.Enabled, ConfigVersion: p.ConfigVersion, ConfigValues: p.ConfigValues, PendingCommands: []store.PluginCommand{}}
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
	BearerToken string `json:"bearer_token"`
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
	token, err := repo.CreatePlugin(ctx, in.ExternalManifest, in.BearerToken)
	if err != nil {
		return "", PluginSync{}, err
	}
	trace.RegisterSecret(token)
	trace.RegisterSecret(in.BearerToken)
	if in.Mode == "http" {
		sync, err := s.RegisterManifest(ctx, in.PluginID, in.ExternalManifest)
		return token, sync, err
	}
	p, err := repo.Plugin(ctx, in.PluginID)
	return token, PluginSync{PluginID: in.PluginID, Enabled: p.Enabled, ConfigVersion: p.ConfigVersion, ConfigValues: p.ConfigValues}, err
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
	if err = ValidatePluginConfig(p.ConfigSchema, values); err != nil {
		return 0, err
	}
	version, err := repo.SavePluginConfig(ctx, id, values)
	if err != nil {
		return 0, err
	}
	if p.Mode == "http" {
		err = s.httpPlugin(ctx, p.EndpointURL, p.EndpointToken, http.MethodPut, "config", map[string]any{"enabled": p.Enabled, "config_version": version, "config_values": values}, nil)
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
	return s.httpPlugin(ctx, p.EndpointURL, p.EndpointToken, http.MethodPut, "config", PluginSync{PluginID: id, Enabled: p.Enabled, ConfigVersion: p.ConfigVersion, ConfigValues: p.ConfigValues}, nil)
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
		state, result := "completed", reply.Result
		if callErr != nil {
			state, result = "failed", "HTTP 插件调用失败"
		}
		if reply.State == "failed" {
			state = "failed"
		}
		save, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		if err = repo.FinishPluginCommand(save, id, cid, state, result); err != nil {
			return cid, err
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
	work, stop := context.WithTimeout(ctx, 15*time.Second)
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
		client = &http.Client{Timeout: 15 * time.Second}
	}
	response, err := client.Do(req)
	if err != nil {
		return errors.New("无法连接插件服务")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return errors.New("插件服务返回 HTTP " + strconv.Itoa(response.StatusCode))
	}
	if output != nil {
		raw, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
		if err != nil || len(raw) > 1<<20 || json.Unmarshal(raw, output) != nil {
			return errors.New("插件响应不是有效 JSON 或超过 1 MiB")
		}
	}
	return nil
}
