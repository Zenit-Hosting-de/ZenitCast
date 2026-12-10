# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

First release of ZenitCast, a self-hosted tool that turns news from your own sources into social media posts,
drafted by LLM command-line tools, reviewed by people and published on a schedule.

### Added

- `deploy/migrate.sh` moves an existing Kubernetes installation to the current version: verified backup of the
  Secret, Helm values and bundled PostgreSQL, then the installer, then an encryption key check.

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
  (Kubernetes) and `timezone` (Helm); empty means UTC.
- Per-source auto-approval toggle in the source dialog.
- **Context feed source** (`context`): other programs publish a JSON document in the versioned schema
  `defaults/schemas/context-feed.v1.schema.json`, polled like RSS with an optional per-source access key
  (encrypted, write-only, sent as Bearer over HTTPS only). `items` become ideas, `context` entries are added as
  capped, clearly delimited background knowledge to idea and draft prompts. See `docs/CONTEXT_FEED.md`.
- `zenitcast admin check-context-feed` validates a context feed file or URL, and `examples/context-feed/` has an
  example document and a minimal feed server.
- Context feeds are fetched with conditional requests (ETag and Last-Modified); the background knowledge is also
  used when a draft is rewritten or regenerated, and the source list shows how old it is.
- Source entries without ideas can be sent to the LLM again with „Ideen erzeugen“.
- Admins see the default time slots of each platform read-only on the schedule page.
- Audit log retention, default 365 days (`general.auditLogRetentionDays`, 30–3650).
- Configurable frontend coverage run (`npm run test:coverage`).
- One GitHub Actions pipeline (`.github/workflows/pipeline.yml`) runs all checks, then builds, signs and publishes
  a multi-arch image for every commit on `main` (`edge`), `develop`, `release/**`, tagged with the branch
  and `sha-<commit>`, tests the Helm install on kind, publishes the signed chart, and releases tags; see "Images
  built by GitHub" in `docs/DEPLOYMENT.md`.
- Own database schemas via `search_path` and PgBouncer transaction pooling with `default_query_exec_mode=exec`.
- Releases: only from tags on `main` or `release/*` with a green CI run; only the highest version gets `latest`;
  the Helm chart is published and signed as an OCI artifact; base images are pinned by digest; SBOMs per binary
  and image platform; `SHA256SUMS` covers every asset.
- One-command Kubernetes install with Helm: the chart now runs a bundled PostgreSQL 17 and Valkey 8 (optional,
  `postgresql.enabled` / `redis.enabled`), generates and keeps the encryption key, setup key and passwords in a
  Secret that survives upgrades and uninstall, restricts the bundled services with NetworkPolicies, ships a
  `helm test` that checks `/readyz` and a `values.schema.json`; every pod meets the Pod Security Standard
  `restricted`.
- `deploy/install.sh` (`make install`) installs or upgrades ZenitCast in one command: namespace with Pod Security
  Standard `restricted`, chart with optional Ingress (`--domain`, TLS Secret or cert-manager), external database
  (`--external-db`), then URL, setup key and backup command. The chart values were cut to what operators set
  (chart 0.2: `ingress.host`, `ingress.tls.*`, `storageClass`, `timezone`, `metrics.podMonitor.*`); fixed security
  settings moved into the templates. The chart README lists the changes for chart 0.1 values.
- Guided Kubernetes install: `deploy/install.sh` runs as `curl … | bash`, asks for namespace, access (an
  IngressClass of the cluster, NodePort, LoadBalancer or port-forward only), host and TLS (a cert-manager
  ClusterIssuer of the cluster, an existing TLS Secret or none), shows a summary with the equivalent
  non-interactive command and prints the real address after install. New options `--service-type`, `--node-port`,
  `--no-ingress`, `--no-tls`, `--public-url`, `--devel`, `--reconfigure` and `--yes`. Outside a checkout it
  installs the newest chart release, or the newest pre-release while there is none; upgrades keep the access unless
  `--reconfigure` or access options are given.
- Chart 0.3.0: `service.type` (`ClusterIP`, `NodePort`, `LoadBalancer`) and `service.nodePort` for access without
  an Ingress, install notes for each access mode, and nginx annotations for every class whose name contains
  `nginx`.
