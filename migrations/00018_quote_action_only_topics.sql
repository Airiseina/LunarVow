-- +goose Up
ALTER TABLE qq_topic_members
    DROP CONSTRAINT IF EXISTS qq_topic_members_check,
    DROP CONSTRAINT IF EXISTS qq_topic_members_check1,
    ADD CONSTRAINT qq_topic_members_reference_check
        CHECK ((basis = 'reference') = (quoted_event_id IS NOT NULL OR quoted_action_id IS NOT NULL));

-- +goose Down
-- Older versions can keep the topic and platform reply anchor, but cannot store an action-only reference.
UPDATE qq_topic_members SET basis = 'start', quoted_action_id = NULL
WHERE quoted_event_id IS NULL AND quoted_action_id IS NOT NULL;

ALTER TABLE qq_topic_members
    DROP CONSTRAINT qq_topic_members_reference_check,
    ADD CONSTRAINT qq_topic_members_check CHECK ((basis = 'reference') = (quoted_event_id IS NOT NULL)),
    ADD CONSTRAINT qq_topic_members_check1 CHECK (quoted_action_id IS NULL OR quoted_event_id IS NOT NULL);
