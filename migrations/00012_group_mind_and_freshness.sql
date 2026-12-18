-- +goose Up
ALTER TABLE group_rhythm_config
 ADD COLUMN judge_mode text NOT NULL DEFAULT 'llm_mind' CHECK (judge_mode IN ('llm_mind','heuristic')),
 ADD COLUMN adaptive_debounce_max_sec int NOT NULL DEFAULT 8 CHECK (adaptive_debounce_max_sec BETWEEN 1 AND 60);
ALTER TABLE qq_group_activity
 ADD COLUMN watch_note text NOT NULL DEFAULT '',
 ADD COLUMN watch_note_updated_at timestamptz,
 ADD COLUMN ignored_streak int NOT NULL DEFAULT 0,
 ADD COLUMN last_proactive_reply_at timestamptz;
ALTER TABLE events
 ADD COLUMN qq_participation_action text NOT NULL DEFAULT '',
 ADD COLUMN qq_participation_angle text NOT NULL DEFAULT '',
 ADD COLUMN qq_participation_thought text NOT NULL DEFAULT '',
 ADD COLUMN open_memory_id bigint REFERENCES user_memories(id) ON DELETE SET NULL;
CREATE TABLE proactive_memory_mentions (
 thread_id uuid REFERENCES threads(id) ON DELETE CASCADE,
 topic_key text NOT NULL,
 mentioned_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(thread_id,topic_key)
);

-- +goose Down
DROP TABLE proactive_memory_mentions;
ALTER TABLE events DROP COLUMN open_memory_id, DROP COLUMN qq_participation_thought, DROP COLUMN qq_participation_angle, DROP COLUMN qq_participation_action;
ALTER TABLE qq_group_activity DROP COLUMN last_proactive_reply_at, DROP COLUMN ignored_streak, DROP COLUMN watch_note_updated_at, DROP COLUMN watch_note;
ALTER TABLE group_rhythm_config DROP COLUMN adaptive_debounce_max_sec, DROP COLUMN judge_mode;
