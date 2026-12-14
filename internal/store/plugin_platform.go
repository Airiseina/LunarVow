package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type PluginField struct {
	Order    *int                   `json:"order,omitempty"`
	Group    string                 `json:"group,omitempty"`
	Type     string                 `json:"type"`
	Title    string                 `json:"title,omitempty"`
	Hint     string                 `json:"hint,omitempty"`
	Default  any                    `json:"default,omitempty"`
	Options  []any                  `json:"options,omitempty"`
	Min      *float64               `json:"min,omitempty"`
	Max      *float64               `json:"max,omitempty"`
	Items    map[string]PluginField `json:"items,omitempty"`
	ItemType string                 `json:"item_type,omitempty"`
	Special  string                 `json:"special,omitempty"`
}
type PluginAction struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
}
type PluginCommand struct {
	ID         int64           `json:"id"`
	ActionID   string          `json:"action_id"`
	Payload    json.RawMessage `json:"payload"`
	State      string          `json:"state"`
	Result     string          `json:"result"`
	CreatedAt  time.Time       `json:"created_at"`
	FinishedAt *time.Time      `json:"finished_at"`
}

func PluginTokenHash(token string) string {
	v := sha256.Sum256([]byte(token))
	return hex.EncodeToString(v[:])
}

func (s ExternalPlugins) Plugin(ctx context.Context, id string) (ExternalPlugin, error) {
	p := ExternalPlugin{}
	err := s.Pool.QueryRow(ctx, `SELECT plugin_id,name,version,description,capabilities,enabled,mode,endpoint_url,repo_url,endpoint_token,config_schema,config_values,config_version,actions,fulfills,granted_capabilities,recent_logs,install_source,registry_id,managed_by_runner,installed_runtime,schedule_enabled,schedule_times,schedule_options,last_scheduled_slot,chat_triggers FROM external_plugins WHERE plugin_id=$1`, id).Scan(&p.PluginID, &p.Name, &p.Version, &p.Description, &p.Capabilities, &p.Enabled, &p.Mode, &p.EndpointURL, &p.RepoURL, &p.EndpointToken, &p.ConfigSchema, &p.ConfigValues, &p.ConfigVersion, &p.Actions, &p.Fulfills, &p.GrantedCapabilities, &p.RecentLogs, &p.InstallSource, &p.RegistryID, &p.ManagedByRunner, &p.InstalledRuntime, &p.ScheduleEnabled, &p.ScheduleTimes, &p.ScheduleOptions, &p.LastScheduledSlot, &p.ChatTriggers)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrPluginMissing
	}
	return p, err
}
func (s ExternalPlugins) AuthenticatePlugin(ctx context.Context, token string) (string, error) {
	if token == "" {
		return "", ErrPluginMissing
	}
	var id string
	err := s.Pool.QueryRow(ctx, `SELECT plugin_id FROM external_plugins WHERE token_hash=$1 AND token_hash<>''`, PluginTokenHash(token)).Scan(&id)
	return id, err
}
func (s ExternalPlugins) CreatePlugin(ctx context.Context, m ExternalManifest, endpointToken string, granted []string) (string, error) {
	token := rand.Text() + rand.Text()
	if granted == nil {
		granted = []string{}
	}
	grants, _ := json.Marshal(granted)
	caps, _ := json.Marshal(m.Capabilities)
	if string(caps) == "null" {
		caps = []byte(`[]`)
	}
	schema, _ := json.Marshal(m.ConfigSchema)
	if string(schema) == "null" {
		schema = []byte(`{}`)
	}
	actions, _ := json.Marshal(m.Actions)
	if string(actions) == "null" {
		actions = []byte(`[]`)
	}
	_, err := s.Pool.Exec(ctx, `INSERT INTO external_plugins(plugin_id,name,version,description,capabilities,mode,endpoint_url,repo_url,token_hash,endpoint_token,config_schema,actions,fulfills,granted_capabilities,chat_triggers)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`, m.PluginID, m.Name, m.Version, m.Description, caps, m.Mode, m.EndpointURL, m.RepoURL, PluginTokenHash(token), endpointToken, schema, actions, pluginFulfills(m), grants, pluginChatTriggers(m))
	var conflict *pgconn.PgError
	if errors.As(err, &conflict) && conflict.Code == "23505" {
		return "", ErrPluginConflict
	}
	return token, err
}
func (s ExternalPlugins) RotatePluginToken(ctx context.Context, id string) (string, error) {
	token := rand.Text() + rand.Text()
	tag, err := s.Pool.Exec(ctx, `UPDATE external_plugins SET token_hash=$2,updated_at=now() WHERE plugin_id=$1`, id, PluginTokenHash(token))
	if err == nil && tag.RowsAffected() == 0 {
		return "", ErrPluginMissing
	}
	return token, err
}
func (s ExternalPlugins) UpdateManifest(ctx context.Context, m ExternalManifest, values map[string]any, version int64) error {
	caps, _ := json.Marshal(m.Capabilities)
	if string(caps) == "null" {
		caps = []byte(`[]`)
	}
	schema, _ := json.Marshal(m.ConfigSchema)
	actions, _ := json.Marshal(m.Actions)
	if string(actions) == "null" {
		actions = []byte(`[]`)
	}
	config, _ := json.Marshal(values)
	tag, err := s.Pool.Exec(ctx, `UPDATE external_plugins SET name=$2,version=$3,description=$4,capabilities=$5,repo_url=$6,config_schema=$7,actions=$8,config_values=$9,fulfills=$11,chat_triggers=$12,
 config_version=config_version+CASE WHEN config_values IS DISTINCT FROM $9::jsonb THEN 1 ELSE 0 END,last_heartbeat_at=now(),updated_at=now()
 WHERE plugin_id=$1 AND config_version=$10`, m.PluginID, m.Name, m.Version, m.Description, caps, m.RepoURL, schema, actions, config, version, pluginFulfills(m), pluginChatTriggers(m))
	if err == nil && tag.RowsAffected() == 0 {
		return InputError("配置刚被更新，请重试注册")
	}
	return err
}
func (s ExternalPlugins) SavePluginConfig(ctx context.Context, id string, values map[string]any) (int64, error) {
	raw, err := json.Marshal(values)
	if err != nil {
		return 0, err
	}
	var version int64
	err = s.Pool.QueryRow(ctx, `UPDATE external_plugins SET config_values=$2,config_version=config_version+1,updated_at=now() WHERE plugin_id=$1 RETURNING config_version`, id, raw).Scan(&version)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrPluginMissing
	}
	return version, err
}
func (s ExternalPlugins) HeartbeatPlugin(ctx context.Context, id, status, summary string, logs *[]string) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE external_plugins SET last_heartbeat_at=now(),last_run_at=CASE WHEN $2='' THEN last_run_at ELSE now() END,last_status=CASE WHEN $2='' THEN last_status ELSE $2 END,last_summary=CASE WHEN $3='' THEN last_summary ELSE $3 END,recent_logs=COALESCE($4::jsonb,recent_logs) WHERE plugin_id=$1`, id, status, summary, logs)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrPluginMissing
	}
	return err
}
func (s ExternalPlugins) QueuePluginCommand(ctx context.Context, id, action string, payload json.RawMessage) (int64, error) {
	var cid int64
	err := s.Pool.QueryRow(ctx, `INSERT INTO external_plugin_commands(source_id,plugin_id,action_id,payload) VALUES($1,$2,$3,$4) RETURNING id`, s.SourceID, id, action, payload).Scan(&cid)
	return cid, err
}
func (s ExternalPlugins) ClaimPluginCommands(ctx context.Context, id string) ([]PluginCommand, error) {
	rows, err := s.Pool.Query(ctx, `WITH pick AS(SELECT c.id FROM external_plugin_commands c JOIN external_plugins p ON p.plugin_id=c.plugin_id WHERE c.source_id=$1 AND c.plugin_id=$2 AND c.state='queued' AND p.enabled ORDER BY c.id LIMIT 8 FOR UPDATE OF c SKIP LOCKED)
 UPDATE external_plugin_commands c SET state='running' FROM pick WHERE c.id=pick.id RETURNING c.id,c.action_id,c.payload,c.state,c.result,c.created_at,c.finished_at`, s.SourceID, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[PluginCommand])
}
func (s ExternalPlugins) FinishPluginCommand(ctx context.Context, id string, cid int64, state, result string) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE external_plugin_commands SET state=$4,result=$5,finished_at=now() WHERE source_id=$1 AND plugin_id=$2 AND id=$3 AND (state IN ('queued','running') OR state=$4)`, s.SourceID, id, cid, state, result)
	if err == nil && tag.RowsAffected() == 0 {
		return InputError("指令不存在或已经结束")
	}
	return err
}
func (s ExternalPlugins) Commands(ctx context.Context, id string) ([]PluginCommand, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id,action_id,payload,state,result,created_at,finished_at FROM external_plugin_commands WHERE source_id=$1 AND plugin_id=$2 ORDER BY id DESC LIMIT 20`, s.SourceID, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[PluginCommand])
}

func (s ExternalPlugins) GrantPluginCapabilities(ctx context.Context, id string, granted []string, actor string) error {
	if granted == nil {
		granted = []string{}
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	raw, _ := json.Marshal(granted)
	tag, err := tx.Exec(ctx, `UPDATE external_plugins SET granted_capabilities=$2,updated_at=now() WHERE plugin_id=$1`, id, raw)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrPluginMissing
	}
	if _, err = tx.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,reason) VALUES($1,'grant_capabilities','plugin',$2,$3)`, actor, id, string(raw)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
