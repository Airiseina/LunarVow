-- +goose Up
CREATE SEQUENCE memory_version_seq START 2;
CREATE TABLE memory_versions (
    source_id uuid NOT NULL REFERENCES sources(id), scope_key text NOT NULL,
    epoch bigint NOT NULL, PRIMARY KEY(source_id,scope_key)
);
-- The sequence allocates values without a shared row lock. Readers compare only
-- the user, conversation and published bot data they can actually use.
-- +goose StatementBegin
CREATE FUNCTION memory_epoch(p_source uuid,p_thread uuid,p_subject text) RETURNS bigint
LANGUAGE sql STABLE AS $$
    SELECT coalesce(max(epoch),1) FROM memory_versions WHERE source_id=p_source
        AND scope_key IN ('public','subject:'||p_subject,'thread:'||p_thread::text);
$$;
CREATE FUNCTION lock_memory_scope(p_source uuid,p_thread uuid,p_subject text) RETURNS void
LANGUAGE plpgsql AS $$
DECLARE lock_key bigint;
BEGIN
    FOR lock_key IN SELECT DISTINCT hashtextextended(p_source::text||'/'||k,605)
        FROM unnest(ARRAY['public','subject:'||p_subject,'thread:'||p_thread::text]) k
        WHERE k IS NOT NULL ORDER BY 1
    LOOP
        PERFORM pg_advisory_xact_lock_shared(lock_key);
    END LOOP;
END;
$$;
CREATE FUNCTION bump_memory_scope(p_source uuid,p_scope text) RETURNS void
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended(p_source::text||'/'||p_scope,605));
    INSERT INTO memory_versions VALUES(p_source,p_scope,nextval('memory_version_seq'))
        ON CONFLICT(source_id,scope_key) DO UPDATE SET epoch=excluded.epoch;
END;
$$;
CREATE FUNCTION memory_audience(p_visibility text,p_thread uuid,p_subject text) RETURNS text
LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE WHEN p_visibility='BOT_PUBLIC' THEN 'public'
        WHEN p_visibility='GROUP_ONLY' THEN 'thread:'||p_thread::text ELSE 'subject:'||p_subject END;
$$;
-- +goose StatementEnd
UPDATE outbox SET memory_epoch=CASE WHEN memory_epoch=(SELECT epoch FROM memory_clock) THEN 1 ELSE -1 END
    WHERE memory_epoch IS NOT NULL;
DELETE FROM memory_summaries;
DROP TRIGGER memory_visibility_changed ON user_memories;
DROP TRIGGER memory_friend_gate ON qq_relations;
DROP TRIGGER memory_group_gate ON qq_group_activity;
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
CREATE FUNCTION invalidate_scoped_memory() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE p_source uuid; p_thread uuid; p_subject text; p_scope text;
BEGIN
    IF TG_TABLE_NAME='qq_relations' THEN
        p_source:=NEW.source_id;
        p_subject:=NEW.actor_id;
        p_scope:='subject:'||p_subject;
    ELSIF TG_TABLE_NAME='qq_group_activity' THEN
        p_thread:=NEW.thread_id;
        SELECT s.id INTO p_source FROM threads t JOIN sources s
            ON t.logical_key='qq:'||s.account_id||':group:'||t.group_id AND s.kind='qq_onebot11' WHERE t.id=p_thread;
        p_scope:='thread:'||p_thread::text;
    ELSIF TG_TABLE_NAME='memory_hidden_events' THEN
        SELECT e.source_id,e.thread_id,e.actor_id,CASE WHEN t.kind='group' THEN 'thread:'||e.thread_id::text ELSE 'subject:'||e.actor_id END
            INTO p_source,p_thread,p_subject,p_scope FROM events e JOIN threads t ON t.id=e.thread_id WHERE e.id=NEW.event_id;
    ELSE
        SELECT source_id,thread_id,owner_id,memory_audience(scope,thread_id,owner_id)
            INTO p_source,p_thread,p_subject,p_scope FROM memory_collections WHERE id=OLD.collection_id;
    END IF;
    PERFORM bump_memory_scope(p_source,p_scope);
    IF TG_TABLE_NAME IN ('qq_relations','qq_group_activity') THEN
        UPDATE memory_watermarks w SET generation=generation+1,retry_at='-infinity'
        WHERE w.source_id=p_source AND EXISTS(SELECT FROM user_memories m
            WHERE m.source_id=w.source_id AND m.scope_key=w.scope_key
            AND ((p_subject IS NOT NULL AND m.subject=p_subject) OR (p_thread IS NOT NULL AND m.thread_id=p_thread)));
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER memory_friend_gate AFTER UPDATE OF score ON qq_relations FOR EACH ROW
    WHEN (OLD.score>=60 AND NEW.score<60) EXECUTE FUNCTION invalidate_scoped_memory();
