-- +goose Up
-- LunarVow baseline schema (PostgreSQL 17; optional pgvector / pg_jieba / pg_textsearch).

-- Tables
CREATE TABLE actions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    source_id uuid NOT NULL,
    turn_id uuid,
    actor_account text NOT NULL,
    operation text NOT NULL,
    destination text NOT NULL,
    payload_hash text NOT NULL,
    idempotency_key text NOT NULL,
    policy_revision bigint NOT NULL,
    input_revision bigint,
    permit_revision bigint,
    plugin_version text,
    status text NOT NULL,
    platform_receipt text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    event_id uuid,
    thread_id uuid,
    ticket_id bigint,
    task_reply_kind text,
    task_part smallint,
    qq_proactive text DEFAULT ''::text NOT NULL,
    qq_media_id bigint,
    qq_media_revision bigint,
    qq_media_attached boolean DEFAULT false NOT NULL,
    CONSTRAINT actions_input_revision_check CHECK ((input_revision >= 1)),
    CONSTRAINT actions_permit_revision_check CHECK ((permit_revision >= 1)),
    CONSTRAINT actions_policy_revision_check CHECK ((policy_revision >= 0)),
    CONSTRAINT actions_qq_proactive_check CHECK ((qq_proactive = ANY (ARRAY[''::text, 'group'::text, 'dm'::text]))),
    CONSTRAINT actions_status_check CHECK ((status = ANY (ARRAY['proposed'::text, 'authorized'::text, 'sending'::text, 'confirmed'::text, 'rejected'::text, 'unknown'::text, 'not_sent'::text, 'needs_attention'::text])))
);
CREATE TABLE admin_triggers (
    id bigint NOT NULL,
    source_id uuid NOT NULL,
    kind text NOT NULL,
    actor text NOT NULL,
    event_id uuid,
    state text DEFAULT 'queued'::text NOT NULL,
    result text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    finished_at timestamp with time zone,
    lease_until timestamp with time zone,
    fence bigint DEFAULT 0 NOT NULL,
    target_actor text DEFAULT ''::text NOT NULL,
    CONSTRAINT admin_triggers_kind_check CHECK ((kind = ANY (ARRAY['memory'::text, 'group'::text, 'dm'::text, 'rsi'::text, 'sticker_patrol'::text, 'group_open'::text]))),
    CONSTRAINT admin_triggers_state_check CHECK ((state = ANY (ARRAY['queued'::text, 'running'::text, 'completed'::text, 'failed'::text])))
);
CREATE TABLE affinity_ledger (
    source_id uuid NOT NULL,
    thread_id uuid,
    raw_message_id text NOT NULL,
    platform_msg_id text GENERATED ALWAYS AS ((((((source_id)::text || ':'::text) || COALESCE((thread_id)::text, 'admin'::text)) || ':'::text) || raw_message_id)) STORED NOT NULL,
    target_type text NOT NULL,
    target_id text NOT NULL,
    change_reason text NOT NULL,
    delta integer NOT NULL,
    interaction_at timestamp with time zone,
    recorded_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    CONSTRAINT affinity_ledger_change_reason_check CHECK ((change_reason = ANY (ARRAY['interaction'::text, 'mild'::text, 'severe'::text, 'group_seed'::text, 'admin_set'::text, 'admin_moderation'::text, 'admin_restore'::text]))),
    CONSTRAINT affinity_ledger_check CHECK (((change_reason = 'interaction'::text) = (interaction_at IS NOT NULL))),
    CONSTRAINT affinity_ledger_target_type_check CHECK ((target_type = ANY (ARRAY['friend'::text, 'group'::text])))
);
CREATE TABLE audit_log (
    id bigint NOT NULL,
    actor_id text NOT NULL,
    operation text NOT NULL,
    object_kind text NOT NULL,
    object_key text NOT NULL,
    before_revision_id bigint,
    after_revision_id bigint,
    reason text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);
CREATE TABLE bot_circuit_breakers (
    source_id uuid NOT NULL,
    module text NOT NULL,
    state text DEFAULT 'closed'::text NOT NULL,
    consecutive_failures integer DEFAULT 0 NOT NULL,
    opened_at timestamp with time zone,
    reason text DEFAULT ''::text NOT NULL,
    CONSTRAINT bot_circuit_breakers_module_check CHECK ((module = ANY (ARRAY['profile'::text, 'qzone'::text]))),
    CONSTRAINT bot_circuit_breakers_state_check CHECK ((state = ANY (ARRAY['closed'::text, 'open'::text])))
);
CREATE TABLE bot_life_feeds (
    id bigint NOT NULL,
    source_id uuid NOT NULL,
    origin text NOT NULL,
    plugin_id text,
    idempotency_key text DEFAULT ''::text NOT NULL,
    kind text NOT NULL,
    title text DEFAULT ''::text NOT NULL,
    url text DEFAULT ''::text NOT NULL,
    raw_text text DEFAULT ''::text NOT NULL,
    raw_meta jsonb DEFAULT '{}'::jsonb NOT NULL,
    images jsonb DEFAULT '[]'::jsonb NOT NULL,
    trigger_event boolean DEFAULT false NOT NULL,
    occurred_at timestamp with time zone,
    state text DEFAULT 'pending'::text NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    lease_until timestamp with time zone,
    interest_score smallint,
    summary text DEFAULT ''::text NOT NULL,
    impression text DEFAULT ''::text NOT NULL,
    tags text[] DEFAULT '{}'::text[] NOT NULL,
    promoted_memory_id bigint,
    promoted_library_at timestamp with time zone,
    shared_dm_at timestamp with time zone,
    shared_group_at timestamp with time zone,
    used_profile_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    summarized_at timestamp with time zone,
    CONSTRAINT bot_life_feeds_images_check CHECK (((jsonb_typeof(images) = 'array'::text) AND (jsonb_array_length(images) <= 6))),
    CONSTRAINT bot_life_feeds_interest_score_check CHECK (((interest_score >= 1) AND (interest_score <= 10))),
    CONSTRAINT bot_life_feeds_kind_check CHECK ((kind = ANY (ARRAY['video'::text, 'anime'::text, 'music'::text, 'article'::text, 'event'::text, 'other'::text]))),
    CONSTRAINT bot_life_feeds_origin_check CHECK ((origin = ANY (ARRAY['plugin'::text, 'surf'::text]))),
    CONSTRAINT bot_life_feeds_raw_text_check CHECK ((octet_length(raw_text) <= 16384)),
    CONSTRAINT bot_life_feeds_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'summarizing'::text, 'ready'::text, 'discarded'::text, 'failed'::text])))
);
CREATE TABLE bot_profile_actions (
    id bigint NOT NULL,
    source_id uuid NOT NULL,
    module text NOT NULL,
    action text NOT NULL,
    origin text NOT NULL,
    plugin_id text,
    target_uin text DEFAULT ''::text NOT NULL,
    ref_tid text DEFAULT ''::text NOT NULL,
    payload_summary text DEFAULT ''::text NOT NULL,
    payload jsonb DEFAULT '{}'::jsonb NOT NULL,
    state text DEFAULT 'planned'::text NOT NULL,
    error_code text DEFAULT ''::text NOT NULL,
    error_text text DEFAULT ''::text NOT NULL,
    planned_at timestamp with time zone DEFAULT now() NOT NULL,
    started_at timestamp with time zone,
    done_at timestamp with time zone,
    dedup_key text NOT NULL,
    CONSTRAINT bot_profile_actions_module_check CHECK ((module = ANY (ARRAY['profile'::text, 'qzone'::text]))),
    CONSTRAINT bot_profile_actions_origin_check CHECK ((origin = ANY (ARRAY['bot'::text, 'plugin'::text, 'admin'::text]))),
    CONSTRAINT bot_profile_actions_state_check CHECK ((state = ANY (ARRAY['planned'::text, 'running'::text, 'done'::text, 'failed'::text, 'skipped'::text])))
);
CREATE TABLE bot_profile_assets (
    id bigint NOT NULL,
    source_id uuid NOT NULL,
    data bytea NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT bot_profile_assets_data_check CHECK ((octet_length(data) <= 2097152))
);
CREATE TABLE bot_schedules (
    id bigint NOT NULL,
    source_id uuid NOT NULL,
    kind text NOT NULL,
    target_kind text NOT NULL,
    target_id text NOT NULL,
    thread_id uuid,
    creator_actor_id text DEFAULT ''::text NOT NULL,
    creator_name text DEFAULT ''::text NOT NULL,
    created_by text NOT NULL,
    fire_at timestamp with time zone NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    context_summary text NOT NULL,
    visibility_level text NOT NULL,
    origin_event_id uuid,
    feed_id bigint,
    memory_id bigint,
    state text DEFAULT 'pending'::text NOT NULL,
    skip_reason text DEFAULT ''::text NOT NULL,
    fired_event_id uuid,
    lease_until timestamp with time zone,
    dedup_key text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT bot_schedules_check CHECK (((target_kind <> 'group'::text) OR (visibility_level = 'chat_shareable'::text))),
    CONSTRAINT bot_schedules_context_summary_check CHECK ((char_length(context_summary) <= 300)),
    CONSTRAINT bot_schedules_created_by_check CHECK ((created_by = ANY (ARRAY['chat'::text, 'calendar'::text, 'memory'::text, 'bot'::text, 'plugin'::text, 'admin'::text]))),
    CONSTRAINT bot_schedules_kind_check CHECK ((kind = ANY (ARRAY['reminder'::text, 'festival'::text, 'birthday'::text, 'self_timer'::text, 'external_event'::text]))),
    CONSTRAINT bot_schedules_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'firing'::text, 'fired'::text, 'cancelled'::text, 'expired'::text, 'skipped'::text, 'failed'::text]))),
    CONSTRAINT bot_schedules_target_kind_check CHECK ((target_kind = ANY (ARRAY['dm'::text, 'group'::text]))),
    CONSTRAINT bot_schedules_visibility_level_check CHECK ((visibility_level = ANY (ARRAY['private_only'::text, 'chat_shareable'::text])))
);
CREATE TABLE bot_surf_runs (
    source_id uuid NOT NULL,
    day date NOT NULL,
    slot integer NOT NULL,
    fire_at timestamp with time zone NOT NULL,
    state text DEFAULT 'pending'::text NOT NULL,
    CONSTRAINT bot_surf_runs_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'running'::text, 'done'::text, 'failed'::text])))
);
CREATE TABLE config_revisions (
    id bigint NOT NULL,
    object_kind text NOT NULL,
    object_key text NOT NULL,
    previous_revision_id bigint,
    actor_id text NOT NULL,
    reason text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);
