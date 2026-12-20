-- +goose Up
CREATE TABLE community_voucher (
    id               uuid PRIMARY KEY,
    slug             text NOT NULL UNIQUE,
    title            text NOT NULL,
    description      text NOT NULL DEFAULT '',
    code_mode        text NOT NULL DEFAULT 'shared' CHECK (code_mode IN ('shared', 'unique_pool')),
    shared_code      text NOT NULL DEFAULT '',
    code_pool        jsonb NOT NULL DEFAULT '[]'::jsonb,
    discount_label   text NOT NULL DEFAULT '',
    redeem_url       text NOT NULL DEFAULT '',
    max_claims       integer NOT NULL DEFAULT 0,
    claimed_count    integer NOT NULL DEFAULT 0,
    per_user_limit   integer NOT NULL DEFAULT 1,
    cooldown_seconds integer NOT NULL DEFAULT 0,
    starts_at        timestamptz,
    ends_at          timestamptz,
    active           boolean NOT NULL DEFAULT true,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE community_voucher_claim (
    id               uuid PRIMARY KEY,
    voucher_id       uuid NOT NULL REFERENCES community_voucher (id) ON DELETE CASCADE,
    voucher_slug     text NOT NULL,
    platform         text NOT NULL,
    external_user_id text NOT NULL,
    username         text NOT NULL DEFAULT '',
    code_issued      text NOT NULL,
    dm_sent          boolean NOT NULL DEFAULT false,
    dm_fallback      boolean NOT NULL DEFAULT false,
    created_at       timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX community_voucher_claim_user_idx ON community_voucher_claim (voucher_id, external_user_id, created_at DESC);
CREATE INDEX community_voucher_claim_created_idx ON community_voucher_claim (created_at DESC);

CREATE TABLE community_faq (
    id           uuid PRIMARY KEY,
    slug         text NOT NULL UNIQUE,
    topic        text NOT NULL DEFAULT 'general',
    question     text NOT NULL,
    answer       text NOT NULL,
    keywords     jsonb NOT NULL DEFAULT '[]'::jsonb,
    action_label text NOT NULL DEFAULT '',
    action_url   text NOT NULL DEFAULT '',
    priority     integer NOT NULL DEFAULT 0,
    active       boolean NOT NULL DEFAULT true,
    hit_count    integer NOT NULL DEFAULT 0,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX community_faq_active_topic_priority_idx ON community_faq (active, topic, priority DESC);

CREATE TABLE community_interaction_log (
    id               uuid PRIMARY KEY,
    platform         text NOT NULL,
    kind             text NOT NULL,
    action           text NOT NULL,
    external_user_id text NOT NULL DEFAULT '',
    username         text NOT NULL DEFAULT '',
    channel_id       text NOT NULL DEFAULT '',
    ref_id           text NOT NULL DEFAULT '',
    outcome          text NOT NULL,
    detail           text NOT NULL DEFAULT '',
    latency_ms       integer NOT NULL DEFAULT 0,
    created_at       timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX community_interaction_log_created_idx ON community_interaction_log (created_at DESC);
CREATE INDEX community_interaction_log_platform_kind_idx ON community_interaction_log (platform, kind, created_at DESC);

ALTER TABLE platform_draft ADD COLUMN IF NOT EXISTS options jsonb;

-- +goose Down
ALTER TABLE platform_draft DROP COLUMN IF EXISTS options;

DROP INDEX IF EXISTS community_interaction_log_platform_kind_idx;
DROP INDEX IF EXISTS community_interaction_log_created_idx;
DROP TABLE IF EXISTS community_interaction_log;

DROP INDEX IF EXISTS community_faq_active_topic_priority_idx;
DROP TABLE IF EXISTS community_faq;

DROP INDEX IF EXISTS community_voucher_claim_created_idx;
DROP INDEX IF EXISTS community_voucher_claim_user_idx;
DROP TABLE IF EXISTS community_voucher_claim;

DROP TABLE IF EXISTS community_voucher;
