-- +goose Up
CREATE TABLE proactive_dm_config (
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton),
 enabled boolean NOT NULL DEFAULT true,
 active_start_hour int NOT NULL DEFAULT 9 CHECK(active_start_hour BETWEEN 0 AND 23),
 active_end_hour int NOT NULL DEFAULT 23 CHECK(active_end_hour BETWEEN 0 AND 24),
 min_idle_hours int NOT NULL DEFAULT 12 CHECK(min_idle_hours BETWEEN 0 AND 168),
 cooldown_60_hours int NOT NULL DEFAULT 48 CHECK(cooldown_60_hours BETWEEN 1 AND 720),
 cooldown_80_hours int NOT NULL DEFAULT 24 CHECK(cooldown_80_hours BETWEEN 1 AND 720),
 cooldown_90_hours int NOT NULL DEFAULT 12 CHECK(cooldown_90_hours BETWEEN 1 AND 720),
 jitter_min_minutes int NOT NULL DEFAULT 2 CHECK(jitter_min_minutes BETWEEN 0 AND 180),
 jitter_max_minutes int NOT NULL DEFAULT 15 CHECK(jitter_max_minutes BETWEEN 0 AND 360),
 daily_global_limit int NOT NULL DEFAULT 5 CHECK(daily_global_limit BETWEEN 1 AND 50),
 updated_at timestamptz NOT NULL DEFAULT now(),
 CHECK(jitter_max_minutes>=jitter_min_minutes)
);
INSERT INTO proactive_dm_config DEFAULT VALUES;
ALTER TABLE qq_relations
 ADD COLUMN unanswered_proactive_count int NOT NULL DEFAULT 0,
 ADD COLUMN proactive_suspended boolean NOT NULL DEFAULT false,
 ADD COLUMN next_proactive_after timestamptz,
 ADD COLUMN last_group_active_at timestamptz;
CREATE TABLE proactive_followups (
 id bigserial PRIMARY KEY,
 source_id uuid NOT NULL REFERENCES sources(id), actor_id text NOT NULL,
 source_kind text NOT NULL DEFAULT 'conversation_followup',
 topic text NOT NULL, context_summary text NOT NULL,
 due_after timestamptz NOT NULL, expires_at timestamptz NOT NULL,
 state text NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','triggered','expired','cancelled')),
 created_at timestamptz NOT NULL DEFAULT now(),
 source_event_id uuid REFERENCES events(id), trigger_event_id uuid REFERENCES events(id)
);
CREATE INDEX proactive_followups_due ON proactive_followups(source_id,due_after) WHERE state='pending';
CREATE INDEX proactive_followups_topic ON proactive_followups(source_id,actor_id,topic,created_at);
CREATE INDEX qq_actor_activity ON events(source_id,actor_id,received_at) WHERE kind='qq_message';
ALTER TABLE events ADD COLUMN proactive_manual boolean NOT NULL DEFAULT false;
ALTER TABLE admin_triggers ADD COLUMN target_actor text NOT NULL DEFAULT '';

CREATE TABLE memory_artifact_chunks (
 id bigserial PRIMARY KEY,
 artifact_id bigint NOT NULL REFERENCES memory_artifacts(id) ON DELETE CASCADE,
 chunk_index int NOT NULL,
 heading_path text NOT NULL DEFAULT '', context_summary text NOT NULL DEFAULT '',
 body text NOT NULL, search_text text NOT NULL,
 embedding real[], vector_space text NOT NULL DEFAULT '',
 UNIQUE(artifact_id,chunk_index)
);
-- Backfill public documents without remote IO. Future uploads use the Go Markdown splitter.
INSERT INTO memory_artifact_chunks(artifact_id,chunk_index,heading_path,body,search_text)
 SELECT d.id,n,d.name,substr(d.body,n*570+1,650),
 '【来源：'||d.name||'】'||E'\n'||substr(d.body,n*570+1,650)
 FROM memory_artifacts d JOIN memory_collections c ON c.id=d.collection_id
 CROSS JOIN LATERAL generate_series(0,greatest(0,(char_length(d.body)-1)/570)) n
 WHERE c.scope='BOT_PUBLIC';
-- +goose StatementBegin
CREATE FUNCTION install_artifact_search() RETURNS void LANGUAGE plpgsql AS $$
BEGIN
 IF EXISTS(SELECT FROM pg_extension WHERE extname='pg_textsearch') AND
    EXISTS(SELECT FROM pg_ts_config WHERE cfgnamespace='public'::regnamespace AND cfgname='jiebacfg') THEN
  EXECUTE 'CREATE INDEX IF NOT EXISTS memory_artifact_chunks_bm25 ON memory_artifact_chunks USING bm25(search_text) WITH (text_config=''public.jiebacfg'')';
 END IF;
END $$;
-- +goose StatementEnd
SELECT install_artifact_search();

-- +goose Down
DROP FUNCTION install_artifact_search();
DROP TABLE memory_artifact_chunks;
ALTER TABLE admin_triggers DROP COLUMN target_actor;
ALTER TABLE events DROP COLUMN proactive_manual;
DROP INDEX qq_actor_activity;
DROP TABLE proactive_followups;
ALTER TABLE qq_relations DROP COLUMN unanswered_proactive_count,DROP COLUMN proactive_suspended,
 DROP COLUMN next_proactive_after,DROP COLUMN last_group_active_at;
DROP TABLE proactive_dm_config;
