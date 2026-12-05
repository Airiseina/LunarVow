-- +goose Up
ALTER TABLE external_plugins
 ADD COLUMN mode text NOT NULL DEFAULT 'pull' CHECK(mode IN ('pull','http')),
 ADD COLUMN endpoint_url text NOT NULL DEFAULT '', ADD COLUMN repo_url text NOT NULL DEFAULT '',
 ADD COLUMN token_hash text NOT NULL DEFAULT '',
 ADD COLUMN endpoint_token text NOT NULL DEFAULT '',
 ADD COLUMN config_schema jsonb NOT NULL DEFAULT '{}', ADD COLUMN config_values jsonb NOT NULL DEFAULT '{}',
 ADD COLUMN config_version bigint NOT NULL DEFAULT 1, ADD COLUMN actions jsonb NOT NULL DEFAULT '[]';
CREATE UNIQUE INDEX external_plugin_token_hash ON external_plugins(token_hash) WHERE token_hash<>'';
CREATE TABLE external_plugin_commands(
 id bigserial PRIMARY KEY,source_id uuid NOT NULL REFERENCES sources(id),plugin_id text NOT NULL REFERENCES external_plugins(plugin_id) ON DELETE CASCADE,
 action_id text NOT NULL,payload jsonb NOT NULL DEFAULT '{}',state text NOT NULL DEFAULT 'queued' CHECK(state IN ('queued','running','completed','failed')),
 result text NOT NULL DEFAULT '',created_at timestamptz NOT NULL DEFAULT now(),finished_at timestamptz
);
CREATE INDEX external_plugin_commands_pending ON external_plugin_commands(source_id,plugin_id,id) WHERE state='queued';

-- +goose Down
DROP TABLE external_plugin_commands;
DROP INDEX external_plugin_token_hash;
ALTER TABLE external_plugins DROP COLUMN mode,DROP COLUMN endpoint_url,DROP COLUMN repo_url,DROP COLUMN token_hash,DROP COLUMN endpoint_token,
 DROP COLUMN config_schema,DROP COLUMN config_values,DROP COLUMN config_version,DROP COLUMN actions;