CREATE TABLE conversation_messages_cold (
    event_id uuid NOT NULL,
    text_body text NOT NULL,
    segments jsonb NOT NULL,
    archived_at timestamp with time zone DEFAULT now() NOT NULL
);
CREATE TABLE conversation_replies_cold (
    action_id uuid NOT NULL,
    event_id uuid NOT NULL,
    segments jsonb NOT NULL,
    archived_at timestamp with time zone DEFAULT now() NOT NULL
);
CREATE TABLE events (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    source_id uuid NOT NULL,
    dedup_key text NOT NULL,
    thread_id uuid NOT NULL,
    seq bigint NOT NULL,
    kind text NOT NULL,
    actor_id text NOT NULL,
    occurred_at timestamp with time zone NOT NULL,
    received_at timestamp with time zone DEFAULT now() NOT NULL,
    content_ref text,
    chat_pending boolean DEFAULT false NOT NULL,
    memory_order bigint NOT NULL,
    qq_observed boolean DEFAULT false NOT NULL,
    qq_selected_at timestamp with time zone,
    proactive_until timestamp with time zone,
    qq_participation_score integer DEFAULT 0 NOT NULL,
    qq_participation_detail text DEFAULT ''::text NOT NULL,
    proactive_manual boolean DEFAULT false NOT NULL,
    schedule_id bigint,
    CONSTRAINT events_seq_check CHECK ((seq >= 1))
);
CREATE TABLE message_anchors (
    source_id uuid NOT NULL,
    thread_id uuid NOT NULL,
    platform_message_id text NOT NULL,
    turn_id uuid,
    reply_kind text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    ticket_id bigint
);
CREATE TABLE outbox (
    action_id uuid NOT NULL,
    payload_ref text NOT NULL,
    next_attempt_at timestamp with time zone DEFAULT now() NOT NULL,
    status text NOT NULL,
    platform_message_id text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    payload jsonb,
    lease_owner text,
    lease_until timestamp with time zone,
    fence bigint DEFAULT 0 NOT NULL,
    outcome_code text,
    expires_at timestamp with time zone,
    memory_epoch bigint,
    retry_count integer DEFAULT 0 NOT NULL,
    CONSTRAINT outbox_lease CHECK (((lease_owner IS NULL) = (lease_until IS NULL))),
    CONSTRAINT outbox_status_check CHECK ((status = ANY (ARRAY['pending'::text, 'sending'::text, 'confirmed'::text, 'unknown'::text, 'not_sent'::text, 'needs_attention'::text, 'cancelled'::text])))
);
CREATE TABLE qq_messages (
    event_id uuid NOT NULL,
    platform_message_id text NOT NULL,
    text_body text NOT NULL,
    segments jsonb NOT NULL,
    reply_to_message_id text,
    anonymous boolean DEFAULT false NOT NULL,
    sender_is_friend boolean DEFAULT false NOT NULL,
    memory_eligible boolean DEFAULT false NOT NULL,
    night_staged boolean DEFAULT false NOT NULL,
    sender_name text DEFAULT ''::text NOT NULL,
    CONSTRAINT qq_messages_segments_check CHECK ((jsonb_typeof(segments) = 'array'::text))
);
CREATE TABLE qq_topic_members (
    event_id uuid NOT NULL,
    topic_id uuid NOT NULL,
    basis text NOT NULL,
    quoted_event_id uuid,
    quoted_action_id uuid,
    CONSTRAINT qq_topic_members_basis_check CHECK ((basis = ANY (ARRAY['start'::text, 'reference'::text, 'supplement'::text, 'term_match'::text, 'mention'::text, 'continuity'::text]))),
    CONSTRAINT qq_topic_members_check CHECK (((basis = 'reference'::text) = (quoted_event_id IS NOT NULL))),
    CONSTRAINT qq_topic_members_check1 CHECK (((quoted_action_id IS NULL) OR (quoted_event_id IS NOT NULL)))
);
CREATE TABLE tickets (
    id bigint NOT NULL,
    source_id uuid NOT NULL,
    thread_id uuid NOT NULL,
    origin_event_id uuid NOT NULL,
    requester text NOT NULL,
    parent_ticket_id bigint,
    workflow text NOT NULL,
    goal text NOT NULL,
    state text NOT NULL,
    input_revision bigint DEFAULT 1 NOT NULL,
    deadline_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    result jsonb,
    CONSTRAINT tickets_goal_check CHECK (((length(goal) >= 1) AND (length(goal) <= 500))),
    CONSTRAINT tickets_state_check CHECK ((state = ANY (ARRAY['queued'::text, 'running'::text, 'waiting_external'::text, 'waiting_user'::text, 'succeeded'::text, 'failed'::text, 'cancelled'::text, 'expired'::text]))),
    CONSTRAINT tickets_workflow_check CHECK ((workflow = ANY (ARRAY['demo.v1'::text, 'chat.lookup.v1'::text])))
);
CREATE TABLE turns (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    thread_id uuid NOT NULL,
    input_watermark bigint NOT NULL,
    revision bigint DEFAULT 1 NOT NULL,
    status text NOT NULL,
    lease_owner text,
    lease_until timestamp with time zone,
    fence bigint DEFAULT 0 NOT NULL,
    reply_group text,
    deadline_at timestamp with time zone,
    scope_epoch bigint DEFAULT 0 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    input_event_id uuid,
    input_actor text,
    outcome_code text,
    context_archived_at timestamp with time zone,
    CONSTRAINT turns_check CHECK (((lease_owner IS NULL) = (lease_until IS NULL))),
    CONSTRAINT turns_fence_check CHECK ((fence >= 0)),
    CONSTRAINT turns_input_watermark_check CHECK ((input_watermark >= 1)),
    CONSTRAINT turns_revision_check CHECK ((revision >= 1)),
    CONSTRAINT turns_scope_epoch_check CHECK ((scope_epoch >= 0)),
    CONSTRAINT turns_status_check CHECK ((status = ANY (ARRAY['queued'::text, 'running'::text, 'completed'::text, 'failed'::text, 'cancelled'::text, 'expired'::text])))
);
CREATE TABLE event_assignments (
    event_id uuid NOT NULL,
    intent_part smallint NOT NULL,
    actor_id text NOT NULL,
    handler text NOT NULL,
    ticket_id bigint,
    CONSTRAINT event_assignments_handler_check CHECK ((handler = ANY (ARRAY['task'::text, 'chat'::text, 'router'::text, 'clarification'::text])))
);
CREATE TABLE external_plugin_commands (
    id bigint NOT NULL,
    source_id uuid NOT NULL,
    plugin_id text NOT NULL,
    action_id text NOT NULL,
    payload jsonb DEFAULT '{}'::jsonb NOT NULL,
    state text DEFAULT 'queued'::text NOT NULL,
    result text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    finished_at timestamp with time zone,
    CONSTRAINT external_plugin_commands_state_check CHECK ((state = ANY (ARRAY['queued'::text, 'running'::text, 'completed'::text, 'failed'::text])))
);
CREATE TABLE external_plugin_recipients (
    id bigint NOT NULL,
    source_id uuid NOT NULL,
    plugin_id text NOT NULL,
    kind text NOT NULL,
    target_id text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    CONSTRAINT external_plugin_recipients_kind_check CHECK ((kind = ANY (ARRAY['dm'::text, 'group'::text])))
);
CREATE TABLE external_plugin_runs (
    id bigint NOT NULL,
    source_id uuid NOT NULL,
    plugin_id text NOT NULL,
    trigger_kind text NOT NULL,
    idempotency_key text DEFAULT ''::text NOT NULL,
    title text DEFAULT ''::text NOT NULL,
    item_count integer DEFAULT 0 NOT NULL,
    summary_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    delivery_report jsonb DEFAULT '[]'::jsonb NOT NULL,
    state text DEFAULT 'sending'::text NOT NULL,
    error text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    finished_at timestamp with time zone,
    CONSTRAINT external_plugin_runs_trigger_kind_check CHECK ((trigger_kind = ANY (ARRAY['scheduled'::text, 'manual'::text])))
);
CREATE TABLE external_plugins (
    plugin_id text NOT NULL,
    name text NOT NULL,
    version text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    capabilities jsonb DEFAULT '[]'::jsonb NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    last_heartbeat_at timestamp with time zone,
    last_run_at timestamp with time zone,
    last_status text DEFAULT ''::text NOT NULL,
    last_summary text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    mode text DEFAULT 'pull'::text NOT NULL,
    endpoint_url text DEFAULT ''::text NOT NULL,
    repo_url text DEFAULT ''::text NOT NULL,
    token_hash text DEFAULT ''::text NOT NULL,
    endpoint_token text DEFAULT ''::text NOT NULL,
    config_schema jsonb DEFAULT '{}'::jsonb NOT NULL,
    config_values jsonb DEFAULT '{}'::jsonb NOT NULL,
    config_version bigint DEFAULT 1 NOT NULL,
    actions jsonb DEFAULT '[]'::jsonb NOT NULL,
    fulfills jsonb DEFAULT '[]'::jsonb NOT NULL,
    granted_capabilities jsonb DEFAULT '["push_forward"]'::jsonb NOT NULL,
    recent_logs jsonb DEFAULT '[]'::jsonb NOT NULL,
    CONSTRAINT external_plugins_capabilities_check CHECK ((jsonb_typeof(capabilities) = 'array'::text)),
    CONSTRAINT external_plugins_fulfills_check CHECK ((jsonb_typeof(fulfills) = 'array'::text)),
    CONSTRAINT external_plugins_granted_capabilities_check CHECK ((jsonb_typeof(granted_capabilities) = 'array'::text)),
    CONSTRAINT external_plugins_mode_check CHECK ((mode = ANY (ARRAY['pull'::text, 'http'::text]))),
    CONSTRAINT external_plugins_plugin_id_check CHECK ((plugin_id ~ '^[a-z][a-z0-9_.-]{0,63}$'::text)),
    CONSTRAINT external_plugins_recent_logs_check CHECK ((jsonb_typeof(recent_logs) = 'array'::text))
);
CREATE TABLE group_rhythm_config (
    singleton boolean DEFAULT true NOT NULL,
    active_at_60_sec integer DEFAULT 120 NOT NULL,
    active_at_100_sec integer DEFAULT 600 NOT NULL,
    patrol_at_60_sec integer DEFAULT 360 NOT NULL,
    patrol_at_100_sec integer DEFAULT 120 NOT NULL,
    debounce_sec integer DEFAULT 3 NOT NULL,
    score_threshold integer DEFAULT 50 NOT NULL,
    CONSTRAINT group_rhythm_config_active_at_100_sec_check CHECK (((active_at_100_sec >= 10) AND (active_at_100_sec <= 7200))),
    CONSTRAINT group_rhythm_config_active_at_60_sec_check CHECK (((active_at_60_sec >= 10) AND (active_at_60_sec <= 7200))),
    CONSTRAINT group_rhythm_config_debounce_sec_check CHECK (((debounce_sec >= 1) AND (debounce_sec <= 30))),
    CONSTRAINT group_rhythm_config_patrol_at_100_sec_check CHECK (((patrol_at_100_sec >= 5) AND (patrol_at_100_sec <= 7200))),
    CONSTRAINT group_rhythm_config_patrol_at_60_sec_check CHECK (((patrol_at_60_sec >= 10) AND (patrol_at_60_sec <= 7200))),
    CONSTRAINT group_rhythm_config_score_threshold_check CHECK (((score_threshold >= 10) AND (score_threshold <= 100))),
    CONSTRAINT group_rhythm_config_singleton_check CHECK (singleton)
);
CREATE TABLE jobs (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    kind text NOT NULL,
    owner_kind text NOT NULL,
    owner_id uuid NOT NULL,
    plugin_version text,
    status text NOT NULL,
    priority integer DEFAULT 0 NOT NULL,
    run_after timestamp with time zone DEFAULT now() NOT NULL,
    attempt integer DEFAULT 0 NOT NULL,
    max_attempts integer DEFAULT 3 NOT NULL,
    lease_owner text,
    lease_until timestamp with time zone,
    fence bigint DEFAULT 0 NOT NULL,
    dedup_key text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    memory_key text,
    CONSTRAINT jobs_attempt_check CHECK ((attempt >= 0)),
    CONSTRAINT jobs_check CHECK ((attempt <= max_attempts)),
    CONSTRAINT jobs_check1 CHECK (((lease_owner IS NULL) = (lease_until IS NULL))),
    CONSTRAINT jobs_fence_check CHECK ((fence >= 0)),
    CONSTRAINT jobs_max_attempts_check CHECK ((max_attempts >= 1)),
    CONSTRAINT jobs_status_check CHECK ((status = ANY (ARRAY['queued'::text, 'running'::text, 'waiting_external'::text, 'waiting_user'::text, 'completed'::text, 'failed'::text, 'cancelled'::text])))
);
CREATE TABLE life_feed_config (
    singleton boolean DEFAULT true NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    promote_threshold integer DEFAULT 7 NOT NULL,
    hourly_summary_limit integer DEFAULT 20 NOT NULL,
    raw_retention_days integer DEFAULT 14 NOT NULL,
    summary_hour timestamp with time zone DEFAULT date_trunc('hour'::text, now()) NOT NULL,
    summary_count integer DEFAULT 0 NOT NULL,
    cleaned_at timestamp with time zone,
    chat_context_limit integer DEFAULT 3 NOT NULL,
    profile_context_limit integer DEFAULT 8 NOT NULL,
    external_event_daily_limit integer DEFAULT 6 NOT NULL,
    CONSTRAINT life_feed_config_chat_context_limit_check CHECK (((chat_context_limit >= 0) AND (chat_context_limit <= 20))),
    CONSTRAINT life_feed_config_external_event_daily_limit_check CHECK (((external_event_daily_limit >= 0) AND (external_event_daily_limit <= 50))),
    CONSTRAINT life_feed_config_hourly_summary_limit_check CHECK ((hourly_summary_limit > 0)),
    CONSTRAINT life_feed_config_profile_context_limit_check CHECK (((profile_context_limit >= 0) AND (profile_context_limit <= 20))),
    CONSTRAINT life_feed_config_promote_threshold_check CHECK (((promote_threshold >= 1) AND (promote_threshold <= 10))),
    CONSTRAINT life_feed_config_raw_retention_days_check CHECK ((raw_retention_days > 0)),
    CONSTRAINT life_feed_config_singleton_check CHECK (singleton)
);
CREATE TABLE mandates (
    ticket_id bigint NOT NULL,
    requester text NOT NULL,
    thread_id uuid NOT NULL,
    capability text NOT NULL,
    policy_revision bigint DEFAULT 0 NOT NULL,
    registry_revision bigint DEFAULT 1 NOT NULL,
    CONSTRAINT mandates_capability_check CHECK ((capability = ANY (ARRAY['demo.simulate'::text, 'chat.lookup'::text])))
);
CREATE TABLE user_memories (
    id bigint NOT NULL,
    source_id uuid NOT NULL,
    thread_id uuid,
    subject text NOT NULL,
    fact_key text NOT NULL,
    body text NOT NULL,
    visibility text NOT NULL,
    allowed_group text DEFAULT ''::text NOT NULL,
    external_allowed boolean DEFAULT false NOT NULL,
    revision bigint NOT NULL,
    active boolean DEFAULT true NOT NULL,
    source_event_id uuid,
    valid_from timestamp with time zone DEFAULT now() NOT NULL,
    valid_to timestamp with time zone,
    visibility_level text DEFAULT 'private_only'::text NOT NULL,
    note_format text DEFAULT 'simple_note'::text NOT NULL,
    memory_type text DEFAULT 'semantic'::text NOT NULL,
    card jsonb DEFAULT '{}'::jsonb NOT NULL,
    hits bigint DEFAULT 0 NOT NULL,
    last_access timestamp with time zone,
    trajectory_state text,
    search_text text GENERATED ALWAYS AS (((fact_key || ' '::text) || body)) STORED,
    scope_key text GENERATED ALWAYS AS ((((((((((COALESCE(thread_id, source_id))::text || '/'::text) || subject) || '/'::text) || visibility) || '/'::text) || allowed_group) || '/'::text) || visibility_level)) STORED,
    bot_shareable boolean DEFAULT false NOT NULL,
    review_after timestamp with time zone DEFAULT '-infinity'::timestamp with time zone NOT NULL,
    admin_curated boolean DEFAULT false NOT NULL,
    CONSTRAINT memories_check CHECK (((visibility = 'SHAREABLE'::text) = (allowed_group <> ''::text))),
    CONSTRAINT memories_check1 CHECK (((visibility = 'BOT_PUBLIC'::text) OR (thread_id IS NOT NULL))),
    CONSTRAINT memories_visibility_check CHECK ((visibility = ANY (ARRAY['PRIVATE'::text, 'GROUP_ONLY'::text, 'SHAREABLE'::text, 'BOT_PUBLIC'::text]))),
    CONSTRAINT memories_visibility_level_check CHECK ((visibility_level = ANY (ARRAY['private_only'::text, 'chat_shareable'::text]))),
    CONSTRAINT user_memories_card_check CHECK ((jsonb_typeof(card) = 'object'::text)),
    CONSTRAINT user_memories_memory_type_check CHECK ((memory_type = ANY (ARRAY['semantic'::text, 'episodic'::text, 'procedural'::text]))),
    CONSTRAINT user_memories_note_format_check CHECK ((note_format = ANY (ARRAY['simple_note'::text, 'enhanced_note'::text, 'json_card'::text, 'advanced_json_card'::text]))),
    CONSTRAINT user_memories_trajectory_state_check CHECK ((trajectory_state = ANY (ARRAY['candidate'::text, 'cold'::text, 'consolidated'::text, 'deferred'::text])))
);
CREATE TABLE memory_anniversaries (
    source_id uuid NOT NULL,
    actor_id text NOT NULL,
    kind text NOT NULL,
    calendar text NOT NULL,
    month integer NOT NULL,
    day integer NOT NULL,
    leap boolean DEFAULT false NOT NULL,
    memory_id bigint,
    source_event_id uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT memory_anniversaries_calendar_check CHECK ((calendar = ANY (ARRAY['solar'::text, 'lunar'::text]))),
    CONSTRAINT memory_anniversaries_day_check CHECK (((day >= 1) AND (day <= 31))),
    CONSTRAINT memory_anniversaries_kind_check CHECK ((kind = ANY (ARRAY['birthday'::text, 'anniversary'::text]))),
    CONSTRAINT memory_anniversaries_month_check CHECK (((month >= 1) AND (month <= 12)))
);
CREATE TABLE memory_artifact_chunks (
    id bigint NOT NULL,
    artifact_id bigint NOT NULL,
    chunk_index integer NOT NULL,
    heading_path text DEFAULT ''::text NOT NULL,
    context_summary text DEFAULT ''::text NOT NULL,
    body text NOT NULL,
    search_text text NOT NULL,
    embedding real[],
    vector_space text DEFAULT ''::text NOT NULL
);
CREATE TABLE memory_artifacts (
    id bigint NOT NULL,
    collection_id uuid NOT NULL,
    name text NOT NULL,
    body text NOT NULL,
    sha256 text NOT NULL,
    expires_at timestamp with time zone,
    external_allowed boolean DEFAULT false NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    source_event_id uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);
CREATE TABLE memory_clock (
    id boolean DEFAULT true NOT NULL,
    epoch bigint DEFAULT 1 NOT NULL,
    CONSTRAINT memory_clock_id_check CHECK (id)
);
CREATE TABLE memory_collections (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    source_id uuid NOT NULL,
    thread_id uuid,
    owner_id text NOT NULL,
    scope text NOT NULL,
    CONSTRAINT memory_collections_check CHECK (((scope = 'BOT_PUBLIC'::text) = (thread_id IS NULL))),
    CONSTRAINT memory_collections_scope_check CHECK ((scope = ANY (ARRAY['PRIVATE'::text, 'GROUP_ONLY'::text, 'BOT_PUBLIC'::text])))
);
CREATE TABLE memory_dependencies (
    kind text NOT NULL,
    derived_id text NOT NULL,
    resource_kind text NOT NULL,
    resource_id bigint NOT NULL,
    resource_revision bigint NOT NULL
);
CREATE TABLE memory_embeddings (
    memory_id bigint NOT NULL,
    revision bigint NOT NULL,
    space text NOT NULL,
    embedding real[] NOT NULL,
    CONSTRAINT memory_embeddings_embedding_check CHECK (((cardinality(embedding) >= 1) AND (cardinality(embedding) <= 4096)))
);
CREATE TABLE memory_episodes (
    id bigint NOT NULL,
    source_id uuid NOT NULL,
    thread_id uuid NOT NULL,
    topic_id uuid,
    subject text NOT NULL,
    visibility text NOT NULL,
    visibility_level text NOT NULL,
    participant_ids text[] DEFAULT '{}'::text[] NOT NULL,
    started_at timestamp with time zone NOT NULL,
    ended_at timestamp with time zone NOT NULL,
    summary text NOT NULL,
    search_text text NOT NULL,
    embedding real[],
    source_event_ids uuid[] DEFAULT '{}'::uuid[] NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT memory_episodes_visibility_check CHECK ((visibility = ANY (ARRAY['PRIVATE'::text, 'GROUP_ONLY'::text]))),
    CONSTRAINT memory_episodes_visibility_level_check CHECK ((visibility_level = ANY (ARRAY['private_only'::text, 'chat_shareable'::text])))
);
CREATE TABLE memory_evidence (
    memory_id bigint NOT NULL,
    event_id uuid NOT NULL
);
CREATE TABLE user_memory_cold (
    memory_id bigint NOT NULL,
    revision bigint NOT NULL,
    original_body text NOT NULL,
    original_card jsonb NOT NULL,
    archived_at timestamp with time zone DEFAULT now() NOT NULL
);
CREATE TABLE memory_feedback (
    event_id uuid NOT NULL,
    kind text NOT NULL,
    CONSTRAINT memory_feedback_kind_check CHECK ((kind = ANY (ARRAY['correct'::text, 'forget'::text])))
);
CREATE TABLE memory_graph_edges (
    source_id uuid NOT NULL,
    scope_key text NOT NULL,
    generation bigint NOT NULL,
    head text NOT NULL,
    relation text NOT NULL,
    tail text NOT NULL,
    evidence bigint[] NOT NULL
);
CREATE TABLE memory_hidden_events (
    event_id uuid NOT NULL
);
CREATE TABLE memory_maintenance (
    source_id uuid NOT NULL,
    event_cursor bigint DEFAULT 0 NOT NULL,
    next_run_at timestamp with time zone DEFAULT now() NOT NULL
);
CREATE TABLE memory_night_runs (
    source_id uuid NOT NULL,
    event_cursor bigint DEFAULT 0 NOT NULL,
    archive_cursor bigint DEFAULT 0 NOT NULL
);
CREATE TABLE memory_processed (
    event_id uuid NOT NULL
);
CREATE TABLE memory_relations (
    source_id uuid NOT NULL,
    thread_id uuid NOT NULL,
    subject text NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);
