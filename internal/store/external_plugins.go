package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"lunarvow/internal/qq"
)

var ErrPluginDisabled = errors.New("插件已在管理面板停用")
var ErrPluginMissing = errors.New("插件尚未注册")
var ErrPluginOnline = errors.New("请等待插件离线后再删除")
var ErrPluginConflict = errors.New("插件 ID 已存在")
var ErrPluginBuiltin = errors.New("插件 ID 已被内置插件使用")

type PluginChatTrigger struct {
	ID           string   `json:"id"`
	Aliases      []string `json:"aliases"`
	RequireImage bool     `json:"require_image,omitempty"`
	AllowGroup   bool     `json:"allow_group,omitempty"`
	AllowDM      bool     `json:"allow_dm,omitempty"`
	Description  string   `json:"description,omitempty"`
}
type ExternalManifest struct {
	ChatTriggers []PluginChatTrigger    `json:"chat_triggers,omitempty"`
	Mode         string                 `json:"mode,omitempty"`
	EndpointURL  string                 `json:"endpoint_url,omitempty"`
	RepoURL      string                 `json:"repo_url,omitempty"`
	ConfigSchema map[string]PluginField `json:"config_schema,omitempty"`
	Actions      []PluginAction         `json:"actions,omitempty"`
	PluginID     string                 `json:"plugin_id"`
	Name         string                 `json:"name"`
	Version      string                 `json:"version"`
	Description  string                 `json:"description"`
	Capabilities []string               `json:"capabilities"`
	Fulfills     []string               `json:"fulfills,omitempty"`
}
type PluginDelivery struct {
	Kind         string `json:"kind"`
	TargetID     string `json:"target_id"`
	State        string `json:"state"`
	Code         string `json:"code"`
	Receipt      string `json:"receipt"`
	FallbackUsed bool   `json:"fallback_used"`
}
type ExternalRun struct {
	ID             int64            `json:"id"`
	TriggerKind    string           `json:"trigger_kind"`
	IdempotencyKey string           `json:"idempotency_key"`
	Title          string           `json:"title"`
	ItemCount      int              `json:"item_count"`
	Summary        json.RawMessage  `json:"summary_json"`
	Report         []PluginDelivery `json:"delivery_report"`
	State          string           `json:"state"`
	Error          string           `json:"error"`
	CreatedAt      time.Time        `json:"created_at"`
	FinishedAt     *time.Time       `json:"finished_at"`
}
type ExternalPlugin struct {
	PluginSchedule
	LastScheduledSlot string `json:"last_scheduled_slot"`
	ExternalManifest
	InstallSource       string             `json:"install_source"`
	RegistryID          *int64             `json:"registry_id"`
	ManagedByRunner     bool               `json:"managed_by_runner"`
	InstalledRuntime    string             `json:"installed_runtime"`
	GrantedCapabilities []string           `json:"granted_capabilities"`
	RecentLogs          []string           `json:"recent_logs"`
	ConfigValues        map[string]any     `json:"config_values"`
	ConfigVersion       int64              `json:"config_version"`
	Commands            []PluginCommand    `json:"recent_commands"`
	EndpointToken       string             `json:"-"`
	Enabled             bool               `json:"enabled"`
	Online              bool               `json:"online"`
	Heartbeat           *time.Time         `json:"last_heartbeat_at"`
	LastRun             *time.Time         `json:"last_run_at"`
	LastStatus          string             `json:"last_status"`
	LastSummary         string             `json:"last_summary"`
	AdminID             string             `json:"admin_id"`
	Recipients          []qq.PushRecipient `json:"recipients"`
	RecentRuns          []ExternalRun      `json:"recent_runs"`
}
type ExternalPlugins struct {
	Pool              *pgxpool.Pool
	SourceID, AdminID string
}

