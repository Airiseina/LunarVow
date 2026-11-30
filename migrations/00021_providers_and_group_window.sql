-- +goose Up
CREATE TABLE model_providers (
 name text PRIMARY KEY CHECK(name ~ '^[a-zA-Z0-9_-]{1,48}$' AND name<>'mock'),
 base_url text NOT NULL, api_key text NOT NULL, enabled boolean NOT NULL DEFAULT true,
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE group_rhythm_config (
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton),
 active_at_60_sec integer NOT NULL DEFAULT 120 CHECK(active_at_60_sec BETWEEN 10 AND 7200),
 active_at_100_sec integer NOT NULL DEFAULT 600 CHECK(active_at_100_sec BETWEEN 10 AND 7200),
 patrol_at_60_sec integer NOT NULL DEFAULT 360 CHECK(patrol_at_60_sec BETWEEN 10 AND 7200),
 patrol_at_100_sec integer NOT NULL DEFAULT 120 CHECK(patrol_at_100_sec BETWEEN 5 AND 7200),
 debounce_sec integer NOT NULL DEFAULT 3 CHECK(debounce_sec BETWEEN 1 AND 30),
 score_threshold integer NOT NULL DEFAULT 50 CHECK(score_threshold BETWEEN 10 AND 100)
);
INSERT INTO group_rhythm_config DEFAULT VALUES;
ALTER TABLE qq_group_activity ADD COLUMN active_until timestamptz;
ALTER TABLE events ADD COLUMN qq_participation_score integer NOT NULL DEFAULT 0,
 ADD COLUMN qq_participation_detail text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE events DROP COLUMN qq_participation_detail,DROP COLUMN qq_participation_score;
ALTER TABLE qq_group_activity DROP COLUMN active_until;
DROP TABLE group_rhythm_config;
DROP TABLE model_providers;
