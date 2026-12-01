-- +goose Up
ALTER TABLE model_calls DROP CONSTRAINT model_calls_purpose_check;
ALTER TABLE model_calls ADD CONSTRAINT model_calls_purpose_check
 CHECK(purpose IN ('chat','probe','route','memory','vision','plugin','rsi','embedding','reranker'));
ALTER TABLE qq_media_items DROP CONSTRAINT qq_media_items_tag_check,
 DROP CONSTRAINT qq_media_items_check,
 ADD COLUMN storage_backend text NOT NULL DEFAULT 'pg' CHECK(storage_backend IN ('pg','seaweedfs')),
 ADD COLUMN storage_key text NOT NULL DEFAULT '',
 ADD COLUMN tags text[] NOT NULL DEFAULT '{}',
 ADD COLUMN description text NOT NULL DEFAULT '',
 ADD CONSTRAINT qq_media_items_check CHECK(state='revoked' OR
   (storage_backend='pg' AND num_nonnulls(blob_sha,face_id,platform_ref)=1) OR
   (storage_backend='seaweedfs' AND storage_key<>'' AND num_nonnulls(blob_sha,face_id,platform_ref)=0));
UPDATE qq_media_items SET tags=ARRAY[tag] WHERE tag<>'';
CREATE TABLE sticker_global_config (
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton),
 auto_collect boolean NOT NULL DEFAULT true,
 auto_send boolean NOT NULL DEFAULT true,
 updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO sticker_global_config DEFAULT VALUES;
CREATE INDEX qq_media_tags ON qq_media_items USING gin(tags) WHERE state='ready';
CREATE INDEX qq_media_storage ON qq_media_items(storage_key) WHERE storage_backend='seaweedfs' AND state<>'revoked';

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT FROM qq_media_items WHERE storage_backend='seaweedfs' AND state<>'revoked') OR
    EXISTS(SELECT FROM qq_media_items WHERE tag NOT IN ('','庆祝','安慰','无语','搞笑','疑惑','赞同','摸鱼','晚安','惊讶','感谢','问候')) OR
    EXISTS(SELECT FROM model_calls WHERE purpose IN ('embedding','reranker')) THEN
  RAISE EXCEPTION 'cannot downgrade with external media, free tags or retrieval call history';
 END IF;
END $$;
-- +goose StatementEnd
DROP INDEX qq_media_tags;
DROP INDEX qq_media_storage;
DROP TABLE sticker_global_config;
ALTER TABLE qq_media_items DROP CONSTRAINT qq_media_items_check,
 DROP COLUMN storage_backend,DROP COLUMN storage_key,DROP COLUMN tags,DROP COLUMN description,
 ADD CHECK(state='revoked' OR num_nonnulls(blob_sha,face_id,platform_ref)=1),
 ADD CHECK(tag IN ('','庆祝','安慰','无语','搞笑','疑惑','赞同','摸鱼','晚安','惊讶','感谢','问候'));
ALTER TABLE model_calls DROP CONSTRAINT model_calls_purpose_check;
ALTER TABLE model_calls ADD CONSTRAINT model_calls_purpose_check
 CHECK(purpose IN ('chat','probe','route','memory','vision','plugin','rsi'));
