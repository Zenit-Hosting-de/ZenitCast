-- +goose Up
-- Connector state of the latest publishing attempt (e.g. the createdAt of
-- a Bluesky record that may exist although the attempt failed), so that a
-- retry on another instance or after a restart can find an earlier post.
ALTER TABLE publication ADD COLUMN attempt_state jsonb;

-- +goose Down
ALTER TABLE publication DROP COLUMN attempt_state;
