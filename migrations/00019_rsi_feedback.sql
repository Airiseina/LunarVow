-- +goose Up
ALTER TABLE rsi_rule_evidence ADD COLUMN lesson_body text NOT NULL DEFAULT '';
ALTER TABLE rsi_style_rules ADD COLUMN generalized_through bigint NOT NULL DEFAULT 0;
-- Record semantic edits at their real write path, for both commands and natural language.
CREATE TABLE memory_feedback (
    event_id uuid PRIMARY KEY REFERENCES events(id),
    kind text NOT NULL CHECK(kind IN ('correct','forget'))
);
UPDATE rsi_deliveries d SET processed=false WHERE processed
    AND NOT EXISTS(SELECT FROM rsi_evaluations e WHERE e.delivery_id=d.id);

-- +goose Down
DROP TABLE memory_feedback;
ALTER TABLE rsi_style_rules DROP COLUMN generalized_through;
ALTER TABLE rsi_rule_evidence DROP COLUMN lesson_body;
