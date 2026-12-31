-- +goose Up
DROP INDEX IF EXISTS autopilot_run_daily_sched_uniq;
CREATE UNIQUE INDEX autopilot_run_daily_sched_running_uniq ON autopilot_run (run_date)
    WHERE trigger = 'schedule' AND status = 'running';

-- +goose Down
DROP INDEX IF EXISTS autopilot_run_daily_sched_running_uniq;
CREATE UNIQUE INDEX autopilot_run_daily_sched_uniq ON autopilot_run (run_date)
    WHERE trigger = 'schedule' AND status IN ('running', 'completed');