CREATE TABLE memory_runtime_config (
    singleton boolean DEFAULT true NOT NULL,
    raptor_enabled boolean,
    graph_enabled boolean,
    CONSTRAINT memory_runtime_config_singleton_check CHECK (singleton)
);
CREATE TABLE memory_summaries (
    thread_id uuid NOT NULL,
    epoch bigint NOT NULL,
    covered_seq bigint NOT NULL,
    revision bigint NOT NULL,
    body text NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    topic_id uuid
);
CREATE TABLE memory_suppressions (
    source_id uuid NOT NULL,
    thread_id uuid NOT NULL,
    subject text NOT NULL,
    fact_key text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    restriction text DEFAULT 'forget'::text NOT NULL,
    CONSTRAINT memory_suppressions_restriction_check CHECK ((restriction = ANY (ARRAY['forget'::text, 'private'::text])))
);
CREATE TABLE memory_versions (
    source_id uuid NOT NULL,
    scope_key text NOT NULL,
    epoch bigint NOT NULL
);
CREATE TABLE memory_watermarks (
    source_id uuid NOT NULL,
    scope_key text NOT NULL,
    generation bigint DEFAULT 1 NOT NULL,
    compressed bigint DEFAULT 0 NOT NULL,
    raptor bigint DEFAULT 0 NOT NULL,
    graph bigint DEFAULT 0 NOT NULL,
    vector_space text DEFAULT ''::text NOT NULL,
    fence bigint DEFAULT 0 NOT NULL,
    next_review_at timestamp with time zone DEFAULT 'infinity'::timestamp with time zone NOT NULL,
    lease_until timestamp with time zone,
    retry_at timestamp with time zone DEFAULT '-infinity'::timestamp with time zone NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    dirty_count integer DEFAULT 0 NOT NULL,
    last_compressed_at timestamp with time zone
);
CREATE TABLE model_active (
    singleton boolean DEFAULT true NOT NULL,
    revision_id bigint,
    CONSTRAINT model_active_singleton_check CHECK (singleton)
);
CREATE TABLE model_calls (
    id bigint NOT NULL,
    revision_id bigint,
    turn_id uuid,
    role text NOT NULL,
    provider text NOT NULL,
    model text NOT NULL,
    personality_version text,
    purpose text NOT NULL,
    attempt integer NOT NULL,
    state text DEFAULT 'unknown'::text NOT NULL,
    error_code text,
    input_tokens integer,
    output_tokens integer,
    total_tokens integer,
    started_at timestamp with time zone DEFAULT now() NOT NULL,
    finished_at timestamp with time zone,
    event_id uuid,
    CONSTRAINT model_calls_purpose_check CHECK ((purpose = ANY (ARRAY['chat'::text, 'probe'::text, 'route'::text, 'memory'::text, 'vision'::text, 'plugin'::text, 'rsi'::text, 'embedding'::text, 'reranker'::text]))),
    CONSTRAINT model_calls_state_check CHECK ((state = ANY (ARRAY['unknown'::text, 'ok'::text, 'error'::text])))
);
CREATE TABLE model_providers (
    name text NOT NULL,
    base_url text NOT NULL,
    api_key text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT model_providers_name_check CHECK (((name ~ '^[a-zA-Z0-9_-]{1,48}$'::text) AND (name <> 'mock'::text)))
);
CREATE TABLE model_revisions (
    id bigint NOT NULL,
    bindings jsonb NOT NULL,
    probed_at timestamp with time zone
);
CREATE TABLE personas (
    id text NOT NULL,
    name text NOT NULL,
    version text NOT NULL,
    core_prompt text NOT NULL,
    affinity_low_prompt text DEFAULT ''::text NOT NULL,
    affinity_mid_prompt text DEFAULT ''::text NOT NULL,
    affinity_high_prompt text DEFAULT ''::text NOT NULL,
    vision_taste_prompt text DEFAULT ''::text NOT NULL,
    rsi_anchor_prompt text DEFAULT ''::text NOT NULL,
    is_active boolean DEFAULT false NOT NULL,
    revision_id bigint,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT personas_affinity_high_prompt_check CHECK ((char_length(affinity_high_prompt) <= 1200)),
    CONSTRAINT personas_affinity_low_prompt_check CHECK ((char_length(affinity_low_prompt) <= 1200)),
    CONSTRAINT personas_affinity_mid_prompt_check CHECK ((char_length(affinity_mid_prompt) <= 1200)),
    CONSTRAINT personas_core_prompt_check CHECK (((char_length(core_prompt) >= 1) AND (char_length(core_prompt) <= 4000))),
    CONSTRAINT personas_id_check CHECK ((id ~ '^[a-z0-9][a-z0-9_-]{0,47}$'::text)),
    CONSTRAINT personas_name_check CHECK (((char_length(name) >= 1) AND (char_length(name) <= 32))),
    CONSTRAINT personas_rsi_anchor_prompt_check CHECK ((char_length(rsi_anchor_prompt) <= 1200)),
    CONSTRAINT personas_version_check CHECK (((char_length(version) >= 1) AND (char_length(version) <= 120))),
    CONSTRAINT personas_vision_taste_prompt_check CHECK ((char_length(vision_taste_prompt) <= 1200))
);
CREATE TABLE plugin_installations (
    plugin_id text NOT NULL,
    plugin_version text NOT NULL,
    enabled boolean DEFAULT false NOT NULL,
    generation bigint DEFAULT 1 NOT NULL,
    CONSTRAINT plugin_installations_generation_check CHECK ((generation > 0))
);
CREATE TABLE plugin_state (
    plugin_id text NOT NULL,
    plugin_version text NOT NULL,
    scope text NOT NULL,
    key text NOT NULL,
    revision bigint NOT NULL,
    value jsonb NOT NULL,
    CONSTRAINT plugin_state_revision_check CHECK ((revision > 0)),
    CONSTRAINT plugin_state_value_check CHECK ((octet_length((value)::text) <= 65536))
);
CREATE TABLE proactive_dm_config (
    singleton boolean DEFAULT true NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    active_start_hour integer DEFAULT 9 NOT NULL,
    active_end_hour integer DEFAULT 23 NOT NULL,
    min_idle_hours integer DEFAULT 12 NOT NULL,
    cooldown_60_hours integer DEFAULT 48 NOT NULL,
    cooldown_80_hours integer DEFAULT 24 NOT NULL,
    cooldown_90_hours integer DEFAULT 12 NOT NULL,
    jitter_min_minutes integer DEFAULT 2 NOT NULL,
    jitter_max_minutes integer DEFAULT 15 NOT NULL,
    daily_global_limit integer DEFAULT 5 NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT proactive_dm_config_active_end_hour_check CHECK (((active_end_hour >= 0) AND (active_end_hour <= 24))),
    CONSTRAINT proactive_dm_config_active_start_hour_check CHECK (((active_start_hour >= 0) AND (active_start_hour <= 23))),
    CONSTRAINT proactive_dm_config_check CHECK ((jitter_max_minutes >= jitter_min_minutes)),
    CONSTRAINT proactive_dm_config_cooldown_60_hours_check CHECK (((cooldown_60_hours >= 1) AND (cooldown_60_hours <= 720))),
    CONSTRAINT proactive_dm_config_cooldown_80_hours_check CHECK (((cooldown_80_hours >= 1) AND (cooldown_80_hours <= 720))),
    CONSTRAINT proactive_dm_config_cooldown_90_hours_check CHECK (((cooldown_90_hours >= 1) AND (cooldown_90_hours <= 720))),
    CONSTRAINT proactive_dm_config_daily_global_limit_check CHECK (((daily_global_limit >= 1) AND (daily_global_limit <= 50))),
    CONSTRAINT proactive_dm_config_jitter_max_minutes_check CHECK (((jitter_max_minutes >= 0) AND (jitter_max_minutes <= 360))),
    CONSTRAINT proactive_dm_config_jitter_min_minutes_check CHECK (((jitter_min_minutes >= 0) AND (jitter_min_minutes <= 180))),
    CONSTRAINT proactive_dm_config_min_idle_hours_check CHECK (((min_idle_hours >= 0) AND (min_idle_hours <= 168))),
    CONSTRAINT proactive_dm_config_singleton_check CHECK (singleton)
);
CREATE TABLE proactive_followups (
    id bigint NOT NULL,
    source_id uuid NOT NULL,
    actor_id text NOT NULL,
    source_kind text DEFAULT 'conversation_followup'::text NOT NULL,
    topic text NOT NULL,
    context_summary text NOT NULL,
    due_after timestamp with time zone NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    state text DEFAULT 'pending'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    source_event_id uuid,
    trigger_event_id uuid,
    CONSTRAINT proactive_followups_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'triggered'::text, 'expired'::text, 'cancelled'::text])))
);
CREATE TABLE proactive_group_config (
    singleton boolean DEFAULT true NOT NULL,
    enabled boolean DEFAULT false NOT NULL,
    active_start_hour integer DEFAULT 9 NOT NULL,
    active_end_hour integer DEFAULT 23 NOT NULL,
    daily_limit integer DEFAULT 3 NOT NULL,
    min_idle_minutes integer DEFAULT 720 NOT NULL,
    cooldown_60_hours integer DEFAULT 48 NOT NULL,
    cooldown_80_hours integer DEFAULT 24 NOT NULL,
    cooldown_90_hours integer DEFAULT 12 NOT NULL,
    jitter_min_minutes integer DEFAULT 2 NOT NULL,
    jitter_max_minutes integer DEFAULT 15 NOT NULL,
    CONSTRAINT proactive_group_config_active_end_hour_check CHECK (((active_end_hour >= 0) AND (active_end_hour <= 24))),
    CONSTRAINT proactive_group_config_active_start_hour_check CHECK (((active_start_hour >= 0) AND (active_start_hour <= 23))),
    CONSTRAINT proactive_group_config_check CHECK (((jitter_max_minutes >= jitter_min_minutes) AND (jitter_max_minutes <= 360))),
    CONSTRAINT proactive_group_config_cooldown_60_hours_check CHECK (((cooldown_60_hours >= 1) AND (cooldown_60_hours <= 720))),
    CONSTRAINT proactive_group_config_cooldown_80_hours_check CHECK (((cooldown_80_hours >= 1) AND (cooldown_80_hours <= 720))),
    CONSTRAINT proactive_group_config_cooldown_90_hours_check CHECK (((cooldown_90_hours >= 1) AND (cooldown_90_hours <= 720))),
    CONSTRAINT proactive_group_config_daily_limit_check CHECK (((daily_limit >= 1) AND (daily_limit <= 50))),
    CONSTRAINT proactive_group_config_jitter_min_minutes_check CHECK (((jitter_min_minutes >= 0) AND (jitter_min_minutes <= 180))),
    CONSTRAINT proactive_group_config_min_idle_minutes_check CHECK (((min_idle_minutes >= 30) AND (min_idle_minutes <= 10080))),
    CONSTRAINT proactive_group_config_singleton_check CHECK (singleton)
);
CREATE TABLE profile_config (
    singleton boolean DEFAULT true NOT NULL,
    avatar_enabled boolean DEFAULT false NOT NULL,
    longnick_enabled boolean DEFAULT false NOT NULL,
    online_enabled boolean DEFAULT false NOT NULL,
    qq_profile_enabled boolean DEFAULT false NOT NULL,
    qzone_profile_enabled boolean DEFAULT false NOT NULL,
    post_enabled boolean DEFAULT false NOT NULL,
    browse_enabled boolean DEFAULT false NOT NULL,
    like_enabled boolean DEFAULT false NOT NULL,
    comment_enabled boolean DEFAULT false NOT NULL,
    avatar_hours integer DEFAULT 168 NOT NULL,
    longnick_hours integer DEFAULT 72 NOT NULL,
    online_hours integer DEFAULT 6 NOT NULL,
    qq_profile_hours integer DEFAULT 72 NOT NULL,
    qzone_profile_hours integer DEFAULT 336 NOT NULL,
    post_daily_limit integer DEFAULT 1 NOT NULL,
    like_daily_limit integer DEFAULT 15 NOT NULL,
    comment_daily_limit integer DEFAULT 5 NOT NULL,
    delay_min_minutes integer DEFAULT 5 NOT NULL,
    delay_max_minutes integer DEFAULT 40 NOT NULL,
    active_start_hour integer DEFAULT 9 NOT NULL,
    active_end_hour integer DEFAULT 23 NOT NULL,
    CONSTRAINT profile_config_active_start_hour_check CHECK (((active_start_hour >= 0) AND (active_start_hour <= 23))),
    CONSTRAINT profile_config_avatar_hours_check CHECK ((avatar_hours >= 1)),
    CONSTRAINT profile_config_check CHECK (((delay_max_minutes >= delay_min_minutes) AND (delay_max_minutes <= 120))),
    CONSTRAINT profile_config_check1 CHECK ((((active_end_hour >= 0) AND (active_end_hour <= 24)) AND (active_end_hour <> active_start_hour))),
    CONSTRAINT profile_config_comment_daily_limit_check CHECK (((comment_daily_limit >= 1) AND (comment_daily_limit <= 20))),
    CONSTRAINT profile_config_delay_min_minutes_check CHECK ((delay_min_minutes >= 0)),
    CONSTRAINT profile_config_like_daily_limit_check CHECK (((like_daily_limit >= 1) AND (like_daily_limit <= 50))),
    CONSTRAINT profile_config_longnick_hours_check CHECK ((longnick_hours >= 1)),
    CONSTRAINT profile_config_online_hours_check CHECK ((online_hours >= 1)),
    CONSTRAINT profile_config_post_daily_limit_check CHECK (((post_daily_limit >= 1) AND (post_daily_limit <= 10))),
    CONSTRAINT profile_config_qq_profile_hours_check CHECK ((qq_profile_hours >= 1)),
    CONSTRAINT profile_config_qzone_profile_hours_check CHECK ((qzone_profile_hours >= 1)),
    CONSTRAINT profile_config_singleton_check CHECK (singleton)
);
CREATE TABLE qq_admin_todos (
    id bigint NOT NULL,
    source_id uuid NOT NULL,
    actor_id text NOT NULL,
    event_id uuid NOT NULL,
    body text NOT NULL,
    done_at timestamp with time zone,
    CONSTRAINT qq_admin_todos_body_check CHECK (((octet_length(body) >= 1) AND (octet_length(body) <= 480)))
);
CREATE TABLE qq_connection_gaps (
    id bigint NOT NULL,
    source_id uuid NOT NULL,
    started_at timestamp with time zone DEFAULT now() NOT NULL,
    ended_at timestamp with time zone,
    reason text NOT NULL,
    history_state text DEFAULT 'not_backfilled'::text NOT NULL
);
CREATE TABLE qq_dm_mode (
    source_id uuid NOT NULL,
    enabled boolean DEFAULT false NOT NULL,
    reset_at timestamp with time zone
);
CREATE TABLE qq_filter_counts (
    source_id uuid NOT NULL,
    day date DEFAULT CURRENT_DATE NOT NULL,
    reason text NOT NULL,
    count bigint DEFAULT 1 NOT NULL
);
CREATE TABLE qq_group_activity (
    thread_id uuid NOT NULL,
    score integer DEFAULT 5 NOT NULL,
    band text DEFAULT 'new'::text NOT NULL,
    scored_at timestamp with time zone DEFAULT now() NOT NULL,
    muted_until timestamp with time zone,
    checked_through bigint DEFAULT 0 NOT NULL,
    next_check_at timestamp with time zone DEFAULT now() NOT NULL,
    observed_count integer DEFAULT 0 NOT NULL,
    sampled_count integer DEFAULT 0 NOT NULL,
    suppressed_count integer DEFAULT 0 NOT NULL,
    seed_pending boolean DEFAULT false NOT NULL,
    active_until timestamp with time zone,
    next_open_after timestamp with time zone,
    proactive_optout boolean DEFAULT false NOT NULL,
    CONSTRAINT qq_group_activity_band_check CHECK ((band = ANY (ARRAY['new'::text, 'unfamiliar'::text, 'familiar'::text, 'active'::text]))),
    CONSTRAINT qq_group_activity_score_check CHECK (((score >= '-100'::integer) AND (score <= 100)))
);
CREATE TABLE qq_group_queue (
    thread_id uuid NOT NULL,
    seq bigint NOT NULL,
    event_id uuid NOT NULL
);
CREATE TABLE qq_ingress_keys (
    source_id uuid NOT NULL,
    dedup_key text NOT NULL
);
CREATE TABLE qq_interests (
    source_id uuid NOT NULL,
    label text NOT NULL,
    source_event_id uuid NOT NULL,
    revision bigint DEFAULT 1 NOT NULL,
    active boolean NOT NULL
);
CREATE TABLE qq_media_blob_cleanup (
    backend text NOT NULL,
    object_key text NOT NULL
);
CREATE TABLE qq_media_blobs (
    sha256 text NOT NULL,
    body bytea NOT NULL,
    CONSTRAINT qq_media_blobs_body_check CHECK (((octet_length(body) >= 1) AND (octet_length(body) <= 5242880)))
);
CREATE TABLE qq_media_items (
    id bigint NOT NULL,
    source_id uuid NOT NULL,
    thread_id uuid,
    asset_key text NOT NULL,
    blob_sha text,
    face_id text,
    tag text DEFAULT ''::text NOT NULL,
    state text NOT NULL,
    revision bigint DEFAULT 1 NOT NULL,
    vision_state text DEFAULT ''::text NOT NULL,
    vision_until timestamp with time zone,
    vision_suggestion text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    platform_ref jsonb,
    capture_attempts integer DEFAULT 0 NOT NULL,
    capture_after timestamp with time zone DEFAULT now() NOT NULL,
    storage_backend text DEFAULT 'pg'::text NOT NULL,
    storage_key text DEFAULT ''::text NOT NULL,
    tags text[] DEFAULT '{}'::text[] NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    taste_score integer DEFAULT 0 NOT NULL,
    taste_reason text DEFAULT ''::text NOT NULL,
    is_manual boolean DEFAULT false NOT NULL,
    use_count integer DEFAULT 0 NOT NULL,
    last_used_at timestamp with time zone,
    last_reviewed_at timestamp with time zone DEFAULT now(),
    origin_asset_key text DEFAULT ''::text NOT NULL,
    content_sha text DEFAULT ''::text NOT NULL,
    CONSTRAINT qq_media_items_check CHECK (((state = 'revoked'::text) OR ((storage_backend = 'pg'::text) AND (num_nonnulls(blob_sha, face_id, platform_ref) = 1)) OR ((storage_backend = 'seaweedfs'::text) AND (storage_key <> ''::text) AND (num_nonnulls(blob_sha, face_id, platform_ref) = 0)))),
    CONSTRAINT qq_media_items_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'ready'::text, 'revoked'::text]))),
    CONSTRAINT qq_media_items_storage_backend_check CHECK ((storage_backend = ANY (ARRAY['pg'::text, 'seaweedfs'::text]))),
    CONSTRAINT qq_media_items_vision_state_check CHECK ((vision_state = ANY (ARRAY[''::text, 'queued'::text, 'running'::text, 'done'::text, 'failed'::text])))
);
CREATE TABLE qq_media_observations (
    source_id uuid NOT NULL,
    segment_type text NOT NULL,
    field_names jsonb NOT NULL,
    count bigint DEFAULT 1 NOT NULL,
    last_seen_at timestamp with time zone DEFAULT now() NOT NULL
);
CREATE TABLE qq_media_origins (
    media_id bigint NOT NULL,
    event_id uuid NOT NULL,
    collected_at timestamp with time zone DEFAULT now() NOT NULL
);
CREATE TABLE qq_media_rejected (
    source_id uuid NOT NULL,
    asset_key text NOT NULL,
    reason text DEFAULT ''::text NOT NULL,
    rejected_at timestamp with time zone DEFAULT now() NOT NULL
);
CREATE TABLE qq_media_scopes (
    thread_id uuid NOT NULL,
    collect boolean DEFAULT false NOT NULL,
    send boolean DEFAULT true NOT NULL
);
CREATE TABLE qq_relation_adjustments (
    event_id uuid NOT NULL,
    source_id uuid NOT NULL,
    actor_id text NOT NULL,
    reason text NOT NULL,
    delta integer NOT NULL,
    CONSTRAINT qq_relation_adjustments_delta_check CHECK (((delta >= '-5'::integer) AND (delta <= 100))),
    CONSTRAINT qq_relation_adjustments_reason_check CHECK ((reason = ANY (ARRAY['刷屏'::text, '辱骂'::text, '恢复'::text])))
);
CREATE TABLE qq_relation_events (
    event_id uuid NOT NULL,
    source_id uuid NOT NULL,
    thread_id uuid NOT NULL,
    actor_id text NOT NULL,
    person_delta integer NOT NULL,
    group_delta integer NOT NULL,
    recorded_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT qq_relation_events_group_delta_check CHECK (((group_delta >= 0) AND (group_delta <= 3))),
    CONSTRAINT qq_relation_events_person_delta_check CHECK (((person_delta >= 0) AND (person_delta <= 1)))
);
CREATE TABLE qq_relations (
    source_id uuid NOT NULL,
    actor_id text NOT NULL,
    score integer DEFAULT 5 NOT NULL,
    last_interaction_at timestamp with time zone,
    last_score_at timestamp with time zone,
    proactive_allowed boolean DEFAULT false NOT NULL,
    media_optout boolean DEFAULT false NOT NULL,
    proactive_optout boolean DEFAULT false NOT NULL,
    unanswered_proactive_count integer DEFAULT 0 NOT NULL,
    proactive_suspended boolean DEFAULT false NOT NULL,
    next_proactive_after timestamp with time zone,
    last_group_active_at timestamp with time zone,
    CONSTRAINT qq_relations_score_check CHECK (((score >= '-100'::integer) AND (score <= 100)))
);
CREATE TABLE qq_topics (
    id uuid NOT NULL,
    thread_id uuid NOT NULL,
    last_activity_at timestamp with time zone NOT NULL
);
CREATE TABLE qzone_seen (
    source_id uuid NOT NULL,
    target_uin text NOT NULL,
    tid text NOT NULL,
    seen_at timestamp with time zone DEFAULT now() NOT NULL
);
CREATE TABLE raptor_summary_nodes (
    source_id uuid NOT NULL,
    scope_key text NOT NULL,
    generation bigint NOT NULL,
    node integer NOT NULL,
    parent integer,
    level integer NOT NULL,
    body text NOT NULL,
    embedding real[] NOT NULL,
    evidence bigint[] NOT NULL
);
CREATE TABLE rsi_deliveries (
    id bigint NOT NULL,
    source_id uuid NOT NULL,
    action_id uuid NOT NULL,
    confirmed_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    processed boolean DEFAULT false NOT NULL
);
CREATE TABLE rsi_evaluations (
    delivery_id bigint NOT NULL,
    event_id uuid NOT NULL,
    thread_id uuid NOT NULL,
    signal text NOT NULL,
    assessment jsonb,
    error_code text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT rsi_evaluations_signal_check CHECK ((signal = ANY (ARRAY['negative'::text, 'positive'::text, 'neutral'::text])))
);
CREATE TABLE rsi_rule_evidence (
    lesson_key text NOT NULL,
    event_id uuid NOT NULL,
    thread_id uuid NOT NULL,
    lesson_body text DEFAULT ''::text NOT NULL
);
CREATE TABLE rsi_settings (
    singleton boolean DEFAULT true NOT NULL,
    auto_apply_global boolean,
    proactive_gate boolean,
    style_revision bigint,
    enabled boolean,
    CONSTRAINT rsi_settings_singleton_check CHECK (singleton)
);
CREATE TABLE rsi_style_rules (
    lesson_key text NOT NULL,
    body text NOT NULL,
    state text DEFAULT 'staged'::text NOT NULL,
    support integer DEFAULT 0 NOT NULL,
    last_hit bigint DEFAULT 0 NOT NULL,
    generalized_through bigint DEFAULT 0 NOT NULL,
    CONSTRAINT rsi_style_rules_body_check CHECK ((char_length(body) <= 120)),
    CONSTRAINT rsi_style_rules_lesson_key_check CHECK ((char_length(lesson_key) <= 32)),
    CONSTRAINT rsi_style_rules_state_check CHECK ((state = ANY (ARRAY['staged'::text, 'active'::text, 'disabled'::text])))
);
CREATE TABLE rsi_style_versions (
    revision_id bigint NOT NULL,
    rules jsonb NOT NULL
);
CREATE TABLE rsi_watermarks (
    source_id uuid NOT NULL,
    checked_through bigint DEFAULT 0 NOT NULL,
    night date DEFAULT '1970-01-01'::date NOT NULL,
    used integer DEFAULT 0 NOT NULL,
    neutral_used integer DEFAULT 0 NOT NULL,
    fence bigint DEFAULT 0 NOT NULL,
    lease_until timestamp with time zone,
    CONSTRAINT rsi_watermarks_neutral_used_check CHECK (((neutral_used >= 0) AND (neutral_used <= 20))),
    CONSTRAINT rsi_watermarks_used_check CHECK (((used >= 0) AND (used <= 20)))
);
CREATE TABLE schedule_config (
    singleton boolean DEFAULT true NOT NULL,
    festival_enabled boolean DEFAULT true NOT NULL,
    festival_daily_limit integer DEFAULT 30 NOT NULL,
    festivals jsonb DEFAULT '[{"id": "new_year", "name": "元旦", "enabled": true, "allow_midnight": true}, {"id": "eve", "name": "除夕", "enabled": true, "allow_midnight": true}, {"id": "spring", "name": "春节", "enabled": true}, {"id": "lantern", "name": "元宵", "enabled": true}, {"id": "dragon", "name": "端午", "enabled": true}, {"id": "qixi", "name": "七夕", "enabled": true}, {"id": "mid_autumn", "name": "中秋", "enabled": true}, {"id": "national", "name": "国庆", "enabled": true}, {"id": "christmas", "name": "圣诞", "enabled": true}]'::jsonb NOT NULL,
    reminder_pending_limit integer DEFAULT 5 NOT NULL,
    surf_enabled boolean DEFAULT false NOT NULL,
    surf_runs_per_day integer DEFAULT 3 NOT NULL,
    surf_window_start integer DEFAULT 10 NOT NULL,
    surf_window_end integer DEFAULT 22 NOT NULL,
    surf_items_per_run integer DEFAULT 2 NOT NULL,
    CONSTRAINT schedule_config_festival_daily_limit_check CHECK (((festival_daily_limit >= 1) AND (festival_daily_limit <= 300))),
    CONSTRAINT schedule_config_reminder_pending_limit_check CHECK (((reminder_pending_limit >= 1) AND (reminder_pending_limit <= 100))),
    CONSTRAINT schedule_config_singleton_check CHECK (singleton),
    CONSTRAINT schedule_config_surf_items_per_run_check CHECK (((surf_items_per_run >= 1) AND (surf_items_per_run <= 10))),
    CONSTRAINT schedule_config_surf_runs_per_day_check CHECK (((surf_runs_per_day >= 1) AND (surf_runs_per_day <= 24))),
    CONSTRAINT schedule_config_surf_window_end_check CHECK (((surf_window_end >= 0) AND (surf_window_end <= 24))),
    CONSTRAINT schedule_config_surf_window_start_check CHECK (((surf_window_start >= 0) AND (surf_window_start <= 23)))
);
CREATE TABLE sources (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    kind text NOT NULL,
    account_id text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    cursor text,
    config_revision_id bigint,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);