CREATE TRIGGER memory_group_gate AFTER UPDATE OF score ON qq_group_activity FOR EACH ROW
    WHEN (OLD.score>=0 AND NEW.score<0) EXECUTE FUNCTION invalidate_scoped_memory();
CREATE TRIGGER memory_hide_scope AFTER INSERT ON memory_hidden_events FOR EACH ROW EXECUTE FUNCTION invalidate_scoped_memory();
CREATE TRIGGER memory_artifact_scope AFTER DELETE OR UPDATE OF body,external_allowed,version,expires_at ON memory_artifacts
    FOR EACH ROW EXECUTE FUNCTION invalidate_scoped_memory();
ALTER TABLE qq_messages ADD COLUMN sender_name text NOT NULL DEFAULT '';
-- Older deployments may have a redundant image switch. The conversation's
-- collect setting is authoritative and survives this migration.
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS(SELECT FROM information_schema.columns WHERE table_schema=current_schema()
        AND table_name='qq_media_scopes' AND column_name='collect_images') THEN
        UPDATE qq_media_scopes SET collect_images=collect;
        ALTER TABLE qq_media_scopes DROP COLUMN collect_images;
    END IF;
END $$;
-- +goose StatementEnd
UPDATE qq_media_items SET vision_state='queued' WHERE blob_sha IS NOT NULL AND state='pending' AND vision_state='';

-- +goose Down
ALTER TABLE qq_messages DROP COLUMN sender_name;
DROP TRIGGER memory_artifact_scope ON memory_artifacts;
DROP TRIGGER memory_hide_scope ON memory_hidden_events;
DROP TRIGGER memory_friend_gate ON qq_relations;
DROP TRIGGER memory_group_gate ON qq_group_activity;
DROP FUNCTION invalidate_scoped_memory();
CREATE TRIGGER memory_visibility_changed AFTER UPDATE OF visibility_level ON user_memories
    FOR EACH ROW WHEN (OLD.visibility_level IS DISTINCT FROM NEW.visibility_level) EXECUTE FUNCTION invalidate_memory_visibility();
CREATE TRIGGER memory_friend_gate AFTER UPDATE OF score ON qq_relations FOR EACH ROW
    WHEN (OLD.score>=60 AND NEW.score<60) EXECUTE FUNCTION invalidate_memory_visibility();
CREATE TRIGGER memory_group_gate AFTER UPDATE OF score ON qq_group_activity FOR EACH ROW
    WHEN (OLD.score>=0 AND NEW.score<0) EXECUTE FUNCTION invalidate_memory_visibility();
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION clear_memory_products() RETURNS trigger LANGUAGE plpgsql AS $$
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
UPDATE memory_clock SET epoch=epoch+1;
DELETE FROM memory_summaries;
DROP FUNCTION memory_audience(text,uuid,text);
DROP FUNCTION bump_memory_scope(uuid,text);
DROP FUNCTION lock_memory_scope(uuid,uuid,text);
DROP FUNCTION memory_epoch(uuid,uuid,text);
DROP TABLE memory_versions;
DROP SEQUENCE memory_version_seq;
