-- +goose Up
-- Retire the old command-driven demo without deleting the audit trail.
UPDATE jobs SET status='cancelled',lease_owner=NULL,lease_until=NULL
    WHERE kind='a4_route' AND status IN ('queued','running');
UPDATE tickets SET state='cancelled',input_revision=input_revision+1
    WHERE workflow='demo.v1' AND state IN ('queued','running','waiting_external','waiting_user');
UPDATE worker_states SET lease_owner=NULL,lease_until=NULL WHERE ticket_id IN (SELECT id FROM tickets WHERE workflow='demo.v1');
UPDATE actions a SET status='rejected' FROM outbox o
    WHERE o.action_id=a.id AND a.task_reply_kind IS NOT NULL AND o.status='pending';
UPDATE outbox o SET status='cancelled',outcome_code='legacy_demo_retired' FROM actions a
    WHERE a.id=o.action_id AND a.task_reply_kind IS NOT NULL AND o.status='pending';
ALTER TABLE tickets DROP CONSTRAINT tickets_workflow_check;
ALTER TABLE tickets ADD CONSTRAINT tickets_workflow_check CHECK (workflow IN ('demo.v1','chat.lookup.v1'));
ALTER TABLE mandates DROP CONSTRAINT mandates_capability_check;
ALTER TABLE mandates ADD CONSTRAINT mandates_capability_check CHECK (capability IN ('demo.simulate','chat.lookup'));

-- +goose Down
-- Historical shutdown changes are intentionally not reversed.
-- +goose StatementBegin
DO $$ BEGIN
  IF EXISTS (SELECT FROM tickets WHERE workflow='chat.lookup.v1') THEN
    RAISE EXCEPTION 'cannot downgrade with lookup history';
  END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE mandates DROP CONSTRAINT mandates_capability_check;
ALTER TABLE mandates ADD CONSTRAINT mandates_capability_check CHECK (capability='demo.simulate');
ALTER TABLE tickets DROP CONSTRAINT tickets_workflow_check;
ALTER TABLE tickets ADD CONSTRAINT tickets_workflow_check CHECK (workflow='demo.v1');