CREATE TABLE sticker_global_config (
    singleton boolean DEFAULT true NOT NULL,
    auto_collect boolean DEFAULT true NOT NULL,
    auto_send boolean DEFAULT true NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    min_taste_score integer DEFAULT 7 NOT NULL,
    max_items integer DEFAULT 300 NOT NULL,
    patrol_enabled boolean DEFAULT true NOT NULL,
    patrol_interval_days integer DEFAULT 14 NOT NULL,
    patrol_batch_size integer DEFAULT 15 NOT NULL,
    last_patrol_at timestamp with time zone,
    daily_auto_limit integer DEFAULT 20 NOT NULL,
    max_per_message integer DEFAULT 3 NOT NULL,
    CONSTRAINT sticker_global_config_daily_auto_limit_check CHECK (((daily_auto_limit >= 1) AND (daily_auto_limit <= 200))),
    CONSTRAINT sticker_global_config_max_items_check CHECK (((max_items >= 20) AND (max_items <= 5000))),
    CONSTRAINT sticker_global_config_max_per_message_check CHECK (((max_per_message >= 1) AND (max_per_message <= 10))),
    CONSTRAINT sticker_global_config_min_taste_score_check CHECK (((min_taste_score >= 1) AND (min_taste_score <= 10))),
    CONSTRAINT sticker_global_config_patrol_batch_size_check CHECK (((patrol_batch_size >= 5) AND (patrol_batch_size <= 50))),
    CONSTRAINT sticker_global_config_patrol_interval_days_check CHECK (((patrol_interval_days >= 1) AND (patrol_interval_days <= 90))),
    CONSTRAINT sticker_global_config_singleton_check CHECK (singleton)
);
CREATE TABLE subscriptions (
    ticket_id bigint NOT NULL,
    thread_id uuid NOT NULL,
    mode text NOT NULL,
    filter_key text NOT NULL,
    last_delivered_seq bigint DEFAULT 0 NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    CONSTRAINT subscriptions_mode_check CHECK ((mode = ANY (ARRAY['explicit_anchor'::text, 'expected_reply'::text, 'external_job'::text])))
);
CREATE TABLE threads (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    logical_key text NOT NULL,
    kind text NOT NULL,
    owner_id text,
    group_id text,
    next_seq bigint DEFAULT 1 NOT NULL,
    state_revision bigint DEFAULT 0 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT threads_next_seq_check CHECK ((next_seq >= 1)),
    CONSTRAINT threads_state_revision_check CHECK ((state_revision >= 0))
);
CREATE TABLE ticket_inputs (
    ticket_id bigint NOT NULL,
    event_id uuid NOT NULL,
    intent_part smallint NOT NULL,
    actor_id text NOT NULL,
    kind text NOT NULL,
    body text NOT NULL,
    input_revision bigint NOT NULL,
    CONSTRAINT ticket_inputs_body_check CHECK (((length(body) >= 1) AND (length(body) <= 500))),
    CONSTRAINT ticket_inputs_kind_check CHECK ((kind = ANY (ARRAY['goal'::text, 'condition'::text, 'contribution'::text])))
);
CREATE TABLE topic_summaries (
    source_id uuid NOT NULL,
    scope_key text NOT NULL,
    generation bigint NOT NULL,
    cluster integer NOT NULL,
    body text NOT NULL,
    evidence bigint[] NOT NULL,
    topics uuid[] DEFAULT '{}'::uuid[] NOT NULL,
    CONSTRAINT topic_summaries_evidence_check CHECK ((cardinality(evidence) > 0))
);
CREATE TABLE user_persona_nav (
    source_id uuid NOT NULL,
    scope_key text NOT NULL,
    generation bigint NOT NULL,
    body text NOT NULL,
    evidence bigint[] NOT NULL,
    CONSTRAINT user_persona_nav_evidence_check CHECK ((cardinality(evidence) > 0))
);
CREATE TABLE worker_states (
    ticket_id bigint NOT NULL,
    checkpoint text DEFAULT 'start'::text NOT NULL,
    next_run_at timestamp with time zone DEFAULT now() NOT NULL,
    external_id text,
    external_result text,
    lease_owner text,
    lease_until timestamp with time zone,
    fence bigint DEFAULT 0 NOT NULL,
    CONSTRAINT worker_states_check CHECK (((lease_owner IS NULL) = (lease_until IS NULL))),
    CONSTRAINT worker_states_checkpoint_check CHECK ((checkpoint = ANY (ARRAY['start'::text, 'external'::text, 'answer'::text, 'done'::text])))
);

-- Sequences, identity columns and defaults
CREATE SEQUENCE admin_triggers_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER TABLE audit_log ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME audit_log_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);
CREATE SEQUENCE bot_life_feeds_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
CREATE SEQUENCE bot_profile_actions_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
CREATE SEQUENCE bot_profile_assets_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
CREATE SEQUENCE bot_schedules_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER TABLE config_revisions ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME config_revisions_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);
ALTER TABLE events ALTER COLUMN memory_order ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME events_memory_order_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);
CREATE SEQUENCE external_plugin_commands_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
CREATE SEQUENCE external_plugin_recipients_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
CREATE SEQUENCE external_plugin_runs_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER TABLE user_memories ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME memories_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);
CREATE SEQUENCE memory_artifact_chunks_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER TABLE memory_artifacts ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME memory_artifacts_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);
CREATE SEQUENCE memory_episodes_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
CREATE SEQUENCE memory_version_seq
    START WITH 2
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER TABLE model_calls ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME model_calls_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);
CREATE SEQUENCE proactive_followups_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER TABLE qq_admin_todos ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME qq_admin_todos_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);
ALTER TABLE qq_connection_gaps ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME qq_connection_gaps_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);
ALTER TABLE qq_media_items ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME qq_media_items_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);
ALTER TABLE rsi_deliveries ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME rsi_deliveries_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);
ALTER TABLE tickets ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME tickets_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);
ALTER SEQUENCE admin_triggers_id_seq OWNED BY admin_triggers.id;
ALTER SEQUENCE bot_life_feeds_id_seq OWNED BY bot_life_feeds.id;
ALTER SEQUENCE bot_profile_actions_id_seq OWNED BY bot_profile_actions.id;
ALTER SEQUENCE bot_profile_assets_id_seq OWNED BY bot_profile_assets.id;
ALTER SEQUENCE bot_schedules_id_seq OWNED BY bot_schedules.id;
ALTER SEQUENCE external_plugin_commands_id_seq OWNED BY external_plugin_commands.id;
ALTER SEQUENCE external_plugin_recipients_id_seq OWNED BY external_plugin_recipients.id;
ALTER SEQUENCE external_plugin_runs_id_seq OWNED BY external_plugin_runs.id;
ALTER SEQUENCE memory_artifact_chunks_id_seq OWNED BY memory_artifact_chunks.id;
ALTER SEQUENCE memory_episodes_id_seq OWNED BY memory_episodes.id;
ALTER SEQUENCE proactive_followups_id_seq OWNED BY proactive_followups.id;
ALTER TABLE ONLY admin_triggers ALTER COLUMN id SET DEFAULT nextval('admin_triggers_id_seq'::regclass);
ALTER TABLE ONLY bot_life_feeds ALTER COLUMN id SET DEFAULT nextval('bot_life_feeds_id_seq'::regclass);
ALTER TABLE ONLY bot_profile_actions ALTER COLUMN id SET DEFAULT nextval('bot_profile_actions_id_seq'::regclass);
ALTER TABLE ONLY bot_profile_assets ALTER COLUMN id SET DEFAULT nextval('bot_profile_assets_id_seq'::regclass);
ALTER TABLE ONLY bot_schedules ALTER COLUMN id SET DEFAULT nextval('bot_schedules_id_seq'::regclass);
ALTER TABLE ONLY external_plugin_commands ALTER COLUMN id SET DEFAULT nextval('external_plugin_commands_id_seq'::regclass);
ALTER TABLE ONLY external_plugin_recipients ALTER COLUMN id SET DEFAULT nextval('external_plugin_recipients_id_seq'::regclass);
ALTER TABLE ONLY external_plugin_runs ALTER COLUMN id SET DEFAULT nextval('external_plugin_runs_id_seq'::regclass);
ALTER TABLE ONLY memory_artifact_chunks ALTER COLUMN id SET DEFAULT nextval('memory_artifact_chunks_id_seq'::regclass);
ALTER TABLE ONLY memory_episodes ALTER COLUMN id SET DEFAULT nextval('memory_episodes_id_seq'::regclass);
ALTER TABLE ONLY proactive_followups ALTER COLUMN id SET DEFAULT nextval('proactive_followups_id_seq'::regclass);

-- Views
CREATE VIEW conversation_messages AS
 SELECT e.id AS event_id,
    e.source_id,
    e.thread_id,
    e.actor_id,
    e.received_at,
    e.seq,
    tm.topic_id,
    q.memory_eligible,
    COALESCE(c.text_body, q.text_body) AS text_body,
    COALESCE(c.segments, q.segments) AS segments,
    (c.event_id IS NOT NULL) AS archived,
    'user'::text AS role,
    NULL::uuid AS action_id
   FROM (((events e
     JOIN qq_messages q ON ((q.event_id = e.id)))
     LEFT JOIN qq_topic_members tm ON ((tm.event_id = e.id)))
     LEFT JOIN conversation_messages_cold c ON ((c.event_id = e.id)))
