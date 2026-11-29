-- +goose Up
ALTER TABLE model_calls DROP CONSTRAINT model_calls_purpose_check;
ALTER TABLE model_calls ADD CONSTRAINT model_calls_purpose_check
    CHECK(purpose IN ('chat','probe','route','memory','vision','plugin','rsi'));

-- Capture confirmation time, including late delivery of old turns. A per-row
-- pending state avoids skipping concurrent commits behind an identity cursor.
CREATE TABLE rsi_deliveries (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source_id uuid NOT NULL REFERENCES sources(id),
    action_id uuid NOT NULL UNIQUE REFERENCES actions(id),
    confirmed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    processed boolean NOT NULL DEFAULT false
);
CREATE INDEX rsi_pending ON rsi_deliveries(source_id,id) WHERE NOT processed;
-- +goose StatementBegin
CREATE FUNCTION capture_rsi_delivery() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.status='confirmed' THEN
        INSERT INTO rsi_deliveries(source_id,action_id)
            SELECT source_id,id FROM actions WHERE id=NEW.action_id AND turn_id IS NOT NULL
            ON CONFLICT(action_id) DO NOTHING;
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER rsi_confirmed AFTER INSERT OR UPDATE OF status ON outbox
    FOR EACH ROW EXECUTE FUNCTION capture_rsi_delivery();
INSERT INTO rsi_deliveries(source_id,action_id,confirmed_at)
    SELECT a.source_id,a.id,coalesce(m.created_at,o.created_at) FROM outbox o JOIN actions a ON a.id=o.action_id
    LEFT JOIN message_anchors m ON m.source_id=a.source_id AND m.thread_id=a.thread_id AND m.platform_message_id=o.platform_message_id
    WHERE o.status='confirmed' AND a.turn_id IS NOT NULL ORDER BY o.created_at,a.id;

CREATE TABLE rsi_watermarks (
    source_id uuid PRIMARY KEY REFERENCES sources(id),
    checked_through bigint NOT NULL DEFAULT 0,
    night date NOT NULL DEFAULT '1970-01-01', used integer NOT NULL DEFAULT 0 CHECK(used BETWEEN 0 AND 20),
    neutral_used integer NOT NULL DEFAULT 0 CHECK(neutral_used BETWEEN 0 AND 4),
    fence bigint NOT NULL DEFAULT 0, lease_until timestamptz
);
CREATE TABLE rsi_evaluations (
    delivery_id bigint PRIMARY KEY REFERENCES rsi_deliveries(id),
    event_id uuid NOT NULL REFERENCES events(id),
    thread_id uuid NOT NULL REFERENCES threads(id),
    signal text NOT NULL CHECK(signal IN ('negative','positive','neutral')),
    assessment jsonb, error_code text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE rsi_style_rules (
    lesson_key text PRIMARY KEY CHECK(char_length(lesson_key)<=32),
    body text NOT NULL CHECK(char_length(body)<=120),
    state text NOT NULL DEFAULT 'staged' CHECK(state IN ('staged','active','disabled')),
    support integer NOT NULL DEFAULT 0,
    last_hit bigint NOT NULL DEFAULT 0
);
CREATE TABLE rsi_rule_evidence (
    lesson_key text NOT NULL REFERENCES rsi_style_rules(lesson_key),
    event_id uuid NOT NULL REFERENCES events(id),
    thread_id uuid NOT NULL REFERENCES threads(id),
    PRIMARY KEY(lesson_key,event_id)
);
CREATE TABLE rsi_settings (
    singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton),
    auto_apply_global boolean, proactive_gate boolean,
    style_revision bigint REFERENCES config_revisions(id)
);
INSERT INTO rsi_settings DEFAULT VALUES;
CREATE TABLE rsi_style_versions (
    revision_id bigint PRIMARY KEY REFERENCES config_revisions(id),
    rules jsonb NOT NULL
);

-- +goose Down
DROP TRIGGER rsi_confirmed ON outbox;
DROP FUNCTION capture_rsi_delivery();
DROP TABLE rsi_style_versions;
DROP TABLE rsi_settings;
DROP TABLE rsi_rule_evidence;
DROP TABLE rsi_style_rules;
DROP TABLE rsi_evaluations;
DROP TABLE rsi_watermarks;
DROP TABLE rsi_deliveries;
-- Retain critic usage history under the old generic probe purpose on downgrade.
UPDATE model_calls SET purpose='probe' WHERE purpose='rsi';
ALTER TABLE model_calls DROP CONSTRAINT model_calls_purpose_check;
ALTER TABLE model_calls ADD CONSTRAINT model_calls_purpose_check
    CHECK(purpose IN ('chat','probe','route','memory','vision','plugin'));
