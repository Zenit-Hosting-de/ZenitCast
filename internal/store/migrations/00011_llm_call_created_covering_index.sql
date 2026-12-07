-- +goose Up
-- The LLM stats aggregate the calls of the last days per adapter. Calls
-- carry the full prompt and response, so reading them from the heap means
-- reading most of the table; the planner chose a sequential scan. The
-- columns the stats need are included so an index-only scan suffices. id
-- is the tie-breaker of the call list order.
DROP INDEX llm_call_created_idx;
CREATE INDEX llm_call_created_idx ON llm_call (created_at DESC, id DESC) INCLUDE (adapter, status, duration_ms);

-- +goose Down
DROP INDEX llm_call_created_idx;
CREATE INDEX llm_call_created_idx ON llm_call (created_at DESC);
