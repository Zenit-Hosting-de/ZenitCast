-- +goose Up
-- Deleting a platform account runs ON DELETE SET NULL on platform_draft and
-- the RESTRICT check on publication once per account; without an index
-- each run is a sequential scan. Drafts without an account are not
-- indexed, as no delete ever looks them up.
CREATE INDEX platform_draft_account_idx ON platform_draft (account_id) WHERE account_id IS NOT NULL;
CREATE INDEX publication_account_idx ON publication (account_id);
-- Ideas of one campaign, newest first (GET /api/ideas?campaignId=...):
-- matches ListIdeas' ORDER BY created_at DESC, id and also serves the
-- ON DELETE SET NULL of a deleted campaign.
CREATE INDEX idea_campaign_idx ON idea (campaign_id, created_at DESC, id);
-- Recent publications on the overview: matches RecentPublications'
-- ORDER BY COALESCE(published_at, created_at) DESC, id, so the query stops
-- at the limit instead of sorting every publication.
CREATE INDEX publication_recent_idx ON publication ((COALESCE(published_at, created_at)) DESC, id);

-- +goose Down
DROP INDEX publication_recent_idx;
DROP INDEX idea_campaign_idx;
DROP INDEX publication_account_idx;
DROP INDEX platform_draft_account_idx;
