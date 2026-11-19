-- +goose Up
CREATE TABLE memory_clock (id boolean PRIMARY KEY DEFAULT true CHECK(id), epoch bigint NOT NULL DEFAULT 1);
INSERT INTO memory_clock DEFAULT VALUES;
CREATE TABLE memories (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 source_id uuid NOT NULL REFERENCES sources(id), thread_id uuid REFERENCES threads(id),
 subject text NOT NULL, fact_key text NOT NULL, body text NOT NULL,
 visibility text NOT NULL CHECK(visibility IN ('PRIVATE','GROUP_ONLY','SHAREABLE','BOT_PUBLIC')),
 allowed_group text NOT NULL DEFAULT '', external_allowed boolean NOT NULL DEFAULT false,
 revision bigint NOT NULL, active boolean NOT NULL DEFAULT true,
 source_event_id uuid REFERENCES events(id), valid_from timestamptz NOT NULL DEFAULT now(), valid_to timestamptz,
 CHECK((visibility='SHAREABLE')=(allowed_group<>'')),
 CHECK(visibility='BOT_PUBLIC' OR thread_id IS NOT NULL)
);
CREATE UNIQUE INDEX memory_active_key ON memories(source_id,thread_id,subject,fact_key,visibility,allowed_group) NULLS NOT DISTINCT WHERE active;
CREATE INDEX memory_visible ON memories(source_id,thread_id,subject) WHERE active;
CREATE TABLE memory_evidence (
 memory_id bigint NOT NULL REFERENCES memories(id), event_id uuid NOT NULL REFERENCES events(id), PRIMARY KEY(memory_id,event_id)
);
CREATE TABLE memory_suppressions (
 source_id uuid NOT NULL REFERENCES sources(id),thread_id uuid NOT NULL REFERENCES threads(id),
 subject text NOT NULL,fact_key text NOT NULL,created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(source_id,thread_id,subject,fact_key)
);
CREATE TABLE memory_hidden_events (event_id uuid PRIMARY KEY REFERENCES events(id));
CREATE TABLE memory_processed (event_id uuid PRIMARY KEY REFERENCES events(id));
CREATE TABLE memory_relations (
 source_id uuid NOT NULL REFERENCES sources(id),thread_id uuid NOT NULL REFERENCES threads(id),
 subject text NOT NULL, updated_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(source_id,thread_id,subject)
);
CREATE TABLE memory_collections (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),source_id uuid NOT NULL REFERENCES sources(id),
 thread_id uuid REFERENCES threads(id),owner_id text NOT NULL,scope text NOT NULL CHECK(scope IN ('PRIVATE','GROUP_ONLY','BOT_PUBLIC')),
 CHECK((scope='BOT_PUBLIC')=(thread_id IS NULL)),
 UNIQUE NULLS NOT DISTINCT (source_id,thread_id,owner_id,scope)
);
CREATE TABLE memory_artifacts (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,collection_id uuid NOT NULL REFERENCES memory_collections(id),
 name text NOT NULL, body text NOT NULL, sha256 text NOT NULL, expires_at timestamptz,
 external_allowed boolean NOT NULL DEFAULT false, version bigint NOT NULL DEFAULT 1, source_event_id uuid REFERENCES events(id),
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX memory_artifacts_collection ON memory_artifacts(collection_id,id);
CREATE TABLE memory_summaries (
 thread_id uuid PRIMARY KEY REFERENCES threads(id), epoch bigint NOT NULL, covered_seq bigint NOT NULL,
 revision bigint NOT NULL, body text NOT NULL, updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE memory_dependencies (
 kind text NOT NULL, derived_id text NOT NULL,resource_kind text NOT NULL,resource_id bigint NOT NULL,resource_revision bigint NOT NULL,
 PRIMARY KEY(kind,derived_id,resource_kind,resource_id)
);
CREATE TABLE memory_maintenance (
 source_id uuid PRIMARY KEY REFERENCES sources(id),event_cursor bigint NOT NULL DEFAULT 0,
 next_run_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE events ADD COLUMN memory_order bigint GENERATED ALWAYS AS IDENTITY;
CREATE INDEX events_memory_cursor ON events(source_id,memory_order);
ALTER TABLE outbox ADD COLUMN memory_epoch bigint;
ALTER TABLE turns ADD COLUMN context_archived_at timestamptz;
ALTER TABLE model_calls DROP CONSTRAINT model_calls_purpose_check;
ALTER TABLE model_calls ADD CONSTRAINT model_calls_purpose_check CHECK(purpose IN ('chat','probe','route','memory'));

-- +goose Down
DELETE FROM model_calls WHERE purpose='memory';
ALTER TABLE model_calls DROP CONSTRAINT model_calls_purpose_check;
ALTER TABLE model_calls ADD CONSTRAINT model_calls_purpose_check CHECK(purpose IN ('chat','probe','route'));
ALTER TABLE turns DROP COLUMN context_archived_at;
ALTER TABLE outbox DROP COLUMN memory_epoch;
DROP INDEX events_memory_cursor;
ALTER TABLE events DROP COLUMN memory_order;
DROP TABLE memory_maintenance,memory_dependencies,memory_summaries,memory_artifacts,memory_collections,memory_relations,memory_processed,memory_hidden_events,memory_suppressions,memory_evidence,memories,memory_clock;