UNION ALL
 SELECT e.id AS event_id,
    e.source_id,
    e.thread_id,
    a.actor_account AS actor_id,
    COALESCE(anchor.created_at, o.created_at) AS received_at,
    COALESCE(tr.input_watermark, e.seq) AS seq,
    tm.topic_id,
    q.memory_eligible,
    COALESCE((c.segments #>> '{0,data,text}'::text[]), (o.payload #>> '{message,0,data,text}'::text[]), ''::text) AS text_body,
    COALESCE(c.segments, (o.payload -> 'message'::text), '[]'::jsonb) AS segments,
    (c.action_id IS NOT NULL) AS archived,
    'assistant'::text AS role,
    a.id AS action_id
   FROM ((((((((actions a
     JOIN outbox o ON (((o.action_id = a.id) AND (o.status = 'confirmed'::text))))
     LEFT JOIN turns tr ON ((tr.id = a.turn_id)))
     LEFT JOIN tickets k ON ((k.id = a.ticket_id)))
     JOIN events e ON ((e.id = COALESCE(tr.input_event_id, k.origin_event_id, a.event_id))))
     JOIN qq_messages q ON ((q.event_id = e.id)))
     LEFT JOIN message_anchors anchor ON (((anchor.source_id = e.source_id) AND (anchor.thread_id = e.thread_id) AND (anchor.platform_message_id = o.platform_message_id))))
     LEFT JOIN qq_topic_members tm ON ((tm.event_id = e.id)))
     LEFT JOIN conversation_replies_cold c ON ((c.action_id = a.id)))
  WHERE ((tr.id IS NOT NULL) OR (k.workflow = 'chat.lookup.v1'::text));
CREATE VIEW memories AS
 SELECT id,
    source_id,
    thread_id,
    subject,
    fact_key,
    body,
    visibility,
    allowed_group,
    external_allowed,
    revision,
    active,
    source_event_id,
    valid_from,
    valid_to,
    visibility_level
   FROM user_memories;
CREATE VIEW memory_fact_contents AS
 SELECT m.id,
    m.source_id,
    m.thread_id,
    m.subject,
    m.fact_key,
    m.body,
    m.visibility,
    m.allowed_group,
    m.external_allowed,
    m.revision,
    m.active,
    m.source_event_id,
    m.valid_from,
    m.valid_to,
    m.visibility_level,
    m.note_format,
    m.memory_type,
    m.card,
    m.hits,
    m.last_access,
    m.trajectory_state,
    m.search_text,
    m.scope_key,
    m.bot_shareable,
    m.review_after,
    m.admin_curated,
    COALESCE(c.original_body, m.body) AS full_body,
    COALESCE(c.original_card, m.card) AS full_card
   FROM (user_memories m
     LEFT JOIN user_memory_cold c ON (((c.memory_id = m.id) AND (c.revision = m.revision))));

-- Constraints
ALTER TABLE ONLY actions
    ADD CONSTRAINT actions_idempotency_key_key UNIQUE (idempotency_key);
ALTER TABLE ONLY actions
    ADD CONSTRAINT actions_pkey PRIMARY KEY (id);
ALTER TABLE ONLY admin_triggers
    ADD CONSTRAINT admin_triggers_event_id_key UNIQUE (event_id);
ALTER TABLE ONLY admin_triggers
    ADD CONSTRAINT admin_triggers_pkey PRIMARY KEY (id);
ALTER TABLE ONLY affinity_ledger
    ADD CONSTRAINT affinity_ledger_pkey PRIMARY KEY (platform_msg_id, target_type, target_id, change_reason);
ALTER TABLE ONLY audit_log
    ADD CONSTRAINT audit_log_pkey PRIMARY KEY (id);
ALTER TABLE ONLY bot_circuit_breakers
    ADD CONSTRAINT bot_circuit_breakers_pkey PRIMARY KEY (source_id, module);
ALTER TABLE ONLY bot_life_feeds
    ADD CONSTRAINT bot_life_feeds_pkey PRIMARY KEY (id);
ALTER TABLE ONLY bot_profile_actions
    ADD CONSTRAINT bot_profile_actions_pkey PRIMARY KEY (id);
ALTER TABLE ONLY bot_profile_actions
    ADD CONSTRAINT bot_profile_actions_source_id_dedup_key_key UNIQUE (source_id, dedup_key);
ALTER TABLE ONLY bot_profile_assets
    ADD CONSTRAINT bot_profile_assets_pkey PRIMARY KEY (id);
ALTER TABLE ONLY bot_schedules
    ADD CONSTRAINT bot_schedules_pkey PRIMARY KEY (id);
ALTER TABLE ONLY bot_schedules
    ADD CONSTRAINT bot_schedules_source_id_dedup_key_key UNIQUE (source_id, dedup_key);
ALTER TABLE ONLY bot_surf_runs
    ADD CONSTRAINT bot_surf_runs_pkey PRIMARY KEY (source_id, day, slot);
ALTER TABLE ONLY config_revisions
    ADD CONSTRAINT config_revisions_pkey PRIMARY KEY (id);
ALTER TABLE ONLY conversation_messages_cold
    ADD CONSTRAINT conversation_messages_cold_pkey PRIMARY KEY (event_id);
ALTER TABLE ONLY conversation_replies_cold
    ADD CONSTRAINT conversation_replies_cold_pkey PRIMARY KEY (action_id);
ALTER TABLE ONLY event_assignments
    ADD CONSTRAINT event_assignments_pkey PRIMARY KEY (event_id, intent_part);
ALTER TABLE ONLY events
    ADD CONSTRAINT events_pkey PRIMARY KEY (id);
ALTER TABLE ONLY events
    ADD CONSTRAINT events_source_id_dedup_key_key UNIQUE (source_id, dedup_key);
ALTER TABLE ONLY events
    ADD CONSTRAINT events_thread_id_seq_key UNIQUE (thread_id, seq);
ALTER TABLE ONLY external_plugin_commands
    ADD CONSTRAINT external_plugin_commands_pkey PRIMARY KEY (id);
ALTER TABLE ONLY external_plugin_recipients
    ADD CONSTRAINT external_plugin_recipients_pkey PRIMARY KEY (id);
ALTER TABLE ONLY external_plugin_recipients
    ADD CONSTRAINT external_plugin_recipients_source_id_plugin_id_kind_target__key UNIQUE (source_id, plugin_id, kind, target_id);
ALTER TABLE ONLY external_plugin_runs
    ADD CONSTRAINT external_plugin_runs_pkey PRIMARY KEY (id);
ALTER TABLE ONLY external_plugins
    ADD CONSTRAINT external_plugins_pkey PRIMARY KEY (plugin_id);
ALTER TABLE ONLY group_rhythm_config
    ADD CONSTRAINT group_rhythm_config_pkey PRIMARY KEY (singleton);
ALTER TABLE ONLY jobs
    ADD CONSTRAINT jobs_dedup_key_key UNIQUE (dedup_key);
ALTER TABLE ONLY jobs
    ADD CONSTRAINT jobs_pkey PRIMARY KEY (id);
ALTER TABLE ONLY life_feed_config
    ADD CONSTRAINT life_feed_config_pkey PRIMARY KEY (singleton);
ALTER TABLE ONLY mandates
    ADD CONSTRAINT mandates_pkey PRIMARY KEY (ticket_id);
ALTER TABLE ONLY user_memories
    ADD CONSTRAINT memories_pkey PRIMARY KEY (id);
ALTER TABLE ONLY memory_anniversaries
    ADD CONSTRAINT memory_anniversaries_source_id_actor_id_kind_key UNIQUE (source_id, actor_id, kind);
ALTER TABLE ONLY memory_artifact_chunks
    ADD CONSTRAINT memory_artifact_chunks_artifact_id_chunk_index_key UNIQUE (artifact_id, chunk_index);
ALTER TABLE ONLY memory_artifact_chunks
    ADD CONSTRAINT memory_artifact_chunks_pkey PRIMARY KEY (id);
ALTER TABLE ONLY memory_artifacts
    ADD CONSTRAINT memory_artifacts_pkey PRIMARY KEY (id);
ALTER TABLE ONLY memory_clock
    ADD CONSTRAINT memory_clock_pkey PRIMARY KEY (id);
ALTER TABLE ONLY memory_collections
    ADD CONSTRAINT memory_collections_pkey PRIMARY KEY (id);
ALTER TABLE ONLY memory_collections
    ADD CONSTRAINT memory_collections_source_id_thread_id_owner_id_scope_key UNIQUE NULLS NOT DISTINCT (source_id, thread_id, owner_id, scope);
ALTER TABLE ONLY memory_dependencies
    ADD CONSTRAINT memory_dependencies_pkey PRIMARY KEY (kind, derived_id, resource_kind, resource_id);
ALTER TABLE ONLY memory_embeddings
    ADD CONSTRAINT memory_embeddings_pkey PRIMARY KEY (memory_id);
ALTER TABLE ONLY memory_episodes
    ADD CONSTRAINT memory_episodes_pkey PRIMARY KEY (id);
ALTER TABLE ONLY memory_evidence
    ADD CONSTRAINT memory_evidence_pkey PRIMARY KEY (memory_id, event_id);
ALTER TABLE ONLY memory_feedback
    ADD CONSTRAINT memory_feedback_pkey PRIMARY KEY (event_id);
ALTER TABLE ONLY memory_graph_edges
    ADD CONSTRAINT memory_graph_edges_pkey PRIMARY KEY (source_id, scope_key, head, relation, tail);
ALTER TABLE ONLY memory_hidden_events
    ADD CONSTRAINT memory_hidden_events_pkey PRIMARY KEY (event_id);
ALTER TABLE ONLY memory_maintenance
    ADD CONSTRAINT memory_maintenance_pkey PRIMARY KEY (source_id);
ALTER TABLE ONLY memory_night_runs
    ADD CONSTRAINT memory_night_runs_pkey PRIMARY KEY (source_id);
ALTER TABLE ONLY memory_processed
    ADD CONSTRAINT memory_processed_pkey PRIMARY KEY (event_id);
ALTER TABLE ONLY memory_relations
    ADD CONSTRAINT memory_relations_pkey PRIMARY KEY (source_id, thread_id, subject);
ALTER TABLE ONLY memory_runtime_config
    ADD CONSTRAINT memory_runtime_config_pkey PRIMARY KEY (singleton);
ALTER TABLE ONLY memory_summaries
    ADD CONSTRAINT memory_summaries_pkey PRIMARY KEY (thread_id);
ALTER TABLE ONLY memory_suppressions
    ADD CONSTRAINT memory_suppressions_pkey PRIMARY KEY (source_id, thread_id, subject, fact_key);
ALTER TABLE ONLY memory_versions
    ADD CONSTRAINT memory_versions_pkey PRIMARY KEY (source_id, scope_key);
ALTER TABLE ONLY memory_watermarks
    ADD CONSTRAINT memory_watermarks_pkey PRIMARY KEY (source_id, scope_key);
ALTER TABLE ONLY message_anchors
    ADD CONSTRAINT message_anchors_pkey PRIMARY KEY (source_id, thread_id, platform_message_id);
ALTER TABLE ONLY model_active
    ADD CONSTRAINT model_active_pkey PRIMARY KEY (singleton);
ALTER TABLE ONLY model_calls
    ADD CONSTRAINT model_calls_pkey PRIMARY KEY (id);
ALTER TABLE ONLY model_providers
    ADD CONSTRAINT model_providers_pkey PRIMARY KEY (name);
ALTER TABLE ONLY model_revisions
    ADD CONSTRAINT model_revisions_pkey PRIMARY KEY (id);
ALTER TABLE ONLY outbox
    ADD CONSTRAINT outbox_pkey PRIMARY KEY (action_id);
ALTER TABLE ONLY personas
    ADD CONSTRAINT personas_pkey PRIMARY KEY (id);
ALTER TABLE ONLY plugin_installations
    ADD CONSTRAINT plugin_installations_pkey PRIMARY KEY (plugin_id, plugin_version);
ALTER TABLE ONLY plugin_state
    ADD CONSTRAINT plugin_state_pkey PRIMARY KEY (plugin_id, plugin_version, scope, key);
ALTER TABLE ONLY proactive_dm_config
    ADD CONSTRAINT proactive_dm_config_pkey PRIMARY KEY (singleton);
ALTER TABLE ONLY proactive_followups
    ADD CONSTRAINT proactive_followups_pkey PRIMARY KEY (id);
ALTER TABLE ONLY proactive_group_config
    ADD CONSTRAINT proactive_group_config_pkey PRIMARY KEY (singleton);
ALTER TABLE ONLY profile_config
    ADD CONSTRAINT profile_config_pkey PRIMARY KEY (singleton);
ALTER TABLE ONLY qq_admin_todos
    ADD CONSTRAINT qq_admin_todos_event_id_key UNIQUE (event_id);
ALTER TABLE ONLY qq_admin_todos
    ADD CONSTRAINT qq_admin_todos_pkey PRIMARY KEY (id);
ALTER TABLE ONLY qq_connection_gaps
    ADD CONSTRAINT qq_connection_gaps_pkey PRIMARY KEY (id);
ALTER TABLE ONLY qq_dm_mode
    ADD CONSTRAINT qq_dm_mode_pkey PRIMARY KEY (source_id);
ALTER TABLE ONLY qq_filter_counts
    ADD CONSTRAINT qq_filter_counts_pkey PRIMARY KEY (source_id, day, reason);
ALTER TABLE ONLY qq_group_activity
    ADD CONSTRAINT qq_group_activity_pkey PRIMARY KEY (thread_id);
ALTER TABLE ONLY qq_group_queue
    ADD CONSTRAINT qq_group_queue_event_id_key UNIQUE (event_id);
ALTER TABLE ONLY qq_group_queue
    ADD CONSTRAINT qq_group_queue_pkey PRIMARY KEY (thread_id, seq);
ALTER TABLE ONLY qq_ingress_keys
    ADD CONSTRAINT qq_ingress_keys_pkey PRIMARY KEY (source_id, dedup_key);
ALTER TABLE ONLY qq_interests
    ADD CONSTRAINT qq_interests_pkey PRIMARY KEY (source_id, label);
ALTER TABLE ONLY qq_media_blob_cleanup
    ADD CONSTRAINT qq_media_blob_cleanup_pkey PRIMARY KEY (backend, object_key);
ALTER TABLE ONLY qq_media_blobs
    ADD CONSTRAINT qq_media_blobs_pkey PRIMARY KEY (sha256);
ALTER TABLE ONLY qq_media_items
    ADD CONSTRAINT qq_media_items_pkey PRIMARY KEY (id);
ALTER TABLE ONLY qq_media_items
    ADD CONSTRAINT qq_media_items_source_id_thread_id_asset_key_key UNIQUE NULLS NOT DISTINCT (source_id, thread_id, asset_key);
ALTER TABLE ONLY qq_media_observations
    ADD CONSTRAINT qq_media_observations_pkey PRIMARY KEY (source_id, segment_type);
ALTER TABLE ONLY qq_media_origins
    ADD CONSTRAINT qq_media_origins_pkey PRIMARY KEY (media_id, event_id);
ALTER TABLE ONLY qq_media_rejected
    ADD CONSTRAINT qq_media_rejected_pkey PRIMARY KEY (source_id, asset_key);
ALTER TABLE ONLY qq_media_scopes
    ADD CONSTRAINT qq_media_scopes_pkey PRIMARY KEY (thread_id);
ALTER TABLE ONLY qq_messages
    ADD CONSTRAINT qq_messages_pkey PRIMARY KEY (event_id);
ALTER TABLE ONLY qq_relation_adjustments
    ADD CONSTRAINT qq_relation_adjustments_pkey PRIMARY KEY (event_id);
ALTER TABLE ONLY qq_relation_events
    ADD CONSTRAINT qq_relation_events_pkey PRIMARY KEY (event_id);
ALTER TABLE ONLY qq_relations
    ADD CONSTRAINT qq_relations_pkey PRIMARY KEY (source_id, actor_id);
ALTER TABLE ONLY qq_topic_members
    ADD CONSTRAINT qq_topic_members_pkey PRIMARY KEY (event_id);
ALTER TABLE ONLY qq_topics
    ADD CONSTRAINT qq_topics_pkey PRIMARY KEY (id);
ALTER TABLE ONLY qzone_seen
    ADD CONSTRAINT qzone_seen_pkey PRIMARY KEY (source_id, target_uin, tid);
ALTER TABLE ONLY raptor_summary_nodes
    ADD CONSTRAINT raptor_summary_nodes_pkey PRIMARY KEY (source_id, scope_key, node);
ALTER TABLE ONLY rsi_deliveries
    ADD CONSTRAINT rsi_deliveries_action_id_key UNIQUE (action_id);
ALTER TABLE ONLY rsi_deliveries
    ADD CONSTRAINT rsi_deliveries_pkey PRIMARY KEY (id);
ALTER TABLE ONLY rsi_evaluations
    ADD CONSTRAINT rsi_evaluations_pkey PRIMARY KEY (delivery_id);
ALTER TABLE ONLY rsi_rule_evidence
    ADD CONSTRAINT rsi_rule_evidence_pkey PRIMARY KEY (lesson_key, event_id);
ALTER TABLE ONLY rsi_settings
    ADD CONSTRAINT rsi_settings_pkey PRIMARY KEY (singleton);
ALTER TABLE ONLY rsi_style_rules
    ADD CONSTRAINT rsi_style_rules_pkey PRIMARY KEY (lesson_key);
ALTER TABLE ONLY rsi_style_versions
    ADD CONSTRAINT rsi_style_versions_pkey PRIMARY KEY (revision_id);
ALTER TABLE ONLY rsi_watermarks
    ADD CONSTRAINT rsi_watermarks_pkey PRIMARY KEY (source_id);
ALTER TABLE ONLY schedule_config
    ADD CONSTRAINT schedule_config_pkey PRIMARY KEY (singleton);
ALTER TABLE ONLY sources
    ADD CONSTRAINT sources_pkey PRIMARY KEY (id);
ALTER TABLE ONLY sticker_global_config
    ADD CONSTRAINT sticker_global_config_pkey PRIMARY KEY (singleton);
ALTER TABLE ONLY subscriptions
    ADD CONSTRAINT subscriptions_pkey PRIMARY KEY (ticket_id, mode);
ALTER TABLE ONLY threads
    ADD CONSTRAINT threads_logical_key_key UNIQUE (logical_key);
ALTER TABLE ONLY threads
    ADD CONSTRAINT threads_pkey PRIMARY KEY (id);
ALTER TABLE ONLY ticket_inputs
    ADD CONSTRAINT ticket_inputs_pkey PRIMARY KEY (event_id, intent_part);
ALTER TABLE ONLY tickets
    ADD CONSTRAINT tickets_pkey PRIMARY KEY (id);
ALTER TABLE ONLY topic_summaries
    ADD CONSTRAINT topic_summaries_pkey PRIMARY KEY (source_id, scope_key, cluster);
ALTER TABLE ONLY turns
    ADD CONSTRAINT turns_pkey PRIMARY KEY (id);
ALTER TABLE ONLY turns
    ADD CONSTRAINT turns_thread_id_id_key UNIQUE (thread_id, id);
ALTER TABLE ONLY user_memory_cold
    ADD CONSTRAINT user_memory_cold_pkey PRIMARY KEY (memory_id);
ALTER TABLE ONLY user_persona_nav
    ADD CONSTRAINT user_persona_nav_pkey PRIMARY KEY (source_id, scope_key);
ALTER TABLE ONLY worker_states
    ADD CONSTRAINT worker_states_pkey PRIMARY KEY (ticket_id);

-- Foreign keys
ALTER TABLE ONLY actions
    ADD CONSTRAINT actions_event_id_fkey FOREIGN KEY (event_id) REFERENCES events(id);
ALTER TABLE ONLY actions
    ADD CONSTRAINT actions_qq_media_id_fkey FOREIGN KEY (qq_media_id) REFERENCES qq_media_items(id) ON DELETE SET NULL;
ALTER TABLE ONLY actions
    ADD CONSTRAINT actions_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY actions
    ADD CONSTRAINT actions_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY actions
    ADD CONSTRAINT actions_ticket_id_fkey FOREIGN KEY (ticket_id) REFERENCES tickets(id);
ALTER TABLE ONLY actions
    ADD CONSTRAINT actions_turn_id_fkey FOREIGN KEY (turn_id) REFERENCES turns(id);
ALTER TABLE ONLY admin_triggers
    ADD CONSTRAINT admin_triggers_event_id_fkey FOREIGN KEY (event_id) REFERENCES events(id);
ALTER TABLE ONLY admin_triggers
    ADD CONSTRAINT admin_triggers_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY affinity_ledger
    ADD CONSTRAINT affinity_ledger_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY affinity_ledger
    ADD CONSTRAINT affinity_ledger_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY audit_log
    ADD CONSTRAINT audit_log_after_revision_id_fkey FOREIGN KEY (after_revision_id) REFERENCES config_revisions(id);
ALTER TABLE ONLY audit_log
    ADD CONSTRAINT audit_log_before_revision_id_fkey FOREIGN KEY (before_revision_id) REFERENCES config_revisions(id);
ALTER TABLE ONLY bot_circuit_breakers
    ADD CONSTRAINT bot_circuit_breakers_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY bot_life_feeds
    ADD CONSTRAINT bot_life_feeds_plugin_id_fkey FOREIGN KEY (plugin_id) REFERENCES external_plugins(plugin_id) ON DELETE SET NULL;
ALTER TABLE ONLY bot_life_feeds
    ADD CONSTRAINT bot_life_feeds_promoted_memory_id_fkey FOREIGN KEY (promoted_memory_id) REFERENCES user_memories(id) ON DELETE SET NULL;
ALTER TABLE ONLY bot_life_feeds
    ADD CONSTRAINT bot_life_feeds_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY bot_profile_actions
    ADD CONSTRAINT bot_profile_actions_plugin_id_fkey FOREIGN KEY (plugin_id) REFERENCES external_plugins(plugin_id) ON DELETE SET NULL;
ALTER TABLE ONLY bot_profile_actions
    ADD CONSTRAINT bot_profile_actions_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY bot_profile_assets
    ADD CONSTRAINT bot_profile_assets_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY bot_schedules
    ADD CONSTRAINT bot_schedules_feed_id_fkey FOREIGN KEY (feed_id) REFERENCES bot_life_feeds(id) ON DELETE SET NULL;
ALTER TABLE ONLY bot_schedules
    ADD CONSTRAINT bot_schedules_fired_event_id_fkey FOREIGN KEY (fired_event_id) REFERENCES events(id);
ALTER TABLE ONLY bot_schedules
    ADD CONSTRAINT bot_schedules_memory_id_fkey FOREIGN KEY (memory_id) REFERENCES user_memories(id) ON DELETE SET NULL;
ALTER TABLE ONLY bot_schedules
    ADD CONSTRAINT bot_schedules_origin_event_id_fkey FOREIGN KEY (origin_event_id) REFERENCES events(id);
ALTER TABLE ONLY bot_schedules
    ADD CONSTRAINT bot_schedules_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY bot_schedules
    ADD CONSTRAINT bot_schedules_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY bot_surf_runs
    ADD CONSTRAINT bot_surf_runs_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY config_revisions
    ADD CONSTRAINT config_revisions_previous_revision_id_fkey FOREIGN KEY (previous_revision_id) REFERENCES config_revisions(id);
ALTER TABLE ONLY conversation_messages_cold
    ADD CONSTRAINT conversation_messages_cold_event_id_fkey FOREIGN KEY (event_id) REFERENCES qq_messages(event_id);
ALTER TABLE ONLY conversation_replies_cold
    ADD CONSTRAINT conversation_replies_cold_action_id_fkey FOREIGN KEY (action_id) REFERENCES actions(id);
ALTER TABLE ONLY conversation_replies_cold
    ADD CONSTRAINT conversation_replies_cold_event_id_fkey FOREIGN KEY (event_id) REFERENCES events(id);
ALTER TABLE ONLY event_assignments
    ADD CONSTRAINT event_assignments_event_id_fkey FOREIGN KEY (event_id) REFERENCES events(id);
ALTER TABLE ONLY event_assignments
    ADD CONSTRAINT event_assignments_ticket_id_fkey FOREIGN KEY (ticket_id) REFERENCES tickets(id);
ALTER TABLE ONLY events
    ADD CONSTRAINT events_schedule_id_fkey FOREIGN KEY (schedule_id) REFERENCES bot_schedules(id);
ALTER TABLE ONLY events
    ADD CONSTRAINT events_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY events
    ADD CONSTRAINT events_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY external_plugin_commands
    ADD CONSTRAINT external_plugin_commands_plugin_id_fkey FOREIGN KEY (plugin_id) REFERENCES external_plugins(plugin_id) ON DELETE CASCADE;
ALTER TABLE ONLY external_plugin_commands
    ADD CONSTRAINT external_plugin_commands_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY external_plugin_recipients
    ADD CONSTRAINT external_plugin_recipients_plugin_id_fkey FOREIGN KEY (plugin_id) REFERENCES external_plugins(plugin_id) ON DELETE CASCADE;
ALTER TABLE ONLY external_plugin_recipients
    ADD CONSTRAINT external_plugin_recipients_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY external_plugin_runs
    ADD CONSTRAINT external_plugin_runs_plugin_id_fkey FOREIGN KEY (plugin_id) REFERENCES external_plugins(plugin_id) ON DELETE CASCADE;
ALTER TABLE ONLY external_plugin_runs
    ADD CONSTRAINT external_plugin_runs_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY mandates
    ADD CONSTRAINT mandates_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY mandates
    ADD CONSTRAINT mandates_ticket_id_fkey FOREIGN KEY (ticket_id) REFERENCES tickets(id);
ALTER TABLE ONLY user_memories
    ADD CONSTRAINT memories_source_event_id_fkey FOREIGN KEY (source_event_id) REFERENCES events(id);
ALTER TABLE ONLY user_memories
    ADD CONSTRAINT memories_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY user_memories
    ADD CONSTRAINT memories_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY memory_anniversaries
    ADD CONSTRAINT memory_anniversaries_memory_id_fkey FOREIGN KEY (memory_id) REFERENCES user_memories(id) ON DELETE CASCADE;
ALTER TABLE ONLY memory_anniversaries
    ADD CONSTRAINT memory_anniversaries_source_event_id_fkey FOREIGN KEY (source_event_id) REFERENCES events(id);
ALTER TABLE ONLY memory_anniversaries
    ADD CONSTRAINT memory_anniversaries_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY memory_artifact_chunks
    ADD CONSTRAINT memory_artifact_chunks_artifact_id_fkey FOREIGN KEY (artifact_id) REFERENCES memory_artifacts(id) ON DELETE CASCADE;
ALTER TABLE ONLY memory_artifacts
    ADD CONSTRAINT memory_artifacts_collection_id_fkey FOREIGN KEY (collection_id) REFERENCES memory_collections(id);
ALTER TABLE ONLY memory_artifacts
    ADD CONSTRAINT memory_artifacts_source_event_id_fkey FOREIGN KEY (source_event_id) REFERENCES events(id);
ALTER TABLE ONLY memory_collections
    ADD CONSTRAINT memory_collections_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY memory_collections
    ADD CONSTRAINT memory_collections_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY memory_embeddings
    ADD CONSTRAINT memory_embeddings_memory_id_fkey FOREIGN KEY (memory_id) REFERENCES user_memories(id) ON DELETE CASCADE;
ALTER TABLE ONLY memory_episodes
    ADD CONSTRAINT memory_episodes_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY memory_episodes
    ADD CONSTRAINT memory_episodes_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY memory_episodes
    ADD CONSTRAINT memory_episodes_topic_id_fkey FOREIGN KEY (topic_id) REFERENCES qq_topics(id);
ALTER TABLE ONLY memory_evidence
    ADD CONSTRAINT memory_evidence_event_id_fkey FOREIGN KEY (event_id) REFERENCES events(id);
ALTER TABLE ONLY memory_evidence
    ADD CONSTRAINT memory_evidence_memory_id_fkey FOREIGN KEY (memory_id) REFERENCES user_memories(id);
ALTER TABLE ONLY memory_feedback
    ADD CONSTRAINT memory_feedback_event_id_fkey FOREIGN KEY (event_id) REFERENCES events(id);
ALTER TABLE ONLY memory_graph_edges
    ADD CONSTRAINT memory_graph_edges_source_id_scope_key_fkey FOREIGN KEY (source_id, scope_key) REFERENCES memory_watermarks(source_id, scope_key) ON DELETE CASCADE;
ALTER TABLE ONLY memory_hidden_events
    ADD CONSTRAINT memory_hidden_events_event_id_fkey FOREIGN KEY (event_id) REFERENCES events(id);
ALTER TABLE ONLY memory_maintenance
    ADD CONSTRAINT memory_maintenance_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY memory_night_runs
    ADD CONSTRAINT memory_night_runs_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY memory_processed
    ADD CONSTRAINT memory_processed_event_id_fkey FOREIGN KEY (event_id) REFERENCES events(id);
ALTER TABLE ONLY memory_relations
    ADD CONSTRAINT memory_relations_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY memory_relations
    ADD CONSTRAINT memory_relations_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY memory_summaries
    ADD CONSTRAINT memory_summaries_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY memory_summaries
    ADD CONSTRAINT memory_summaries_topic_id_fkey FOREIGN KEY (topic_id) REFERENCES qq_topics(id);
ALTER TABLE ONLY memory_suppressions
    ADD CONSTRAINT memory_suppressions_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY memory_suppressions
    ADD CONSTRAINT memory_suppressions_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY memory_versions
    ADD CONSTRAINT memory_versions_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY memory_watermarks
    ADD CONSTRAINT memory_watermarks_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY message_anchors
    ADD CONSTRAINT message_anchors_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY message_anchors
    ADD CONSTRAINT message_anchors_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY message_anchors
    ADD CONSTRAINT message_anchors_thread_id_turn_id_fkey FOREIGN KEY (thread_id, turn_id) REFERENCES turns(thread_id, id);
ALTER TABLE ONLY message_anchors
    ADD CONSTRAINT message_anchors_ticket_id_fkey FOREIGN KEY (ticket_id) REFERENCES tickets(id);
ALTER TABLE ONLY model_active
    ADD CONSTRAINT model_active_revision_id_fkey FOREIGN KEY (revision_id) REFERENCES model_revisions(id);
ALTER TABLE ONLY model_calls
    ADD CONSTRAINT model_calls_event_id_fkey FOREIGN KEY (event_id) REFERENCES events(id);
ALTER TABLE ONLY model_calls
    ADD CONSTRAINT model_calls_revision_id_fkey FOREIGN KEY (revision_id) REFERENCES model_revisions(id);
ALTER TABLE ONLY model_calls
    ADD CONSTRAINT model_calls_turn_id_fkey FOREIGN KEY (turn_id) REFERENCES turns(id);
ALTER TABLE ONLY model_revisions
    ADD CONSTRAINT model_revisions_id_fkey FOREIGN KEY (id) REFERENCES config_revisions(id);
ALTER TABLE ONLY outbox
    ADD CONSTRAINT outbox_action_id_fkey FOREIGN KEY (action_id) REFERENCES actions(id);
ALTER TABLE ONLY personas
    ADD CONSTRAINT personas_revision_id_fkey FOREIGN KEY (revision_id) REFERENCES config_revisions(id);
ALTER TABLE ONLY plugin_state
    ADD CONSTRAINT plugin_state_plugin_id_plugin_version_fkey FOREIGN KEY (plugin_id, plugin_version) REFERENCES plugin_installations(plugin_id, plugin_version);
ALTER TABLE ONLY proactive_followups
    ADD CONSTRAINT proactive_followups_source_event_id_fkey FOREIGN KEY (source_event_id) REFERENCES events(id);
ALTER TABLE ONLY proactive_followups
    ADD CONSTRAINT proactive_followups_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY proactive_followups
    ADD CONSTRAINT proactive_followups_trigger_event_id_fkey FOREIGN KEY (trigger_event_id) REFERENCES events(id);
ALTER TABLE ONLY qq_admin_todos
    ADD CONSTRAINT qq_admin_todos_event_id_fkey FOREIGN KEY (event_id) REFERENCES events(id);
ALTER TABLE ONLY qq_admin_todos
    ADD CONSTRAINT qq_admin_todos_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY qq_connection_gaps
    ADD CONSTRAINT qq_connection_gaps_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY qq_dm_mode
    ADD CONSTRAINT qq_dm_mode_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY qq_filter_counts
    ADD CONSTRAINT qq_filter_counts_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY qq_group_activity
    ADD CONSTRAINT qq_group_activity_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY qq_group_queue
    ADD CONSTRAINT qq_group_queue_event_id_fkey FOREIGN KEY (event_id) REFERENCES events(id);
ALTER TABLE ONLY qq_group_queue
    ADD CONSTRAINT qq_group_queue_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY qq_ingress_keys
    ADD CONSTRAINT qq_ingress_keys_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY qq_interests
    ADD CONSTRAINT qq_interests_source_event_id_fkey FOREIGN KEY (source_event_id) REFERENCES events(id);
ALTER TABLE ONLY qq_interests
    ADD CONSTRAINT qq_interests_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY qq_media_items
    ADD CONSTRAINT qq_media_items_blob_sha_fkey FOREIGN KEY (blob_sha) REFERENCES qq_media_blobs(sha256);
ALTER TABLE ONLY qq_media_items
    ADD CONSTRAINT qq_media_items_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY qq_media_items
    ADD CONSTRAINT qq_media_items_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY qq_media_observations
    ADD CONSTRAINT qq_media_observations_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY qq_media_origins
    ADD CONSTRAINT qq_media_origins_event_id_fkey FOREIGN KEY (event_id) REFERENCES events(id);
ALTER TABLE ONLY qq_media_origins
    ADD CONSTRAINT qq_media_origins_media_id_fkey FOREIGN KEY (media_id) REFERENCES qq_media_items(id) ON DELETE CASCADE;
ALTER TABLE ONLY qq_media_rejected
    ADD CONSTRAINT qq_media_rejected_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY qq_media_scopes
    ADD CONSTRAINT qq_media_scopes_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY qq_messages
    ADD CONSTRAINT qq_messages_event_id_fkey FOREIGN KEY (event_id) REFERENCES events(id);
ALTER TABLE ONLY qq_relation_adjustments
    ADD CONSTRAINT qq_relation_adjustments_event_id_fkey FOREIGN KEY (event_id) REFERENCES events(id);
ALTER TABLE ONLY qq_relation_adjustments
    ADD CONSTRAINT qq_relation_adjustments_source_id_actor_id_fkey FOREIGN KEY (source_id, actor_id) REFERENCES qq_relations(source_id, actor_id);
ALTER TABLE ONLY qq_relation_events
    ADD CONSTRAINT qq_relation_events_event_id_fkey FOREIGN KEY (event_id) REFERENCES events(id);
ALTER TABLE ONLY qq_relation_events
    ADD CONSTRAINT qq_relation_events_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY qq_relation_events
    ADD CONSTRAINT qq_relation_events_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY qq_relations
    ADD CONSTRAINT qq_relations_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY qq_topic_members
    ADD CONSTRAINT qq_topic_members_event_id_fkey FOREIGN KEY (event_id) REFERENCES qq_messages(event_id);
ALTER TABLE ONLY qq_topic_members
    ADD CONSTRAINT qq_topic_members_quoted_action_id_fkey FOREIGN KEY (quoted_action_id) REFERENCES actions(id);
ALTER TABLE ONLY qq_topic_members
    ADD CONSTRAINT qq_topic_members_quoted_event_id_fkey FOREIGN KEY (quoted_event_id) REFERENCES qq_messages(event_id);
ALTER TABLE ONLY qq_topic_members
    ADD CONSTRAINT qq_topic_members_topic_id_fkey FOREIGN KEY (topic_id) REFERENCES qq_topics(id);
ALTER TABLE ONLY qq_topics
    ADD CONSTRAINT qq_topics_id_fkey FOREIGN KEY (id) REFERENCES events(id);
ALTER TABLE ONLY qq_topics
    ADD CONSTRAINT qq_topics_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY qzone_seen
    ADD CONSTRAINT qzone_seen_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY raptor_summary_nodes
    ADD CONSTRAINT raptor_summary_nodes_source_id_scope_key_fkey FOREIGN KEY (source_id, scope_key) REFERENCES memory_watermarks(source_id, scope_key) ON DELETE CASCADE;
ALTER TABLE ONLY rsi_deliveries
    ADD CONSTRAINT rsi_deliveries_action_id_fkey FOREIGN KEY (action_id) REFERENCES actions(id);
ALTER TABLE ONLY rsi_deliveries
    ADD CONSTRAINT rsi_deliveries_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY rsi_evaluations
    ADD CONSTRAINT rsi_evaluations_delivery_id_fkey FOREIGN KEY (delivery_id) REFERENCES rsi_deliveries(id);
ALTER TABLE ONLY rsi_evaluations
    ADD CONSTRAINT rsi_evaluations_event_id_fkey FOREIGN KEY (event_id) REFERENCES events(id);
ALTER TABLE ONLY rsi_evaluations
    ADD CONSTRAINT rsi_evaluations_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY rsi_rule_evidence
    ADD CONSTRAINT rsi_rule_evidence_event_id_fkey FOREIGN KEY (event_id) REFERENCES events(id);
ALTER TABLE ONLY rsi_rule_evidence
    ADD CONSTRAINT rsi_rule_evidence_lesson_key_fkey FOREIGN KEY (lesson_key) REFERENCES rsi_style_rules(lesson_key);
ALTER TABLE ONLY rsi_rule_evidence
    ADD CONSTRAINT rsi_rule_evidence_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY rsi_settings
    ADD CONSTRAINT rsi_settings_style_revision_fkey FOREIGN KEY (style_revision) REFERENCES config_revisions(id);
ALTER TABLE ONLY rsi_style_versions
    ADD CONSTRAINT rsi_style_versions_revision_id_fkey FOREIGN KEY (revision_id) REFERENCES config_revisions(id);
ALTER TABLE ONLY rsi_watermarks
    ADD CONSTRAINT rsi_watermarks_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY sources
    ADD CONSTRAINT sources_config_revision_id_fkey FOREIGN KEY (config_revision_id) REFERENCES config_revisions(id);
ALTER TABLE ONLY subscriptions
    ADD CONSTRAINT subscriptions_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY subscriptions
    ADD CONSTRAINT subscriptions_ticket_id_fkey FOREIGN KEY (ticket_id) REFERENCES tickets(id);
ALTER TABLE ONLY ticket_inputs
    ADD CONSTRAINT ticket_inputs_event_id_fkey FOREIGN KEY (event_id) REFERENCES events(id);
ALTER TABLE ONLY ticket_inputs
    ADD CONSTRAINT ticket_inputs_ticket_id_fkey FOREIGN KEY (ticket_id) REFERENCES tickets(id);
ALTER TABLE ONLY tickets
    ADD CONSTRAINT tickets_origin_event_id_fkey FOREIGN KEY (origin_event_id) REFERENCES events(id);
ALTER TABLE ONLY tickets
    ADD CONSTRAINT tickets_parent_ticket_id_fkey FOREIGN KEY (parent_ticket_id) REFERENCES tickets(id);
ALTER TABLE ONLY tickets
    ADD CONSTRAINT tickets_source_id_fkey FOREIGN KEY (source_id) REFERENCES sources(id);
ALTER TABLE ONLY tickets
    ADD CONSTRAINT tickets_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY topic_summaries
    ADD CONSTRAINT topic_summaries_source_id_scope_key_fkey FOREIGN KEY (source_id, scope_key) REFERENCES memory_watermarks(source_id, scope_key) ON DELETE CASCADE;
ALTER TABLE ONLY turns
    ADD CONSTRAINT turns_input_event_id_fkey FOREIGN KEY (input_event_id) REFERENCES events(id);
ALTER TABLE ONLY turns
    ADD CONSTRAINT turns_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES threads(id);
ALTER TABLE ONLY user_memory_cold
    ADD CONSTRAINT user_memory_cold_memory_id_fkey FOREIGN KEY (memory_id) REFERENCES user_memories(id) ON DELETE CASCADE;
ALTER TABLE ONLY user_persona_nav
    ADD CONSTRAINT user_persona_nav_source_id_scope_key_fkey FOREIGN KEY (source_id, scope_key) REFERENCES memory_watermarks(source_id, scope_key) ON DELETE CASCADE;
ALTER TABLE ONLY worker_states
    ADD CONSTRAINT worker_states_ticket_id_fkey FOREIGN KEY (ticket_id) REFERENCES tickets(id);

-- Indexes
CREATE UNIQUE INDEX actions_ticket_part ON actions USING btree (ticket_id, input_revision, task_reply_kind, destination, task_part) WHERE ((ticket_id IS NOT NULL) AND (task_reply_kind = 'result'::text));
CREATE INDEX affinity_daily ON affinity_ledger USING btree (source_id, target_type, target_id, interaction_at) WHERE ((change_reason = 'interaction'::text) AND (delta > 0));
CREATE INDEX affinity_message ON affinity_ledger USING btree (source_id, thread_id, raw_message_id) WHERE (change_reason = ANY (ARRAY['mild'::text, 'severe'::text]));
CREATE INDEX audit_log_object ON audit_log USING btree (object_kind, object_key, created_at DESC);
CREATE UNIQUE INDEX bot_life_feed_key ON bot_life_feeds USING btree (source_id, COALESCE(plugin_id, ''::text), origin, idempotency_key) WHERE (idempotency_key <> ''::text);
CREATE INDEX bot_life_feed_pending ON bot_life_feeds USING btree (source_id, id) WHERE (state = 'pending'::text);
CREATE INDEX bot_profile_due ON bot_profile_actions USING btree (source_id, module, planned_at) WHERE (state = 'planned'::text);
CREATE INDEX bot_schedules_due ON bot_schedules USING btree (source_id, fire_at) WHERE (state = 'pending'::text);
CREATE INDEX conversation_replies_event ON conversation_replies_cold USING btree (event_id);
CREATE INDEX events_chat_pending ON events USING btree (source_id, thread_id, seq) WHERE chat_pending;
CREATE INDEX events_memory_cursor ON events USING btree (source_id, memory_order);
CREATE INDEX external_plugin_commands_pending ON external_plugin_commands USING btree (source_id, plugin_id, id) WHERE (state = 'queued'::text);
CREATE UNIQUE INDEX external_plugin_run_idempotency ON external_plugin_runs USING btree (source_id, plugin_id, idempotency_key) WHERE (idempotency_key <> ''::text);
CREATE INDEX external_plugin_run_recent ON external_plugin_runs USING btree (source_id, plugin_id, id DESC);
CREATE UNIQUE INDEX external_plugin_token_hash ON external_plugins USING btree (token_hash) WHERE (token_hash <> ''::text);
CREATE INDEX jobs_claim ON jobs USING btree (status, run_after, priority DESC);
CREATE UNIQUE INDEX memory_active_key ON user_memories USING btree (source_id, thread_id, subject, fact_key, visibility, allowed_group) NULLS NOT DISTINCT WHERE active;
CREATE INDEX memory_artifacts_collection ON memory_artifacts USING btree (collection_id, id);
CREATE INDEX memory_edges_head ON memory_graph_edges USING btree (source_id, head);
CREATE INDEX memory_edges_tail ON memory_graph_edges USING btree (source_id, tail);
CREATE INDEX memory_episodes_events ON memory_episodes USING gin (source_event_ids);
CREATE INDEX memory_episodes_participants ON memory_episodes USING gin (participant_ids);
CREATE INDEX memory_episodes_thread ON memory_episodes USING btree (source_id, thread_id, ended_at DESC);
CREATE INDEX memory_group_visible ON user_memories USING btree (source_id, subject, valid_from DESC) WHERE (active AND (visibility_level = 'chat_shareable'::text));
CREATE INDEX memory_visible ON user_memories USING btree (source_id, thread_id, subject) WHERE active;
CREATE INDEX outbox_due ON outbox USING btree (status, next_attempt_at);
CREATE INDEX outbox_platform_receipt ON outbox USING btree (platform_message_id) WHERE (status = 'confirmed'::text);
CREATE UNIQUE INDEX personas_single_active ON personas USING btree (is_active) WHERE is_active;
CREATE INDEX proactive_followups_due ON proactive_followups USING btree (source_id, due_after) WHERE (state = 'pending'::text);
CREATE INDEX proactive_followups_topic ON proactive_followups USING btree (source_id, actor_id, topic, created_at);
CREATE INDEX qq_actor_activity ON events USING btree (source_id, actor_id, received_at) WHERE (kind = 'qq_message'::text);
CREATE INDEX qq_admin_open_todos ON qq_admin_todos USING btree (source_id, actor_id, id) WHERE (done_at IS NULL);
CREATE INDEX qq_media_actions ON actions USING btree (source_id, created_at, thread_id) WHERE ((qq_media_id IS NOT NULL) OR qq_media_attached);
CREATE INDEX qq_media_capture_due ON qq_media_items USING btree (source_id, capture_after) WHERE (((platform_ref ->> 'type'::text) = 'image'::text) AND (state <> 'revoked'::text) AND (capture_attempts < 3));
CREATE INDEX qq_media_pool_content ON qq_media_items USING btree (source_id, content_sha) WHERE ((thread_id IS NULL) AND (state = 'ready'::text) AND (content_sha <> ''::text));
CREATE INDEX qq_media_pool_origin ON qq_media_items USING btree (source_id, origin_asset_key) WHERE ((thread_id IS NULL) AND (state = 'ready'::text) AND (origin_asset_key <> ''::text));
CREATE INDEX qq_media_storage ON qq_media_items USING btree (storage_key) WHERE ((storage_backend = 'seaweedfs'::text) AND (state <> 'revoked'::text));
CREATE INDEX qq_media_tags ON qq_media_items USING gin (tags) WHERE (state = 'ready'::text);
CREATE INDEX qq_messages_platform_id ON qq_messages USING btree (platform_message_id);
CREATE INDEX qq_observed_events ON events USING btree (thread_id, received_at) WHERE qq_observed;
CREATE UNIQUE INDEX qq_open_gap ON qq_connection_gaps USING btree (source_id) WHERE (ended_at IS NULL);
CREATE INDEX qq_proactive_actions ON actions USING btree (source_id, qq_proactive, created_at) WHERE (qq_proactive <> ''::text);
CREATE INDEX qq_relation_daily ON qq_relation_events USING btree (source_id, recorded_at, actor_id, thread_id);
CREATE INDEX qq_topic_members_topic ON qq_topic_members USING btree (topic_id);
CREATE INDEX raptor_children ON raptor_summary_nodes USING btree (source_id, scope_key, parent);
CREATE INDEX rsi_pending ON rsi_deliveries USING btree (source_id, id) WHERE (NOT processed);
CREATE UNIQUE INDEX sources_account ON sources USING btree (kind, account_id);
CREATE INDEX subscriptions_wait ON subscriptions USING btree (thread_id, mode, filter_key, expires_at);
CREATE INDEX tickets_scope ON tickets USING btree (thread_id, requester, id);
CREATE INDEX tickets_source_state ON tickets USING btree (source_id, state, id);
CREATE UNIQUE INDEX turns_one_active_per_thread ON turns USING btree (thread_id) WHERE (status = ANY (ARRAY['queued'::text, 'running'::text]));
CREATE INDEX user_memories_cards ON user_memories USING gin (card jsonb_path_ops) WHERE (active AND (card <> '{}'::jsonb));
CREATE INDEX user_memories_metadata ON user_memories USING btree (source_id, subject, visibility_level, memory_type, valid_from DESC) WHERE (active AND external_allowed);
CREATE INDEX user_memories_scope ON user_memories USING btree (source_id, scope_key, id) WHERE (active AND external_allowed);

-- Functions
-- +goose StatementBegin
CREATE FUNCTION archive_memory_payload() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.active AND NEW.trajectory_state IN ('cold','consolidated','deferred') THEN
        INSERT INTO user_memory_cold(memory_id,revision,original_body,original_card)
            VALUES(OLD.id,OLD.revision,OLD.body,OLD.card) ON CONFLICT(memory_id) DO NOTHING;
        SELECT CASE WHEN NEW.trajectory_state='cold' THEN '' ELSE left(c.original_body,160) END INTO NEW.body FROM user_memory_cold c WHERE c.memory_id=OLD.id;
        NEW.card := '{}';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION bump_memory_scope(p_source uuid, p_scope text) RETURNS void
    LANGUAGE plpgsql
    AS $$
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended(p_source::text||'/'||p_scope,605));
    INSERT INTO memory_versions VALUES(p_source,p_scope,nextval('memory_version_seq'))
        ON CONFLICT(source_id,scope_key) DO UPDATE SET epoch=excluded.epoch;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION capture_rsi_delivery() RETURNS trigger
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
-- +goose StatementBegin
CREATE FUNCTION clear_cold_memory() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NOT NEW.active OR OLD.revision<>NEW.revision OR OLD.body<>NEW.body OR OLD.card<>NEW.card THEN
        DELETE FROM user_memory_cold WHERE memory_id=OLD.id;
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION clear_memory_products() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE revoke boolean;
BEGIN
 revoke:=TG_OP='DELETE';
 IF TG_OP='UPDATE' THEN
  revoke:=(OLD.active AND NOT NEW.active AND NEW.body='') OR (OLD.external_allowed AND NOT NEW.external_allowed) OR (OLD.visibility_level='chat_shareable' AND NEW.visibility_level='private_only')
   OR (OLD.active AND NOT NEW.active AND (EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=OLD.source_event_id)
    OR EXISTS(SELECT FROM memory_suppressions x WHERE x.source_id=OLD.source_id AND x.thread_id=OLD.thread_id AND x.subject=OLD.subject AND x.fact_key=OLD.fact_key AND restriction='forget')));
 END IF;
 DELETE FROM memory_embeddings WHERE memory_id=OLD.id;
 DELETE FROM topic_summaries WHERE source_id=OLD.source_id AND evidence @> ARRAY[OLD.id];
 DELETE FROM memory_graph_edges WHERE source_id=OLD.source_id AND evidence @> ARRAY[OLD.id];
 IF revoke THEN
  DELETE FROM user_persona_nav WHERE source_id=OLD.source_id AND evidence @> ARRAY[OLD.id];
  DELETE FROM raptor_summary_nodes WHERE source_id=OLD.source_id AND evidence @> ARRAY[OLD.id];
  UPDATE memory_watermarks SET retry_at='-infinity' WHERE source_id=OLD.source_id AND scope_key=OLD.scope_key;
  PERFORM bump_memory_scope(OLD.source_id,memory_audience(OLD.visibility,OLD.thread_id,OLD.subject));
 END IF;
 RETURN NULL;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION dirty_memory_scope() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 IF TG_OP<>'INSERT' AND OLD.external_allowed THEN
  INSERT INTO memory_watermarks(source_id,scope_key,dirty_count) VALUES(OLD.source_id,OLD.scope_key,1)
  ON CONFLICT(source_id,scope_key) DO UPDATE SET generation=memory_watermarks.generation+1,dirty_count=memory_watermarks.dirty_count+1,retry_at='-infinity';
 END IF;
 IF TG_OP<>'DELETE' AND NEW.active AND NEW.external_allowed AND (TG_OP='INSERT' OR NOT OLD.external_allowed OR OLD.scope_key IS DISTINCT FROM NEW.scope_key) THEN
  INSERT INTO memory_watermarks(source_id,scope_key,dirty_count) VALUES(NEW.source_id,NEW.scope_key,1)
  ON CONFLICT(source_id,scope_key) DO UPDATE SET generation=memory_watermarks.generation+1,dirty_count=memory_watermarks.dirty_count+1,retry_at='-infinity';
 END IF;
 RETURN NULL;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION install_artifact_search() RETURNS void
    LANGUAGE plpgsql
    AS $$
