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

### Security

- Secrets (OAuth tokens, client secrets, CLI credentials) are encrypted with AES-GCM, and the vault key can be
  rotated.
- Passwords are hashed with argon2id and need at least 12 characters; login attempts are rate limited (IPv6 per
  /64); sessions use CSRF tokens and a `__Host-` cookie over HTTPS.
- Strict Content Security Policy, origin checks, request body limit and server timeouts.

[Unreleased]: https://github.com/Zenit-Hosting-de/ZenitCast/commits/main
