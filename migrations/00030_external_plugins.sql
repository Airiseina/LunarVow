-- +goose Up
CREATE TABLE external_plugins (
 plugin_id text PRIMARY KEY CHECK(plugin_id ~ '^[a-z][a-z0-9_.-]{0,63}$'),
 name text NOT NULL, version text NOT NULL, description text NOT NULL DEFAULT '',
 capabilities jsonb NOT NULL DEFAULT '[]' CHECK(jsonb_typeof(capabilities)='array'),
 enabled boolean NOT NULL DEFAULT true, last_heartbeat_at timestamptz,
 last_run_at timestamptz, last_status text NOT NULL DEFAULT '', last_summary text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE external_plugin_recipients (
 id bigserial PRIMARY KEY, source_id uuid NOT NULL REFERENCES sources(id),
 plugin_id text NOT NULL REFERENCES external_plugins(plugin_id) ON DELETE CASCADE,
 kind text NOT NULL CHECK(kind IN ('dm','group')), target_id text NOT NULL,
 enabled boolean NOT NULL DEFAULT true, UNIQUE(source_id,plugin_id,kind,target_id)
);
CREATE TABLE external_plugin_runs (
 id bigserial PRIMARY KEY, source_id uuid NOT NULL REFERENCES sources(id),
 plugin_id text NOT NULL REFERENCES external_plugins(plugin_id) ON DELETE CASCADE,
 trigger_kind text NOT NULL CHECK(trigger_kind IN ('scheduled','manual')),
 idempotency_key text NOT NULL DEFAULT '', title text NOT NULL DEFAULT '', item_count int NOT NULL DEFAULT 0,
 summary_json jsonb NOT NULL DEFAULT '{}', delivery_report jsonb NOT NULL DEFAULT '[]',
 state text NOT NULL DEFAULT 'sending', error text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(), finished_at timestamptz
);
CREATE UNIQUE INDEX external_plugin_run_idempotency ON external_plugin_runs(source_id,plugin_id,idempotency_key)
 WHERE idempotency_key<>'';
CREATE INDEX external_plugin_run_recent ON external_plugin_runs(source_id,plugin_id,id DESC);

-- +goose Down
DROP TABLE external_plugin_runs,external_plugin_recipients,external_plugins;
