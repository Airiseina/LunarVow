-- +goose Up
CREATE TABLE bot_few_shot_samples (
  id bigserial PRIMARY KEY,
  source_id uuid NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
  scope_key text NOT NULL DEFAULT 'global',
  scenario text NOT NULL DEFAULT '',
  user_text text NOT NULL,
  bot_reply text NOT NULL,
  source_kind text NOT NULL DEFAULT 'manual' CHECK (source_kind IN ('seed', 'manual', 'harvested')),
  source_event_id uuid REFERENCES events(id) ON DELETE SET NULL,
  state text NOT NULL DEFAULT 'active' CHECK (state IN ('staged', 'active', 'disabled')),
  score integer NOT NULL DEFAULT 5 CHECK (score BETWEEN 1 AND 5),
  use_count integer NOT NULL DEFAULT 0,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (source_id, scope_key, user_text, bot_reply)
);
CREATE INDEX bot_few_shot_active_idx ON bot_few_shot_samples (source_id, state, scope_key, score DESC, id DESC);

CREATE TABLE bot_mood_state (
  source_id uuid PRIMARY KEY REFERENCES sources(id) ON DELETE CASCADE,
  label text NOT NULL DEFAULT '松弛带点吐槽欲',
  valence double precision NOT NULL DEFAULT 0.15 CHECK (valence BETWEEN -1.0 AND 1.0),
  energy double precision NOT NULL DEFAULT 0.55 CHECK (energy BETWEEN 0.0 AND 1.0),
  snark double precision NOT NULL DEFAULT 0.45 CHECK (snark BETWEEN 0.0 AND 1.0),
  reason text NOT NULL DEFAULT '',
  half_life_minutes integer NOT NULL DEFAULT 180 CHECK (half_life_minutes BETWEEN 30 AND 1440),
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE bot_expression_patterns (
  id bigserial PRIMARY KEY,
  source_id uuid NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
  scope_key text NOT NULL DEFAULT 'global',
  situation text NOT NULL,
  style_note text NOT NULL,
  example text NOT NULL DEFAULT '',
  support integer NOT NULL DEFAULT 1 CHECK (support >= 1),
  state text NOT NULL DEFAULT 'staged' CHECK (state IN ('staged', 'active', 'disabled')),
  last_seen_at timestamptz NOT NULL DEFAULT now(),
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (source_id, scope_key, situation)
);
CREATE INDEX bot_expression_active_idx ON bot_expression_patterns (source_id, state, scope_key, support DESC, last_seen_at DESC);

CREATE TABLE qq_group_jargon (
  id bigserial PRIMARY KEY,
  source_id uuid NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
  thread_id uuid REFERENCES threads(id) ON DELETE CASCADE,
  term text NOT NULL,
  meaning text NOT NULL,
  usage_hint text NOT NULL DEFAULT '',
  occurrences integer NOT NULL DEFAULT 1 CHECK (occurrences >= 1),
  state text NOT NULL DEFAULT 'staged' CHECK (state IN ('staged', 'active', 'disabled')),
  last_seen_at timestamptz NOT NULL DEFAULT now(),
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX qq_group_jargon_unique_idx ON qq_group_jargon (source_id, coalesce(thread_id, '00000000-0000-0000-0000-000000000000'::uuid), lower(term));
CREATE INDEX qq_group_jargon_active_idx ON qq_group_jargon (source_id, state, thread_id, occurrences DESC);

ALTER TABLE threads
  ADD COLUMN IF NOT EXISTS style_mined_order bigint NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS style_mine_lease_until timestamptz;

-- +goose Down
ALTER TABLE threads
  DROP COLUMN IF EXISTS style_mine_lease_until,
  DROP COLUMN IF EXISTS style_mined_order;
DROP TABLE IF EXISTS qq_group_jargon;
DROP TABLE IF EXISTS bot_expression_patterns;
DROP TABLE IF EXISTS bot_mood_state;
DROP TABLE IF EXISTS bot_few_shot_samples;
