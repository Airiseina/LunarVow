-- +goose Up
ALTER TABLE model_calls DROP CONSTRAINT model_calls_purpose_check,
 ADD CONSTRAINT model_calls_purpose_check CHECK(purpose IN ('chat','probe','route','memory','vision','plugin','rsi','embedding','reranker','briefing'));
CREATE TABLE briefing_config (
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton),
 enabled boolean NOT NULL DEFAULT false,
 push_time_bj text NOT NULL DEFAULT '21:30',
 topics jsonb NOT NULL DEFAULT '[]' CHECK(jsonb_typeof(topics)='array'),
 max_items int NOT NULL DEFAULT 10 CHECK(max_items BETWEEN 3 AND 30),
 fetch_article_body boolean NOT NULL DEFAULT false,
 last_scheduled_day text NOT NULL DEFAULT '',
 updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO briefing_config(singleton) VALUES(true);
CREATE TABLE briefing_sources (
 id bigserial PRIMARY KEY, name text NOT NULL, kind text NOT NULL CHECK(kind IN ('rss','hot_json')),
 url text NOT NULL, topic_hint text NOT NULL DEFAULT '', enabled boolean NOT NULL DEFAULT true,
 created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE briefing_recipients (
 id bigserial PRIMARY KEY, source_id uuid NOT NULL REFERENCES sources(id),
 kind text NOT NULL CHECK(kind IN ('dm','group')), target_id text NOT NULL, enabled boolean NOT NULL DEFAULT true,
 UNIQUE(source_id,kind,target_id)
);
CREATE TABLE briefing_seen_items (
 source_id uuid NOT NULL REFERENCES sources(id), dedup_hash text NOT NULL, canonical_url text NOT NULL DEFAULT '',
 title text NOT NULL DEFAULT '', seen_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(source_id,dedup_hash)
);
CREATE TABLE briefing_runs (
 id bigserial PRIMARY KEY, source_id uuid NOT NULL REFERENCES sources(id),
 trigger_kind text NOT NULL CHECK(trigger_kind IN ('scheduled','manual')), state text NOT NULL DEFAULT 'running',
 item_count int NOT NULL DEFAULT 0, summary_json jsonb NOT NULL DEFAULT '{}', delivery_report jsonb NOT NULL DEFAULT '[]',
 error text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(), finished_at timestamptz
);
CREATE INDEX briefing_runs_source ON briefing_runs(source_id,id DESC);
-- An independent outbox keeps public broadcasts out of chat history, affinity and RSI.
CREATE TABLE briefing_deliveries (
 id bigserial PRIMARY KEY, run_id bigint NOT NULL REFERENCES briefing_runs(id) ON DELETE CASCADE,
 kind text NOT NULL CHECK(kind IN ('dm','group')), target_id text NOT NULL,
 state text NOT NULL DEFAULT 'queued', operation text NOT NULL, payload jsonb NOT NULL, fallback_text text NOT NULL,
 fallback_used boolean NOT NULL DEFAULT false, attempts int NOT NULL DEFAULT 0,
 code text NOT NULL DEFAULT '', receipt text NOT NULL DEFAULT '', lease_until timestamptz,
 UNIQUE(run_id,kind,target_id)
);
CREATE INDEX briefing_pending ON briefing_deliveries(id) WHERE state IN ('queued','sending');
ALTER TABLE admin_triggers DROP CONSTRAINT admin_triggers_kind_check,
 ADD CONSTRAINT admin_triggers_kind_check CHECK(kind IN ('memory','group','dm','rsi','sticker_patrol','briefing'));

-- +goose Down
DELETE FROM model_calls WHERE purpose='briefing';
ALTER TABLE model_calls DROP CONSTRAINT model_calls_purpose_check,
 ADD CONSTRAINT model_calls_purpose_check CHECK(purpose IN ('chat','probe','route','memory','vision','plugin','rsi','embedding','reranker'));
DELETE FROM admin_triggers WHERE kind='briefing';
ALTER TABLE admin_triggers DROP CONSTRAINT admin_triggers_kind_check,
 ADD CONSTRAINT admin_triggers_kind_check CHECK(kind IN ('memory','group','dm','rsi','sticker_patrol'));
DROP TABLE briefing_deliveries,briefing_runs,briefing_seen_items,briefing_recipients,briefing_sources,briefing_config;
