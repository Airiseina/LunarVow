-- +goose Up
ALTER TABLE bot_life_feeds ADD COLUMN canonical_url text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX bot_life_feeds_source_canonical_url_idx ON bot_life_feeds(source_id, canonical_url) WHERE canonical_url <> '';
CREATE TABLE bot_feed_deliveries (
 id bigserial PRIMARY KEY,
 source_id uuid NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
 feed_id bigint NOT NULL REFERENCES bot_life_feeds(id) ON DELETE CASCADE,
 channel_kind text NOT NULL CHECK (channel_kind IN ('group_open','external_event','qzone')),
 target_id text NOT NULL,
 delivered_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(source_id,feed_id,channel_kind,target_id)
);
CREATE INDEX bot_feed_deliveries_target_idx ON bot_feed_deliveries(source_id,channel_kind,target_id,delivered_at DESC);
ALTER TABLE qq_group_activity ADD COLUMN weather_city text, ADD COLUMN last_open_angle text;
ALTER TABLE events ADD COLUMN open_angle text, ADD COLUMN open_feed_id bigint REFERENCES bot_life_feeds(id) ON DELETE SET NULL;
ALTER TABLE bot_mood_state ADD COLUMN reason_updated_at timestamptz;
-- Preserve the age of existing reasons before the first empty nudge.
UPDATE bot_mood_state SET reason_updated_at=updated_at WHERE reason<>'';

-- +goose Down
ALTER TABLE bot_mood_state DROP COLUMN reason_updated_at;
ALTER TABLE events DROP COLUMN open_feed_id, DROP COLUMN open_angle;
ALTER TABLE qq_group_activity DROP COLUMN last_open_angle, DROP COLUMN weather_city;
DROP TABLE bot_feed_deliveries;
DROP INDEX bot_life_feeds_source_canonical_url_idx;
ALTER TABLE bot_life_feeds DROP COLUMN canonical_url;
