-- +goose Up
ALTER TABLE sticker_global_config
  ADD COLUMN min_taste_score int NOT NULL DEFAULT 7 CHECK (min_taste_score BETWEEN 1 AND 10),
  ADD COLUMN max_items int NOT NULL DEFAULT 300 CHECK (max_items BETWEEN 20 AND 5000);
ALTER TABLE qq_media_items
  ADD COLUMN taste_score int NOT NULL DEFAULT 0,
  ADD COLUMN taste_reason text NOT NULL DEFAULT '',
  ADD COLUMN is_manual boolean NOT NULL DEFAULT false,
  ADD COLUMN use_count int NOT NULL DEFAULT 0,
  ADD COLUMN last_used_at timestamptz;
UPDATE qq_media_items SET is_manual=true WHERE asset_key LIKE 'sha:%' AND thread_id IS NULL;
-- Persist whether the outgoing payload actually included media, before an async receipt arrives.
ALTER TABLE actions ADD COLUMN qq_media_attached boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE actions DROP COLUMN qq_media_attached;
ALTER TABLE qq_media_items DROP COLUMN last_used_at, DROP COLUMN use_count,
  DROP COLUMN is_manual, DROP COLUMN taste_reason, DROP COLUMN taste_score;
ALTER TABLE sticker_global_config DROP COLUMN max_items, DROP COLUMN min_taste_score;
