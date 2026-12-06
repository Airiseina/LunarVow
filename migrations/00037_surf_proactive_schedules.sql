-- +goose Up
CREATE TABLE bot_schedules (
 id bigserial PRIMARY KEY, source_id uuid NOT NULL REFERENCES sources(id),
 kind text NOT NULL CHECK(kind IN ('reminder','festival','birthday','self_timer','external_event')),
 target_kind text NOT NULL CHECK(target_kind IN ('dm','group')), target_id text NOT NULL,
 thread_id uuid REFERENCES threads(id), creator_actor_id text NOT NULL DEFAULT '', creator_name text NOT NULL DEFAULT '',
 created_by text NOT NULL CHECK(created_by IN ('chat','calendar','memory','bot','plugin','admin')),
 fire_at timestamptz NOT NULL, expires_at timestamptz NOT NULL,
 context_summary text NOT NULL CHECK(char_length(context_summary)<=300),
 visibility_level text NOT NULL CHECK(visibility_level IN ('private_only','chat_shareable')),
 origin_event_id uuid REFERENCES events(id), feed_id bigint REFERENCES bot_life_feeds(id) ON DELETE SET NULL,
 memory_id bigint REFERENCES user_memories(id) ON DELETE SET NULL,
 state text NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','firing','fired','cancelled','expired','skipped','failed')),
 skip_reason text NOT NULL DEFAULT '', fired_event_id uuid REFERENCES events(id), lease_until timestamptz,
 dedup_key text NOT NULL, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(source_id,dedup_key), CHECK(target_kind<>'group' OR visibility_level='chat_shareable')
);
CREATE INDEX bot_schedules_due ON bot_schedules(source_id,fire_at) WHERE state='pending';
CREATE TABLE proactive_group_config (
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton), enabled boolean NOT NULL DEFAULT false,
 active_start_hour int NOT NULL DEFAULT 9 CHECK(active_start_hour BETWEEN 0 AND 23),
 active_end_hour int NOT NULL DEFAULT 23 CHECK(active_end_hour BETWEEN 0 AND 24),
 daily_limit int NOT NULL DEFAULT 3 CHECK(daily_limit BETWEEN 1 AND 50),
 min_idle_minutes int NOT NULL DEFAULT 720 CHECK(min_idle_minutes BETWEEN 30 AND 10080),
 cooldown_60_hours int NOT NULL DEFAULT 48 CHECK(cooldown_60_hours BETWEEN 1 AND 720),
 cooldown_80_hours int NOT NULL DEFAULT 24 CHECK(cooldown_80_hours BETWEEN 1 AND 720),
 cooldown_90_hours int NOT NULL DEFAULT 12 CHECK(cooldown_90_hours BETWEEN 1 AND 720),
 jitter_min_minutes int NOT NULL DEFAULT 2 CHECK(jitter_min_minutes BETWEEN 0 AND 180),
 jitter_max_minutes int NOT NULL DEFAULT 15 CHECK(jitter_max_minutes BETWEEN jitter_min_minutes AND 360)
);
INSERT INTO proactive_group_config DEFAULT VALUES;
ALTER TABLE qq_group_activity ADD COLUMN next_open_after timestamptz, ADD COLUMN proactive_optout boolean NOT NULL DEFAULT false;
CREATE TABLE schedule_config (
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton), festival_enabled boolean NOT NULL DEFAULT true,
 festival_daily_limit int NOT NULL DEFAULT 30 CHECK(festival_daily_limit BETWEEN 1 AND 300),
 festivals jsonb NOT NULL DEFAULT '[{"id":"new_year","name":"元旦","enabled":true,"allow_midnight":true},{"id":"eve","name":"除夕","enabled":true,"allow_midnight":true},{"id":"spring","name":"春节","enabled":true},{"id":"lantern","name":"元宵","enabled":true},{"id":"dragon","name":"端午","enabled":true},{"id":"qixi","name":"七夕","enabled":true},{"id":"mid_autumn","name":"中秋","enabled":true},{"id":"national","name":"国庆","enabled":true},{"id":"christmas","name":"圣诞","enabled":true}]',
 reminder_pending_limit int NOT NULL DEFAULT 5 CHECK(reminder_pending_limit BETWEEN 1 AND 100),
 surf_enabled boolean NOT NULL DEFAULT false, surf_runs_per_day int NOT NULL DEFAULT 3 CHECK(surf_runs_per_day BETWEEN 1 AND 24),
 surf_window_start int NOT NULL DEFAULT 10 CHECK(surf_window_start BETWEEN 0 AND 23),
 surf_window_end int NOT NULL DEFAULT 22 CHECK(surf_window_end BETWEEN 0 AND 24)
);
INSERT INTO schedule_config DEFAULT VALUES;
CREATE TABLE memory_anniversaries (
 source_id uuid NOT NULL REFERENCES sources(id), actor_id text NOT NULL,
 kind text NOT NULL CHECK(kind IN ('birthday','anniversary')), calendar text NOT NULL CHECK(calendar IN ('solar','lunar')),
 month int NOT NULL CHECK(month BETWEEN 1 AND 12), day int NOT NULL CHECK(day BETWEEN 1 AND 31), leap boolean NOT NULL DEFAULT false,
 memory_id bigint REFERENCES user_memories(id) ON DELETE CASCADE, source_event_id uuid REFERENCES events(id),
 created_at timestamptz NOT NULL DEFAULT now(), UNIQUE(source_id,actor_id,kind)
);
-- Durable random slots survive restarts and are claimed before any network IO.
CREATE TABLE bot_surf_runs (
 source_id uuid NOT NULL REFERENCES sources(id), day date NOT NULL, slot int NOT NULL,
 fire_at timestamptz NOT NULL, state text NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','running','done','failed')),
 PRIMARY KEY(source_id,day,slot)
);
ALTER TABLE events ADD COLUMN schedule_id bigint REFERENCES bot_schedules(id);
-- Preserve group/dm markers: event.kind and schedule_id distinguish intent, so existing delivery code stays compatible.
ALTER TABLE admin_triggers DROP CONSTRAINT admin_triggers_kind_check;
ALTER TABLE admin_triggers ADD CONSTRAINT admin_triggers_kind_check CHECK(kind IN ('memory','group','dm','rsi','sticker_patrol','briefing','group_open'));