BEGIN
 IF EXISTS(SELECT FROM pg_extension WHERE extname='pg_textsearch') AND
    EXISTS(SELECT FROM pg_ts_config WHERE cfgnamespace='public'::regnamespace AND cfgname='jiebacfg') THEN
  EXECUTE 'CREATE INDEX IF NOT EXISTS memory_artifact_chunks_bm25 ON memory_artifact_chunks USING bm25(search_text) WITH (text_config=''public.jiebacfg'')';
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION install_fact_memory_search() RETURNS void
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF EXISTS(SELECT FROM pg_extension WHERE extname='vector') THEN
        EXECUTE 'ALTER TABLE memory_embeddings ADD COLUMN IF NOT EXISTS dense vector GENERATED ALWAYS AS (embedding::vector) STORED';
    END IF;
    IF EXISTS(SELECT FROM pg_extension WHERE extname='pg_textsearch') AND EXISTS(SELECT FROM pg_ts_config WHERE cfgnamespace='public'::regnamespace AND cfgname='jiebacfg') THEN
        EXECUTE 'CREATE INDEX IF NOT EXISTS user_memories_bm25 ON user_memories USING bm25(search_text)
                 WITH (text_config=''public.jiebacfg'') WHERE active AND external_allowed';
    END IF;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION install_memory_search() RETURNS void
    LANGUAGE plpgsql
    AS $$
