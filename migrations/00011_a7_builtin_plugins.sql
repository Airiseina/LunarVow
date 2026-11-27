-- +goose Up
CREATE TABLE plugin_installations (
    plugin_id text NOT NULL,
    plugin_version text NOT NULL,
    enabled boolean NOT NULL DEFAULT false,
    generation bigint NOT NULL DEFAULT 1 CHECK (generation > 0),
    PRIMARY KEY (plugin_id, plugin_version)
);

CREATE TABLE plugin_state (
    plugin_id text NOT NULL,
    plugin_version text NOT NULL,
    scope text NOT NULL,
    key text NOT NULL,
    revision bigint NOT NULL CHECK (revision > 0),
    value jsonb NOT NULL CHECK (octet_length(value::text) <= 65536),
    PRIMARY KEY (plugin_id, plugin_version, scope, key),
    FOREIGN KEY (plugin_id, plugin_version) REFERENCES plugin_installations(plugin_id, plugin_version)
);

ALTER TABLE model_calls DROP CONSTRAINT model_calls_purpose_check;
ALTER TABLE model_calls ADD CONSTRAINT model_calls_purpose_check CHECK (purpose IN ('chat','probe','route','memory','vision','plugin'));

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM plugin_installations) OR EXISTS (SELECT 1 FROM model_calls WHERE purpose='plugin') THEN
    RAISE EXCEPTION 'cannot downgrade with plugin installations or plugin model calls';
  END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE model_calls DROP CONSTRAINT model_calls_purpose_check;
ALTER TABLE model_calls ADD CONSTRAINT model_calls_purpose_check CHECK (purpose IN ('chat','probe','route','memory','vision'));
DROP TABLE plugin_state;
DROP TABLE plugin_installations;
