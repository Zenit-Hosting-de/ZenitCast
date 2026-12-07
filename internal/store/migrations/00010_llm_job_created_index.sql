-- +goose Up
-- The LLM job list orders by (created_at DESC, id DESC) with a LIMIT;
-- unfiltered it sorted the whole table. Retention deletes by created_at.
CREATE INDEX llm_job_created_idx ON llm_job (created_at DESC, id DESC);

-- +goose Down
DROP INDEX llm_job_created_idx;
