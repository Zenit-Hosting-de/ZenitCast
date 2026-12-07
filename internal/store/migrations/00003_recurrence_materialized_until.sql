-- +goose Up
-- The latest occurrence the rolling generator has created for a
-- recurrence. Entries can be moved by hand, so max(planned_at) of the
-- entries is not a reliable cursor.
ALTER TABLE recurrence ADD COLUMN materialized_until timestamptz;

UPDATE recurrence r SET materialized_until = (
    SELECT max(e.planned_at) FROM schedule_entry e WHERE e.recurrence_id = r.id
);

-- +goose Down
ALTER TABLE recurrence DROP COLUMN materialized_until;
