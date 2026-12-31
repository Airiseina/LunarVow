-- +goose Up
CREATE TABLE bot_feed_claims (
 source_id uuid NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
 feed_key text NOT NULL,
 feed_id bigint NOT NULL REFERENCES bot_life_feeds(id) ON DELETE CASCADE,
 owner_kind text NOT NULL CHECK (owner_kind IN ('schedule','group_open','confirmed')),
 owner_id text NOT NULL,
 claimed_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(source_id,feed_key)
);
CREATE INDEX bot_feed_claim_owner ON bot_feed_claims(source_id,owner_kind,owner_id);
CREATE TABLE bot_recent_openings (
 source_id uuid NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
 dedup_key text NOT NULL,
 thread_id uuid NOT NULL,
 mentioned_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(source_id,dedup_key)
);

-- +goose StatementBegin
CREATE FUNCTION bot_feed_key(f bot_life_feeds) RETURNS text LANGUAGE sql IMMUTABLE AS $$
 SELECT coalesce('bvid:'||nullif(f.video_bvid,''),'aid:'||nullif(f.video_aid,''),
                 'url:'||nullif(f.canonical_url,''),'feed:'||f.id)
$$;
-- +goose StatementEnd

INSERT INTO bot_feed_claims
 SELECT f.source_id,bot_feed_key(f),f.id,'confirmed',d.id::text,d.delivered_at
 FROM bot_feed_deliveries d JOIN bot_life_feeds f ON f.id=d.feed_id AND f.source_id=d.source_id
 ON CONFLICT DO NOTHING;
INSERT INTO bot_feed_claims
 SELECT f.source_id,bot_feed_key(f),f.id,CASE WHEN b.state='fired' THEN 'confirmed' ELSE 'schedule' END,b.id::text,b.created_at
 FROM bot_schedules b JOIN bot_life_feeds f ON f.id=b.feed_id AND f.source_id=b.source_id
 WHERE b.feed_id IS NOT NULL AND b.state IN ('pending','firing','fired')
 ORDER BY (b.state='fired') DESC,b.id ON CONFLICT DO NOTHING;

-- All channels confirm through this ledger, including late receipts.
-- +goose StatementBegin
CREATE FUNCTION confirm_feed_claim() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 INSERT INTO bot_feed_claims(source_id,feed_key,feed_id,owner_kind,owner_id)
 SELECT f.source_id,bot_feed_key(f),f.id,'confirmed',NEW.id::text FROM bot_life_feeds f
 WHERE f.id=NEW.feed_id AND f.source_id=NEW.source_id
 ON CONFLICT(source_id,feed_key) DO UPDATE SET owner_kind='confirmed',owner_id=excluded.owner_id,feed_id=excluded.feed_id;
 RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER confirm_feed_claim AFTER INSERT ON bot_feed_deliveries FOR EACH ROW EXECUTE FUNCTION confirm_feed_claim();

-- FinishTurn updates the turn before enqueueing. Only decide silence at commit.
-- +goose StatementBegin
CREATE FUNCTION release_silent_opening() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 DELETE FROM bot_feed_claims c USING events e
 WHERE e.id=NEW.input_event_id AND e.open_feed_id=c.feed_id AND e.source_id=c.source_id
 AND c.owner_kind='group_open' AND c.owner_id=e.id::text
 AND NOT EXISTS(SELECT FROM actions a WHERE a.turn_id=NEW.id);
 RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE CONSTRAINT TRIGGER release_silent_opening AFTER UPDATE OF status ON turns
 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.status IN ('completed','expired','failed'))
 EXECUTE FUNCTION release_silent_opening();

-- +goose StatementBegin
CREATE FUNCTION release_closed_schedule() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 DELETE FROM bot_feed_claims c WHERE c.source_id=NEW.source_id AND c.owner_kind='schedule'
 AND c.owner_id=NEW.id::text AND NOT EXISTS(
 SELECT FROM actions a JOIN outbox o ON o.action_id=a.id WHERE a.event_id=NEW.fired_event_id
 AND o.status IN ('sending','unknown','needs_attention','confirmed'));
 RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER release_closed_schedule AFTER UPDATE OF state ON bot_schedules
 FOR EACH ROW WHEN (NEW.feed_id IS NOT NULL AND NEW.state IN ('failed','expired','cancelled','skipped'))
 EXECUTE FUNCTION release_closed_schedule();

-- Existing memory_scope_changed increments generation for each affected scope.
UPDATE user_memories SET active=false,external_allowed=false,valid_to=now(),revision=nextval('memory_version_seq')
 WHERE subject='bot_self' AND admin_curated=false AND active AND fact_key LIKE '形象与空间:%';
UPDATE bot_mood_state SET reason='' WHERE reason IN ('刚发了条空间说说','刚换了新状态');

-- +goose Down
DROP TRIGGER confirm_feed_claim ON bot_feed_deliveries;
DROP FUNCTION confirm_feed_claim();
DROP TRIGGER release_closed_schedule ON bot_schedules;
DROP FUNCTION release_closed_schedule();
DROP TRIGGER release_silent_opening ON turns;
DROP FUNCTION release_silent_opening();
DROP FUNCTION bot_feed_key(bot_life_feeds);
DROP TABLE bot_recent_openings;
DROP TABLE bot_feed_claims;
