-- +goose Up
ALTER TABLE memories RENAME TO user_memories;
ALTER TABLE user_memories
    ADD COLUMN note_format text NOT NULL DEFAULT 'simple_note'
        CHECK (note_format IN ('simple_note','enhanced_note','json_card','advanced_json_card')),
    ADD COLUMN memory_type text NOT NULL DEFAULT 'semantic'
        CHECK (memory_type IN ('semantic','episodic','procedural')),
    ADD COLUMN card jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(card)='object'),
    ADD COLUMN hits bigint NOT NULL DEFAULT 0,
    ADD COLUMN last_access timestamptz,
    ADD COLUMN trajectory_state text CHECK (trajectory_state IN ('candidate','cold')),
    ADD COLUMN search_text text GENERATED ALWAYS AS (fact_key || ' ' || body) STORED,
    ADD COLUMN scope_key text GENERATED ALWAYS AS (
        coalesce(thread_id,source_id)::text || '/' || subject || '/' || visibility || '/' || allowed_group || '/' || visibility_level
    ) STORED;
CREATE VIEW memories AS SELECT id,source_id,thread_id,subject,fact_key,body,visibility,allowed_group,
    external_allowed,revision,active,source_event_id,valid_from,valid_to,visibility_level FROM user_memories;
CREATE INDEX user_memories_scope ON user_memories(source_id,scope_key,id) WHERE active AND external_allowed;
CREATE INDEX user_memories_metadata ON user_memories(source_id,subject,visibility_level,memory_type,valid_from DESC) WHERE active AND external_allowed;
CREATE INDEX user_memories_cards ON user_memories USING gin(card jsonb_path_ops) WHERE active AND card<>'{}';

