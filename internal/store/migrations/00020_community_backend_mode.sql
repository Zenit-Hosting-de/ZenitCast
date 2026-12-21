-- +goose Up
ALTER TABLE community_voucher DROP CONSTRAINT IF EXISTS community_voucher_code_mode_check;
ALTER TABLE community_voucher ADD CONSTRAINT community_voucher_code_mode_check
    CHECK (code_mode IN ('shared', 'unique_pool', 'external'));
ALTER TABLE community_voucher ADD COLUMN IF NOT EXISTS external_source text NOT NULL DEFAULT '';
ALTER TABLE community_voucher ADD COLUMN IF NOT EXISTS product_focus text NOT NULL DEFAULT '';
ALTER TABLE community_voucher ADD COLUMN IF NOT EXISTS key_points jsonb NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE community_voucher ADD COLUMN IF NOT EXISTS utm_campaign text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE community_voucher DROP COLUMN IF EXISTS utm_campaign;
ALTER TABLE community_voucher DROP COLUMN IF EXISTS key_points;
ALTER TABLE community_voucher DROP COLUMN IF EXISTS product_focus;
ALTER TABLE community_voucher DROP COLUMN IF EXISTS external_source;
UPDATE community_voucher SET code_mode = 'shared' WHERE code_mode = 'external';
ALTER TABLE community_voucher DROP CONSTRAINT IF EXISTS community_voucher_code_mode_check;
ALTER TABLE community_voucher ADD CONSTRAINT community_voucher_code_mode_check
    CHECK (code_mode IN ('shared', 'unique_pool'));