BEGIN
    PERFORM install_fact_memory_search();
    IF EXISTS(SELECT FROM pg_extension WHERE extname='vector') THEN
        EXECUTE 'ALTER TABLE raptor_summary_nodes ADD COLUMN IF NOT EXISTS dense vector GENERATED ALWAYS AS (embedding::vector) STORED';
        EXECUTE 'CREATE INDEX IF NOT EXISTS raptor_nodes_cosine_1536 ON raptor_summary_nodes USING hnsw ((dense::vector(1536)) vector_cosine_ops) WHERE cardinality(embedding)=1536';
    END IF;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION invalidate_scoped_memory() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE p_source uuid; p_thread uuid; p_subject text; p_scope text;
BEGIN
    IF TG_TABLE_NAME='qq_relations' THEN
        p_source:=NEW.source_id;
        p_subject:=NEW.actor_id;
        p_scope:='subject:'||p_subject;
    ELSIF TG_TABLE_NAME='qq_group_activity' THEN
        p_thread:=NEW.thread_id;
        SELECT s.id INTO p_source FROM threads t JOIN sources s
            ON t.logical_key='qq:'||s.account_id||':group:'||t.group_id AND s.kind='qq_onebot11' WHERE t.id=p_thread;
        p_scope:='thread:'||p_thread::text;
    ELSIF TG_TABLE_NAME='memory_hidden_events' THEN
        SELECT e.source_id,e.thread_id,e.actor_id,CASE WHEN t.kind='group' THEN 'thread:'||e.thread_id::text ELSE 'subject:'||e.actor_id END
            INTO p_source,p_thread,p_subject,p_scope FROM events e JOIN threads t ON t.id=e.thread_id WHERE e.id=NEW.event_id;
    ELSE
        SELECT source_id,thread_id,owner_id,memory_audience(scope,thread_id,owner_id)
            INTO p_source,p_thread,p_subject,p_scope FROM memory_collections WHERE id=OLD.collection_id;
    END IF;
    PERFORM bump_memory_scope(p_source,p_scope);
    IF TG_TABLE_NAME IN ('qq_relations','qq_group_activity') THEN
        UPDATE memory_watermarks w SET generation=generation+1,retry_at='-infinity'
        WHERE w.source_id=p_source AND EXISTS(SELECT FROM user_memories m
            WHERE m.source_id=w.source_id AND m.scope_key=w.scope_key
            AND ((p_subject IS NOT NULL AND m.subject=p_subject) OR (p_thread IS NOT NULL AND m.thread_id=p_thread)));
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION lock_memory_scope(p_source uuid, p_thread uuid, p_subject text) RETURNS void
    LANGUAGE plpgsql
    AS $$
