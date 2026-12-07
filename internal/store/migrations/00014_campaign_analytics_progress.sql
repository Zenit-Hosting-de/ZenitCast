-- +goose Up
-- End of the last analytics period collected for a campaign (exclusive).
-- Persisted so that periods missed while ZenitCast was not running are
-- caught up after a restart instead of only the latest period.
ALTER TABLE campaign ADD COLUMN analytics_collected_until timestamptz;

-- +goose Down
ALTER TABLE campaign DROP COLUMN analytics_collected_until;
