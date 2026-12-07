-- +goose Up
-- One analytics row per campaign, utm_source and period. Concurrent
-- collectors could store a period twice before; keep one row of each group
-- (the one with the most clicks, then the lowest id) and drop the rest.
DELETE FROM analytics_snapshot a
USING (
    SELECT id, row_number() OVER (
        PARTITION BY campaign_id, utm_source, period_start
        ORDER BY clicks DESC NULLS LAST, id
    ) AS n
    FROM analytics_snapshot
) d
WHERE a.id = d.id AND d.n > 1;

CREATE UNIQUE INDEX analytics_snapshot_period_key
    ON analytics_snapshot (campaign_id, utm_source, period_start);

-- +goose Down
DROP INDEX analytics_snapshot_period_key;
