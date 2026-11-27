-- +goose Up
CREATE TABLE qq_media_scopes (
    thread_id uuid PRIMARY KEY REFERENCES threads(id),
    collect boolean NOT NULL DEFAULT false,
    send boolean NOT NULL DEFAULT false
);
CREATE TABLE qq_media_blobs (
    sha256 text PRIMARY KEY,
    body bytea NOT NULL CHECK (octet_length(body) BETWEEN 1 AND 5242880)
);
CREATE TABLE qq_media_items (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source_id uuid NOT NULL REFERENCES sources(id),
    thread_id uuid REFERENCES threads(id),
    asset_key text NOT NULL,
    blob_sha text REFERENCES qq_media_blobs(sha256),
    face_id text,
    tag text NOT NULL DEFAULT '' CHECK (tag IN ('','庆祝','安慰','无语')),
    state text NOT NULL CHECK (state IN ('pending','ready','revoked')),
    revision bigint NOT NULL DEFAULT 1,
    vision_state text NOT NULL DEFAULT '' CHECK (vision_state IN ('','queued','running','done','failed')),
    vision_until timestamptz,
    vision_suggestion text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (state='revoked' OR ((blob_sha IS NULL)<>(face_id IS NULL))),
    UNIQUE NULLS NOT DISTINCT(source_id,thread_id,asset_key)
);
CREATE TABLE qq_media_origins (
    media_id bigint NOT NULL REFERENCES qq_media_items(id),
    event_id uuid NOT NULL REFERENCES events(id),
    collected_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY(media_id,event_id)
);
ALTER TABLE actions ADD COLUMN qq_media_id bigint REFERENCES qq_media_items(id);
ALTER TABLE actions ADD COLUMN qq_media_revision bigint;
CREATE INDEX qq_media_actions ON actions(source_id,created_at,thread_id,qq_media_id) WHERE qq_media_id IS NOT NULL;
ALTER TABLE model_calls DROP CONSTRAINT model_calls_purpose_check;
ALTER TABLE model_calls ADD CONSTRAINT model_calls_purpose_check CHECK(purpose IN ('chat','probe','route','memory','vision'));

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM model_calls WHERE purpose='vision') THEN
    RAISE EXCEPTION 'cannot downgrade with vision history';
  END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE model_calls DROP CONSTRAINT model_calls_purpose_check;
ALTER TABLE model_calls ADD CONSTRAINT model_calls_purpose_check CHECK(purpose IN ('chat','probe','route','memory'));
DROP INDEX qq_media_actions;
ALTER TABLE actions DROP COLUMN qq_media_revision,DROP COLUMN qq_media_id;
DROP TABLE qq_media_origins;
DROP TABLE qq_media_items;
DROP TABLE qq_media_blobs;
DROP TABLE qq_media_scopes;
