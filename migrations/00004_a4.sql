-- +goose Up
CREATE TABLE tickets (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source_id uuid NOT NULL REFERENCES sources(id),
    thread_id uuid NOT NULL REFERENCES threads(id),
    origin_event_id uuid NOT NULL REFERENCES events(id),
    requester text NOT NULL,
    parent_ticket_id bigint REFERENCES tickets(id),
    workflow text NOT NULL CHECK (workflow='demo.v1'),
    goal text NOT NULL CHECK (length(goal) BETWEEN 1 AND 500),
    state text NOT NULL CHECK (state IN ('queued','running','waiting_external','waiting_user','succeeded','failed','cancelled','expired')),
    input_revision bigint NOT NULL DEFAULT 1,
    deadline_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    result jsonb
);
CREATE INDEX tickets_source_state ON tickets(source_id,state,id);
CREATE INDEX tickets_scope ON tickets(thread_id,requester,id);
CREATE TABLE mandates (
    ticket_id bigint PRIMARY KEY REFERENCES tickets(id),
    requester text NOT NULL,
    thread_id uuid NOT NULL REFERENCES threads(id),
    capability text NOT NULL CHECK (capability='demo.simulate'),
    policy_revision bigint NOT NULL DEFAULT 0,
    registry_revision bigint NOT NULL DEFAULT 1
);
CREATE TABLE ticket_inputs (
    ticket_id bigint NOT NULL REFERENCES tickets(id),
    event_id uuid NOT NULL REFERENCES events(id),
    intent_part smallint NOT NULL,
    actor_id text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('goal','condition','contribution')),
    body text NOT NULL CHECK (length(body) BETWEEN 1 AND 500),
    input_revision bigint NOT NULL,
    PRIMARY KEY(event_id,intent_part)
);
CREATE TABLE subscriptions (
    ticket_id bigint NOT NULL REFERENCES tickets(id),
    thread_id uuid NOT NULL REFERENCES threads(id),
    mode text NOT NULL CHECK (mode IN ('explicit_anchor','expected_reply','external_job')),
    filter_key text NOT NULL,
    last_delivered_seq bigint NOT NULL DEFAULT 0,
    expires_at timestamptz NOT NULL,
    PRIMARY KEY(ticket_id,mode)
);
CREATE INDEX subscriptions_wait ON subscriptions(thread_id,mode,filter_key,expires_at);
CREATE TABLE event_assignments (
    event_id uuid NOT NULL REFERENCES events(id),
    intent_part smallint NOT NULL,
    actor_id text NOT NULL,
    handler text NOT NULL CHECK (handler IN ('task','chat','router','clarification')),
    ticket_id bigint REFERENCES tickets(id),
    PRIMARY KEY(event_id,intent_part)
);
CREATE TABLE worker_states (
    ticket_id bigint PRIMARY KEY REFERENCES tickets(id),
    checkpoint text NOT NULL DEFAULT 'start' CHECK (checkpoint IN ('start','external','answer','done')),
    next_run_at timestamptz NOT NULL DEFAULT now(),
    external_id text,
    external_result text,
    lease_owner text,
    lease_until timestamptz,
    fence bigint NOT NULL DEFAULT 0,
    CHECK ((lease_owner IS NULL)=(lease_until IS NULL))
);
ALTER TABLE actions ADD COLUMN ticket_id bigint REFERENCES tickets(id);
ALTER TABLE actions ADD COLUMN task_reply_kind text;
ALTER TABLE actions ADD COLUMN task_part smallint;
CREATE UNIQUE INDEX actions_ticket_part ON actions(ticket_id,input_revision,task_reply_kind,destination,task_part) WHERE ticket_id IS NOT NULL AND task_reply_kind='result';
ALTER TABLE message_anchors ADD COLUMN ticket_id bigint REFERENCES tickets(id);
ALTER TABLE model_calls DROP CONSTRAINT model_calls_purpose_check;
ALTER TABLE model_calls ADD CONSTRAINT model_calls_purpose_check CHECK(purpose IN ('chat','probe','route'));
ALTER TABLE model_calls ADD COLUMN event_id uuid REFERENCES events(id);

-- +goose Down
DELETE FROM model_calls WHERE purpose='route';
ALTER TABLE model_calls DROP COLUMN event_id;
ALTER TABLE model_calls DROP CONSTRAINT model_calls_purpose_check;
ALTER TABLE model_calls ADD CONSTRAINT model_calls_purpose_check CHECK(purpose IN ('chat','probe'));
ALTER TABLE message_anchors DROP COLUMN ticket_id;
DROP INDEX actions_ticket_part;
ALTER TABLE actions DROP COLUMN task_part, DROP COLUMN task_reply_kind, DROP COLUMN ticket_id;
DROP TABLE worker_states;
DROP TABLE event_assignments;
DROP TABLE subscriptions;
DROP TABLE ticket_inputs;
DROP TABLE mandates;
DROP TABLE tickets;
