# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

First release of ZenitCast, a self-hosted tool that turns news from your own sources into social media posts,
drafted by LLM command-line tools, reviewed by people and published on a schedule.

### Added

- **Sources:** RSS/Atom feeds, changelogs and GitHub releases, status pages, JSON offers and manual ideas, polled
  on a schedule; config forms are generated from each source type's schema, and sources can be polled on demand.
- **LLM drafting:** generic adapter for LLM command-line tools (presets, answer parsers, German prompt templates and
  answer schemas) running in a separate worker; logins to the CLIs in the browser terminal or by importing a
  credential archive; Redis job queue with routing strategies and resubmission of lost jobs.
- **Ideas and drafts:** idea and draft pipeline with brand voice, forbidden-phrase check, UTM links and validation
  against the character and link limits of the target account; draft editor with live counter and variant
  comparison.
- **Review:** draft status machine with review comments, history and audit log.
- **Scheduling:** time slots, recurrences and a scheduler that publishes due posts and retries transient failures
  at the retry time the platform reports.
- **Platforms:** Mastodon, Bluesky (app passwords), LinkedIn company pages, X, Reddit (subreddit and post flair),
  Facebook Pages and Instagram, and Discord webhooks; OAuth apps and accounts are managed on the accounts page,
  which also shows per-account platform limits.
- **Analytics:** engagement metrics are fetched 1 hour, 1 day and 1 week after publishing and then weekly up to 30
  days, with backoff on errors and rate limits; click numbers from an external analytics system via a provider
  plugin; campaign reports with totals per platform and per post.
- **Web interface:** Angular frontend built on zenit-ui with overview, campaigns, ideas, review, schedule,
  sources, accounts, LLM and settings pages; first-run setup with a setup key; users with roles.
- **Settings:** validated, versioned configuration documents with defaults, edited and imported in the UI.
- **Operations:** single `zenitcast` binary with app, worker and combined roles; PostgreSQL and Redis; health and
  Prometheus metrics endpoints; container image (multi-stage, non-root, read-only root file system), Docker
  Compose and Kubernetes manifests; optional `ZENITCAST_GITHUB_TOKEN` for the changelog source.
- **Documentation:** architecture and REST API documents, German user guide, deployment, development and
  operator legal notes, contributing guide, security policy and code of conduct.
- **CI and releases:** GitHub Actions with Go and frontend checks, end-to-end tests, CodeQL, govulncheck, npm
  audit, license, secret, Dockerfile and workflow linting; signed multi-arch releases with SBOM, provenance
  attestations and signed binary checksums; grouped Dependabot updates.
- Configurable worker time zone for reset clock times without a zone: `ZENITCAST_WORKER_TZ` (Compose), `TZ`
  (Kubernetes) and `worker.timezone` (Helm); empty means UTC.
- Per-source auto-approval toggle in the source dialog.
- **Context feed source** (`context`): other programs publish a JSON document in the versioned schema
  `defaults/schemas/context-feed.v1.schema.json`, polled like RSS with an optional per-source access key
  (encrypted, write-only, sent as Bearer over HTTPS only). `items` become ideas, `context` entries are added as
  capped, clearly delimited background knowledge to idea and draft prompts. See `docs/CONTEXT_FEED.md`.
- `zenitcast admin check-context-feed` validates a context feed file or URL, and `examples/context-feed/` has an
  example document and a minimal feed server.

### Changed

- Faster database queries: indexes on `idea.source_item_id` and `llm_job_id` references for source deletion and
  job retention, custom query plans for list queries and audit cursor pages bounded by the `created_at` index.

### Fixed

- Database: concurrent migrations are serialised with an advisory lock; `plan_cache_mode` is set after connecting
  so connection poolers accept the connection; consistent lock order when accepting ideas, selecting variants and
  cancelling schedule entries.
- Worker: every start gets a new heartbeat identity, and sessions of a killed worker are ended on start.
- Scheduling: a publish in flight is not aborted on shutdown; the platform default slots are used when none are
  configured; recurrence rules denser than hourly are rejected.
- Sources: ideas of stored items are enqueued when a poll is cancelled.
- LLM: short Claude Code limit messages are detected; LLM calls are paged with a createdAt and id cursor.
- Analytics: Facebook Pages read post views insights instead of removed impressions metrics; all rows of a
  campaign period are stored in one transaction.
- Web interface: draft editor stays usable when siblings or platforms fail to load; regenerating is disabled
  while a draft has unsaved edits and its dialog states that the old text is replaced and plans are revoked; the
  review editor counts against the draft account's character limit; schedule and new idea dialogs stay open while
  saving; unsaved config edits are not replaced by another document or a restore; pages do not read failed
  resources; disconnecting an account describes what happens to planned posts; passwords are set as entered,
  without trimming spaces; every campaign slug the server accepts is accepted.
- Deployment: the startup probe allows time for migrations and the migration lock; the nginx ingress body limit
  is raised for credential archive uploads; Helm always mounts a read-only presets directory on the worker.
- Publishing: X and LinkedIn accept a duplicate rejection only for retries of the same post; Instagram reuses the
  stored container on retry instead of posting twice; a 503 with quota left uses only `Retry-After`.
- Review and scheduling: the selection stays on a publishing or published variant; cancelling a late entry keeps
  earlier recurrence occurrences; concurrent next-slot planning gets distinct slots.
- Analytics: missed periods are backfilled while the process runs.
- LLM jobs are paged with a createdAt and id cursor; adapter probes stop before the store closes on shutdown.

### Security

- Secrets (OAuth tokens, client secrets, CLI credentials) are encrypted with AES-GCM, and the vault key can be
  rotated.
- Passwords are hashed with argon2id and need at least 12 characters; login attempts are rate limited (IPv6 per
  /64); sessions use CSRF tokens and a `__Host-` cookie over HTTPS.
- Strict Content Security Policy, origin checks, request body limit and server timeouts.
- CLI session sockets are closed once the user loses admin access, is deactivated or deleted, changes the
  password or logs out.
- Vault key rotation no longer overwrites secrets changed or deleted during the rotation.
- Credential imports drop curl/wget rc files and agy settings.
- Successful logins no longer reset the per-IP login limiter; concurrent argon2id runs are capped;
  `X-Forwarded-For` entries with a port are parsed.
- A stored source access key is not sent to a new host after the source URL moves to another origin.

[Unreleased]: https://github.com/Zenit-Hosting-de/ZenitCast/commits/main
