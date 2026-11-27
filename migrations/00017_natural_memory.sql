-- +goose Up
ALTER TABLE outbox ADD COLUMN retry_count integer NOT NULL DEFAULT 0;
ALTER TABLE qq_media_scopes ALTER COLUMN send SET DEFAULT true;
ALTER TABLE qq_media_items DROP CONSTRAINT qq_media_items_tag_check,
    ADD CHECK(tag IN ('','庆祝','安慰','无语','搞笑','疑惑','赞同','摸鱼','晚安','惊讶','感谢','问候'));
UPDATE jobs SET max_attempts=greatest(max_attempts,2) WHERE kind='a5_extract' AND status IN ('queued','running');

-- +goose Down
UPDATE qq_media_items SET tag='',state='pending',revision=revision+1
    WHERE tag NOT IN ('','庆祝','安慰','无语');
ALTER TABLE qq_media_items DROP CONSTRAINT qq_media_items_tag_check,
    ADD CHECK(tag IN ('','庆祝','安慰','无语'));
ALTER TABLE qq_media_scopes ALTER COLUMN send SET DEFAULT false;
ALTER TABLE outbox DROP COLUMN retry_count;
