-- +goose Up
CREATE TABLE autopilot_run (
    id                  uuid PRIMARY KEY,
    run_date            text NOT NULL CHECK (run_date ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}$'),
    trigger             text NOT NULL CHECK (trigger IN ('schedule', 'manual')),
    status              text NOT NULL CHECK (status IN ('running', 'completed', 'skipped', 'failed')),
    idea_id             uuid REFERENCES idea (id) ON DELETE SET NULL,
    post_id             uuid REFERENCES post (id) ON DELETE SET NULL,
    draft_ids           uuid[] NOT NULL DEFAULT '{}',
    media_asset_ids     uuid[] NOT NULL DEFAULT '{}',
    selected_media_kind text NOT NULL DEFAULT '',
    summary             text NOT NULL DEFAULT '',
    error               text NOT NULL DEFAULT '',
    triggered_by        text NOT NULL DEFAULT '',
    started_at          timestamptz NOT NULL DEFAULT now(),
    finished_at         timestamptz
);

CREATE INDEX autopilot_run_idea_idx ON autopilot_run (idea_id) WHERE idea_id IS NOT NULL;
CREATE INDEX autopilot_run_post_idx ON autopilot_run (post_id) WHERE post_id IS NOT NULL;
CREATE INDEX autopilot_run_date_started_idx ON autopilot_run (run_date DESC, started_at DESC);
CREATE UNIQUE INDEX autopilot_run_daily_sched_uniq ON autopilot_run (run_date)
    WHERE trigger = 'schedule' AND status IN ('running', 'completed');

-- +goose Down
DROP INDEX autopilot_run_daily_sched_uniq;
DROP INDEX autopilot_run_date_started_idx;
DROP INDEX autopilot_run_post_idx;
DROP INDEX autopilot_run_idea_idx;
DROP TABLE autopilot_run;
