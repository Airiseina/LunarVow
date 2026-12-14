-- +goose Up
ALTER TABLE external_plugins ADD COLUMN chat_triggers jsonb NOT NULL DEFAULT '[]'::jsonb;
CREATE TABLE plugin_chat_jobs (
    id bigserial PRIMARY KEY,
    source_id uuid NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    plugin_id text NOT NULL REFERENCES external_plugins(plugin_id) ON DELETE CASCADE,
    trigger_id text NOT NULL,
    thread_id uuid NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
    dedup_key text NOT NULL,
    chat_kind text NOT NULL CHECK (chat_kind IN ('dm','group')),
    group_id text NOT NULL DEFAULT '',
    actor_id text NOT NULL,
    platform_message_id text NOT NULL,
    reply_to_message_id text NOT NULL DEFAULT '',
    text_body text NOT NULL DEFAULT '',
    segments jsonb NOT NULL DEFAULT '[]'::jsonb,
    require_image boolean NOT NULL DEFAULT false,
    state text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued','running','completed','failed')),
    lease_owner text,
    lease_until timestamptz,
    result_text text NOT NULL DEFAULT '',
    receipt_id text NOT NULL DEFAULT '',
    error_code text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    UNIQUE (source_id, dedup_key)
);
CREATE INDEX plugin_chat_jobs_queue ON plugin_chat_jobs(source_id,state,created_at);
CREATE INDEX plugin_chat_jobs_leases ON plugin_chat_jobs(source_id,state,lease_until) WHERE state='running';

-- +goose Down
DROP TABLE plugin_chat_jobs;
ALTER TABLE external_plugins DROP COLUMN chat_triggers;
