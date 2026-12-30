-- +goose Up
CREATE INDEX IF NOT EXISTS publication_published_platform_idx
    ON publication (platform, published_at DESC, id)
    WHERE status = 'PUBLISHED' AND published_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS publication_created_status_idx
    ON publication (created_at DESC, status);

CREATE INDEX IF NOT EXISTS media_asset_draft_ready_sel_idx
    ON media_asset (draft_id, sort_order, created_at, id)
    WHERE status = 'ready' AND selected = true;

CREATE INDEX IF NOT EXISTS autopilot_run_completed_post_idx
    ON autopilot_run (post_id, started_at DESC)
    WHERE post_id IS NOT NULL AND status = 'completed';

-- +goose Down
DROP INDEX IF EXISTS autopilot_run_completed_post_idx;
DROP INDEX IF EXISTS media_asset_draft_ready_sel_idx;
DROP INDEX IF EXISTS publication_created_status_idx;
DROP INDEX IF EXISTS publication_published_platform_idx;
