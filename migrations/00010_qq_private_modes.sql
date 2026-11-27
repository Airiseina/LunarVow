-- +goose Up
ALTER TABLE qq_relations DROP CONSTRAINT qq_relations_score_check;
ALTER TABLE qq_relations ADD CONSTRAINT qq_relations_score_check CHECK (score BETWEEN -100 AND 100);
ALTER TABLE qq_relations ADD COLUMN proactive_optout boolean NOT NULL DEFAULT false;
ALTER TABLE qq_relation_adjustments DROP CONSTRAINT qq_relation_adjustments_reason_check;
ALTER TABLE qq_relation_adjustments DROP CONSTRAINT qq_relation_adjustments_delta_check;
ALTER TABLE qq_relation_adjustments ADD CONSTRAINT qq_relation_adjustments_reason_check CHECK (reason IN ('刷屏','辱骂','恢复'));
ALTER TABLE qq_relation_adjustments ADD CONSTRAINT qq_relation_adjustments_delta_check CHECK (delta BETWEEN -5 AND 100);

CREATE TABLE qq_dm_mode (
    source_id uuid PRIMARY KEY REFERENCES sources(id),
    enabled boolean NOT NULL DEFAULT false,
    reset_at timestamptz
);

CREATE TABLE qq_admin_todos (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source_id uuid NOT NULL REFERENCES sources(id),
    actor_id text NOT NULL,
    event_id uuid NOT NULL UNIQUE REFERENCES events(id),
    body text NOT NULL CHECK (octet_length(body) BETWEEN 1 AND 480),
    done_at timestamptz
);
CREATE INDEX qq_admin_open_todos ON qq_admin_todos(source_id,actor_id,id) WHERE done_at IS NULL;

-- Preserve an explicit opt-out from the old interface. A default legacy value
-- did not represent a user choice.
WITH choices AS (
    SELECT DISTINCT ON (e.source_id,e.actor_id) e.source_id,e.actor_id,
           trim(q.text_body)='关闭主动消息' AS opted_out
    FROM events e JOIN threads t ON t.id=e.thread_id JOIN qq_messages q ON q.event_id=e.id
    WHERE t.kind='dm' AND NOT q.anonymous AND trim(q.text_body) IN ('开启主动消息','关闭主动消息')
    ORDER BY e.source_id,e.actor_id,e.seq DESC
)
UPDATE qq_relations r SET proactive_optout=c.opted_out
FROM choices c WHERE r.source_id=c.source_id AND r.actor_id=c.actor_id;

UPDATE qq_followups SET state='cancelled' WHERE state IN ('pending','queued');
WITH retired AS (
    UPDATE outbox o SET status='cancelled',outcome_code='legacy_followup_retired'
    FROM actions a WHERE a.id=o.action_id AND a.qq_proactive='dm'
      AND a.idempotency_key LIKE 'qq:followup:%' AND o.status='pending'
    RETURNING o.action_id
)
UPDATE actions SET status='rejected' WHERE id IN (SELECT action_id FROM retired);

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM qq_admin_todos) OR EXISTS (SELECT 1 FROM qq_dm_mode WHERE reset_at IS NOT NULL)
     OR EXISTS (SELECT 1 FROM qq_relations WHERE score<0)
     OR EXISTS (SELECT 1 FROM qq_relation_adjustments WHERE reason='恢复') THEN
    RAISE EXCEPTION 'cannot downgrade with new QQ private-mode data';
  END IF;
END $$;
-- +goose StatementEnd
DROP TABLE qq_admin_todos;
DROP TABLE qq_dm_mode;
ALTER TABLE qq_relations DROP COLUMN proactive_optout;
ALTER TABLE qq_relations DROP CONSTRAINT qq_relations_score_check;
ALTER TABLE qq_relations ADD CONSTRAINT qq_relations_score_check CHECK (score BETWEEN 0 AND 100);
ALTER TABLE qq_relation_adjustments DROP CONSTRAINT qq_relation_adjustments_reason_check;
ALTER TABLE qq_relation_adjustments DROP CONSTRAINT qq_relation_adjustments_delta_check;
ALTER TABLE qq_relation_adjustments ADD CONSTRAINT qq_relation_adjustments_reason_check CHECK (reason IN ('刷屏','辱骂'));
ALTER TABLE qq_relation_adjustments ADD CONSTRAINT qq_relation_adjustments_delta_check CHECK (delta BETWEEN -5 AND 0);
