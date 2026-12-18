-- +goose Up
CREATE TABLE media_asset (
    id                      uuid PRIMARY KEY,
    draft_id                uuid NOT NULL REFERENCES platform_draft (id) ON DELETE CASCADE,
    kind                    text NOT NULL CHECK (kind IN ('image', 'video', 'audio')),
    status                  text NOT NULL CHECK (status IN ('queued', 'generating', 'ready', 'failed')),
    source                  text NOT NULL CHECK (source IN ('ai', 'mcp', 'upload', 'mux')),
    provider                text NOT NULL DEFAULT '',
    model                   text NOT NULL DEFAULT '',
    mcp_server_id           text NOT NULL DEFAULT '',
    mcp_tool                text NOT NULL DEFAULT '',
    prompt                  text NOT NULL DEFAULT '',
    negative_prompt         text NOT NULL DEFAULT '',
    alt_text                text NOT NULL DEFAULT '',
    transcript              text NOT NULL DEFAULT '',
    aspect_ratio            text NOT NULL DEFAULT '',
    voice_id                text NOT NULL DEFAULT '',
    audio_mode              text NOT NULL DEFAULT 'none' CHECK (audio_mode IN ('none', 'tts', 'sfx', 'music')),
    source_asset_id         uuid REFERENCES media_asset (id) ON DELETE SET NULL,
    attached_audio_asset_id uuid REFERENCES media_asset (id) ON DELETE SET NULL,
    mime_type               text NOT NULL DEFAULT '',
    size_bytes              bigint NOT NULL DEFAULT 0,
    width                   integer NOT NULL DEFAULT 0,
    height                  integer NOT NULL DEFAULT 0,
    duration_ms             bigint NOT NULL DEFAULT 0,
    storage_key             text NOT NULL DEFAULT '',
    sha256                  text NOT NULL DEFAULT '',
    selected                boolean NOT NULL DEFAULT false,
    sort_order              integer NOT NULL DEFAULT 0,
    error                   text NOT NULL DEFAULT '',
    cost_hint               text NOT NULL DEFAULT '',
    job_id                  text NOT NULL DEFAULT '',
    created_by              text NOT NULL DEFAULT '',
    created_at              timestamptz NOT NULL DEFAULT now(),
    updated_at              timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX media_asset_draft_order_idx ON media_asset (draft_id, sort_order, created_at, id);
CREATE INDEX media_asset_source_asset_idx ON media_asset (source_asset_id) WHERE source_asset_id IS NOT NULL;
CREATE INDEX media_asset_attached_audio_idx ON media_asset (attached_audio_asset_id) WHERE attached_audio_asset_id IS NOT NULL;
CREATE INDEX media_asset_status_created_idx ON media_asset (status, created_at);

-- +goose Down
DROP INDEX media_asset_status_created_idx;
DROP INDEX media_asset_attached_audio_idx;
DROP INDEX media_asset_source_asset_idx;
DROP INDEX media_asset_draft_order_idx;
DROP TABLE media_asset;
