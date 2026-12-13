-- +goose Up
-- Normalized content hash on source_item for reliable deduplication across
-- primary JSON-v1 context feeds and RSS-2.0 fallbacks even when GUIDs or URLs
-- differ.
ALTER TABLE source_item ADD COLUMN content_hash text NOT NULL DEFAULT '';
CREATE INDEX source_item_source_content_hash_idx ON source_item (source_id, content_hash)
    WHERE content_hash <> '';

-- Per-source feed sync health metrics (primary/fallback status, failure streak,
-- deduplication counters and latest sync duration).
CREATE TABLE source_sync_health (
    source_id            uuid PRIMARY KEY REFERENCES source (id) ON DELETE CASCADE,
    status               text NOT NULL DEFAULT 'idle' CHECK (status IN ('healthy', 'degraded', 'error', 'idle')),
    using_fallback       boolean NOT NULL DEFAULT false,
    consecutive_failures integer NOT NULL DEFAULT 0,
    total_syncs          integer NOT NULL DEFAULT 0,
    total_errors         integer NOT NULL DEFAULT 0,
    total_fallback_syncs integer NOT NULL DEFAULT 0,
    total_deduplicated   integer NOT NULL DEFAULT 0,
    last_success_at      timestamptz,
    last_fallback_at     timestamptz,
    last_duration_ms     bigint,
    primary_error        text NOT NULL DEFAULT '',
    updated_at           timestamptz NOT NULL DEFAULT now()
);

-- Automatic campaign suggestions derived from newly imported feed items.
-- Idempotency per item is enforced via UNIQUE (source_item_id).
CREATE TABLE campaign_suggestion (
    id             uuid PRIMARY KEY,
    source_id      uuid NOT NULL REFERENCES source (id) ON DELETE CASCADE,
    source_item_id uuid NOT NULL UNIQUE REFERENCES source_item (id) ON DELETE CASCADE,
    template_id    text NOT NULL,
    template_name  text NOT NULL,
    suggested_name text NOT NULL,
    suggested_slug text NOT NULL,
    description    text NOT NULL DEFAULT '',
    reason         text NOT NULL DEFAULT '',
    tags           text[] NOT NULL DEFAULT '{}',
    status         text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'ACCEPTED', 'DISMISSED')),
    campaign_id    uuid REFERENCES campaign (id) ON DELETE SET NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    resolved_at    timestamptz
);
CREATE INDEX campaign_suggestion_status_idx ON campaign_suggestion (status, created_at DESC, id);
CREATE INDEX campaign_suggestion_source_idx ON campaign_suggestion (source_id);
CREATE INDEX campaign_suggestion_campaign_idx ON campaign_suggestion (campaign_id)
    WHERE campaign_id IS NOT NULL;

-- +goose Down
DROP TABLE campaign_suggestion;
DROP TABLE source_sync_health;
DROP INDEX source_item_source_content_hash_idx;
ALTER TABLE source_item DROP COLUMN content_hash;
