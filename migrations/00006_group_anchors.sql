-- +goose Up
ALTER TABLE message_anchors ADD COLUMN action_id uuid REFERENCES actions(id) ON DELETE CASCADE;

-- The existing primary key indexes (source_id, thread_id, platform_message_id)
-- and makes repeated bubble receipts safe with ON CONFLICT DO NOTHING.
CREATE INDEX message_anchors_action_id_idx ON message_anchors(action_id) WHERE action_id IS NOT NULL;

UPDATE message_anchors anchor SET action_id=a.id
FROM outbox o JOIN actions a ON a.id=o.action_id
WHERE anchor.action_id IS NULL AND anchor.source_id=a.source_id
  AND anchor.thread_id=a.thread_id AND anchor.platform_message_id=o.platform_message_id;

-- +goose Down
DROP INDEX message_anchors_action_id_idx;
ALTER TABLE message_anchors DROP COLUMN action_id;