func (s ExternalPlugins) Register(ctx context.Context, m ExternalManifest) (bool, error) {
	if m.Capabilities == nil {
		m.Capabilities = []string{}
	}
	caps, err := json.Marshal(m.Capabilities)
	if err != nil {
		return false, err
	}
	var enabled bool
	err = s.Pool.QueryRow(ctx, `INSERT INTO external_plugins(plugin_id,name,version,description,capabilities,fulfills,chat_triggers,last_heartbeat_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,now()) ON CONFLICT(plugin_id) DO UPDATE SET name=excluded.name,version=excluded.version,
 description=excluded.description,capabilities=excluded.capabilities,fulfills=excluded.fulfills,chat_triggers=excluded.chat_triggers,last_heartbeat_at=now(),updated_at=now() RETURNING enabled`, m.PluginID, m.Name, m.Version, m.Description, caps, pluginFulfills(m), pluginChatTriggers(m)).Scan(&enabled)
	return enabled, err
}
func (s ExternalPlugins) List(ctx context.Context) ([]ExternalPlugin, error) {
	rows, err := s.Pool.Query(ctx, `SELECT plugin_id,name,version,description,capabilities,enabled,
 coalesce(last_heartbeat_at>=now()-interval '10 minutes',false),last_heartbeat_at,last_run_at,last_status,last_summary,mode,endpoint_url,repo_url,config_schema,config_values,config_version,actions,fulfills,granted_capabilities,recent_logs,install_source,registry_id,managed_by_runner,installed_runtime,schedule_enabled,schedule_times,schedule_options,last_scheduled_slot,chat_triggers FROM external_plugins ORDER BY plugin_id`)
	if err != nil {
		return nil, err
	}
	result := []ExternalPlugin{}
	for rows.Next() {
		var p ExternalPlugin
		if err = rows.Scan(&p.PluginID, &p.Name, &p.Version, &p.Description, &p.Capabilities, &p.Enabled, &p.Online, &p.Heartbeat, &p.LastRun, &p.LastStatus, &p.LastSummary, &p.Mode, &p.EndpointURL, &p.RepoURL, &p.ConfigSchema, &p.ConfigValues, &p.ConfigVersion, &p.Actions, &p.Fulfills, &p.GrantedCapabilities, &p.RecentLogs, &p.InstallSource, &p.RegistryID, &p.ManagedByRunner, &p.InstalledRuntime, &p.ScheduleEnabled, &p.ScheduleTimes, &p.ScheduleOptions, &p.LastScheduledSlot, &p.ChatTriggers); err != nil {
			rows.Close()
			return nil, err
		}
		p.AdminID = s.AdminID
		result = append(result, p)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for i := range result {
		result[i].Commands, err = s.Commands(ctx, result[i].PluginID)
		if err != nil {
			return nil, err
		}
		result[i].Recipients, err = s.Recipients(ctx, result[i].PluginID)
		if err != nil {
			return nil, err
		}
		result[i].RecentRuns, err = s.Runs(ctx, result[i].PluginID)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}
func (s ExternalPlugins) Operate(ctx context.Context, id, op, actor string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var found string
	if op == "delete" {
		var online bool
		err = tx.QueryRow(ctx, `SELECT NOT managed_by_runner AND coalesce(last_heartbeat_at>=now()-interval '10 minutes',false) FROM external_plugins WHERE plugin_id=$1 FOR UPDATE`, id).Scan(&online)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPluginMissing
		}
		if err != nil {
			return err
		}
		if online {
			return ErrPluginOnline
		}
		err = tx.QueryRow(ctx, `DELETE FROM external_plugins WHERE plugin_id=$1 RETURNING plugin_id`, id).Scan(&found)
	} else {
		err = tx.QueryRow(ctx, `UPDATE external_plugins SET enabled=$2,updated_at=now() WHERE plugin_id=$1 RETURNING plugin_id`, id, op == "enable").Scan(&found)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPluginMissing
		}
	}
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,reason) VALUES($1,$2,'external_plugin',$3,'admin_console')`, actor, op, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (s ExternalPlugins) Recipients(ctx context.Context, id string) ([]qq.PushRecipient, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id,kind,target_id,enabled FROM external_plugin_recipients WHERE source_id=$1 AND plugin_id=$2 ORDER BY id`, s.SourceID, id)
	if err != nil {
		return nil, err
	}
	result, err := pgx.CollectRows(rows, pgx.RowToStructByName[qq.PushRecipient])
	if result == nil {
		result = []qq.PushRecipient{}
	}
	return result, err
}
func (s ExternalPlugins) SaveRecipient(ctx context.Context, id string, r qq.PushRecipient) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO external_plugin_recipients(source_id,plugin_id,kind,target_id,enabled) VALUES($1,$2,$3,$4,$5)
 ON CONFLICT(source_id,plugin_id,kind,target_id) DO UPDATE SET enabled=excluded.enabled`, s.SourceID, id, r.Kind, r.TargetID, r.Enabled)
	var foreignKey *pgconn.PgError
	if errors.As(err, &foreignKey) && foreignKey.Code == "23503" && foreignKey.ConstraintName == "external_plugin_recipients_plugin_id_fkey" {
		return ErrPluginMissing
	}
	return err
}
func (s ExternalPlugins) DeleteRecipient(ctx context.Context, id string, rid int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM external_plugin_recipients WHERE source_id=$1 AND plugin_id=$2 AND id=$3`, s.SourceID, id, rid)
	return err
}
func (s ExternalPlugins) Runs(ctx context.Context, id string) ([]ExternalRun, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id,trigger_kind,idempotency_key,title,item_count,summary_json,delivery_report,state,error,created_at,finished_at
 FROM external_plugin_runs WHERE source_id=$1 AND plugin_id=$2 ORDER BY id DESC LIMIT 20`, s.SourceID, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []ExternalRun{}
	for rows.Next() {
		var r ExternalRun
		if err = rows.Scan(&r.ID, &r.TriggerKind, &r.IdempotencyKey, &r.Title, &r.ItemCount, &r.Summary, &r.Report, &r.State, &r.Error, &r.CreatedAt, &r.FinishedAt); err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, rows.Err()
}

// Begin reserves the unique key before external IO. Concurrent retries observe
// the original run, including its sending state, instead of sending twice.
func (s ExternalPlugins) Begin(ctx context.Context, id string, r ExternalRun) (ExternalRun, bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return r, false, err
	}
	defer tx.Rollback(ctx)
	var enabled bool
	err = tx.QueryRow(ctx, `SELECT enabled FROM external_plugins WHERE plugin_id=$1 FOR SHARE`, id).Scan(&enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false, ErrPluginMissing
	}
	if err != nil {
		return r, false, err
	}
	if !enabled {
		return r, false, ErrPluginDisabled
	}
	err = tx.QueryRow(ctx, `INSERT INTO external_plugin_runs(source_id,plugin_id,trigger_kind,idempotency_key,title,item_count,summary_json)
 VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(source_id,plugin_id,idempotency_key) WHERE idempotency_key<>'' DO NOTHING RETURNING id,state`, s.SourceID, id, r.TriggerKind, r.IdempotencyKey, r.Title, r.ItemCount, r.Summary).Scan(&r.ID, &r.State)
	duplicate := errors.Is(err, pgx.ErrNoRows)
	if duplicate {
		err = tx.QueryRow(ctx, `SELECT id,state FROM external_plugin_runs WHERE source_id=$1 AND plugin_id=$2 AND idempotency_key=$3`, s.SourceID, id, r.IdempotencyKey).Scan(&r.ID, &r.State)
	}
	if err != nil {
		return r, false, err
	}
	return r, duplicate, tx.Commit(ctx)
}
func (s ExternalPlugins) Finish(ctx context.Context, id string, r ExternalRun) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	report, err := json.Marshal(r.Report)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE external_plugin_runs SET state=$4,error=$5,delivery_report=$6,finished_at=now() WHERE source_id=$1 AND plugin_id=$2 AND id=$3`, s.SourceID, id, r.ID, r.State, r.Error, report); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE external_plugins SET last_run_at=now(),last_status=$2,last_summary=$3,last_heartbeat_at=now(),updated_at=now() WHERE plugin_id=$1`, id, r.State, r.Title); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func pluginFulfills(m ExternalManifest) []byte {
	if m.Fulfills == nil {
		return []byte(`[]`)
	}
	raw, _ := json.Marshal(m.Fulfills)
	return raw
}

// RecordFailedPluginRun records pre-send failures even if a hot switch was changed during remote IO.
func (s ExternalPlugins) RecordFailedPluginRun(ctx context.Context, id string, r ExternalRun) (ExternalRun, error) {
	tx, e := s.Pool.Begin(ctx)
	if e != nil {
		return r, e
	}
	defer tx.Rollback(ctx)
	e = tx.QueryRow(ctx, `INSERT INTO external_plugin_runs(source_id,plugin_id,trigger_kind,idempotency_key,title,item_count,summary_json,delivery_report,state,error,finished_at) VALUES($1,$2,$3,$4,$5,0,'{}','[]','failed',$6,now()) RETURNING id,state,created_at,finished_at`, s.SourceID, id, r.TriggerKind, r.IdempotencyKey, r.Title, r.Error).Scan(&r.ID, &r.State, &r.CreatedAt, &r.FinishedAt)
	if e != nil {
		return r, e
	}
	if _, e = tx.Exec(ctx, `UPDATE external_plugins SET last_run_at=now(),last_status='failed',last_summary=$2,updated_at=now() WHERE plugin_id=$1`, id, r.Error); e != nil {
		return r, e
	}
	return r, tx.Commit(ctx)
}

func pluginChatTriggers(m ExternalManifest) []byte {
	if m.ChatTriggers == nil {
		return []byte(`[]`)
	}
	raw, _ := json.Marshal(m.ChatTriggers)
	return raw
}
