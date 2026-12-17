-- +goose Up
-- title, url and promoted_memory_id already survive raw material retention.
ALTER TABLE bot_life_feeds ADD COLUMN video_bvid text NOT NULL DEFAULT '',
 ADD COLUMN video_aid text NOT NULL DEFAULT '';
UPDATE bot_life_feeds SET video_bvid=coalesce(substring(url from 'bilibili[.]com/video/(BV[A-Za-z0-9]{10})'),''),
 video_aid=coalesce(raw_meta->>'aid','')
 WHERE kind='video';
CREATE INDEX bot_life_video_ref ON bot_life_feeds(source_id,video_bvid) WHERE video_bvid<>'';

-- +goose Down
ALTER TABLE bot_life_feeds DROP COLUMN video_bvid, DROP COLUMN video_aid;
