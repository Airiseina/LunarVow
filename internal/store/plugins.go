package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"lunarvow/sdk"
)

type Plugins struct{ Pool *pgxpool.Pool }

type PluginKey struct{ ID, Version string }

type PluginInstallation struct {
	PluginKey
	Enabled    bool
	Generation int64
}

func (s Plugins) Installation(ctx context.Context, key PluginKey) (PluginInstallation, error) {
	i := PluginInstallation{PluginKey: key}
	err := s.Pool.QueryRow(ctx, `SELECT enabled,generation FROM plugin_installations WHERE plugin_id=$1 AND plugin_version=$2`,
		key.ID, key.Version).Scan(&i.Enabled, &i.Generation)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return i, err
}

func (s Plugins) SetEnabled(ctx context.Context, key PluginKey, enabled bool, username string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `INSERT INTO plugin_installations(plugin_id,plugin_version,enabled) VALUES($1,$2,$3)
      ON CONFLICT (plugin_id,plugin_version) DO UPDATE SET enabled=EXCLUDED.enabled,generation=plugin_installations.generation+1
      WHERE plugin_installations.enabled IS DISTINCT FROM EXCLUDED.enabled`, key.ID, key.Version, enabled)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		operation := "disable"
		if enabled {
			operation = "enable"
		}
		if _, err = tx.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,reason)
          VALUES ($1,$2,'plugin',$3,'admin_console')`, "admin:"+username, operation, key.ID+"@"+key.Version); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s Plugins) PluginState(ctx context.Context, i PluginInstallation, scope, key string) (sdk.State, error) {
	var state sdk.State
	err := s.Pool.QueryRow(ctx, `SELECT COALESCE(s.revision,0),s.value FROM plugin_installations p
      LEFT JOIN plugin_state s ON s.plugin_id=p.plugin_id AND s.plugin_version=p.plugin_version AND s.scope=$4 AND s.key=$5
      WHERE p.plugin_id=$1 AND p.plugin_version=$2 AND p.enabled AND p.generation=$3`,
		i.ID, i.Version, i.Generation, scope, key).Scan(&state.Revision, &state.Value)
	if errors.Is(err, pgx.ErrNoRows) {
		return sdk.State{}, sdk.Error{Code: "not_enabled"}
	}
	return state, err
}

func (s Plugins) CompareAndSwapPluginState(ctx context.Context, i PluginInstallation, scope, key string, expected int64, value json.RawMessage) (sdk.State, error) {
	if expected < 0 || len(value) > sdk.MaxState || !json.Valid(value) {
		return sdk.State{}, sdk.Error{Code: "invalid_state"}
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return sdk.State{}, err
	}
	defer tx.Rollback(ctx)
	var generation int64
	err = tx.QueryRow(ctx, `SELECT generation FROM plugin_installations WHERE plugin_id=$1 AND plugin_version=$2
      AND enabled AND generation=$3 FOR SHARE`, i.ID, i.Version, i.Generation).Scan(&generation)
	if errors.Is(err, pgx.ErrNoRows) {
		return sdk.State{}, sdk.Error{Code: "not_enabled"}
	}
	if err != nil {
		return sdk.State{}, err
	}
	var state sdk.State
	if expected == 0 {
		err = tx.QueryRow(ctx, `INSERT INTO plugin_state(plugin_id,plugin_version,scope,key,revision,value)
          VALUES($1,$2,$3,$4,1,$5) ON CONFLICT DO NOTHING RETURNING revision,value`, i.ID, i.Version, scope, key, value).
			Scan(&state.Revision, &state.Value)
	} else {
		err = tx.QueryRow(ctx, `UPDATE plugin_state SET value=$5,revision=revision+1 WHERE plugin_id=$1 AND plugin_version=$2
          AND scope=$3 AND key=$4 AND revision=$6 RETURNING revision,value`, i.ID, i.Version, scope, key, value, expected).
			Scan(&state.Revision, &state.Value)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return sdk.State{}, sdk.Error{Code: "state_conflict", Retryable: true}
	}
	if err != nil {
		return sdk.State{}, err
	}
	return state, tx.Commit(ctx)
}
