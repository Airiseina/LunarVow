-- +goose Up
CREATE TABLE plugin_registries (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL,
    index_url text NOT NULL UNIQUE,
    download_proxy text DEFAULT ''::text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    last_synced_at timestamp with time zone,
    last_error text DEFAULT ''::text NOT NULL,
    cached_index jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);
ALTER TABLE external_plugins
    ADD COLUMN install_source text DEFAULT 'manual'::text NOT NULL,
    ADD COLUMN registry_id bigint REFERENCES plugin_registries(id) ON DELETE SET NULL,
    ADD COLUMN managed_by_runner boolean DEFAULT false NOT NULL,
    ADD COLUMN installed_runtime text DEFAULT ''::text NOT NULL;
INSERT INTO plugin_registries(name,index_url,enabled)
VALUES ('LunarVow Official Plugins','https://raw.githubusercontent.com/Airiseina/local-plugins/main/plugins.json',true)
ON CONFLICT (index_url) DO NOTHING;

-- +goose Down
ALTER TABLE external_plugins
    DROP COLUMN IF EXISTS installed_runtime,
    DROP COLUMN IF EXISTS managed_by_runner,
    DROP COLUMN IF EXISTS registry_id,
    DROP COLUMN IF EXISTS install_source;
DROP TABLE IF EXISTS plugin_registries;
