-- +goose Up
ALTER TABLE schedule_config
 ADD COLUMN surf_items_per_run int NOT NULL DEFAULT 2 CHECK(surf_items_per_run BETWEEN 1 AND 10);
ALTER TABLE life_feed_config
 ADD COLUMN chat_context_limit int NOT NULL DEFAULT 3 CHECK(chat_context_limit BETWEEN 0 AND 20),
 ADD COLUMN profile_context_limit int NOT NULL DEFAULT 8 CHECK(profile_context_limit BETWEEN 0 AND 20),
 ADD COLUMN external_event_daily_limit int NOT NULL DEFAULT 6 CHECK(external_event_daily_limit BETWEEN 0 AND 50);

-- +goose Down
ALTER TABLE life_feed_config
 DROP COLUMN external_event_daily_limit,
 DROP COLUMN profile_context_limit,
 DROP COLUMN chat_context_limit;
ALTER TABLE schedule_config
 DROP COLUMN surf_items_per_run;
