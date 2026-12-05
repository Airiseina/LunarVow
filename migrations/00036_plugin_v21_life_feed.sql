-- +goose Up
ALTER TABLE external_plugins
 ADD COLUMN granted_capabilities jsonb NOT NULL DEFAULT '["push_forward"]' CHECK(jsonb_typeof(granted_capabilities)='array'),
 ADD COLUMN recent_logs jsonb NOT NULL DEFAULT '[]' CHECK(jsonb_typeof(recent_logs)='array');
CREATE TABLE bot_life_feeds (
 id bigserial PRIMARY KEY, source_id uuid NOT NULL REFERENCES sources(id),
 origin text NOT NULL CHECK(origin IN ('plugin','surf')), plugin_id text REFERENCES external_plugins(plugin_id) ON DELETE SET NULL,
 idempotency_key text NOT NULL DEFAULT '', kind text NOT NULL CHECK(kind IN ('video','anime','music','article','event','other')),
 title text NOT NULL DEFAULT '', url text NOT NULL DEFAULT '', raw_text text NOT NULL DEFAULT '' CHECK(octet_length(raw_text)<=16384),
 raw_meta jsonb NOT NULL DEFAULT '{}', images jsonb NOT NULL DEFAULT '[]' CHECK(jsonb_typeof(images)='array' AND jsonb_array_length(images)<=6),
 trigger_event boolean NOT NULL DEFAULT false, occurred_at timestamptz,
 state text NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','summarizing','ready','discarded','failed')),
 attempts int NOT NULL DEFAULT 0, lease_until timestamptz,
 interest_score smallint CHECK(interest_score BETWEEN 1 AND 10), summary text NOT NULL DEFAULT '', impression text NOT NULL DEFAULT '', tags text[] NOT NULL DEFAULT '{}',
 promoted_memory_id bigint REFERENCES user_memories(id) ON DELETE SET NULL, promoted_library_at timestamptz,
 shared_dm_at timestamptz, shared_group_at timestamptz, used_profile_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(), summarized_at timestamptz
);
CREATE UNIQUE INDEX bot_life_feed_key ON bot_life_feeds(source_id,coalesce(plugin_id,''),origin,idempotency_key) WHERE idempotency_key<>'';
CREATE INDEX bot_life_feed_pending ON bot_life_feeds(source_id,id) WHERE state='pending';
CREATE TABLE life_feed_config (
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton), enabled boolean NOT NULL DEFAULT true,
 promote_threshold int NOT NULL DEFAULT 7 CHECK(promote_threshold BETWEEN 1 AND 10),
 hourly_summary_limit int NOT NULL DEFAULT 20 CHECK(hourly_summary_limit>0),
 raw_retention_days int NOT NULL DEFAULT 14 CHECK(raw_retention_days>0),
 summary_hour timestamptz NOT NULL DEFAULT date_trunc('hour',now()), summary_count int NOT NULL DEFAULT 0,
 cleaned_at timestamptz
);
INSERT INTO life_feed_config DEFAULT VALUES;
-- Summary and vision calls reuse the existing memory/vision purposes.
-- +goose Down
DROP TABLE life_feed_config;
DROP TABLE bot_life_feeds;
ALTER TABLE external_plugins DROP COLUMN recent_logs, DROP COLUMN granted_capabilities;
