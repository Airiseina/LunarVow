-- +goose Up
ALTER TABLE qq_media_items
 ADD COLUMN origin_asset_key text NOT NULL DEFAULT '',
 ADD COLUMN content_sha text NOT NULL DEFAULT '';
UPDATE qq_media_items SET
 origin_asset_key=regexp_replace(asset_key, ':pool:[0-9]+$', ''),
 content_sha=coalesce(blob_sha, substring(storage_key from '([0-9a-f]{64})'), '');
CREATE INDEX qq_media_pool_origin ON qq_media_items(source_id,origin_asset_key)
 WHERE thread_id IS NULL AND state='ready' AND origin_asset_key<>'';
CREATE INDEX qq_media_pool_content ON qq_media_items(source_id,content_sha)
 WHERE thread_id IS NULL AND state='ready' AND content_sha<>'';
ALTER TABLE sticker_global_config
 ADD COLUMN daily_auto_limit int NOT NULL DEFAULT 20 CHECK(daily_auto_limit BETWEEN 1 AND 200),
 ADD COLUMN max_per_message int NOT NULL DEFAULT 3 CHECK(max_per_message BETWEEN 1 AND 10);

-- Only known, nonempty content hashes identify duplicates. SeaweedFS has no blob_sha.
CREATE TEMP TABLE sticker_dedup_removed ON COMMIT DROP AS
 SELECT id,storage_backend,coalesce(nullif(storage_key,''),blob_sha,'') AS object_key
 FROM (SELECT m.*,row_number() OVER(PARTITION BY source_id,content_sha
       ORDER BY is_manual DESC,use_count DESC,taste_score DESC,id ASC) AS position
       FROM qq_media_items m WHERE thread_id IS NULL AND state='ready' AND content_sha<>'') ranked
 WHERE position>1;
-- Existing FK actions use SET NULL; media origins use CASCADE.
DELETE FROM qq_media_items m USING sticker_dedup_removed d WHERE m.id=d.id;
INSERT INTO qq_media_blob_cleanup(backend,object_key)
 SELECT DISTINCT d.storage_backend,d.object_key FROM sticker_dedup_removed d
 WHERE d.object_key<>'' AND NOT EXISTS(SELECT FROM qq_media_items m
  WHERE (m.storage_backend=d.storage_backend AND m.storage_key=d.object_key)
     OR (d.storage_backend='pg' AND m.blob_sha=d.object_key))
 ON CONFLICT DO NOTHING;

ALTER TABLE briefing_config ADD COLUMN mode text NOT NULL DEFAULT 'cloud_fallback'
 CHECK(mode IN ('off','cloud_only','cloud_fallback'));
UPDATE briefing_config SET mode=CASE WHEN enabled THEN 'cloud_fallback' ELSE 'off' END;
-- Keep older enabled-only callers compatible with explicit mode selection.
-- +goose StatementBegin
CREATE FUNCTION sync_briefing_mode() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP='INSERT' THEN
  NEW.enabled := NEW.mode <> 'off';
 ELSIF NEW.mode IS DISTINCT FROM OLD.mode THEN
  NEW.enabled := NEW.mode <> 'off';
 ELSIF NEW.enabled IS DISTINCT FROM OLD.enabled THEN
  NEW.mode := CASE WHEN NOT NEW.enabled THEN 'off' WHEN OLD.mode='off' THEN 'cloud_fallback' ELSE OLD.mode END;
 ELSE
  NEW.enabled := NEW.mode <> 'off';
 END IF;
 RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER briefing_mode_sync BEFORE INSERT OR UPDATE ON briefing_config
 FOR EACH ROW EXECUTE FUNCTION sync_briefing_mode();
ALTER TABLE briefing_runs
 ADD COLUMN origin text NOT NULL DEFAULT 'cloud' CHECK(origin IN ('cloud','local')),
 ADD COLUMN idempotency_key text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX briefing_run_idempotency ON briefing_runs(source_id,idempotency_key)
 WHERE idempotency_key<>'';

-- +goose Down
DROP INDEX briefing_run_idempotency;
ALTER TABLE briefing_runs DROP COLUMN idempotency_key,DROP COLUMN origin;
DROP TRIGGER briefing_mode_sync ON briefing_config;
DROP FUNCTION sync_briefing_mode();
ALTER TABLE briefing_config DROP COLUMN mode;
ALTER TABLE sticker_global_config DROP COLUMN daily_auto_limit,DROP COLUMN max_per_message;
DROP INDEX qq_media_pool_origin;
DROP INDEX qq_media_pool_content;
ALTER TABLE qq_media_items DROP COLUMN origin_asset_key,DROP COLUMN content_sha;
