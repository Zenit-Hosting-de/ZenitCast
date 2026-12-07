-- +goose Up
-- Dashboard counts of open and failed schedule entries (200k entries:
-- sequential scan per count otherwise).
CREATE INDEX schedule_entry_status_idx ON schedule_entry (status);
-- Items of a source, newest first (GET /api/sources/{id}/items): read in
-- list order and stop at the limit instead of sorting all items.
CREATE INDEX source_item_source_published_idx ON source_item (source_id, (COALESCE(published_at, created_at)) DESC, id);
-- Idea list without status filter, newest first (idea_status_idx only
-- serves the list of one status).
CREATE INDEX idea_created_idx ON idea (created_at DESC, id);

-- +goose Down
DROP INDEX idea_created_idx;
DROP INDEX source_item_source_published_idx;
DROP INDEX schedule_entry_status_idx;
