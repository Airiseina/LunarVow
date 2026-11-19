-- +goose Up
CREATE TABLE qq_topics (
    id uuid PRIMARY KEY REFERENCES events(id),
    thread_id uuid NOT NULL REFERENCES threads(id),
    last_activity_at timestamptz NOT NULL
);
CREATE TABLE qq_topic_members (
    event_id uuid PRIMARY KEY REFERENCES qq_messages(event_id),
    topic_id uuid NOT NULL REFERENCES qq_topics(id),
    basis text NOT NULL CHECK (basis IN ('start','reference','supplement','term_match')),
    quoted_event_id uuid REFERENCES qq_messages(event_id),
    quoted_action_id uuid REFERENCES actions(id),
    CHECK ((basis='reference')=(quoted_event_id IS NOT NULL)),
    CHECK (quoted_action_id IS NULL OR quoted_event_id IS NOT NULL)
);
CREATE INDEX qq_topic_members_topic ON qq_topic_members(topic_id);
CREATE INDEX qq_messages_platform_id ON qq_messages(platform_message_id);
CREATE INDEX outbox_platform_receipt ON outbox(platform_message_id) WHERE status='confirmed';

-- +goose Down
DROP INDEX outbox_platform_receipt;
DROP INDEX qq_messages_platform_id;
DROP TABLE qq_topic_members;
DROP TABLE qq_topics;
