-- +goose Up
-- Background knowledge of context feed sources: each successful poll
-- replaces the snapshot of its source.
CREATE TABLE source_context (
    source_id  uuid PRIMARY KEY REFERENCES source (id) ON DELETE CASCADE,
    entries    jsonb NOT NULL DEFAULT '[]',
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE source_context;
