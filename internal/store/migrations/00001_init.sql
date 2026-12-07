-- +goose Up
CREATE TABLE app_user (
    id            uuid PRIMARY KEY,
    username      text NOT NULL UNIQUE,
    display_name  text NOT NULL DEFAULT '',
    password_hash text NOT NULL,
    role          text NOT NULL CHECK (role IN ('ADMIN', 'EDITOR', 'REVIEWER')),
    active        boolean NOT NULL DEFAULT true,
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_login_at timestamptz
);

CREATE TABLE user_session (
    id         uuid PRIMARY KEY,
    user_id    uuid NOT NULL REFERENCES app_user (id) ON DELETE CASCADE,
    token_hash text NOT NULL UNIQUE,
    csrf_token text NOT NULL,
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    ip         text NOT NULL DEFAULT '',
    user_agent text NOT NULL DEFAULT ''
);
CREATE INDEX user_session_user_idx ON user_session (user_id);
CREATE INDEX user_session_expires_idx ON user_session (expires_at);

CREATE TABLE setup_state (
    id           integer PRIMARY KEY CHECK (id = 1),
    completed_at timestamptz,
    completed_by text NOT NULL DEFAULT ''
);
INSERT INTO setup_state (id) VALUES (1);

CREATE TABLE config_document (
    key        text PRIMARY KEY,
    version    integer NOT NULL CHECK (version > 0),
    data       jsonb NOT NULL,
    updated_by text NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE config_history (
    id         uuid PRIMARY KEY,
    key        text NOT NULL,
    version    integer NOT NULL,
    data       jsonb NOT NULL,
    changed_by text NOT NULL DEFAULT '',
    changed_at timestamptz NOT NULL DEFAULT now(),
    comment    text NOT NULL DEFAULT '',
    UNIQUE (key, version)
);

CREATE TABLE secret (
    id          uuid PRIMARY KEY,
    scope       text NOT NULL,
    name        text NOT NULL,
    value_enc   bytea NOT NULL,
    nonce       bytea NOT NULL,
    key_version integer NOT NULL DEFAULT 1,
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (scope, name)
);

CREATE TABLE audit_log (
    id          uuid PRIMARY KEY,
    actor       text NOT NULL,
    action      text NOT NULL,
    target_type text NOT NULL DEFAULT '',
    target_id   text NOT NULL DEFAULT '',
    details     jsonb,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_log_created_idx ON audit_log (created_at DESC);

CREATE TABLE campaign (
    id          uuid PRIMARY KEY,
    slug        text NOT NULL UNIQUE,
    name        text NOT NULL,
    description text NOT NULL DEFAULT '',
    starts_at   timestamptz,
    ends_at     timestamptz,
    active      boolean NOT NULL DEFAULT true
);

CREATE TABLE source (
    id                  uuid PRIMARY KEY,
    type                text NOT NULL,
    name                text NOT NULL,
    config              jsonb NOT NULL DEFAULT '{}',
    enabled             boolean NOT NULL DEFAULT true,
    poll_interval       interval NOT NULL DEFAULT '1 hour',
    auto_generate_ideas boolean NOT NULL DEFAULT false,
    auto_approve        boolean NOT NULL DEFAULT false,
    default_campaign_id uuid REFERENCES campaign (id) ON DELETE SET NULL,
    target_platforms    text[] NOT NULL DEFAULT '{}',
    cursor              jsonb,
    last_polled_at      timestamptz,
    last_error          text NOT NULL DEFAULT ''
);

CREATE TABLE source_item (
    id           uuid PRIMARY KEY,
    source_id    uuid NOT NULL REFERENCES source (id) ON DELETE CASCADE,
    external_id  text NOT NULL,
    title        text NOT NULL DEFAULT '',
    url          text NOT NULL DEFAULT '',
    summary      text NOT NULL DEFAULT '',
    content      text NOT NULL DEFAULT '',
    published_at timestamptz,
    fingerprint  text NOT NULL DEFAULT '',
    raw          jsonb,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (source_id, external_id)
);
CREATE INDEX source_item_fingerprint_idx ON source_item (fingerprint);

CREATE TABLE llm_job (
    id          uuid PRIMARY KEY,
    task        text NOT NULL,
    status      text NOT NULL CHECK (status IN ('QUEUED', 'RUNNING', 'DONE', 'FAILED')),
    strategy    text NOT NULL DEFAULT '',
    request     jsonb NOT NULL DEFAULT '{}',
    result      jsonb,
    correlation jsonb,
    created_at  timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);
CREATE INDEX llm_job_status_idx ON llm_job (status, created_at DESC);

CREATE TABLE llm_call (
    id             uuid PRIMARY KEY,
    job_id         uuid NOT NULL REFERENCES llm_job (id) ON DELETE CASCADE,
    task           text NOT NULL,
    adapter        text NOT NULL,
    model          text NOT NULL DEFAULT '',
    attempt        integer NOT NULL DEFAULT 1,
    is_correction  boolean NOT NULL DEFAULT false,
    prompt         text NOT NULL DEFAULT '',
    response_raw   text NOT NULL DEFAULT '',
    response_json  jsonb,
    stderr_excerpt text NOT NULL DEFAULT '',
    status         text NOT NULL CHECK (status IN ('SUCCESS', 'INVALID_JSON', 'TIMEOUT', 'LIMIT', 'AUTH', 'ERROR')),
    error          text NOT NULL DEFAULT '',
    duration_ms    bigint NOT NULL DEFAULT 0,
    created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX llm_call_job_idx ON llm_call (job_id);
CREATE INDEX llm_call_adapter_created_idx ON llm_call (adapter, created_at DESC);
CREATE INDEX llm_call_created_idx ON llm_call (created_at DESC);

CREATE TABLE llm_adapter_state (
    adapter              text PRIMARY KEY,
    installed_version    text NOT NULL DEFAULT '',
    install_confirmed_by text NOT NULL DEFAULT '',
    install_confirmed_at timestamptz,
    health               text NOT NULL,
    paused_until         timestamptz,
    pause_reason         text NOT NULL DEFAULT '',
    last_probe_at        timestamptz,
    updated_at           timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE idea (
    id             uuid PRIMARY KEY,
    source_item_id uuid REFERENCES source_item (id) ON DELETE SET NULL,
    campaign_id    uuid REFERENCES campaign (id) ON DELETE SET NULL,
    title          text NOT NULL,
    angle          text NOT NULL DEFAULT '',
    notes          text NOT NULL DEFAULT '',
    status         text NOT NULL CHECK (status IN ('NEW', 'ACCEPTED', 'DISCARDED')),
    origin         text NOT NULL CHECK (origin IN ('LLM', 'MANUAL')),
    llm_job_id     uuid REFERENCES llm_job (id) ON DELETE SET NULL,
    created_by     text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idea_status_idx ON idea (status, created_at DESC);

CREATE TABLE post (
    id          uuid PRIMARY KEY,
    idea_id     uuid NOT NULL REFERENCES idea (id) ON DELETE CASCADE,
    campaign_id uuid REFERENCES campaign (id) ON DELETE SET NULL,
    target_url  text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX post_idea_idx ON post (idea_id);
CREATE INDEX post_campaign_idx ON post (campaign_id);

CREATE TABLE platform_account (
    id               uuid PRIMARY KEY,
    platform         text NOT NULL,
    display_name     text NOT NULL DEFAULT '',
    settings         jsonb NOT NULL DEFAULT '{}',
    credentials_enc  bytea,
    nonce            bytea,
    key_version      integer NOT NULL DEFAULT 1,
    token_expires_at timestamptz,
    status           text NOT NULL DEFAULT 'connected',
    created_at       timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE platform_draft (
    id               uuid PRIMARY KEY,
    post_id          uuid NOT NULL REFERENCES post (id) ON DELETE CASCADE,
    platform         text NOT NULL,
    account_id       uuid REFERENCES platform_account (id) ON DELETE SET NULL,
    variant_no       integer NOT NULL DEFAULT 1,
    adapter          text NOT NULL DEFAULT '',
    llm_job_id       uuid REFERENCES llm_job (id) ON DELETE SET NULL,
    text             text NOT NULL DEFAULT '',
    hashtags         text[] NOT NULL DEFAULT '{}',
    link_url         text NOT NULL DEFAULT '',
    media            jsonb,
    status           text NOT NULL CHECK (status IN ('DRAFT', 'IN_REVIEW', 'APPROVED', 'REJECTED', 'SCHEDULED',
                                                     'PUBLISHING', 'PUBLISHED', 'FAILED')),
    version          integer NOT NULL DEFAULT 1,
    approved_version integer,
    selected         boolean NOT NULL DEFAULT false,
    warnings         jsonb NOT NULL DEFAULT '[]',
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    updated_by       text NOT NULL DEFAULT ''
);
CREATE INDEX platform_draft_post_idx ON platform_draft (post_id);
CREATE INDEX platform_draft_status_idx ON platform_draft (status, updated_at DESC);

CREATE TABLE review_event (
    id            uuid PRIMARY KEY,
    draft_id      uuid NOT NULL REFERENCES platform_draft (id) ON DELETE CASCADE,
    actor         text NOT NULL,
    action        text NOT NULL,
    from_status   text NOT NULL DEFAULT '',
    to_status     text NOT NULL DEFAULT '',
    comment       text NOT NULL DEFAULT '',
    draft_version integer NOT NULL DEFAULT 0,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX review_event_draft_idx ON review_event (draft_id, created_at);

CREATE TABLE time_slot (
    id         uuid PRIMARY KEY,
    platform   text NOT NULL,
    account_id uuid REFERENCES platform_account (id) ON DELETE CASCADE,
    weekday    smallint NOT NULL CHECK (weekday BETWEEN 0 AND 6),
    local_time text NOT NULL CHECK (local_time ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    timezone   text NOT NULL,
    active     boolean NOT NULL DEFAULT true
);

CREATE TABLE recurrence (
    id        uuid PRIMARY KEY,
    draft_id  uuid NOT NULL REFERENCES platform_draft (id) ON DELETE CASCADE,
    rrule     text NOT NULL,
    timezone  text NOT NULL,
    until     timestamptz,
    max_count integer
);
CREATE INDEX recurrence_draft_idx ON recurrence (draft_id);

CREATE TABLE schedule_entry (
    id            uuid PRIMARY KEY,
    draft_id      uuid NOT NULL REFERENCES platform_draft (id) ON DELETE CASCADE,
    recurrence_id uuid REFERENCES recurrence (id) ON DELETE SET NULL,
    planned_at    timestamptz NOT NULL,
    status        text NOT NULL CHECK (status IN ('PLANNED', 'DUE', 'DONE', 'CANCELLED', 'FAILED')),
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX schedule_entry_due_idx ON schedule_entry (planned_at) WHERE status = 'PLANNED';
CREATE INDEX schedule_entry_planned_idx ON schedule_entry (planned_at);
CREATE INDEX schedule_entry_draft_idx ON schedule_entry (draft_id);
CREATE UNIQUE INDEX schedule_entry_recurrence_uq ON schedule_entry (recurrence_id, planned_at)
    WHERE recurrence_id IS NOT NULL;

CREATE TABLE publication (
    id                uuid PRIMARY KEY,
    schedule_entry_id uuid NOT NULL REFERENCES schedule_entry (id) ON DELETE CASCADE,
    draft_id          uuid NOT NULL REFERENCES platform_draft (id) ON DELETE CASCADE,
    platform          text NOT NULL,
    account_id        uuid NOT NULL REFERENCES platform_account (id) ON DELETE RESTRICT,
    idempotency_key   text NOT NULL UNIQUE,
    external_post_id  text NOT NULL DEFAULT '',
    external_url      text NOT NULL DEFAULT '',
    status            text NOT NULL CHECK (status IN ('PENDING', 'PUBLISHED', 'FAILED')),
    attempts          integer NOT NULL DEFAULT 0,
    last_error        text NOT NULL DEFAULT '',
    published_at      timestamptz,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX publication_entry_idx ON publication (schedule_entry_id);
CREATE INDEX publication_draft_idx ON publication (draft_id);
CREATE INDEX publication_status_idx ON publication (status, updated_at);
CREATE INDEX publication_published_idx ON publication (published_at DESC);

CREATE TABLE metric_snapshot (
    id             uuid PRIMARY KEY,
    publication_id uuid NOT NULL REFERENCES publication (id) ON DELETE CASCADE,
    fetched_at     timestamptz NOT NULL DEFAULT now(),
    impressions    bigint,
    reach          bigint,
    likes          bigint,
    shares         bigint,
    comments       bigint,
    clicks         bigint,
    raw            jsonb
);
CREATE INDEX metric_snapshot_pub_idx ON metric_snapshot (publication_id, fetched_at DESC);

CREATE TABLE analytics_snapshot (
    id           uuid PRIMARY KEY,
    campaign_id  uuid NOT NULL REFERENCES campaign (id) ON DELETE CASCADE,
    utm_source   text NOT NULL,
    period_start timestamptz NOT NULL,
    period_end   timestamptz NOT NULL,
    clicks       bigint,
    sessions     bigint,
    conversions  bigint,
    raw          jsonb
);
CREATE INDEX analytics_snapshot_campaign_idx ON analytics_snapshot (campaign_id, period_start);

-- +goose Down
DROP TABLE analytics_snapshot;
DROP TABLE metric_snapshot;
DROP TABLE publication;
DROP TABLE schedule_entry;
DROP TABLE recurrence;
DROP TABLE time_slot;
DROP TABLE review_event;
DROP TABLE platform_draft;
DROP TABLE platform_account;
DROP TABLE post;
DROP TABLE idea;
DROP TABLE llm_adapter_state;
DROP TABLE llm_call;
DROP TABLE llm_job;
DROP TABLE source_item;
DROP TABLE source;
DROP TABLE campaign;
DROP TABLE audit_log;
DROP TABLE secret;
DROP TABLE config_history;
DROP TABLE config_document;
DROP TABLE setup_state;
DROP TABLE user_session;
DROP TABLE app_user;
