-- +goose Up
ALTER TABLE qq_media_items DROP CONSTRAINT qq_media_items_check,
    ADD COLUMN platform_ref jsonb, ADD COLUMN capture_attempts integer NOT NULL DEFAULT 0,
    ADD COLUMN capture_after timestamptz NOT NULL DEFAULT now(),
    ADD CHECK (state='revoked' OR num_nonnulls(blob_sha,face_id,platform_ref)=1);
CREATE INDEX qq_media_capture_due ON qq_media_items(source_id,capture_after)
    WHERE platform_ref->>'type'='image' AND state<>'revoked' AND capture_attempts<3;
ALTER TABLE events ADD COLUMN proactive_until timestamptz;
-- Named proposals can be superseded or forgotten before the classifier returns.
ALTER TABLE jobs ADD COLUMN memory_key text;
ALTER TABLE memory_suppressions ADD COLUMN restriction text NOT NULL DEFAULT 'forget'
    CHECK (restriction IN ('forget','private'));
ALTER TABLE user_memories ADD COLUMN bot_shareable boolean NOT NULL DEFAULT false,
    ADD COLUMN review_after timestamptz NOT NULL DEFAULT '-infinity',
    DROP CONSTRAINT user_memories_trajectory_state_check,
    ADD CHECK (trajectory_state IN ('candidate','cold','consolidated','deferred'));

-- Keep a revisioned original outside the working set. The active row retains the
-- searchable projection and owns all grants, citations and revocation decisions.
CREATE TABLE user_memory_cold (
    memory_id bigint PRIMARY KEY REFERENCES user_memories(id) ON DELETE CASCADE,
    revision bigint NOT NULL, original_body text NOT NULL, original_card jsonb NOT NULL,
    archived_at timestamptz NOT NULL DEFAULT now()
);
-- Only the working-set state is targeted by the archiver's UPDATE. The privacy
-- triggers on explicit edits still run for corrections, revocations and deletion.
-- +goose StatementBegin
CREATE FUNCTION archive_memory_payload() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.active AND NEW.trajectory_state IN ('cold','consolidated','deferred') THEN
        INSERT INTO user_memory_cold(memory_id,revision,original_body,original_card)
            VALUES(OLD.id,OLD.revision,OLD.body,OLD.card) ON CONFLICT(memory_id) DO NOTHING;
        SELECT CASE WHEN NEW.trajectory_state='cold' THEN '' ELSE left(c.original_body,160) END INTO NEW.body FROM user_memory_cold c WHERE c.memory_id=OLD.id;
        NEW.card := '{}';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER memory_archive_payload BEFORE UPDATE OF trajectory_state ON user_memories
    FOR EACH ROW EXECUTE FUNCTION archive_memory_payload();
UPDATE user_memories SET trajectory_state='cold' WHERE active AND trajectory_state='cold';
CREATE VIEW memory_fact_contents AS SELECT m.*,
    coalesce(c.original_body,m.body) AS full_body,coalesce(c.original_card,m.card) AS full_card
    FROM user_memories m LEFT JOIN user_memory_cold c ON c.memory_id=m.id AND c.revision=m.revision;
-- +goose StatementBegin
CREATE FUNCTION clear_cold_memory() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT NEW.active OR OLD.revision<>NEW.revision OR OLD.body<>NEW.body OR OLD.card<>NEW.card THEN
        DELETE FROM user_memory_cold WHERE memory_id=OLD.id;
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER memory_forget_cold AFTER UPDATE OF active,body,card,revision ON user_memories
    FOR EACH ROW EXECUTE FUNCTION clear_cold_memory();

ALTER FUNCTION install_memory_search() RENAME TO install_fact_memory_search;
-- +goose StatementBegin
CREATE FUNCTION install_memory_search() RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    PERFORM install_fact_memory_search();
    IF EXISTS(SELECT FROM pg_extension WHERE extname='vector') THEN
        EXECUTE 'ALTER TABLE raptor_summary_nodes ADD COLUMN IF NOT EXISTS dense vector GENERATED ALWAYS AS (embedding::vector) STORED';
        EXECUTE 'CREATE INDEX IF NOT EXISTS raptor_nodes_cosine_1536 ON raptor_summary_nodes USING hnsw ((dense::vector(1536)) vector_cosine_ops) WHERE cardinality(embedding)=1536';
    END IF;
END;
$$;
-- +goose StatementEnd
SELECT install_memory_search();

-- +goose Down
UPDATE qq_media_items SET state='revoked',revision=revision+1 WHERE platform_ref IS NOT NULL;
DROP INDEX qq_media_capture_due;
ALTER TABLE qq_media_items DROP CONSTRAINT qq_media_items_check,DROP COLUMN platform_ref,DROP COLUMN capture_attempts,DROP COLUMN capture_after,
    ADD CHECK (state='revoked' OR ((blob_sha IS NULL)<>(face_id IS NULL)));
DROP FUNCTION install_memory_search();
ALTER FUNCTION install_fact_memory_search() RENAME TO install_memory_search;
DROP INDEX IF EXISTS raptor_nodes_cosine_1536;
ALTER TABLE raptor_summary_nodes DROP COLUMN IF EXISTS dense;
DROP TRIGGER memory_forget_cold ON user_memories;
DROP FUNCTION clear_cold_memory();
DROP VIEW memory_fact_contents;
DROP TRIGGER memory_archive_payload ON user_memories;
DROP FUNCTION archive_memory_payload();
UPDATE user_memories m SET body=c.original_body,card=c.original_card FROM user_memory_cold c WHERE c.memory_id=m.id AND c.revision=m.revision;
DROP TABLE user_memory_cold;
UPDATE user_memories SET trajectory_state=CASE WHEN fact_key LIKE '对话片段·%' THEN 'candidate' END WHERE trajectory_state IN ('consolidated','deferred');
ALTER TABLE user_memories DROP CONSTRAINT user_memories_trajectory_state_check,
    ADD CHECK (trajectory_state IN ('candidate','cold')), DROP COLUMN bot_shareable, DROP COLUMN review_after;
UPDATE events SET chat_pending=false WHERE kind='qq_dm_open';
ALTER TABLE events DROP COLUMN proactive_until;
ALTER TABLE jobs DROP COLUMN memory_key;
DELETE FROM memory_suppressions WHERE restriction='private';
ALTER TABLE memory_suppressions DROP COLUMN restriction;
