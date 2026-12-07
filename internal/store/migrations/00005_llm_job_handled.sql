-- +goose Up
-- handled_at marks a final job whose result handler has finished (or given
-- up); handler_lease_until keeps a redelivered result from running the
-- handler while another consumer still runs it. A result whose job is final
-- but not handled is handled again on redelivery (e.g. after a crash).
ALTER TABLE llm_job ADD COLUMN handled_at timestamptz;
ALTER TABLE llm_job ADD COLUMN handler_lease_until timestamptz;

-- Results of jobs that were final before this migration were dispatched
-- by the earlier consumer.
UPDATE llm_job SET handled_at = finished_at WHERE status IN ('DONE', 'FAILED');

-- +goose Down
ALTER TABLE llm_job DROP COLUMN handler_lease_until;
ALTER TABLE llm_job DROP COLUMN handled_at;
