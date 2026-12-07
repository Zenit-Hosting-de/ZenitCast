-- +goose Up
-- The review list orders by (updated_at DESC, id) with a LIMIT. Without a
-- matching index the unfiltered list sorts every draft; with one status
-- the old (status, updated_at DESC) index lacked the id tie-breaker.
CREATE INDEX platform_draft_updated_idx ON platform_draft (updated_at DESC, id);
DROP INDEX platform_draft_status_idx;
CREATE INDEX platform_draft_status_idx ON platform_draft (status, updated_at DESC, id);

-- +goose Down
DROP INDEX platform_draft_status_idx;
CREATE INDEX platform_draft_status_idx ON platform_draft (status, updated_at DESC);
DROP INDEX platform_draft_updated_idx;
