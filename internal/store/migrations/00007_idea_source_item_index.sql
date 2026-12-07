-- +goose Up
-- Deleting a source cascades to its items, and ON DELETE SET NULL then
-- looks up the ideas of every item; the ideas job handler also lists the
-- ideas of one item.
CREATE INDEX idea_source_item_idx ON idea (source_item_id);

-- +goose Down
DROP INDEX idea_source_item_idx;
