-- +goose Up
CREATE UNIQUE INDEX sources_account ON sources(kind, account_id);
CREATE TABLE qq_messages (
    event_id uuid PRIMARY KEY REFERENCES events(id),
    platform_message_id text NOT NULL,
    text_body text NOT NULL,
    segments jsonb NOT NULL CHECK (jsonb_typeof(segments) = 'array'),
    reply_to_message_id text,
    anonymous boolean NOT NULL DEFAULT false
);
ALTER TABLE actions ADD COLUMN event_id uuid REFERENCES events(id);
ALTER TABLE actions ADD COLUMN thread_id uuid REFERENCES threads(id);
ALTER TABLE outbox ADD COLUMN payload jsonb;
ALTER TABLE outbox ADD COLUMN lease_owner text;
ALTER TABLE outbox ADD COLUMN lease_until timestamptz;
ALTER TABLE outbox ADD COLUMN fence bigint NOT NULL DEFAULT 0;
ALTER TABLE outbox ADD COLUMN outcome_code text;
ALTER TABLE outbox ADD COLUMN expires_at timestamptz;
ALTER TABLE outbox ADD CONSTRAINT outbox_lease CHECK ((lease_owner IS NULL) = (lease_until IS NULL));
CREATE TABLE qq_filter_counts (
    source_id uuid NOT NULL REFERENCES sources(id),
    day date NOT NULL DEFAULT CURRENT_DATE,
    reason text NOT NULL,
    count bigint NOT NULL DEFAULT 1,
    PRIMARY KEY (source_id, day, reason)
);
CREATE TABLE qq_connection_gaps (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source_id uuid NOT NULL REFERENCES sources(id),
    started_at timestamptz NOT NULL DEFAULT now(),
    ended_at timestamptz,
    reason text NOT NULL,
    history_state text NOT NULL DEFAULT 'not_backfilled'
);
CREATE UNIQUE INDEX qq_open_gap ON qq_connection_gaps(source_id) WHERE ended_at IS NULL;
CREATE TABLE qq_media_observations (
    source_id uuid NOT NULL REFERENCES sources(id),
    segment_type text NOT NULL,
    field_names jsonb NOT NULL,
    count bigint NOT NULL DEFAULT 1,
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (source_id, segment_type)
);

-- +goose Down
DROP TABLE qq_media_observations;
DROP TABLE qq_connection_gaps;
DROP TABLE qq_filter_counts;
ALTER TABLE outbox DROP CONSTRAINT outbox_lease;
ALTER TABLE outbox DROP COLUMN payload, DROP COLUMN lease_owner, DROP COLUMN lease_until, DROP COLUMN fence, DROP COLUMN outcome_code, DROP COLUMN expires_at;
ALTER TABLE actions DROP COLUMN event_id, DROP COLUMN thread_id;
DROP TABLE qq_messages;
DROP INDEX sources_account;
