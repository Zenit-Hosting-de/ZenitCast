-- +goose Up
-- Redacted, shortened message of the last failed health probe of an
-- adapter, shown on the LLM page so that admins see why it is not UP.
ALTER TABLE llm_adapter_state ADD COLUMN last_probe_message text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE llm_adapter_state DROP COLUMN last_probe_message;
