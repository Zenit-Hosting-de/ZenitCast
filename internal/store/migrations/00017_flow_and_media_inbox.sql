-- +goose Up
CREATE TABLE flow_prompt (
    id                     uuid PRIMARY KEY,
    source_id              uuid REFERENCES source (id) ON DELETE SET NULL,
    source_item_id         uuid REFERENCES source_item (id) ON DELETE SET NULL,
    context_entry_id       text NOT NULL DEFAULT '',
    campaign_id            uuid REFERENCES campaign (id) ON DELETE SET NULL,
    title                  text NOT NULL,
    target_platform        text NOT NULL,
    aspect_ratio           text NOT NULL,
    duration_sec           integer NOT NULL DEFAULT 8,
    scene                  text NOT NULL DEFAULT '',
    camera_movement        text NOT NULL DEFAULT '',
    lighting               text NOT NULL DEFAULT '',
    style                  text NOT NULL DEFAULT '',
    audio_cue              text NOT NULL DEFAULT '',
    negative_prompt        text NOT NULL DEFAULT '',
    full_prompt            text NOT NULL,
    voiceover_script       text NOT NULL DEFAULT '',
    suggested_hashtags     text[] NOT NULL DEFAULT '{}',
    source_context_summary text NOT NULL DEFAULT '',
    metadata               jsonb,
    created_by             text NOT NULL DEFAULT '',
    created_at             timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX flow_prompt_created_idx ON flow_prompt (created_at DESC, id);
CREATE INDEX flow_prompt_source_idx ON flow_prompt (source_id) WHERE source_id IS NOT NULL;
CREATE INDEX flow_prompt_source_item_idx ON flow_prompt (source_item_id) WHERE source_item_id IS NOT NULL;
CREATE INDEX flow_prompt_campaign_idx ON flow_prompt (campaign_id) WHERE campaign_id IS NOT NULL;

CREATE TABLE media_inbox_item (
    id             uuid PRIMARY KEY,
    filename       text NOT NULL,
    original_name  text NOT NULL DEFAULT '',
    mime_type      text NOT NULL,
    media_kind     text NOT NULL CHECK (media_kind IN ('video', 'image')),
    size_bytes     bigint NOT NULL CHECK (size_bytes > 0),
    sha256_hash    text NOT NULL UNIQUE,
    storage_path   text NOT NULL,
    voiceover_path text NOT NULL DEFAULT '',
    width          integer NOT NULL DEFAULT 0,
    height         integer NOT NULL DEFAULT 0,
    duration_sec   double precision NOT NULL DEFAULT 0,
    aspect_ratio   text NOT NULL DEFAULT '',
    source         text NOT NULL CHECK (source IN ('upload', 'watch_folder')),
    status         text NOT NULL CHECK (status IN ('PENDING', 'PROCESSING', 'READY', 'ASSIGNED', 'QUEUED', 'FAILED')),
    status_message text NOT NULL DEFAULT '',
    draft_id       uuid REFERENCES platform_draft (id) ON DELETE SET NULL,
    campaign_id    uuid REFERENCES campaign (id) ON DELETE SET NULL,
    flow_prompt_id uuid REFERENCES flow_prompt (id) ON DELETE SET NULL,
    options        jsonb NOT NULL DEFAULT '{}',
    triggers       jsonb NOT NULL DEFAULT '{}',
    created_by     text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX media_inbox_created_idx ON media_inbox_item (created_at DESC, id);
CREATE INDEX media_inbox_status_idx ON media_inbox_item (status, created_at DESC, id);
CREATE INDEX media_inbox_draft_idx ON media_inbox_item (draft_id) WHERE draft_id IS NOT NULL;
CREATE INDEX media_inbox_campaign_idx ON media_inbox_item (campaign_id) WHERE campaign_id IS NOT NULL;
CREATE INDEX media_inbox_flow_prompt_idx ON media_inbox_item (flow_prompt_id) WHERE flow_prompt_id IS NOT NULL;

-- +goose Down
DROP TABLE media_inbox_item;
DROP TABLE flow_prompt;