- `deploy/install.sh --status` shows release, chart and app version, pods and the address of the web UI;
  `--uninstall` removes the release after a confirmation and lists what stays on purpose (the Secret with the
  encryption key, the PostgreSQL and Valkey volumes) with the commands to delete it; `--uninstall --purge` also
  deletes those and the namespace after the namespace name is typed (`--purge --yes` without a terminal); a
  namespace that holds anything else (other releases, pods, PVCs, the `--external-db` Secret) is kept.
- `deploy/install.sh` keeps `publicUrl` in step with the access mode, also on upgrades and `--reconfigure`: Ingress
  `https://HOST` (`http://HOST` without TLS; with only `--domain` the TLS of the installed release decides), the
  chart default without external access, and for NodePort and LoadBalancer the address found after the install
  (asked with a terminal, skipped with `--public-url`). `--public-url` accepts ports and IPv6 addresses.
- `deploy/install.sh` runs `helm test` after every install or upgrade and fails with the log commands if the app
  is not ready (`--skip-test` skips it).
- `deploy/compose/setup.sh` installs or updates ZenitCast with Docker Compose in one command
  (`curl … | bash`): downloads the compose files of the newest release (`edge` while there is none), writes `.env`
  with generated encryption key, PostgreSQL password and setup key (mode 600, existing secrets are kept), starts the
  stack, waits for `/readyz` and prints the setup address and key. Options `--domain`, `--port`, `--version`,
  `--external-db`, `--dir`, `--yes`; `--status` shows the containers and readiness; `--backup` writes a database dump
  and a copy of `.env` to `backups/`. Every re-run backs up the database before updating and never downgrades.
- Compose profile `proxy`: Caddy serves `ZENITCAST_DOMAIN` over HTTPS with a Let's Encrypt certificate. The compose
  network has a fixed subnet (`ZENITCAST_SUBNET`) for `ZENITCAST_TRUSTED_PROXIES`; `.env` names `COMPOSE_FILE` and
  `COMPOSE_PROFILES`, so plain `docker compose up -d` works.
- `zenitcast admin check-key` prints the configured key versions and how many stored values use each; it exits 1
  when values need a key that is not configured.
- `/readyz` checks that the configured encryption key opens the stored data (`checks.encryption_key`: `ok`,
  `mismatch`, `unavailable`); on a mismatch the app logs one error with the counts and stays unready, and the Helm
  test prints a `check-key` hint.
- `deploy/install.sh`: `--tls-upstream` for TLS terminated in front of the cluster; `--backup FILE` and
  `--no-backup` for the database dump it now takes before every upgrade of the bundled PostgreSQL; a failed install
  prints the pods, events and likely fixes; it waits for the cert-manager certificate
  (`ZENITCAST_INSTALL_CERT_WAIT`) and the Ingress address; the next steps list the OAuth redirect URLs and skip the
  setup key once setup is done; upgrades show the old and new chart and app version and warn about downgrades.
- Helm chart: `ingress.nginxAnnotations` (default `name`: a class name containing "nginx"; opt-in `auto` detects
  ingress-nginx by its controller and needs read access to IngressClasses; `true`/`false` force it; `install.sh`
  sets it from the controller of the chosen class);
  with an Ingress and empty `trustedProxies` the app trusts the private ranges; the notes list the OAuth redirect
  URLs and warn about a non-local `http://` public URL; the chart README documents key rotation and restoring into a
  new cluster.
- Overview: an „Erste Schritte“ panel for admins (LLM, platform account, optional source, first scheduled post), an
  alert when the worker is not running and a „Neue Ideen“ metric. `GET /api/dashboard` adds `accountsConnected` and
  `sources`.
- LLM page: the reason of the last failed probe („Letzte Prüfung“, `lastProbeMessage` in the adapter state, redacted
  and capped at 300 characters), a next-step hint per state and an explanation of install and login order.
- Accounts: a warning under the redirect URL when it does not match the browser address or uses `http://` for a
  host other than localhost; admins get a „Plattform wählen“ action in the empty state.
- Reddit accounts work without a User-Agent of their own: the default is `web:<host>:zenitcast:<version>`.
- Documentation: one install path per method through to a first published Discord post (README „Install“, German
  „Schnellstart“), Compose reverse proxy and backup/restore, restoring into a new cluster, Helm key rotation, the
  encryption key check and the expand-only migration rule.