-- +goose Down
DELETE FROM admin_triggers WHERE kind='group_open';
ALTER TABLE admin_triggers DROP CONSTRAINT admin_triggers_kind_check;
ALTER TABLE admin_triggers ADD CONSTRAINT admin_triggers_kind_check CHECK(kind IN ('memory','group','dm','rsi','sticker_patrol','briefing'));
-- Preserve confirmed history; stop only unfinished synthetic work before removing the schedule schema.
UPDATE outbox SET status='cancelled',outcome_code='migration_down'
 WHERE status='pending' AND action_id IN(SELECT a.id FROM actions a JOIN events e ON e.id=a.event_id WHERE e.kind IN ('qq_group_open','qq_schedule_fire'));
UPDATE turns SET status='cancelled',outcome_code='migration_down',lease_owner=NULL,lease_until=NULL
 WHERE status IN ('running','queued') AND input_event_id IN(SELECT id FROM events WHERE kind IN ('qq_group_open','qq_schedule_fire'));
UPDATE events SET chat_pending=false WHERE kind IN ('qq_group_open','qq_schedule_fire');
UPDATE bot_schedules SET fired_event_id=NULL;
ALTER TABLE events DROP COLUMN schedule_id;
DROP TABLE memory_anniversaries, bot_surf_runs, schedule_config, proactive_group_config;
ALTER TABLE qq_group_activity DROP COLUMN next_open_after, DROP COLUMN proactive_optout;
DROP TABLE bot_schedules;
