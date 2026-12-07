-- +goose Up
ALTER TABLE qzone_seen ADD COLUMN content_excerpt text NOT NULL DEFAULT '',
 ADD COLUMN abstime bigint NOT NULL DEFAULT 0, ADD COLUMN images_count int NOT NULL DEFAULT 0, ADD COLUMN images jsonb NOT NULL DEFAULT '[]';
ALTER TABLE bot_profile_actions ADD COLUMN mode text NOT NULL DEFAULT '' CHECK(mode IN ('','direct','ai'));
ALTER TABLE bot_profile_assets ADD COLUMN origin text NOT NULL DEFAULT 'admin' CHECK(origin IN ('admin','surf')),
 ADD COLUMN content_sha text NOT NULL DEFAULT '', ADD COLUMN taste_score smallint NOT NULL DEFAULT 0,
 ADD COLUMN description text NOT NULL DEFAULT '', ADD COLUMN source_url text NOT NULL DEFAULT '',
 ADD COLUMN used_at timestamptz, ADD COLUMN last_reviewed_at timestamptz;
UPDATE bot_profile_assets p SET content_sha=encode(sha256(data),'hex')
 WHERE NOT EXISTS(SELECT FROM bot_profile_assets older WHERE older.source_id=p.source_id AND older.id<p.id AND older.data=p.data);
UPDATE bot_profile_assets p SET used_at=(SELECT max(a.done_at) FROM bot_profile_actions a
 WHERE a.source_id=p.source_id AND a.action='set_qq_avatar' AND a.state='done' AND a.payload->>'file'='profile-asset:'||p.id::text);
CREATE UNIQUE INDEX profile_asset_sha ON bot_profile_assets(source_id,content_sha) WHERE content_sha<>'';
CREATE TABLE bot_profile_asset_rejected (
 source_id uuid NOT NULL REFERENCES sources(id), content_sha text NOT NULL,
 reason text NOT NULL, rejected_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(source_id,content_sha)
);
ALTER TABLE profile_config ADD COLUMN avatar_pool_max int NOT NULL DEFAULT 10 CHECK(avatar_pool_max BETWEEN 1 AND 10),
 ADD COLUMN avatar_min_score int NOT NULL DEFAULT 8 CHECK(avatar_min_score BETWEEN 7 AND 10),
 ADD COLUMN avatar_cleanup_enabled bool NOT NULL DEFAULT true,
 ADD COLUMN avatar_cleanup_days int NOT NULL DEFAULT 30 CHECK(avatar_cleanup_days BETWEEN 7 AND 180),
 ADD COLUMN avatar_last_cleanup_at timestamptz;
ALTER TABLE schedule_config ADD COLUMN surf_interests text[] NOT NULL DEFAULT '{}' CHECK(cardinality(surf_interests)<=30),
 ADD COLUMN surf_interest_mode text NOT NULL DEFAULT 'mixed' CHECK(surf_interest_mode IN ('custom_only','mixed','persona_auto')),
 ADD COLUMN surf_exclude_topics text[] NOT NULL DEFAULT '{}' CHECK(cardinality(surf_exclude_topics)<=20);
ALTER TABLE proactive_followups ADD COLUMN ref_tid text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX proactive_qzone_tid ON proactive_followups(source_id,actor_id,ref_tid) WHERE source_kind='qzone_feed';

-- +goose Down
DROP INDEX proactive_qzone_tid;
DELETE FROM proactive_followups WHERE source_kind='qzone_feed';
ALTER TABLE proactive_followups DROP COLUMN ref_tid;
ALTER TABLE schedule_config DROP COLUMN surf_interests, DROP COLUMN surf_interest_mode, DROP COLUMN surf_exclude_topics;
ALTER TABLE profile_config DROP COLUMN avatar_pool_max, DROP COLUMN avatar_min_score, DROP COLUMN avatar_cleanup_enabled,
 DROP COLUMN avatar_cleanup_days, DROP COLUMN avatar_last_cleanup_at;
DROP TABLE bot_profile_asset_rejected;
DROP INDEX profile_asset_sha;
ALTER TABLE bot_profile_assets DROP COLUMN origin, DROP COLUMN content_sha, DROP COLUMN taste_score,
 DROP COLUMN description, DROP COLUMN source_url, DROP COLUMN used_at, DROP COLUMN last_reviewed_at;
ALTER TABLE bot_profile_actions DROP COLUMN mode;
ALTER TABLE qzone_seen DROP COLUMN content_excerpt, DROP COLUMN abstime, DROP COLUMN images_count, DROP COLUMN images;
