-- +goose Up
CREATE TABLE config_revisions (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    object_kind text NOT NULL,
    object_key text NOT NULL,
    previous_revision_id bigint REFERENCES config_revisions(id),
    actor_id text NOT NULL,
    reason text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sources (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    kind text NOT NULL,
    account_id text NOT NULL,
    enabled boolean NOT NULL DEFAULT true,
    cursor text,
    config_revision_id bigint REFERENCES config_revisions(id),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE threads (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    logical_key text NOT NULL UNIQUE,
    kind text NOT NULL,
    owner_id text,
    group_id text,
    next_seq bigint NOT NULL DEFAULT 1 CHECK (next_seq >= 1),
    state_revision bigint NOT NULL DEFAULT 0 CHECK (state_revision >= 0),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE events (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    source_id uuid NOT NULL REFERENCES sources(id),
    dedup_key text NOT NULL,
    thread_id uuid NOT NULL REFERENCES threads(id),
    seq bigint NOT NULL CHECK (seq >= 1),
    kind text NOT NULL,
    actor_id text NOT NULL,
    occurred_at timestamptz NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now(),
    content_ref text,
    UNIQUE (source_id, dedup_key),
    UNIQUE (thread_id, seq)
);

CREATE TABLE turns (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    thread_id uuid NOT NULL REFERENCES threads(id),
    input_watermark bigint NOT NULL CHECK (input_watermark >= 1),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision >= 1),
    status text NOT NULL CHECK (status IN ('queued', 'running', 'completed', 'failed', 'cancelled', 'expired')),
    lease_owner text,
    lease_until timestamptz,
    fence bigint NOT NULL DEFAULT 0 CHECK (fence >= 0),
    reply_group text,
    deadline_at timestamptz,
    scope_epoch bigint NOT NULL DEFAULT 0 CHECK (scope_epoch >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((lease_owner IS NULL) = (lease_until IS NULL)),
    UNIQUE (thread_id, id)
);
CREATE UNIQUE INDEX turns_one_active_per_thread ON turns(thread_id) WHERE status IN ('queued', 'running');

CREATE TABLE jobs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    kind text NOT NULL,
    owner_kind text NOT NULL,
    owner_id uuid NOT NULL,
    plugin_version text,
    status text NOT NULL CHECK (status IN ('queued', 'running', 'waiting_external', 'waiting_user', 'completed', 'failed', 'cancelled')),
    priority integer NOT NULL DEFAULT 0,
    run_after timestamptz NOT NULL DEFAULT now(),
    attempt integer NOT NULL DEFAULT 0 CHECK (attempt >= 0),
    max_attempts integer NOT NULL DEFAULT 3 CHECK (max_attempts >= 1),
    lease_owner text,
    lease_until timestamptz,
    fence bigint NOT NULL DEFAULT 0 CHECK (fence >= 0),
    dedup_key text NOT NULL UNIQUE,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (attempt <= max_attempts),
    CHECK ((lease_owner IS NULL) = (lease_until IS NULL))
);
CREATE INDEX jobs_claim ON jobs(status, run_after, priority DESC);

CREATE TABLE actions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    source_id uuid NOT NULL REFERENCES sources(id),
    turn_id uuid REFERENCES turns(id),
    actor_account text NOT NULL,
    operation text NOT NULL,
    destination text NOT NULL,
    payload_hash text NOT NULL,
    idempotency_key text NOT NULL UNIQUE,
    policy_revision bigint NOT NULL CHECK (policy_revision >= 0),
    input_revision bigint CHECK (input_revision >= 1),
    permit_revision bigint CHECK (permit_revision >= 1),
    plugin_version text,
    status text NOT NULL CHECK (status IN ('proposed', 'authorized', 'sending', 'confirmed', 'rejected', 'unknown', 'not_sent', 'needs_attention')),
    platform_receipt text,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE outbox (
    action_id uuid PRIMARY KEY REFERENCES actions(id),
    payload_ref text NOT NULL,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    status text NOT NULL CHECK (status IN ('pending', 'sending', 'confirmed', 'unknown', 'not_sent', 'needs_attention', 'cancelled')),
    platform_message_id text,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX outbox_due ON outbox(status, next_attempt_at);

CREATE TABLE message_anchors (
    source_id uuid NOT NULL REFERENCES sources(id),
    thread_id uuid NOT NULL REFERENCES threads(id),
    platform_message_id text NOT NULL,
    turn_id uuid,
    reply_kind text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (source_id, thread_id, platform_message_id),
    FOREIGN KEY (thread_id, turn_id) REFERENCES turns(thread_id, id)
);

CREATE TABLE audit_log (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    actor_id text NOT NULL,
    operation text NOT NULL,
    object_kind text NOT NULL,
    object_key text NOT NULL,
    before_revision_id bigint REFERENCES config_revisions(id),
    after_revision_id bigint REFERENCES config_revisions(id),
    reason text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_log_object ON audit_log(object_kind, object_key, created_at DESC);

-- +goose Down
DROP TABLE audit_log;
DROP TABLE message_anchors;
DROP TABLE outbox;
DROP TABLE actions;
DROP TABLE jobs;
DROP TABLE turns;
DROP TABLE events;
DROP TABLE threads;
DROP TABLE sources;
DROP TABLE config_revisions;
