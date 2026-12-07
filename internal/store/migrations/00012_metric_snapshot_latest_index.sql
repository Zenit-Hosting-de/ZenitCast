-- +goose Up
-- The latest snapshot of a publication is picked with ORDER BY
-- fetched_at DESC, id LIMIT 1 (campaign report: once per publication).
-- Without id in the index every lookup ran an incremental sort.
DROP INDEX metric_snapshot_pub_idx;
CREATE INDEX metric_snapshot_pub_idx ON metric_snapshot (publication_id, fetched_at DESC, id);

-- +goose Down
DROP INDEX metric_snapshot_pub_idx;
CREATE INDEX metric_snapshot_pub_idx ON metric_snapshot (publication_id, fetched_at DESC);
