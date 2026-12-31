-- +goose Up
ALTER TABLE bot_mood_state
    ADD COLUMN control_mode text NOT NULL DEFAULT 'ai_auto' CHECK (control_mode IN ('ai_auto', 'manual')),
    ADD COLUMN last_ai_updated_date date,
    ADD COLUMN ai_lease_until timestamptz;

CREATE TABLE bilibili_style_progress (
    source_id uuid PRIMARY KEY REFERENCES sources(id) ON DELETE CASCADE,
    mined_date date NOT NULL,
    feed_id bigint NOT NULL
);

-- +goose Down
DROP TABLE bilibili_style_progress;
ALTER TABLE bot_mood_state
    DROP COLUMN ai_lease_until,
    DROP COLUMN last_ai_updated_date,
    DROP COLUMN control_mode;