- Users can change their own password under Einstellungen → „Mein Konto“ (`POST /api/auth/password`, `204`; a wrong
  current password gives `422` `invalid_password`); all other sessions of the user are ended and the change is
  audited as `user.password_change`. Every role can open the settings page; editors and reviewers only see
  „Mein Konto“.
- `ZENITCAST_PUBLISH_MAX_LATENESS` (default `6h`, `0` turns it off): a post that was not sent and is overdue by more
  than this, for example after downtime, fails with code `missed` instead of going out late; „Erneut versuchen“
  still sends it.
- Review list: the selected variant shows „Gewählt“, the others „Alternative – wird nicht veröffentlicht“, and a „Zu
  lang“ badge marks drafts over the character limit (`overLimit` in the draft summary).
- Schedule: moving an entry opens a dialog with a fixed time (checked to be in the future) or the next free time
  slot of the entry's platform and account.
- Draft editor: Ctrl/Cmd+S saves unsaved text.
- Audit log entries for time slots, campaigns, source polls, adapter probes, LLM job retries and account tests
  (`slot.*`, `campaign.*`, `source.poll`, `llm.probe`, `llm.job_retry`, `account.test`).

### Changed

- Faster database queries: indexes on `idea.source_item_id` and `llm_job_id` references for source deletion and
  job retention, custom query plans for list queries and audit cursor pages bounded by the `created_at` index.
- More indexes for the review list, LLM job list and stats, the latest metric snapshot, entry status counts,
  source items and the ideas list; expired LLM jobs are deleted in batches; recurrences are materialised in batches
  of 500 with a fixed number of statements per batch. `docs/DEPLOYMENT.md` explains raising `pool_max_conns`.
- `POST /api/config/import` answers `200` with the list of documents that actually changed.
- CLI: `--help` on every command and admin subcommand prints its usage and exits 0 instead of running it; help
  texts document exit codes, `--password-stdin` and the address guard of `check-context-feed`.
- German API messages use the same wording as the web interface.
- Web interface: the ideas list loads older ideas beyond the first 100; accepted ideas are announced per platform;
  failed publications show their time on the overview; layout fixes for panels, filters and the narrow header.
- Releases: only semver tags are released, the image is tagged only after signing and attestation, and one SBOM
  is generated and attested per image platform; Kubernetes and Helm always pull the image.
- Deployment manifests pin the release version instead of `:latest`; CI checks that all of them agree.
- The app gets 90 s to stop (Kubernetes, Helm, Compose), so a publish in flight is never cut off.
- Only the selected variant of a post can be approved, scheduled or published; published posts are final.
- „Neu erzeugen“ on an approved or scheduled draft first withdraws the approval and plan after confirmation.
- The review list loads short rows page by page; the calendar and the ideas list say when entries are not shown;
  the campaign report pages its posts.
- A campaign slug cannot change once a draft carries its tracking link; clicks are collected for 30 days after a
  campaign ends and missed days are caught up after a restart.
- Disabled platforms get no drafts; requesting one explicitly is refused.
- Labels: „Idee anlegen“ and „Erneut versuchen“ everywhere.
- Compose publishes the web UI on `127.0.0.1` only (`ZENITCAST_HTTP_BIND`, default `127.0.0.1`), and
  `POSTGRES_PASSWORD` is required; the fallback password `zenitcast` is gone. Installations that reached port 8080
  from outside need `ZENITCAST_HTTP_BIND=0.0.0.0` or a proxy after updating. `setup.sh` fills the password itself;
  when you update `compose.json` by hand, an existing bundled database that had no `POSTGRES_PASSWORD` needs
  `POSTGRES_PASSWORD=zenitcast` (the password it was created with, not a new random value), and setups with an
  external database (empty `COMPOSE_PROFILES`) need any non-empty dummy value.
- `deploy/install.sh`: a new install with `--domain` and `--yes` needs a TLS choice unless exactly one Ready
  ClusterIssuer exists; the IngressClass is always set explicitly; releases stuck in `pending-*` are refused with
  the matching `helm uninstall` or `helm rollback` command; the Secret backup command writes
  `zenitcast-secret-backup.json` that `kubectl apply` restores in a new cluster.
