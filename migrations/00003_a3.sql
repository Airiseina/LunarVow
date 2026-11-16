-- +goose Up
ALTER TABLE events ADD COLUMN chat_pending boolean NOT NULL DEFAULT false;
CREATE INDEX events_chat_pending ON events(source_id,thread_id,seq) WHERE chat_pending;
ALTER TABLE turns ADD COLUMN input_event_id uuid REFERENCES events(id);
ALTER TABLE turns ADD COLUMN input_actor text;
ALTER TABLE turns ADD COLUMN outcome_code text;
CREATE TABLE model_revisions (
    id bigint PRIMARY KEY REFERENCES config_revisions(id),
    bindings jsonb NOT NULL,
    probed_at timestamptz
);
CREATE TABLE model_active (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    revision_id bigint REFERENCES model_revisions(id)
);
INSERT INTO model_active(singleton) VALUES (true);
CREATE TABLE model_calls (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    revision_id bigint REFERENCES model_revisions(id),
    turn_id uuid REFERENCES turns(id),
    role text NOT NULL,
    provider text NOT NULL,
    model text NOT NULL,
    personality_version text,
    purpose text NOT NULL CHECK (purpose IN ('chat','probe')),
    attempt integer NOT NULL,
    state text NOT NULL DEFAULT 'unknown' CHECK (state IN ('unknown','ok','error')),
    error_code text,
    input_tokens integer,
    output_tokens integer,
    total_tokens integer,
    started_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);

-- +goose Down
DROP TABLE model_calls;
DROP TABLE model_active;
DROP TABLE model_revisions;
ALTER TABLE turns DROP COLUMN outcome_code, DROP COLUMN input_actor, DROP COLUMN input_event_id;
DROP INDEX events_chat_pending;
ALTER TABLE events DROP COLUMN chat_pending;
