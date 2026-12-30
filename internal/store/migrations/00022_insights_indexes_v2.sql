-- +goose Up
CREATE INDEX IF NOT EXISTS publication_published_at_idx
    ON publication (published_at DESC, id)
    WHERE status = 'PUBLISHED' AND published_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS media_asset_created_idx
    ON media_asset (created_at DESC);

CREATE INDEX IF NOT EXISTS autopilot_run_completed_post_id_idx
    ON autopilot_run (post_id, started_at DESC, id DESC)
    WHERE post_id IS NOT NULL AND status = 'completed';

-- +goose Down
DROP INDEX IF EXISTS autopilot_run_completed_post_id_idx;
DROP INDEX IF EXISTS media_asset_created_idx;
DROP INDEX IF EXISTS publication_published_at_idx;
