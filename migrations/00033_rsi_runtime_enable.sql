-- +goose Up
ALTER TABLE rsi_settings ADD COLUMN enabled boolean;
ALTER TABLE rsi_watermarks DROP CONSTRAINT rsi_watermarks_neutral_used_check, ADD CONSTRAINT rsi_watermarks_neutral_used_check CHECK(neutral_used BETWEEN 0 AND 20);

-- +goose Down
ALTER TABLE rsi_settings DROP COLUMN enabled;
UPDATE rsi_watermarks SET neutral_used=least(neutral_used,4);
ALTER TABLE rsi_watermarks DROP CONSTRAINT rsi_watermarks_neutral_used_check,ADD CONSTRAINT rsi_watermarks_neutral_used_check CHECK(neutral_used BETWEEN 0 AND 4);
