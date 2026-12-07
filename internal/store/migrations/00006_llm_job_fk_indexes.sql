-- +goose Up
-- LLM job retention deletes old jobs in bulk; ON DELETE SET NULL then
-- looks up the referencing ideas and drafts of every deleted job.
CREATE INDEX idea_llm_job_idx ON idea (llm_job_id);
CREATE INDEX platform_draft_llm_job_idx ON platform_draft (llm_job_id);

-- +goose Down
DROP INDEX platform_draft_llm_job_idx;
DROP INDEX idea_llm_job_idx;
