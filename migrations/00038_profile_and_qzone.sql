-- +goose Up
CREATE TABLE bot_profile_actions (
 id bigserial PRIMARY KEY, source_id uuid NOT NULL REFERENCES sources(id),
 module text NOT NULL CHECK(module IN ('profile','qzone')), action text NOT NULL,
 origin text NOT NULL CHECK(origin IN ('bot','plugin','admin')),
 plugin_id text REFERENCES external_plugins(plugin_id) ON DELETE SET NULL,
 target_uin text NOT NULL DEFAULT '', ref_tid text NOT NULL DEFAULT '',
 payload_summary text NOT NULL DEFAULT '', payload jsonb NOT NULL DEFAULT '{}',
 state text NOT NULL DEFAULT 'planned' CHECK(state IN ('planned','running','done','failed','skipped')),
 error_code text NOT NULL DEFAULT '', error_text text NOT NULL DEFAULT '',
 planned_at timestamptz NOT NULL DEFAULT now(), started_at timestamptz, done_at timestamptz,
 dedup_key text NOT NULL, UNIQUE(source_id,dedup_key)
);
CREATE INDEX bot_profile_due ON bot_profile_actions(source_id,module,planned_at) WHERE state='planned';
CREATE TABLE bot_circuit_breakers (
 source_id uuid NOT NULL REFERENCES sources(id), module text NOT NULL CHECK(module IN ('profile','qzone')),
 state text NOT NULL DEFAULT 'closed' CHECK(state IN ('closed','open')),
 consecutive_failures int NOT NULL DEFAULT 0, opened_at timestamptz, reason text NOT NULL DEFAULT '',
 PRIMARY KEY(source_id,module)
);
CREATE TABLE qzone_seen (
 source_id uuid NOT NULL REFERENCES sources(id), target_uin text NOT NULL, tid text NOT NULL,
 seen_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(source_id,target_uin,tid)
);
-- Image bytes live only in the asset store; the action ledger contains references.
CREATE TABLE bot_profile_assets (
 id bigserial PRIMARY KEY, source_id uuid NOT NULL REFERENCES sources(id),
 data bytea NOT NULL CHECK(octet_length(data)<=2097152), created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE profile_config (
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton),
 avatar_enabled boolean NOT NULL DEFAULT false, longnick_enabled boolean NOT NULL DEFAULT false,
 online_enabled boolean NOT NULL DEFAULT false, qq_profile_enabled boolean NOT NULL DEFAULT false,
 qzone_profile_enabled boolean NOT NULL DEFAULT false, post_enabled boolean NOT NULL DEFAULT false,
 browse_enabled boolean NOT NULL DEFAULT false, like_enabled boolean NOT NULL DEFAULT false, comment_enabled boolean NOT NULL DEFAULT false,
 avatar_hours int NOT NULL DEFAULT 168 CHECK(avatar_hours>=168),
 longnick_hours int NOT NULL DEFAULT 72 CHECK(longnick_hours>=72),
 online_hours int NOT NULL DEFAULT 6 CHECK(online_hours>=6),
 qq_profile_hours int NOT NULL DEFAULT 72 CHECK(qq_profile_hours>=72),
 qzone_profile_hours int NOT NULL DEFAULT 336 CHECK(qzone_profile_hours>=336),
 post_daily_limit int NOT NULL DEFAULT 1 CHECK(post_daily_limit BETWEEN 1 AND 1),
 like_daily_limit int NOT NULL DEFAULT 15 CHECK(like_daily_limit BETWEEN 1 AND 15),
 comment_daily_limit int NOT NULL DEFAULT 5 CHECK(comment_daily_limit BETWEEN 1 AND 5),
 delay_min_minutes int NOT NULL DEFAULT 5 CHECK(delay_min_minutes>=5),
 delay_max_minutes int NOT NULL DEFAULT 40 CHECK(delay_max_minutes>=delay_min_minutes AND delay_max_minutes<=40),
 active_start_hour int NOT NULL DEFAULT 9 CHECK(active_start_hour BETWEEN 0 AND 23),
 active_end_hour int NOT NULL DEFAULT 23 CHECK(active_end_hour BETWEEN 0 AND 24 AND active_end_hour<>active_start_hour)
);
INSERT INTO profile_config DEFAULT VALUES;
-- Reuse purpose=memory for isolated summary decisions and purpose=vision for images.
-- +goose Down
DROP TABLE profile_config, bot_profile_assets, qzone_seen, bot_circuit_breakers, bot_profile_actions;