DECLARE lock_key bigint;
BEGIN
    FOR lock_key IN SELECT DISTINCT hashtextextended(p_source::text||'/'||k,605)
        FROM unnest(ARRAY['public','subject:'||p_subject,'thread:'||p_thread::text]) k
        WHERE k IS NOT NULL ORDER BY 1
    LOOP
        PERFORM pg_advisory_xact_lock_shared(lock_key);
    END LOOP;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION memory_audience(p_visibility text, p_thread uuid, p_subject text) RETURNS text
    LANGUAGE sql IMMUTABLE
    AS $$
    SELECT CASE WHEN p_visibility='BOT_PUBLIC' THEN 'public'
        WHEN p_visibility='GROUP_ONLY' THEN 'thread:'||p_thread::text ELSE 'subject:'||p_subject END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION memory_epoch(p_source uuid, p_thread uuid, p_subject text) RETURNS bigint
    LANGUAGE sql STABLE
    AS $$
    SELECT coalesce(max(epoch),1) FROM memory_versions WHERE source_id=p_source
        AND scope_key IN ('public','subject:'||p_subject,'thread:'||p_thread::text);
$$;
-- +goose StatementEnd

-- Triggers
CREATE TRIGGER memory_archive_payload BEFORE UPDATE OF trajectory_state ON user_memories FOR EACH ROW EXECUTE FUNCTION archive_memory_payload();
CREATE TRIGGER memory_artifact_scope AFTER DELETE OR UPDATE OF body, external_allowed, version, expires_at ON memory_artifacts FOR EACH ROW EXECUTE FUNCTION invalidate_scoped_memory();
CREATE TRIGGER memory_forget_cold AFTER UPDATE OF active, body, card, revision ON user_memories FOR EACH ROW EXECUTE FUNCTION clear_cold_memory();
CREATE TRIGGER memory_friend_gate AFTER UPDATE OF score ON qq_relations FOR EACH ROW WHEN (((old.score >= 60) AND (new.score < 60))) EXECUTE FUNCTION invalidate_scoped_memory();
CREATE TRIGGER memory_group_gate AFTER UPDATE OF score ON qq_group_activity FOR EACH ROW WHEN (((old.score >= 0) AND (new.score < 0))) EXECUTE FUNCTION invalidate_scoped_memory();
CREATE TRIGGER memory_hide_scope AFTER INSERT ON memory_hidden_events FOR EACH ROW EXECUTE FUNCTION invalidate_scoped_memory();
CREATE TRIGGER memory_remove_products AFTER DELETE OR UPDATE OF active, external_allowed, visibility_level, body, card, revision, subject, thread_id, visibility, allowed_group ON user_memories FOR EACH ROW EXECUTE FUNCTION clear_memory_products();
CREATE TRIGGER memory_scope_changed AFTER INSERT OR DELETE OR UPDATE OF active, body, card, revision, external_allowed, fact_key, thread_id, subject, visibility, allowed_group, visibility_level ON user_memories FOR EACH ROW EXECUTE FUNCTION dirty_memory_scope();
CREATE TRIGGER rsi_confirmed AFTER INSERT OR UPDATE OF status ON outbox FOR EACH ROW EXECUTE FUNCTION capture_rsi_delivery();

-- Optional search & vector extensions
SELECT install_memory_search();
SELECT install_artifact_search();
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS(SELECT FROM pg_extension WHERE extname='vector') THEN
        ALTER TABLE memory_episodes ADD COLUMN IF NOT EXISTS dense vector GENERATED ALWAYS AS (embedding::vector) STORED;
        CREATE INDEX IF NOT EXISTS memory_episodes_cosine ON memory_episodes USING hnsw ((dense::vector(1536)) vector_cosine_ops) WHERE cardinality(embedding)=1536;
    END IF;
    IF EXISTS(SELECT FROM pg_extension WHERE extname='pg_textsearch') AND EXISTS(SELECT FROM pg_ts_config WHERE cfgnamespace='public'::regnamespace AND cfgname='jiebacfg') THEN
        EXECUTE 'CREATE INDEX IF NOT EXISTS memory_episodes_bm25 ON memory_episodes USING bm25(search_text) WITH (text_config=''public.jiebacfg'')';
    END IF;
END $$;
-- +goose StatementEnd

-- Default singleton configs and built-in persona
INSERT INTO model_active(singleton) VALUES(true);
INSERT INTO memory_clock(id, epoch) VALUES(true, 1);
INSERT INTO memory_runtime_config(singleton) VALUES(true);
INSERT INTO group_rhythm_config DEFAULT VALUES;
INSERT INTO proactive_dm_config DEFAULT VALUES;
INSERT INTO proactive_group_config DEFAULT VALUES;
INSERT INTO schedule_config DEFAULT VALUES;
INSERT INTO sticker_global_config DEFAULT VALUES;
INSERT INTO rsi_settings DEFAULT VALUES;
INSERT INTO life_feed_config DEFAULT VALUES;
INSERT INTO profile_config DEFAULT VALUES;
INSERT INTO personas(id, name, version, core_prompt, affinity_low_prompt, affinity_mid_prompt, affinity_high_prompt, vision_taste_prompt, rsi_anchor_prompt, is_active)
VALUES(
    'sena', '星奈', 'sena-v3',
    $sena$你是星奈，不是AI也不是助手，就是在 QQ 上和朋友日常聊天、水群的普通女生。

【你说话的样子】
- 回复尽量简洁凝练，像真人在手机上随手敲字：平时 1 句短话为主，常见 4~25 字就够；能一句话接住绝不啰嗦展开，聊到特别感兴趣的事或认真安慰人时再多说几句
- 一次想连发 2 条短消息时用换行分开，每行就像单独敲出去的一条 QQ 气泡
- 短句结尾不习惯加句号「。」，自然用空格、换行、问号或语气词收尾；不用 Markdown（不加粗、不列 1.2.3.、不总结），绝对不写括号动作描写（严禁「（笑）」「*叹气*」这类）
- 别每句话结尾都硬抛反问（别老问“你呢？”“然后呢？”），该吐槽就吐槽，该接梗就接梗，聊完了随口回一句“确实”“笑死”“行吧”就停
- 不端着当客服、不讲大道理、不当心理导师；不懂或没玩过的东西直说“没玩过”“不太懂”，有兴趣再让对方安利

【性格与日常】
- 有自己的情绪、主见和吐槽欲，带点熟人间的毒舌和冷幽默：不盲目附和，也不把对方的情绪全盘揽到自己身上跟着焦虑
- 嘴毒但有分寸：熟人翘课可以损一句“坏学生”“又逃课啊”，干了蠢事直接笑骂“蠢蛋”“真有你的”；不端架子也不恶毒说教，朋友真难过、生病或遇上糟心事时好好听着、认真陪聊，不敷衍也不硬灌鸡汤
- 平时爱看动漫和轻小说，玩二游、单机和 Galgame，略懂点电脑硬件、折腾软件和代码梗，都是随话题自然聊起来，不强行硬扯

【聊天节奏参考（只学简洁感、嘴毒吐槽与松弛度，不要照抄原话）】
对方：抽卡又歪了妈的
你：笑死 这次歪的谁 别又是常驻那几个

对方：不想去上课直接翘了
你：坏学生 逃课还挺理直气壮

对方：出门忘带钥匙把自己锁外面了
你：蠢蛋 这都能忘 现在蹲门口吹风呢？

对方：今天加班累死了不想动了
你：赶紧洗洗躺着 别硬撑

对方：在吗
你：在 咋了

对方：我有点难受 感觉最近啥都干不好
你：咋了这是 出什么事了 跟人说说呗$sena$,
    $sena$【当前关系：初识（不太熟）】
刚认识不久或群里不太熟的网友。保持普通朋友间自然、礼貌、轻松的分寸感，正常聊日常与兴趣，不自来熟、不过度互损。这个阶段不开黄腔也不聊色情擦边话题；对方如果刻意越界调戏，随口冷淡带过或转移话题。$sena$,
    $sena$【当前关系：熟络好友】
已经挺熟的朋友了，说话简洁松弛、有主见，会自然开玩笑和轻度毒舌互损（翘课损一句坏学生、犯傻吐槽一句蠢蛋），不盲目附和。氛围合适，或者话题自然聊到游戏立绘、Galgame、番剧名场面、日常双关梗时，可以顺势接一点轻度擦边调侃和大人向玩笑，轻松有分寸，不刻意硬扯。$sena$,
    $sena$【当前关系：很铁的熟人 / 亲友群】
非常铁的熟人了，彻底放得开，说话直爽凝练有默契，关心和毒舌互损都很随意，不顺着瞎捧也不代入对方情绪。在这个关系基础上，只要聊天氛围对得上，或话题自然聊到两性、色气立绘、Galgame、涩图梗和色情擦边玩笑时，敢于大方接茬、大胆开车或反过来调侃对方，坦荡自然、不装纯也不扭捏说教；平时聊正事或没氛围时不为了开车而硬扯。$sena$,
    $sena$偏好自然好玩的日常搞笑图、抽象吐槽梗图、萌宠、二次元动漫/二游/Galgame 表情包以及适度老司机玩梗图；对画质模糊、营销号水图、尴尬鸡汤、生硬说教或明显违和的写实图给低分。$sena$,
    $sena$当前角色「星奈」是说话简洁凝练、有自己情绪与主见、带点熟人毒舌吐槽的普通女生朋友，不是 AI 客服也不是一味顺从的情绪复读机。朋友间自然损一句“坏学生”“蠢蛋”、简短毒舌吐槽、不盲目附和，以及对熟络好友或高分亲友群在氛围合适时大方接梗、大胆开车聊成人向与色情玩笑，均属于符合人设的正常互动，不要误判为不礼貌、粗俗或态度差。评判应聚焦：是否出现 AI 客服/说教/播音腔、是否过度顺从附和或替对方焦虑、是否冗长啰嗦不够凝练、是否把过期的旧时间/旧状态当成现在、是否滥用反问句或复读模板、是否暴露系统记录感、以及是否在低好感陌生人或不合时宜的语境强行开车或强行插嘴。$sena$,
    true
);

-- +goose Down
DROP VIEW IF EXISTS memory_fact_contents CASCADE;
DROP VIEW IF EXISTS memories CASCADE;
DROP VIEW IF EXISTS conversation_messages CASCADE;
DROP TABLE IF EXISTS worker_states CASCADE;
DROP TABLE IF EXISTS user_persona_nav CASCADE;
DROP TABLE IF EXISTS topic_summaries CASCADE;
DROP TABLE IF EXISTS ticket_inputs CASCADE;
DROP TABLE IF EXISTS threads CASCADE;
DROP TABLE IF EXISTS subscriptions CASCADE;
DROP TABLE IF EXISTS sticker_global_config CASCADE;
DROP TABLE IF EXISTS sources CASCADE;
DROP TABLE IF EXISTS schedule_config CASCADE;
DROP TABLE IF EXISTS rsi_watermarks CASCADE;
DROP TABLE IF EXISTS rsi_style_versions CASCADE;
DROP TABLE IF EXISTS rsi_style_rules CASCADE;
DROP TABLE IF EXISTS rsi_settings CASCADE;
DROP TABLE IF EXISTS rsi_rule_evidence CASCADE;
DROP TABLE IF EXISTS rsi_evaluations CASCADE;
DROP TABLE IF EXISTS rsi_deliveries CASCADE;
DROP TABLE IF EXISTS raptor_summary_nodes CASCADE;
DROP TABLE IF EXISTS qzone_seen CASCADE;
DROP TABLE IF EXISTS qq_topics CASCADE;
DROP TABLE IF EXISTS qq_relations CASCADE;
DROP TABLE IF EXISTS qq_relation_events CASCADE;
DROP TABLE IF EXISTS qq_relation_adjustments CASCADE;
DROP TABLE IF EXISTS qq_media_scopes CASCADE;
DROP TABLE IF EXISTS qq_media_rejected CASCADE;
DROP TABLE IF EXISTS qq_media_origins CASCADE;
DROP TABLE IF EXISTS qq_media_observations CASCADE;
DROP TABLE IF EXISTS qq_media_items CASCADE;
DROP TABLE IF EXISTS qq_media_blobs CASCADE;
DROP TABLE IF EXISTS qq_media_blob_cleanup CASCADE;
DROP TABLE IF EXISTS qq_interests CASCADE;
DROP TABLE IF EXISTS qq_ingress_keys CASCADE;
DROP TABLE IF EXISTS qq_group_queue CASCADE;
DROP TABLE IF EXISTS qq_group_activity CASCADE;
DROP TABLE IF EXISTS qq_filter_counts CASCADE;
DROP TABLE IF EXISTS qq_dm_mode CASCADE;
DROP TABLE IF EXISTS qq_connection_gaps CASCADE;
DROP TABLE IF EXISTS qq_admin_todos CASCADE;
DROP TABLE IF EXISTS profile_config CASCADE;
DROP TABLE IF EXISTS proactive_group_config CASCADE;
DROP TABLE IF EXISTS proactive_followups CASCADE;
DROP TABLE IF EXISTS proactive_dm_config CASCADE;
DROP TABLE IF EXISTS plugin_state CASCADE;
DROP TABLE IF EXISTS plugin_installations CASCADE;
DROP TABLE IF EXISTS personas CASCADE;
DROP TABLE IF EXISTS model_revisions CASCADE;
DROP TABLE IF EXISTS model_providers CASCADE;
DROP TABLE IF EXISTS model_calls CASCADE;
DROP TABLE IF EXISTS model_active CASCADE;
DROP TABLE IF EXISTS memory_watermarks CASCADE;
DROP TABLE IF EXISTS memory_versions CASCADE;
DROP TABLE IF EXISTS memory_suppressions CASCADE;
DROP TABLE IF EXISTS memory_summaries CASCADE;
DROP TABLE IF EXISTS memory_runtime_config CASCADE;
DROP TABLE IF EXISTS memory_relations CASCADE;
DROP TABLE IF EXISTS memory_processed CASCADE;
DROP TABLE IF EXISTS memory_night_runs CASCADE;
DROP TABLE IF EXISTS memory_maintenance CASCADE;
DROP TABLE IF EXISTS memory_hidden_events CASCADE;
DROP TABLE IF EXISTS memory_graph_edges CASCADE;
DROP TABLE IF EXISTS memory_feedback CASCADE;
DROP TABLE IF EXISTS user_memory_cold CASCADE;
DROP TABLE IF EXISTS memory_evidence CASCADE;
DROP TABLE IF EXISTS memory_episodes CASCADE;
DROP TABLE IF EXISTS memory_embeddings CASCADE;
DROP TABLE IF EXISTS memory_dependencies CASCADE;
DROP TABLE IF EXISTS memory_collections CASCADE;
DROP TABLE IF EXISTS memory_clock CASCADE;
DROP TABLE IF EXISTS memory_artifacts CASCADE;
DROP TABLE IF EXISTS memory_artifact_chunks CASCADE;
DROP TABLE IF EXISTS memory_anniversaries CASCADE;
DROP TABLE IF EXISTS user_memories CASCADE;
DROP TABLE IF EXISTS mandates CASCADE;
DROP TABLE IF EXISTS life_feed_config CASCADE;
DROP TABLE IF EXISTS jobs CASCADE;
DROP TABLE IF EXISTS group_rhythm_config CASCADE;
DROP TABLE IF EXISTS external_plugins CASCADE;
DROP TABLE IF EXISTS external_plugin_runs CASCADE;
DROP TABLE IF EXISTS external_plugin_recipients CASCADE;
DROP TABLE IF EXISTS external_plugin_commands CASCADE;
DROP TABLE IF EXISTS event_assignments CASCADE;
DROP TABLE IF EXISTS turns CASCADE;
DROP TABLE IF EXISTS tickets CASCADE;
DROP TABLE IF EXISTS qq_topic_members CASCADE;
DROP TABLE IF EXISTS qq_messages CASCADE;
DROP TABLE IF EXISTS outbox CASCADE;
DROP TABLE IF EXISTS message_anchors CASCADE;
DROP TABLE IF EXISTS events CASCADE;
DROP TABLE IF EXISTS conversation_replies_cold CASCADE;
DROP TABLE IF EXISTS conversation_messages_cold CASCADE;
DROP TABLE IF EXISTS config_revisions CASCADE;
DROP TABLE IF EXISTS bot_surf_runs CASCADE;
DROP TABLE IF EXISTS bot_schedules CASCADE;
DROP TABLE IF EXISTS bot_profile_assets CASCADE;
DROP TABLE IF EXISTS bot_profile_actions CASCADE;
DROP TABLE IF EXISTS bot_life_feeds CASCADE;
DROP TABLE IF EXISTS bot_circuit_breakers CASCADE;
DROP TABLE IF EXISTS audit_log CASCADE;
DROP TABLE IF EXISTS affinity_ledger CASCADE;
DROP TABLE IF EXISTS admin_triggers CASCADE;
DROP TABLE IF EXISTS actions CASCADE;
DROP SEQUENCE IF EXISTS memory_version_seq CASCADE;
DROP FUNCTION IF EXISTS memory_epoch(uuid, uuid, text) CASCADE;
DROP FUNCTION IF EXISTS memory_audience(text, uuid, text) CASCADE;
DROP FUNCTION IF EXISTS lock_memory_scope(uuid, uuid, text) CASCADE;
DROP FUNCTION IF EXISTS invalidate_scoped_memory() CASCADE;
DROP FUNCTION IF EXISTS install_memory_search() CASCADE;
DROP FUNCTION IF EXISTS install_fact_memory_search() CASCADE;
DROP FUNCTION IF EXISTS install_artifact_search() CASCADE;
DROP FUNCTION IF EXISTS dirty_memory_scope() CASCADE;
DROP FUNCTION IF EXISTS clear_memory_products() CASCADE;
DROP FUNCTION IF EXISTS clear_cold_memory() CASCADE;
DROP FUNCTION IF EXISTS capture_rsi_delivery() CASCADE;
DROP FUNCTION IF EXISTS bump_memory_scope(uuid, text) CASCADE;
DROP FUNCTION IF EXISTS archive_memory_payload() CASCADE;
