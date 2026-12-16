-- +goose Up
ALTER TABLE bot_life_feeds DROP CONSTRAINT bot_life_feeds_origin_check,
    ADD CONSTRAINT bot_life_feeds_origin_check CHECK (origin IN ('plugin', 'surf', 'gateway'));

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION capture_rsi_delivery() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.status='confirmed' THEN
        INSERT INTO rsi_deliveries(source_id,action_id)
            SELECT a.source_id,a.id FROM actions a JOIN sources s ON s.id=a.source_id
            WHERE s.kind='qq_onebot11' AND a.id=NEW.action_id AND a.turn_id IS NOT NULL
            ON CONFLICT(action_id) DO NOTHING;
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE TABLE gateway_platforms (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    source_id uuid NOT NULL UNIQUE REFERENCES sources(id) ON DELETE CASCADE,
    platform text NOT NULL,
    protocol text NOT NULL CHECK (protocol IN ('bilicat.v1','channel.v1')),
    account_id text NOT NULL,
    display_name text NOT NULL DEFAULT '',
    token_hash text NOT NULL UNIQUE,
    enabled boolean NOT NULL DEFAULT true,
    advertised_capabilities text[] NOT NULL DEFAULT '{}',
    granted_capabilities text[] NOT NULL DEFAULT '{}',
    browse_schema jsonb NOT NULL DEFAULT '[]',
    store_id uuid,
    checkpoint_revision bigint NOT NULL DEFAULT 0,
    baseline_at timestamptz,
    online boolean NOT NULL DEFAULT false,
    last_seen_at timestamptz,
    health_json jsonb NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE gateway_platform_settings (
    source_id uuid PRIMARY KEY REFERENCES sources(id) ON DELETE CASCADE,
    dm_enabled boolean NOT NULL DEFAULT false,
    dm_reply_max_chars int NOT NULL DEFAULT 500 CHECK (dm_reply_max_chars BETWEEN 50 AND 4000),
    browse_enabled boolean NOT NULL DEFAULT false,
    browse_runs_per_day int NOT NULL DEFAULT 3 CHECK (browse_runs_per_day BETWEEN 1 AND 24),
    browse_interval_minutes int NOT NULL DEFAULT 0 CHECK (browse_interval_minutes BETWEEN 0 AND 1440),
    browse_items_per_run int NOT NULL DEFAULT 2 CHECK (browse_items_per_run BETWEEN 1 AND 10),
    window_start_hour int NOT NULL DEFAULT 9 CHECK (window_start_hour BETWEEN 0 AND 23),
    window_end_hour int NOT NULL DEFAULT 23 CHECK (window_end_hour BETWEEN 0 AND 24),
    browse_options jsonb NOT NULL DEFAULT '{}',
    next_browse_at timestamptz,
    last_browse_at timestamptz,
    last_browse_status text NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE channel_windows (
    source_id uuid NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    window_id uuid NOT NULL,
    peer_id text NOT NULL,
    old_anchor text NOT NULL DEFAULT '0',
    top_seq text NOT NULL DEFAULT '0',
    covered_to text NOT NULL DEFAULT '0',
    received_through bigint NOT NULL DEFAULT 0,
    expected_count bigint,
    coverage text NOT NULL DEFAULT 'open' CHECK (coverage IN ('open','complete','partial')),
    gap_reason text,
    baseline_at timestamptz,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (source_id, window_id)
);
CREATE INDEX channel_windows_peer ON channel_windows(source_id, peer_id, updated_at DESC);

CREATE TABLE channel_inbox (
    source_id uuid NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    wire_event_id text NOT NULL,
    window_id uuid,
    peer_id text NOT NULL,
    seq text NOT NULL DEFAULT '0',
    kind text NOT NULL,
    disposition text NOT NULL CHECK (disposition IN ('stored','duplicate','filtered')),
    event_id uuid REFERENCES events(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (source_id, wire_event_id)
);
CREATE INDEX channel_inbox_window ON channel_inbox(source_id, window_id);

CREATE TABLE channel_messages (
    event_id uuid PRIMARY KEY REFERENCES events(id) ON DELETE CASCADE,
    source_id uuid NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    platform_message_id text NOT NULL DEFAULT '',
    seq text NOT NULL DEFAULT '0',
    peer_id text NOT NULL,
    sender_name text NOT NULL DEFAULT '',
    msg_type text NOT NULL DEFAULT 'text',
    text_body text NOT NULL DEFAULT '',
    attachments jsonb NOT NULL DEFAULT '[]',
    platform_at timestamptz,
    time_trust text NOT NULL DEFAULT 'platform',
    revoked boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX channel_messages_peer ON channel_messages(source_id, peer_id, created_at DESC);

CREATE TABLE channel_send_state (
    source_id uuid NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    peer_id text NOT NULL,
    last_in_seq text,
    last_consumed_seq text,
    last_block_seq text,
    privacy_denied boolean NOT NULL DEFAULT false,
    unresolved_action_id uuid REFERENCES actions(id) ON DELETE SET NULL,
    not_before timestamptz,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (source_id, peer_id)
);

-- +goose Down
DROP TABLE channel_send_state;
DROP TABLE channel_messages;
DROP TABLE channel_inbox;
DROP TABLE channel_windows;
DROP TABLE gateway_platform_settings;
DROP TABLE gateway_platforms;

DELETE FROM bot_life_feeds WHERE origin = 'gateway';
ALTER TABLE bot_life_feeds DROP CONSTRAINT bot_life_feeds_origin_check,
    ADD CONSTRAINT bot_life_feeds_origin_check CHECK (origin IN ('plugin', 'surf'));

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION capture_rsi_delivery() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.status='confirmed' THEN
        INSERT INTO rsi_deliveries(source_id,action_id)
            SELECT source_id,id FROM actions WHERE id=NEW.action_id AND turn_id IS NOT NULL
            ON CONFLICT(action_id) DO NOTHING;
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
