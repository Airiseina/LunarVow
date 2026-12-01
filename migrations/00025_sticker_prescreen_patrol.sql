-- +goose Up
ALTER TABLE qq_media_origins DROP CONSTRAINT qq_media_origins_media_id_fkey,
 ADD CONSTRAINT qq_media_origins_media_id_fkey FOREIGN KEY(media_id) REFERENCES qq_media_items(id) ON DELETE CASCADE;
ALTER TABLE actions DROP CONSTRAINT actions_qq_media_id_fkey,
 ADD CONSTRAINT actions_qq_media_id_fkey FOREIGN KEY(qq_media_id) REFERENCES qq_media_items(id) ON DELETE SET NULL;
CREATE TABLE qq_media_rejected (
 source_id uuid NOT NULL REFERENCES sources(id),
 asset_key text NOT NULL,
 reason text NOT NULL DEFAULT '',
 rejected_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(source_id,asset_key)
);
ALTER TABLE sticker_global_config
 ADD COLUMN patrol_enabled boolean NOT NULL DEFAULT true,
 ADD COLUMN patrol_interval_days int NOT NULL DEFAULT 14 CHECK(patrol_interval_days BETWEEN 1 AND 90),
 ADD COLUMN patrol_batch_size int NOT NULL DEFAULT 15 CHECK(patrol_batch_size BETWEEN 5 AND 50),
 ADD COLUMN last_patrol_at timestamptz;
ALTER TABLE qq_media_items ADD COLUMN last_reviewed_at timestamptz DEFAULT now();
UPDATE qq_media_items SET last_reviewed_at=created_at;
ALTER TABLE admin_triggers DROP CONSTRAINT admin_triggers_kind_check,
 ADD CONSTRAINT admin_triggers_kind_check CHECK(kind IN ('memory','group','dm','rsi','sticker_patrol'));
-- SQL cannot contact Filer. Preserve object keys for transaction-free Go cleanup,
-- including retries after a temporarily unavailable object store.
CREATE TABLE qq_media_blob_cleanup (
 backend text NOT NULL,
 object_key text NOT NULL,
 PRIMARY KEY(backend,object_key)
);
INSERT INTO qq_media_blob_cleanup(backend,object_key)
 SELECT DISTINCT storage_backend,storage_key FROM qq_media_items
 WHERE state='revoked' AND storage_backend='seaweedfs' AND storage_key<>'';
DELETE FROM qq_media_items WHERE state='revoked';
DELETE FROM qq_media_blobs b WHERE NOT EXISTS(SELECT FROM qq_media_items m WHERE m.blob_sha=b.sha256);
DROP INDEX qq_media_actions;
CREATE INDEX qq_media_actions ON actions(source_id,created_at,thread_id) WHERE qq_media_id IS NOT NULL OR qq_media_attached;

-- +goose Down
DROP INDEX qq_media_actions;
CREATE INDEX qq_media_actions ON actions(source_id,created_at,thread_id,qq_media_id) WHERE qq_media_id IS NOT NULL;
DROP TABLE qq_media_blob_cleanup;
DELETE FROM admin_triggers WHERE kind='sticker_patrol';
ALTER TABLE admin_triggers DROP CONSTRAINT admin_triggers_kind_check,
 ADD CONSTRAINT admin_triggers_kind_check CHECK(kind IN ('memory','group','dm','rsi'));
ALTER TABLE qq_media_items DROP COLUMN last_reviewed_at;
ALTER TABLE sticker_global_config DROP COLUMN patrol_enabled,DROP COLUMN patrol_interval_days,
 DROP COLUMN patrol_batch_size,DROP COLUMN last_patrol_at;
DROP TABLE qq_media_rejected;
ALTER TABLE actions DROP CONSTRAINT actions_qq_media_id_fkey,
 ADD CONSTRAINT actions_qq_media_id_fkey FOREIGN KEY(qq_media_id) REFERENCES qq_media_items(id);
ALTER TABLE qq_media_origins DROP CONSTRAINT qq_media_origins_media_id_fkey,
 ADD CONSTRAINT qq_media_origins_media_id_fkey FOREIGN KEY(media_id) REFERENCES qq_media_items(id);
