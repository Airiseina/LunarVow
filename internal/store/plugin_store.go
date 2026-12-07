package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type PluginRegistry struct {
	ID            int64           `json:"id"`
	Name          string          `json:"name"`
	IndexURL      string          `json:"index_url"`
	DownloadProxy string          `json:"download_proxy"`
	Enabled       bool            `json:"enabled"`
	LastSyncedAt  *time.Time      `json:"last_synced_at"`
	LastError     string          `json:"last_error"`
	CachedIndex   json.RawMessage `json:"cached_index"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
}

type PluginRegistries struct{ Pool *pgxpool.Pool }

const registryColumns = `id,name,index_url,download_proxy,enabled,last_synced_at,last_error,cached_index,created_at,updated_at`

func registryScan(row pgx.Row) (PluginRegistry, error) {
	var r PluginRegistry
	err := row.Scan(&r.ID, &r.Name, &r.IndexURL, &r.DownloadProxy, &r.Enabled, &r.LastSyncedAt, &r.LastError, &r.CachedIndex, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrPluginMissing
	}
	return r, err
}
func (s PluginRegistries) ListRegistries(ctx context.Context) ([]PluginRegistry, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+registryColumns+` FROM plugin_registries ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PluginRegistry{}
	for rows.Next() {
		r, e := registryScan(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
func (s PluginRegistries) GetRegistry(ctx context.Context, id int64) (PluginRegistry, error) {
	return registryScan(s.Pool.QueryRow(ctx, `SELECT `+registryColumns+` FROM plugin_registries WHERE id=$1`, id))
}
func (s PluginRegistries) CreateRegistry(ctx context.Context, r PluginRegistry) (PluginRegistry, error) {
	out, err := registryScan(s.Pool.QueryRow(ctx, `INSERT INTO plugin_registries(name,index_url,download_proxy,enabled) VALUES($1,$2,$3,$4) RETURNING `+registryColumns, r.Name, r.IndexURL, r.DownloadProxy, r.Enabled))
	return out, registryError(err)
}
func (s PluginRegistries) UpdateRegistry(ctx context.Context, r PluginRegistry) (PluginRegistry, error) {
	out, err := registryScan(s.Pool.QueryRow(ctx, `UPDATE plugin_registries SET name=$2,index_url=$3,download_proxy=$4,enabled=$5,cached_index=CASE WHEN index_url<>$3 THEN '{}'::jsonb ELSE cached_index END,updated_at=now() WHERE id=$1 RETURNING `+registryColumns, r.ID, r.Name, r.IndexURL, r.DownloadProxy, r.Enabled))
	return out, registryError(err)
}
func registryError(err error) error {
	var p *pgconn.PgError
	if errors.As(err, &p) && p.Code == "23505" {
		return InputError("商店源地址已存在")
	}
	return err
}
func (s PluginRegistries) DeleteRegistry(ctx context.Context, id int64) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM plugin_registries WHERE id=$1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrPluginMissing
	}
	return err
}

// Failed synchronizations retain the last usable index.
func (s PluginRegistries) SaveRegistryCache(ctx context.Context, id int64, raw json.RawMessage, lastError string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE plugin_registries SET cached_index=COALESCE($2::jsonb,cached_index),last_error=$3,last_synced_at=CASE WHEN $3='' THEN now() ELSE last_synced_at END,updated_at=now() WHERE id=$1`, id, raw, lastError)
	return err
}
func (s ExternalPlugins) UpdatePluginInstallMeta(ctx context.Context, id, source string, registryID *int64, managed bool, runtime string) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE external_plugins SET install_source=$2,registry_id=$3,managed_by_runner=$4,installed_runtime=$5,updated_at=now() WHERE plugin_id=$1`, id, source, registryID, managed, runtime)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrPluginMissing
	}
	return err
}

// Updating the transport never changes administrator grants or business config.
func (s ExternalPlugins) UpdateEndpoint(ctx context.Context, id, endpoint, token, version, source string) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE external_plugins SET endpoint_url=$2,endpoint_token=$3,version=$4,install_source=$5,updated_at=now() WHERE plugin_id=$1`, id, endpoint, token, version, source)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrPluginMissing
	}
	return err
}
