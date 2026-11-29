-- +goose Up
DROP VIEW memory_fact_contents;
ALTER TABLE user_memories ADD COLUMN admin_curated boolean NOT NULL DEFAULT false;
-- The contents view must expose the new admission provenance too.
CREATE OR REPLACE VIEW memory_fact_contents AS
SELECT m.*, coalesce(c.original_body,m.body) AS full_body, coalesce(c.original_card,m.card) AS full_card
FROM user_memories m LEFT JOIN user_memory_cold c ON c.memory_id=m.id AND c.revision=m.revision;

CREATE TABLE admin_triggers (
    id bigserial PRIMARY KEY,
    source_id uuid NOT NULL REFERENCES sources(id),
    kind text NOT NULL CHECK(kind IN ('memory','group','dm','rsi')),
    actor text NOT NULL,
    event_id uuid REFERENCES events(id),
    state text NOT NULL DEFAULT 'queued' CHECK(state IN ('queued','running','completed','failed')),
    result text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    lease_until timestamptz,
    fence bigint NOT NULL DEFAULT 0,
    UNIQUE(event_id)
);

-- +goose Down
DROP TABLE admin_triggers;
DROP VIEW memory_fact_contents;
ALTER TABLE user_memories DROP COLUMN admin_curated;
CREATE VIEW memory_fact_contents AS
SELECT m.*, coalesce(c.original_body,m.body) AS full_body, coalesce(c.original_card,m.card) AS full_card
FROM user_memories m LEFT JOIN user_memory_cold c ON c.memory_id=m.id AND c.revision=m.revision;
