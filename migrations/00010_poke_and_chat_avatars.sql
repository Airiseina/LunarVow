-- +goose Up
ALTER TABLE actions ADD COLUMN qq_poke_target text NOT NULL DEFAULT '';
ALTER TABLE bot_profile_assets DROP CONSTRAINT IF EXISTS bot_profile_assets_origin_check;
ALTER TABLE bot_profile_assets ADD CONSTRAINT bot_profile_assets_origin_check CHECK (origin IN ('admin', 'surf', 'chat'));

-- +goose Down
ALTER TABLE bot_profile_assets DROP CONSTRAINT IF EXISTS bot_profile_assets_origin_check;
DELETE FROM bot_profile_assets WHERE origin = 'chat';
ALTER TABLE bot_profile_assets ADD CONSTRAINT bot_profile_assets_origin_check CHECK (origin IN ('admin', 'surf'));
ALTER TABLE actions DROP COLUMN IF EXISTS qq_poke_target;