ALTER TABLE qq_messages ADD COLUMN night_staged boolean NOT NULL DEFAULT false;
CREATE TABLE memory_night_runs (
    source_id uuid PRIMARY KEY REFERENCES sources(id), event_cursor bigint NOT NULL DEFAULT 0, archive_cursor bigint NOT NULL DEFAULT 0
);
-- Keep the hot ingress row and its delivery keys; move only the heavy payload.
CREATE TABLE conversation_messages_cold (
    event_id uuid PRIMARY KEY REFERENCES qq_messages(event_id), text_body text NOT NULL, segments jsonb NOT NULL,
    archived_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE conversation_replies_cold (
    action_id uuid PRIMARY KEY REFERENCES actions(id), event_id uuid NOT NULL REFERENCES events(id),
    segments jsonb NOT NULL, archived_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX conversation_replies_event ON conversation_replies_cold(event_id);
CREATE VIEW conversation_messages AS
    SELECT e.id AS event_id,e.source_id,e.thread_id,e.actor_id,e.received_at,e.seq,tm.topic_id,q.memory_eligible,
        coalesce(c.text_body,q.text_body) AS text_body,coalesce(c.segments,q.segments) AS segments,
        c.event_id IS NOT NULL AS archived,'user'::text AS role,NULL::uuid AS action_id
    FROM events e JOIN qq_messages q ON q.event_id=e.id LEFT JOIN qq_topic_members tm ON tm.event_id=e.id
    LEFT JOIN conversation_messages_cold c ON c.event_id=e.id
    UNION ALL
    SELECT e.id,e.source_id,e.thread_id,a.actor_account,coalesce(anchor.created_at,o.created_at),coalesce(tr.input_watermark,e.seq),tm.topic_id,q.memory_eligible,
        coalesce(c.segments#>>'{0,data,text}',o.payload#>>'{message,0,data,text}',''),coalesce(c.segments,o.payload->'message','[]'),
        c.action_id IS NOT NULL,'assistant'::text,a.id
    FROM actions a JOIN outbox o ON o.action_id=a.id AND o.status='confirmed'
    LEFT JOIN turns tr ON tr.id=a.turn_id LEFT JOIN tickets k ON k.id=a.ticket_id
    JOIN events e ON e.id=coalesce(tr.input_event_id,k.origin_event_id,a.event_id) JOIN qq_messages q ON q.event_id=e.id
    LEFT JOIN message_anchors anchor ON anchor.source_id=e.source_id AND anchor.thread_id=e.thread_id AND anchor.platform_message_id=o.platform_message_id
    LEFT JOIN qq_topic_members tm ON tm.event_id=e.id LEFT JOIN conversation_replies_cold c ON c.action_id=a.id
    WHERE tr.id IS NOT NULL OR k.workflow='chat.lookup.v1';

-- The three products have independent checkpoints. Changing audience dirties both scopes.
CREATE TABLE memory_watermarks (
    source_id uuid NOT NULL REFERENCES sources(id),scope_key text NOT NULL, generation bigint NOT NULL DEFAULT 1,
    compressed bigint NOT NULL DEFAULT 0,raptor bigint NOT NULL DEFAULT 0,graph bigint NOT NULL DEFAULT 0,
    vector_space text NOT NULL DEFAULT '', fence bigint NOT NULL DEFAULT 0,
    next_review_at timestamptz NOT NULL DEFAULT 'infinity',lease_until timestamptz, retry_at timestamptz NOT NULL DEFAULT '-infinity', updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY(source_id,scope_key)
);
INSERT INTO memory_watermarks(source_id,scope_key)
    SELECT DISTINCT source_id,scope_key FROM user_memories WHERE active AND external_allowed;
-- +goose StatementBegin
CREATE FUNCTION dirty_memory_scope() RETURNS trigger LANGUAGE plpgsql AS $$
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
CREATE TRIGGER memory_scope_changed AFTER INSERT OR DELETE OR UPDATE OF active,body,card,revision,external_allowed,
    fact_key,thread_id,subject,visibility,allowed_group,visibility_level ON user_memories
    FOR EACH ROW EXECUTE FUNCTION dirty_memory_scope();

CREATE TABLE memory_embeddings (
    memory_id bigint PRIMARY KEY REFERENCES user_memories(id) ON DELETE CASCADE, revision bigint NOT NULL,
    space text NOT NULL, embedding real[] NOT NULL CHECK (cardinality(embedding) BETWEEN 1 AND 4096)
);
CREATE TABLE topic_summaries (
    source_id uuid NOT NULL,scope_key text NOT NULL,generation bigint NOT NULL,cluster integer NOT NULL,
    body text NOT NULL,evidence bigint[] NOT NULL CHECK(cardinality(evidence)>0),topics uuid[] NOT NULL DEFAULT '{}',
    PRIMARY KEY(source_id,scope_key,cluster), FOREIGN KEY(source_id,scope_key) REFERENCES memory_watermarks ON DELETE CASCADE
);
CREATE TABLE user_persona_nav (
    source_id uuid NOT NULL,scope_key text NOT NULL,generation bigint NOT NULL,body text NOT NULL,
    evidence bigint[] NOT NULL CHECK(cardinality(evidence)>0),PRIMARY KEY(source_id,scope_key),
    FOREIGN KEY(source_id,scope_key) REFERENCES memory_watermarks ON DELETE CASCADE
);
CREATE TABLE raptor_summary_nodes (
    source_id uuid NOT NULL,scope_key text NOT NULL,generation bigint NOT NULL,node integer NOT NULL,
    parent integer,level integer NOT NULL,body text NOT NULL,embedding real[] NOT NULL, evidence bigint[] NOT NULL,
    PRIMARY KEY(source_id,scope_key,node), FOREIGN KEY(source_id,scope_key) REFERENCES memory_watermarks ON DELETE CASCADE
);
CREATE INDEX raptor_children ON raptor_summary_nodes(source_id,scope_key,parent);
CREATE TABLE memory_graph_edges (
    source_id uuid NOT NULL,scope_key text NOT NULL,generation bigint NOT NULL,
    head text NOT NULL,relation text NOT NULL,tail text NOT NULL,evidence bigint[] NOT NULL,
    PRIMARY KEY(source_id,scope_key,head,relation,tail), FOREIGN KEY(source_id,scope_key) REFERENCES memory_watermarks ON DELETE CASCADE
);
CREATE INDEX memory_edges_tail ON memory_graph_edges(source_id,tail);
CREATE INDEX memory_edges_head ON memory_graph_edges(source_id,head);

-- Revocation takes effect even for cached summaries and remote calls already in flight.
-- +goose StatementBegin
CREATE FUNCTION clear_memory_products() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM memory_embeddings WHERE memory_id=OLD.id;
    DELETE FROM topic_summaries WHERE source_id=OLD.source_id AND scope_key=OLD.scope_key;
    DELETE FROM user_persona_nav WHERE source_id=OLD.source_id AND scope_key=OLD.scope_key;
    DELETE FROM raptor_summary_nodes WHERE source_id=OLD.source_id AND scope_key=OLD.scope_key;
    DELETE FROM memory_graph_edges WHERE source_id=OLD.source_id AND scope_key=OLD.scope_key;
    IF TG_OP='DELETE' OR OLD.visibility_level=NEW.visibility_level THEN
        UPDATE memory_clock SET epoch=epoch+1;
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER memory_remove_products AFTER DELETE OR UPDATE OF active,external_allowed,visibility_level,body,card,
    revision,subject,thread_id,visibility,allowed_group ON user_memories FOR EACH ROW EXECUTE FUNCTION clear_memory_products();
CREATE TRIGGER memory_friend_gate AFTER UPDATE OF score ON qq_relations FOR EACH ROW
    WHEN (OLD.score>=60 AND NEW.score<60) EXECUTE FUNCTION invalidate_memory_visibility();
CREATE TRIGGER memory_group_gate AFTER UPDATE OF score ON qq_group_activity FOR EACH ROW
    WHEN (OLD.score>=0 AND NEW.score<0) EXECUTE FUNCTION invalidate_memory_visibility();

-- The administrator installs extensions. Call this again after upgrading a plain PG installation.
-- +goose StatementBegin
CREATE FUNCTION install_memory_search() RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS(SELECT FROM pg_extension WHERE extname='vector') THEN
        EXECUTE 'ALTER TABLE memory_embeddings ADD COLUMN IF NOT EXISTS dense vector GENERATED ALWAYS AS (embedding::vector) STORED';
    END IF;
    IF EXISTS(SELECT FROM pg_extension WHERE extname='pg_textsearch') AND EXISTS(SELECT FROM pg_ts_config WHERE cfgnamespace='public'::regnamespace AND cfgname='jiebacfg') THEN
        EXECUTE 'CREATE INDEX IF NOT EXISTS user_memories_bm25 ON user_memories USING bm25(search_text)
                 WITH (text_config=''public.jiebacfg'') WHERE active AND external_allowed';
    END IF;
END;
$$;
-- +goose StatementEnd
SELECT install_memory_search();

-- +goose Down
UPDATE outbox o SET payload=jsonb_set(o.payload,'{message}',c.segments,true) FROM conversation_replies_cold c WHERE o.action_id=c.action_id;
UPDATE qq_messages q SET text_body=c.text_body,segments=c.segments FROM conversation_messages_cold c WHERE c.event_id=q.event_id;
DROP TRIGGER memory_group_gate ON qq_group_activity;
DROP TRIGGER memory_friend_gate ON qq_relations;
DROP TRIGGER memory_remove_products ON user_memories;
DROP FUNCTION clear_memory_products();
DROP FUNCTION install_memory_search();
DROP TABLE memory_graph_edges,raptor_summary_nodes,user_persona_nav,topic_summaries,memory_embeddings;
DROP TRIGGER memory_scope_changed ON user_memories;
DROP FUNCTION dirty_memory_scope();
DROP TABLE memory_watermarks;
DROP VIEW conversation_messages;
DROP TABLE memory_night_runs;
ALTER TABLE qq_messages DROP COLUMN night_staged;
DROP TABLE conversation_replies_cold,conversation_messages_cold;
DROP VIEW memories;
DROP INDEX IF EXISTS user_memories_bm25;
UPDATE user_memories SET active=false,valid_to=now() WHERE active AND trajectory_state='cold';
ALTER TABLE user_memories DROP COLUMN scope_key,DROP COLUMN search_text,DROP COLUMN trajectory_state,DROP COLUMN last_access,DROP COLUMN hits,
    DROP COLUMN card,DROP COLUMN memory_type,DROP COLUMN note_format;
ALTER TABLE user_memories RENAME TO memories;
UPDATE memory_clock SET epoch=epoch+1;
