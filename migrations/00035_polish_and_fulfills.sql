-- +goose Up
ALTER TABLE external_plugins ADD COLUMN fulfills jsonb NOT NULL DEFAULT '[]' CHECK(jsonb_typeof(fulfills)='array');

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION clear_memory_products() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE revoke boolean;
BEGIN
 revoke:=TG_OP='DELETE';
 IF TG_OP='UPDATE' THEN
  revoke:=(OLD.active AND NOT NEW.active AND NEW.body='') OR (OLD.external_allowed AND NOT NEW.external_allowed) OR (OLD.visibility_level='chat_shareable' AND NEW.visibility_level='private_only')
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
-- +goose StatementEnd

-- +goose Down
ALTER TABLE external_plugins DROP COLUMN fulfills;

-- +goose StatementBegin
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
-- +goose StatementEnd
