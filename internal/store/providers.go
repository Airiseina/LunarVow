package store

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"lunarvow/internal/memory/retriever"
	"lunarvow/internal/model"
	"lunarvow/internal/trace"
)

type Providers struct {
	Pool     *pgxpool.Pool
	Defaults map[string]model.Provider
	Fallback model.Bindings
}
type ProviderView struct {
	Name      string `json:"name"`
	BaseURL   string `json:"base_url"`
	Enabled   bool   `json:"enabled"`
	HasKey    bool   `json:"has_key"`
	MaskedKey string `json:"masked_key"`
	Builtin   bool   `json:"builtin"`
}

func (p Providers) Resolve(ctx context.Context, name string) (model.Provider, error) {
	var value model.Provider
	var enabled bool
	err := p.Pool.QueryRow(ctx, `SELECT base_url,api_key,enabled FROM model_providers WHERE name=$1`, name).Scan(&value.BaseURL, &value.Key, &enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		if value, ok := p.Defaults[name]; ok {
			trace.RegisterSecret(value.Key)
			return value, nil
		}
	}
	if err != nil || !enabled {
		return model.Provider{}, model.Failure{Code: "provider_unavailable"}
	}
	trace.RegisterSecret(value.Key)
	return value, nil
}
func (p Providers) Names(ctx context.Context) (map[string]bool, error) {
	out := map[string]bool{"mock": true}
	for name := range p.Defaults {
		out[name] = true
	}
	rows, err := p.Pool.Query(ctx, `SELECT name,enabled FROM model_providers`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var enabled bool
		if err = rows.Scan(&name, &enabled); err != nil {
			return nil, err
		}
		out[name] = enabled
	}
	return out, rows.Err()
}
func (p Providers) List(ctx context.Context) ([]ProviderView, error) {
	views := map[string]ProviderView{}
	makeView := func(name string, v model.Provider, enabled, builtin bool) ProviderView {
		masked := ""
		if v.Key != "" {
			masked = "****"
			if len(v.Key) >= 8 {
				masked = "****" + v.Key[len(v.Key)-4:]
			}
		}
		return ProviderView{name, v.BaseURL, enabled, v.Key != "", masked, builtin}
	}
	for name, v := range p.Defaults {
		views[name] = makeView(name, v, true, true)
	}
	if _, ok := views["default"]; !ok {
		views["default"] = ProviderView{Name: "default", Builtin: true}
	}
	rows, err := p.Pool.Query(ctx, `SELECT name,base_url,api_key,enabled FROM model_providers`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var v model.Provider
		var enabled bool
		if err = rows.Scan(&name, &v.BaseURL, &v.Key, &enabled); err != nil {
			return nil, err
		}
		trace.RegisterSecret(v.Key)
		views[name] = makeView(name, v, enabled, false)
	}
	names := []string{}
	for name := range views {
		names = append(names, name)
	}
	sort.Strings(names)
	out := []ProviderView{}
	for _, name := range names {
		out = append(out, views[name])
	}
	return out, rows.Err()
}
func (p Providers) Save(ctx context.Context, name, base, key string, enabled bool) error {
	u, err := url.Parse(base)
	if !model.ValidProviderName(name) || name == "mock" || err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return InputError("请填写合法服务商名称及 HTTP(S) 地址，地址不可内嵌账号密码")
	}
	trace.RegisterSecret(key)
	insertKey := key
	if insertKey == "" {
		insertKey = p.Defaults[name].Key
		trace.RegisterSecret(insertKey)
	}
	_, err = p.Pool.Exec(ctx, `INSERT INTO model_providers(name,base_url,api_key,enabled) VALUES($1,$2,$3,$4)
 ON CONFLICT(name) DO UPDATE SET base_url=excluded.base_url,api_key=CASE WHEN $5='' THEN model_providers.api_key ELSE excluded.api_key END,enabled=excluded.enabled,updated_at=now()`, name, base, insertKey, enabled, key)
	return err
}
func (p Providers) Delete(ctx context.Context, name string) error {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var used bool
	fallback := p.Fallback
	if fallback == nil {
		fallback = model.Bindings{}
	}
	raw, _ := json.Marshal(fallback)
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM model_active a LEFT JOIN model_revisions r ON r.id=a.revision_id CROSS JOIN LATERAL jsonb_each($2::jsonb || coalesce(r.bindings,'{}'::jsonb)) b WHERE b.value->>'provider'=$1) FROM model_active FOR UPDATE`, name, raw).Scan(&used); err != nil {
		return err
	}
	if used {
		return InputError("当前生效模型仍引用该服务商，请先切换绑定")
	}
	if _, err = tx.Exec(ctx, `DELETE FROM model_providers WHERE name=$1`, name); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Resolve retrieval bindings once per operation so Space and Embed use the same
// URL/model even if an administrator publishes a revision during the request.
func (p Providers) MemoryResolver(base MemoryServices, client *http.Client) func(context.Context) (MemoryServices, error) {
	return func(ctx context.Context) (MemoryServices, error) {
		result := base
		revision, err := (Models{Pool: p.Pool}).Active(ctx)
		if err != nil {
			return result, err
		}
		for _, role := range []string{"embedding", "reranker"} {
			target, ok := revision.Bindings[role]
			if !ok || target.Provider == "" {
				continue
			}
			if target.Provider == "disabled" {
				if role == "embedding" {
					result.Encoder = nil
				} else {
					result.Reranker = nil
				}
				continue
			}
			remote, err := p.RetrievalRemote(ctx, role, target, revision.ID, client)
			if err != nil {
				slog.WarnContext(ctx, "检索模型配置不可用，使用关键词回退", "role", role, "reason", model.Code(err))
				if role == "embedding" {
					result.Encoder = nil
				} else {
					result.Reranker = nil
				}
				continue
			}
			if role == "embedding" {
				result.Encoder = remote
			} else {
				result.Reranker = remote
			}
		}
		if err = p.Pool.QueryRow(ctx, `SELECT coalesce(raptor_enabled,$1),coalesce(graph_enabled,$2) FROM memory_runtime_config WHERE singleton`, result.Raptor, result.Graph).Scan(&result.Raptor, &result.Graph); err != nil {
			return result, err
		}
		result.Resolve = nil
		return result, nil
	}
}

// RetrievalRemote is shared by live retrieval and panel probes, including query parameters.
func (p Providers) RetrievalRemote(ctx context.Context, role string, target model.Target, revision int64, client *http.Client) (retriever.Remote, error) {
	provider, err := p.Resolve(ctx, target.Provider)
	if err != nil {
		return retriever.Remote{}, err
	}
	endpoint, err := url.Parse(provider.BaseURL)
	if err != nil {
		return retriever.Remote{}, model.Failure{Code: "invalid_endpoint"}
	}
	path := target.Path
	if path == "" {
		if role == "embedding" {
			path = "embeddings"
		} else {
			path = "rerank"
		}
	}
	relative, err := url.Parse(path)
	if err != nil || relative.IsAbs() || relative.Host != "" {
		return retriever.Remote{}, model.Failure{Code: "invalid_endpoint"}
	}
	if strings.HasPrefix(relative.Path, "/") {
		endpoint.Path = relative.Path
	} else {
		endpoint.Path = strings.TrimRight(endpoint.Path, "/") + "/" + relative.Path
	}
	query := endpoint.Query()
	for key, values := range relative.Query() {
		query[key] = values
	}
	endpoint.RawQuery = query.Encode()
	remote := retriever.Remote{Endpoint: retriever.Endpoint{URL: endpoint.String(), Model: target.Model}, Client: client, Key: provider.Key}
	return (Models{Pool: p.Pool}).ObserveRetrieval(remote, target, revision), nil
}
