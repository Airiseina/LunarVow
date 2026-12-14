-- +goose Up
ALTER TABLE model_calls
    ADD COLUMN IF NOT EXISTS trace_id text,
    ADD COLUMN IF NOT EXISTS operation text,
    ADD COLUMN IF NOT EXISTS http_status integer,
    ADD COLUMN IF NOT EXISTS error_detail text;

CREATE INDEX IF NOT EXISTS model_calls_error_recent_idx
    ON model_calls (id DESC) WHERE state = 'error';

-- +goose Down
DROP INDEX IF EXISTS model_calls_error_recent_idx;
ALTER TABLE model_calls
    DROP COLUMN IF EXISTS error_detail,
    DROP COLUMN IF EXISTS http_status,
    DROP COLUMN IF EXISTS operation,
    DROP COLUMN IF EXISTS trace_id;
