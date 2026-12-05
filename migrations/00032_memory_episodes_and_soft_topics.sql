-- +goose Up
ALTER TABLE qq_topic_members DROP CONSTRAINT qq_topic_members_basis_check,
 ADD CONSTRAINT qq_topic_members_basis_check CHECK(basis IN ('start','reference','supplement','term_match','mention','continuity'));
CREATE TABLE memory_runtime_config(singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton),raptor_enabled boolean,graph_enabled boolean);
INSERT INTO memory_runtime_config(singleton) VALUES(true);
ALTER TABLE memory_watermarks ADD COLUMN dirty_count int NOT NULL DEFAULT 0,ADD COLUMN last_compressed_at timestamptz;
CREATE TABLE memory_episodes(
 id bigserial PRIMARY KEY,source_id uuid NOT NULL REFERENCES sources(id),thread_id uuid NOT NULL REFERENCES threads(id),topic_id uuid REFERENCES qq_topics(id),
 subject text NOT NULL,visibility text NOT NULL CHECK(visibility IN ('PRIVATE','GROUP_ONLY')),visibility_level text NOT NULL CHECK(visibility_level IN ('private_only','chat_shareable')),
 participant_ids text[] NOT NULL DEFAULT '{}',started_at timestamptz NOT NULL,ended_at timestamptz NOT NULL,
 summary text NOT NULL,search_text text NOT NULL,embedding real[],source_event_ids uuid[] NOT NULL DEFAULT '{}',created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX memory_episodes_thread ON memory_episodes(source_id,thread_id,ended_at DESC);
CREATE INDEX memory_episodes_participants ON memory_episodes USING gin(participant_ids);
CREATE INDEX memory_episodes_events ON memory_episodes USING gin(source_event_ids);
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT FROM pg_extension WHERE extname='vector') THEN
  ALTER TABLE memory_episodes ADD COLUMN dense vector GENERATED ALWAYS AS (embedding::vector) STORED;
  CREATE INDEX memory_episodes_cosine ON memory_episodes USING hnsw((dense::vector(1536)) vector_cosine_ops) WHERE cardinality(embedding)=1536;
 END IF;
 IF EXISTS(SELECT FROM pg_extension WHERE extname='pg_textsearch') AND EXISTS(SELECT FROM pg_ts_config WHERE cfgname='jiebacfg') THEN
  EXECUTE 'CREATE INDEX memory_episodes_bm25 ON memory_episodes USING bm25(search_text) WITH (text_config=''public.jiebacfg'')';
 END IF;
END $$;
CREATE OR REPLACE FUNCTION clear_memory_products() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE revoke boolean;
BEGIN
 revoke:=TG_OP='DELETE';
 IF TG_OP='UPDATE' THEN
  revoke:=(OLD.external_allowed AND NOT NEW.external_allowed) OR (OLD.visibility_level='chat_shareable' AND NEW.visibility_level='private_only')
   OR (OLD.active AND NOT NEW.active AND (EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=OLD.source_event_id)
    OR EXISTS(SELECT FROM memory_suppressions x WHERE x.source_id=OLD.source_id AND x.thread_id=OLD.thread_id AND x.subject=OLD.subject AND x.fact_key=OLD.fact_key AND restriction='forget')));
 END IF;
 DELETE FROM memory_embeddings WHERE memory_id=OLD.id;
 DELETE FROM topic_summaries WHERE source_id=OLD.source_id AND evidence @> ARRAY[OLD.id];
 DELETE FROM memory_graph_edges WHERE source_id=OLD.source_id AND evidence @> ARRAY[OLD.id];
 IF revoke THEN
  DELETE FROM user_persona_nav WHERE source_id=OLD.source_id AND evidence @> ARRAY[OLD.id];
  DELETE FROM raptor_summary_nodes WHERE source_id=OLD.source_id AND evidence @> ARRAY[OLD.id];
  UPDATE memory_watermarks SET retry_at='-infinity' WHERE source_id=OLD.source_id AND scope_key=OLD.scope_key;
  PERFORM bump_memory_scope(OLD.source_id,memory_audience(OLD.visibility,OLD.thread_id,OLD.subject));
 END IF;
 RETURN NULL;
END $$;
CREATE OR REPLACE FUNCTION dirty_memory_scope() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP<>'INSERT' AND OLD.external_allowed THEN
  INSERT INTO memory_watermarks(source_id,scope_key,dirty_count) VALUES(OLD.source_id,OLD.scope_key,1)
  ON CONFLICT(source_id,scope_key) DO UPDATE SET generation=memory_watermarks.generation+1,dirty_count=memory_watermarks.dirty_count+1,retry_at='-infinity';
 END IF;
 IF TG_OP<>'DELETE' AND NEW.active AND NEW.external_allowed AND (TG_OP='INSERT' OR NOT OLD.external_allowed OR OLD.scope_key IS DISTINCT FROM NEW.scope_key) THEN
  INSERT INTO memory_watermarks(source_id,scope_key,dirty_count) VALUES(NEW.source_id,NEW.scope_key,1)
  ON CONFLICT(source_id,scope_key) DO UPDATE SET generation=memory_watermarks.generation+1,dirty_count=memory_watermarks.dirty_count+1,retry_at='-infinity';
 END IF;
 RETURN NULL;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE memory_episodes,memory_runtime_config;
ALTER TABLE memory_watermarks DROP COLUMN dirty_count,DROP COLUMN last_compressed_at;
UPDATE qq_topic_members SET basis='term_match' WHERE basis IN ('mention','continuity');
ALTER TABLE qq_topic_members DROP CONSTRAINT qq_topic_members_basis_check,
 ADD CONSTRAINT qq_topic_members_basis_check CHECK(basis IN ('start','reference','supplement','term_match'));
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION clear_memory_products() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM memory_embeddings WHERE memory_id=OLD.id;
    DELETE FROM topic_summaries WHERE source_id=OLD.source_id AND scope_key=OLD.scope_key;
    DELETE FROM user_persona_nav WHERE source_id=OLD.source_id AND scope_key=OLD.scope_key;
    DELETE FROM raptor_summary_nodes WHERE source_id=OLD.source_id AND scope_key=OLD.scope_key;
    DELETE FROM memory_graph_edges WHERE source_id=OLD.source_id AND scope_key=OLD.scope_key;
    PERFORM bump_memory_scope(OLD.source_id,memory_audience(OLD.visibility,OLD.thread_id,OLD.subject));
    IF TG_OP='UPDATE' AND (NEW.source_id,NEW.thread_id,NEW.subject,NEW.visibility)
        IS DISTINCT FROM (OLD.source_id,OLD.thread_id,OLD.subject,OLD.visibility) THEN
        PERFORM bump_memory_scope(NEW.source_id,memory_audience(NEW.visibility,NEW.thread_id,NEW.subject));
    END IF;
    RETURN NULL;
END;
$$;
CREATE OR REPLACE FUNCTION dirty_memory_scope() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP <> 'INSERT' AND OLD.external_allowed THEN
        INSERT INTO memory_watermarks(source_id,scope_key) VALUES(OLD.source_id,OLD.scope_key)
        ON CONFLICT(source_id,scope_key) DO UPDATE SET generation=memory_watermarks.generation+1,retry_at='-infinity';
    END IF;
    IF TG_OP <> 'DELETE' AND NEW.active AND NEW.external_allowed THEN
        INSERT INTO memory_watermarks(source_id,scope_key) VALUES(NEW.source_id,NEW.scope_key)
        ON CONFLICT(source_id,scope_key) DO UPDATE SET generation=memory_watermarks.generation+1,retry_at='-infinity';
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
