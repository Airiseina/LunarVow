-- +goose Up
CREATE TABLE platform_identity_bindings (
    id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    gateway_source_id     uuid NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    platform              text NOT NULL,
    external_user_id      text NOT NULL,
    external_display_name text NOT NULL DEFAULT '',
    qq_source_id          uuid NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    qq_actor_id           text NOT NULL,
    status                text NOT NULL CHECK (status IN ('pending', 'approved', 'rejected', 'revoked')),
    requested_by          text NOT NULL CHECK (requested_by IN ('admin', 'external_dm', 'qq_dm')),
    request_note          text NOT NULL DEFAULT '',
    video_forward_target  text NOT NULL DEFAULT 'inherit' CHECK (video_forward_target IN ('inherit', 'auto', 'client', 'qq')),
    reviewed_by           text,
    reviewed_at           timestamptz,
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now()
);
-- 同一外部账号最多只有一条 pending/approved 记录
CREATE UNIQUE INDEX idx_platform_bindings_ext_active
    ON platform_identity_bindings (gateway_source_id, external_user_id)
    WHERE status IN ('pending', 'approved');
-- 同一个 QQ 好友在同一个外部平台实例下唯一绑定一个外部账号（但允许同时绑定 B 站 + 抖音 + 贴吧）
CREATE UNIQUE INDEX idx_platform_bindings_qq_active
    ON platform_identity_bindings (gateway_source_id, qq_actor_id)
    WHERE status IN ('pending', 'approved');
CREATE INDEX idx_platform_bindings_qq_lookup
    ON platform_identity_bindings (qq_source_id, qq_actor_id, status);

CREATE TABLE gateway_turns (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    source_id        uuid NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    thread_id        uuid NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
    event_id         uuid NOT NULL UNIQUE REFERENCES events(id) ON DELETE CASCADE,
    peer_id          text NOT NULL,
    status           text NOT NULL CHECK (status IN ('queued', 'routing', 'waiting_video', 'running', 'completed', 'cancelled', 'expired', 'failed')),
    route_kind       text NOT NULL DEFAULT 'chat', -- chat / lookup / video_forward / binding
    route_payload    jsonb NOT NULL DEFAULT '{}'::jsonb,
    video_context    text NOT NULL DEFAULT '',
    search_context   text NOT NULL DEFAULT '',
    lease_owner      text,
    lease_until      timestamptz,
    fence            bigint NOT NULL DEFAULT 0,
    attempt          int NOT NULL DEFAULT 0,
    max_attempts     int NOT NULL DEFAULT 2,
    error_code       text NOT NULL DEFAULT '',
    deadline_at      timestamptz NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idx_gateway_turns_claim
    ON gateway_turns (status, source_id, created_at)
    WHERE status IN ('queued', 'routing', 'waiting_video', 'running');
CREATE INDEX idx_gateway_turns_thread_active
    ON gateway_turns (thread_id)
    WHERE status IN ('routing', 'waiting_video', 'running');

ALTER TABLE gateway_platform_settings
    ADD COLUMN video_forward_target text NOT NULL DEFAULT 'auto' CHECK (video_forward_target IN ('auto', 'client', 'qq')),
    ADD COLUMN max_concurrent_turns int NOT NULL DEFAULT 2 CHECK (max_concurrent_turns BETWEEN 1 AND 8);

-- +goose Down
ALTER TABLE gateway_platform_settings DROP COLUMN max_concurrent_turns, DROP COLUMN video_forward_target;
DROP TABLE gateway_turns;
DROP TABLE platform_identity_bindings;
