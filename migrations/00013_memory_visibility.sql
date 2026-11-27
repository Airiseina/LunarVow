-- +goose Up
ALTER TABLE memories ADD COLUMN visibility_level text NOT NULL DEFAULT 'private_only'
    CHECK (visibility_level IN ('private_only','chat_shareable'));
UPDATE memories SET visibility_level='chat_shareable'
    WHERE visibility IN ('GROUP_ONLY','SHAREABLE','BOT_PUBLIC');
CREATE INDEX memory_group_visible ON memories(source_id,subject,valid_from DESC)
    WHERE active AND visibility_level='chat_shareable';
UPDATE memory_clock SET epoch=epoch+1;
-- +goose StatementBegin
CREATE FUNCTION invalidate_memory_visibility() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE memory_clock SET epoch=epoch+1;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER memory_visibility_changed AFTER UPDATE OF visibility_level ON memories
    FOR EACH ROW WHEN (OLD.visibility_level IS DISTINCT FROM NEW.visibility_level)
    EXECUTE FUNCTION invalidate_memory_visibility();

-- +goose Down
DROP TRIGGER memory_visibility_changed ON memories;
DROP FUNCTION invalidate_memory_visibility();
-- An older reader does not understand a private override on a formerly shared row.
UPDATE memories SET active=false,valid_to=now() WHERE active AND visibility_level='private_only'
    AND visibility IN ('GROUP_ONLY','SHAREABLE','BOT_PUBLIC');
UPDATE memory_clock SET epoch=epoch+1;
DROP INDEX memory_group_visible;
ALTER TABLE memories DROP COLUMN visibility_level;
