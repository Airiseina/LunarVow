-- +goose Up
ALTER TABLE events ADD COLUMN qq_observed boolean NOT NULL DEFAULT false;
ALTER TABLE actions ADD COLUMN qq_proactive text NOT NULL DEFAULT '' CHECK (qq_proactive IN ('','group','dm'));
CREATE INDEX qq_proactive_actions ON actions(source_id,qq_proactive,created_at) WHERE qq_proactive<>'';
CREATE TABLE qq_relations (
    source_id uuid NOT NULL REFERENCES sources(id),
    actor_id text NOT NULL,
    score integer NOT NULL DEFAULT 0 CHECK (score BETWEEN 0 AND 100),
    last_interaction_at timestamptz,
    last_score_at timestamptz,
    proactive_allowed boolean NOT NULL DEFAULT false,
    media_optout boolean NOT NULL DEFAULT false,
    PRIMARY KEY(source_id,actor_id)
);
CREATE TABLE qq_group_activity (
    thread_id uuid PRIMARY KEY REFERENCES threads(id),
    score integer NOT NULL DEFAULT 0 CHECK (score BETWEEN 0 AND 100),
    band text NOT NULL DEFAULT 'new' CHECK (band IN ('new','unfamiliar','familiar','active')),
    scored_at timestamptz NOT NULL DEFAULT now(),
    muted_until timestamptz,
    checked_through bigint NOT NULL DEFAULT 0,
    next_check_at timestamptz NOT NULL DEFAULT now(),
    observed_count integer NOT NULL DEFAULT 0,
    sampled_count integer NOT NULL DEFAULT 0,
    suppressed_count integer NOT NULL DEFAULT 0
);
CREATE TABLE qq_relation_events (
    event_id uuid PRIMARY KEY REFERENCES events(id),
    source_id uuid NOT NULL REFERENCES sources(id),
    thread_id uuid NOT NULL REFERENCES threads(id),
    actor_id text NOT NULL,
    person_delta integer NOT NULL CHECK (person_delta BETWEEN 0 AND 1),
    group_delta integer NOT NULL CHECK (group_delta BETWEEN 0 AND 3),
    recorded_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX qq_relation_daily ON qq_relation_events(source_id,recorded_at,actor_id,thread_id);
CREATE TABLE qq_relation_adjustments (
    event_id uuid PRIMARY KEY REFERENCES events(id),
    source_id uuid NOT NULL,
    actor_id text NOT NULL,
    reason text NOT NULL CHECK (reason IN ('刷屏','辱骂')),
    delta integer NOT NULL CHECK (delta BETWEEN -5 AND 0),
    FOREIGN KEY(source_id,actor_id) REFERENCES qq_relations(source_id,actor_id)
);
CREATE TABLE qq_interests (
    source_id uuid NOT NULL REFERENCES sources(id),
    label text NOT NULL,
    source_event_id uuid NOT NULL REFERENCES events(id),
    revision bigint NOT NULL DEFAULT 1,
    active boolean NOT NULL,
    PRIMARY KEY(source_id,label)
);
CREATE INDEX qq_observed_events ON events(thread_id,received_at) WHERE qq_observed;
CREATE TABLE qq_followups (
    event_id uuid PRIMARY KEY REFERENCES events(id),
    source_id uuid NOT NULL,
    actor_id text NOT NULL,
    body text NOT NULL CHECK (octet_length(body) BETWEEN 1 AND 480),
    expires_at timestamptz NOT NULL,
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','queued','cancelled')),
    FOREIGN KEY(source_id,actor_id) REFERENCES qq_relations(source_id,actor_id)
);
CREATE UNIQUE INDEX qq_one_pending_followup ON qq_followups(source_id,actor_id) WHERE state='pending';

-- +goose Down
DROP TABLE qq_followups;
DROP TABLE qq_interests;
DROP TABLE qq_relation_adjustments;
DROP INDEX qq_observed_events;
DROP TABLE qq_relation_events;
DROP TABLE qq_group_activity;
DROP TABLE qq_relations;
DROP INDEX qq_proactive_actions;
ALTER TABLE actions DROP COLUMN qq_proactive;
ALTER TABLE events DROP COLUMN qq_observed;
