-- +goose Up
ALTER TABLE qq_relations ALTER COLUMN score SET DEFAULT 5;
UPDATE qq_group_activity SET score=greatest(0,score-floor(extract(epoch FROM now()-scored_at)/86400)::integer);
ALTER TABLE qq_group_activity DROP CONSTRAINT qq_group_activity_score_check;
ALTER TABLE qq_group_activity ADD CONSTRAINT qq_group_activity_score_check CHECK (score BETWEEN -100 AND 100);
ALTER TABLE qq_group_activity ALTER COLUMN score SET DEFAULT 5;
ALTER TABLE qq_group_activity ADD COLUMN seed_pending boolean NOT NULL DEFAULT false;
ALTER TABLE qq_messages ADD COLUMN sender_is_friend boolean NOT NULL DEFAULT false;
ALTER TABLE qq_messages ADD COLUMN memory_eligible boolean NOT NULL DEFAULT false;
ALTER TABLE memory_summaries ADD COLUMN topic_id uuid REFERENCES qq_topics;
-- Older records carry no friendship/score evidence at the time of admission.
-- Invalidate pre-gate derived prompts and summaries, while retaining source data.
UPDATE memory_clock SET epoch=epoch+1;
ALTER TABLE events ADD COLUMN qq_selected_at timestamptz;
UPDATE events e SET qq_selected_at=e.received_at FROM qq_group_activity g
    WHERE g.thread_id=e.thread_id AND g.score>=60 AND e.qq_observed AND
    (e.chat_pending OR EXISTS(SELECT 1 FROM turns tr WHERE tr.input_event_id=e.id));
UPDATE events e SET chat_pending=false FROM qq_group_activity g
    WHERE g.thread_id=e.thread_id AND g.score<60 AND e.qq_observed AND e.chat_pending;
CREATE TABLE qq_ingress_keys (
    source_id uuid NOT NULL REFERENCES sources,
    dedup_key text NOT NULL,
    PRIMARY KEY(source_id,dedup_key)
);
INSERT INTO qq_ingress_keys SELECT source_id,dedup_key FROM events WHERE kind='qq_message';

CREATE TABLE affinity_ledger (
    source_id uuid NOT NULL REFERENCES sources,
    thread_id uuid REFERENCES threads,
    raw_message_id text NOT NULL,
    -- Raw OneBot IDs may repeat across accounts and conversations. HTTP admin
    -- adjustments have an operation UUID and no originating QQ conversation.
    platform_msg_id text GENERATED ALWAYS AS
        (source_id::text || ':' || coalesce(thread_id::text,'admin') || ':' || raw_message_id) STORED,
    target_type text NOT NULL CHECK (target_type IN ('friend','group')),
    target_id text NOT NULL,
    change_reason text NOT NULL CHECK (change_reason IN
        ('interaction','mild','severe','group_seed','admin_set','admin_moderation','admin_restore')),
    delta integer NOT NULL,
    interaction_at timestamptz,
    recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK ((change_reason='interaction')=(interaction_at IS NOT NULL)),
    PRIMARY KEY (platform_msg_id,target_type,target_id,change_reason)
);
CREATE INDEX affinity_daily ON affinity_ledger(source_id,target_type,target_id,interaction_at)
    WHERE change_reason='interaction' AND delta>0;
CREATE INDEX affinity_message ON affinity_ledger(source_id,thread_id,raw_message_id) WHERE change_reason IN ('mild','severe');
INSERT INTO affinity_ledger(source_id,thread_id,raw_message_id,target_type,target_id,change_reason,delta,interaction_at,recorded_at)
SELECT r.source_id,r.thread_id,q.platform_message_id,d.kind,d.target,'interaction',d.delta,r.recorded_at,r.recorded_at
FROM qq_relation_events r JOIN qq_messages q USING(event_id) JOIN threads t ON t.id=r.thread_id
CROSS JOIN LATERAL (VALUES ('friend',r.actor_id,r.person_delta),('group',t.group_id,r.group_delta)) d(kind,target,delta)
WHERE d.target IS NOT NULL AND d.delta>0;
INSERT INTO affinity_ledger(source_id,thread_id,raw_message_id,target_type,target_id,change_reason,delta,recorded_at)
SELECT a.source_id,e.thread_id,q.platform_message_id,'friend',a.actor_id,
       CASE WHEN a.reason='恢复' THEN 'admin_restore' ELSE 'admin_moderation' END,a.delta,e.received_at
FROM qq_relation_adjustments a JOIN events e ON e.id=a.event_id JOIN qq_messages q ON q.event_id=e.id;

CREATE TABLE qq_group_queue (
    thread_id uuid NOT NULL REFERENCES threads,
    seq bigint NOT NULL,
    event_id uuid NOT NULL UNIQUE REFERENCES events,
    PRIMARY KEY(thread_id,seq)
);
INSERT INTO qq_group_queue
SELECT g.thread_id,e.seq,e.id FROM qq_group_activity g CROSS JOIN LATERAL (
    SELECT seq,id FROM events WHERE thread_id=g.thread_id AND qq_observed AND seq>g.checked_through
    AND NOT chat_pending ORDER BY seq DESC LIMIT 50
) e WHERE g.score>=60;

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM qq_group_activity WHERE score<0) THEN
    RAISE EXCEPTION 'the previous schema cannot represent a banned group';
  END IF;
END $$;
-- +goose StatementEnd
DROP TABLE qq_group_queue;
DROP TABLE qq_ingress_keys;
DROP TABLE affinity_ledger;
ALTER TABLE events DROP COLUMN qq_selected_at;
ALTER TABLE qq_messages DROP COLUMN sender_is_friend;
ALTER TABLE qq_messages DROP COLUMN memory_eligible;
ALTER TABLE memory_summaries DROP COLUMN topic_id;
ALTER TABLE qq_group_activity DROP COLUMN seed_pending;
ALTER TABLE qq_group_activity DROP CONSTRAINT qq_group_activity_score_check;
ALTER TABLE qq_group_activity ADD CONSTRAINT qq_group_activity_score_check CHECK (score BETWEEN 0 AND 100);
ALTER TABLE qq_group_activity ALTER COLUMN score SET DEFAULT 0;
ALTER TABLE qq_relations ALTER COLUMN score SET DEFAULT 0;