- First setup: errors land on the step they belong to (setup key or user fields), and a setup completed elsewhere
  leads to the login; the setup page explains where to find the key.
- OAuth callback errors of the platforms are mapped to clear messages for a denied access, a missing scope and a
  redirect URL mismatch; the provider's error is logged, never shown.
- Sessions end at the latest 30 days after login, however often they are used.
- Compose: `setup.sh` and `example.env` set `ZENITCAST_METRICS_ADDR=:9090`, so `/metrics` stays inside the compose
  network (an explicit empty value keeps the old behaviour), and the bundled Caddy answers `/metrics` with 404.
- `GET /api/health/llm` returns only the overall status and each adapter's health to anonymous callers; version,
  pause end and last probe time need a session.
- Saving an approved, scheduled or failed draft asks first, because it withdraws the approval and cancels its
  planned entries; a warning shows while such a draft has unsaved text.
- A save conflict keeps your text: the editor loads the current state and lets you save your text over it; closing
  the dialog keeps your text unsaved in the editor, and only an explicit action takes the current state.
- Sources: internal poll errors show a fixed German text at the source and log the details.
- LLM call retention deletes in batches of 5000 rows; new indexes on the account and campaign references and for
  the recent publications list (migration `00016`).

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
- Brand check: text and forbidden phrases are normalised before matching; phrases that are empty after
  normalisation are ignored.
- UTM links: all existing `utm_*` parameters are replaced, internationalised hosts stay readable, and fullwidth
  hashtags count towards the limit.
- LLM: limit and login patterns only match the CLI's error texts, not its answer; the llm_call records of deferred
  attempts are kept; a retry without a usable adapter stays FAILED; a cached CLI token is dropped once the app no
  longer sends one; login input is queued so a full terminal cannot block the worker.
- Analytics: the metric fetch backoff no longer overflows after many failures.
- Settings: cached documents are replaced when the stored version goes back; the database URL check explains
  unescaped characters in the password.
- Web interface: rejected role, lock and time slot changes switch their controls back; a stale client ID error
  is cleared; tables keep working when campaigns or platforms fail to load.
- Reject and unschedule check the draft version the reviewer saw; leaving the editor with unsaved text asks first.
- An account with scheduled posts cannot be disconnected, so its posts are never sent from another account.
- Limit and login patterns only match the CLI's error output; dropped terminal input and trimmed session output
  are shown to the user; saved or removed CLI tokens reach the worker at once.
- A blank access key field keeps the stored key; only the explicit remove action deletes it.
- Scheduling: a 429 with a known reset time no longer uses up attempts and pauses the whole account until then;
  entries that had not started when the app stops go back to PLANNED; a post the platform accepted is recorded
  in Redis first and the database write is retried, so a failed write never leads to a second post; an `auth`
  error marks the account `expired`, and its further posts fail at once until it is connected again.
- Discord: an automatic retry no longer resends a message whose earlier request may have reached Discord; it fails
  with `uncertain` and asks you to check the channel.
- Mastodon: a retry more than 50 minutes after the first attempt (outside the idempotency key window) first looks
  for an earlier status with the same text and uses it instead of posting again.
- Sources: feed item URLs are canonicalised (http/https, host case, default ports, text fragments, `utm_*`/`mc_*`,
  `fbclid`, `gclid`, query order, trailing slash), so a feed that moves to https or adds tracking parameters
  creates no duplicates; items stored before are still recognised.
- Schedule page: moving or cancelling an entry that changed meanwhile reloads the list.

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
- Adapter overrides and extra arguments are rejected when they contain `--dangerously-skip-permissions` or the
  `bypassPermissions` permission mode, in any quoting.
- Logins wait at most 2 s for a password hashing slot and are additionally limited per user name.
- Brand check folds ß, ẞ and SS together and removes duplicate and invisible phrases from prompts.
- Connectors refuse connections to loopback, link-local (including `169.254.169.254`), unspecified, multicast and
  cloud metadata addresses, checked on the connected socket; private LAN addresses stay allowed.

[Unreleased]: https://github.com/Zenit-Hosting-de/ZenitCast/commits/main
