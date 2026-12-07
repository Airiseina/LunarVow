-- +goose Up
ALTER TABLE external_plugins
 ADD COLUMN schedule_enabled bool NOT NULL DEFAULT false,
 ADD COLUMN schedule_times text[] NOT NULL DEFAULT '{}' CHECK(cardinality(schedule_times)<=6),
 ADD COLUMN schedule_options jsonb NOT NULL DEFAULT '{}'::jsonb,
 ADD COLUMN last_scheduled_slot text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE external_plugins DROP COLUMN schedule_enabled, DROP COLUMN schedule_times,
 DROP COLUMN schedule_options, DROP COLUMN last_scheduled_slot;
