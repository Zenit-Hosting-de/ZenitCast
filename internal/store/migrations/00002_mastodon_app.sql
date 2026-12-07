-- +goose Up
-- OAuth apps registered on Mastodon instances (POST /api/v1/apps), cached per
-- normalized instance URL and redirect URI so connecting further accounts on
-- the same instance reuses the registration. The client secret is sealed with
-- the encryption keyring (internal/crypto), bound to the row by its key.
CREATE TABLE mastodon_app (
    instance_url      text NOT NULL,
    redirect_uri      text NOT NULL,
    client_id         text NOT NULL,
    client_secret_enc bytea NOT NULL,
    nonce             bytea NOT NULL,
    key_version       integer NOT NULL,
    scopes            text NOT NULL DEFAULT '',
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (instance_url, redirect_uri)
);

-- +goose Down
DROP TABLE mastodon_app;
