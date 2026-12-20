# Deployment

ZenitCast ships as one image, `ghcr.io/zenit-hosting-de/zenitcast` (`linux/amd64`, `linux/arm64`). Releases are
tagged `vX.Y.Z`, `X.Y` and `latest`; every green commit on `main` is tagged `edge` and `sha-<commit>` (see
[Images built by GitHub](#images-built-by-github)). The same image runs in two roles:

- **app** (`ZENITCAST_ROLE=app`): web UI, REST API, scheduler, publishing. Needs PostgreSQL, Redis and the encryption
  key. Can run with several replicas.
- **worker** (`ZENITCAST_ROLE=worker`): runs the LLM CLIs. Needs only Redis and a persistent volume at `/data`.
  Runs with **exactly one** replica, because the volume holds the CLI installations and login data.
- **all**: both in one process, for quick tests only (no isolation between the roles).

Pin a version tag (`vX.Y.Z`) in production instead of `latest`. The shipped files already do: the Kubernetes
manifests, the compose default (`ZENITCAST_VERSION` in `example.env`) and the Helm chart's `appVersion` name the
current release, with `imagePullPolicy: IfNotPresent`, so a pod restart never pulls a different version. They are
raised together with every release; `.github/scripts/check-deploy-version.sh` (run in every pipeline run, for
release tags with the tag) fails when they disagree or do not match the release tag. To update, raise the tag on
purpose after a backup (see [Updates and rollback](#updates-and-rollback)).

**Before the first release.** No `v*` tag has been pushed yet, so the version the shipped files name does not exist
on ghcr.io yet. Until it does, use the images and charts built from `main`: `deploy/compose/setup.sh` falls back to
`edge` by itself (with a notice), `deploy/install.sh` outside a checkout installs the newest pre-release chart (the
same as `--devel`), and for the manifests or a hand-written `.env` set a `sha-<commit>` tag (see [Images built by
GitHub](#images-built-by-github)).

## Requirements

- PostgreSQL 15 or newer (own database, or own schema via `search_path` in the URL)
- Redis 7 or newer (can be shared; use `ZENITCAST_REDIS_PREFIX` to separate keys)
- A public HTTPS address for the UI and OAuth callbacks (`ZENITCAST_PUBLIC_URL`)
- Outbound HTTPS from both roles (platform APIs from the app, LLM vendors and CLI installers from the worker)

Database migrations run automatically when the app starts (`zenitcast migrate` runs them manually).

## Environment variables

Only infrastructure and secrets are configured via the environment. Everything else is configured in the web UI.
Every variable can also be read from a file: set `NAME_FILE=/path/to/file` instead of `NAME` (Docker and Kubernetes
secrets).

| Variable | Role | Required | Default | Meaning |
|---|---|---|---|---|
| `ZENITCAST_ROLE` | all | no | `all` | `app`, `worker` or `all` |
| `ZENITCAST_REDIS_URL` | all | yes | | e.g. `redis://:password@redis:6379/0` (`rediss://` for TLS) |
| `ZENITCAST_REDIS_PREFIX` | all | no | `zc:` | key prefix, to share an existing Redis instance |
| `ZENITCAST_DATABASE_URL` | app | yes | | PostgreSQL URL, e.g. `postgres://zenitcast:pw@db:5432/zenitcast?sslmode=require` |
| `ZENITCAST_ENCRYPTION_KEY` | app | yes | | 32 random bytes, base64; encrypts tokens and secrets in the database (checked against the stored data at start, see [Encryption key check](#encryption-key-check)) |
| `ZENITCAST_ENCRYPTION_KEY_OLD` | app | no | | previous key during a rotation (see below) |
| `ZENITCAST_SETUP_KEY` | app | no | generated | key for the first admin account; if unset, one is generated and logged once |
| `ZENITCAST_PUBLIC_URL` | app | yes | | public base URL, e.g. `https://zenitcast.example.com`; OAuth callbacks are `<URL>/api/oauth/<platform>/callback`, and its host is part of the default Reddit User-Agent `web:<host>:zenitcast:<version>` |
| `ZENITCAST_LISTEN_ADDR` | all | no | `:8080` | HTTP listen address (the worker serves only health and metrics) |
| `ZENITCAST_METRICS_ADDR` | all | no | (Compose: `:9090`) | separate listen address for `/metrics`, e.g. `:9090`; when set, `/metrics` is no longer served on `ZENITCAST_LISTEN_ADDR` |
| `ZENITCAST_PUBLISH_MAX_LATENESS` | app | no | `6h` | how late a scheduled post may still be published, as a Go duration (`6h`, `90m`). A post that has not been sent and is overdue by more than this, for example after downtime, fails with code `missed` instead of going out late; users can still send it with „Erneut versuchen“. `0` turns the check off; negative or invalid values stop the start. Compose passes it from `.env` to the app; in the Helm chart set `app.publishMaxLateness`; the plain Kubernetes manifests do not set it, so add it to the app container's environment there |
| `ZENITCAST_TRUSTED_PROXIES` | app | no | | comma-separated IP addresses or CIDRs of reverse proxies, e.g. `10.0.0.0/8,fd00::/8`; their `X-Forwarded-For` header determines the client IP (login rate limits, audit log, request log). Empty: no proxy is trusted |
| `ZENITCAST_DATA_DIR` | worker, app | no | `/data` | volume for `tools/` (installed CLIs), `cli-home/` (login data), `presets/` (extra presets), and local generated/uploaded `media/`. Compose, `deploy/k8s/30-deployment-app.json`, and default Helm (`app.persistence.enabled=false`) run `app` with a read-only root filesystem and no writable `/data` volume, so local media requires a writable `/data` mount or S3 object storage configured in the UI |
| `ZENITCAST_GITHUB_TOKEN` | app | no | | GitHub token for the changelog source (GitHub releases API); raises the rate limit, read-only access is enough |
| `ZENITCAST_ALLOW_CUSTOM_COMMANDS` | app, worker | no | `false` | allow CLI commands that are not defined by a preset; set it to the same value on app and worker (the app validates adapter configurations with it) |
| `ZENITCAST_SOURCES_BLOCK_PRIVATE` | app | no | `false` | also refuse source fetches (RSS, status, offers, changelog) to private ranges: RFC 1918, unique local IPv6 (`fc00::/7`) and `100.64.0.0/10`. Loopback, link-local and cloud metadata addresses are always refused. See [Source fetches and private networks](#source-fetches-and-private-networks) |
| `TZ` | worker | no | UTC | IANA time zone of the worker, e.g. `Europe/Berlin`. Limit reset times that a CLI prints without a zone (`resets 2am`) are read in this zone, so set it to the zone of your CLI account. Compose: `ZENITCAST_WORKER_TZ` in `.env`; Kubernetes: not set in `deploy/k8s/31-deployment-worker.json` (add a `TZ` env entry if needed); Helm: `timezone` |
| `ZENITCAST_LOG_LEVEL` | all | no | `info` | `debug`, `info`, `warn` (alias `warning`) or `error` |
| `ZENITCAST_LOG_FORMAT` | all | no | `json` | `json` or `text` |

Never give the worker `ZENITCAST_DATABASE_URL` or `ZENITCAST_ENCRYPTION_KEY`; everything it needs arrives with the
job via Redis.

### Database connection pool

The app holds at most `max(4, number of CPUs)` PostgreSQL connections per process by default (pgx pool default). With
many concurrent users or API clients, requests then wait for a free connection. Raise the limit with the
`pool_max_conns` parameter in `ZENITCAST_DATABASE_URL`, e.g.
`postgres://zenitcast:pw@db:5432/zenitcast?sslmode=require&pool_max_conns=16`. Measured on a 4-CPU host with 30
parallel API clients: median response time 303 ms with the default (4 connections), 174 ms with `pool_max_conns=16`.
Every app replica opens its own pool, so keep replicas × `pool_max_conns` (plus other clients such as backups) below
the server's `max_connections`.

### Own schema (search_path)

ZenitCast can share a database with other applications in its own schema. Create the schema first, owned by the
ZenitCast role, and name it in the URL:

```sql
CREATE SCHEMA zenitcast AUTHORIZATION zenitcast;
```

`postgres://zenitcast:pw@db:5432/shared?sslmode=require&search_path=zenitcast`

All tables, the migration bookkeeping (`goose_db_version`) and the migration lock (`goose_lock`) are created in that
schema; nothing is written to `public`. If the schema does not exist, startup fails with "no schema of search_path
exists; create the schema first" instead of migrating somewhere else. The test suite runs every test in its own
non-public schema this way. For backups of a shared database see [Backup and restore](#backup-and-restore).

### PgBouncer and other connection poolers

- **Session pooling** works without changes.
- **Transaction pooling** works if you add `default_query_exec_mode=exec` to `ZENITCAST_DATABASE_URL`, e.g.
  `postgres://zenitcast:pw@pgbouncer:6432/zenitcast?sslmode=require&default_query_exec_mode=exec`. pgx otherwise
  caches named prepared statements per connection, which a transaction pooler hands to other server connections
  (`prepared statement "stmtcache_..." does not exist`). `default_query_exec_mode=cache_describe` also works and
  saves one round trip per query, but after a schema change the cached descriptions can be stale until the app is
  restarted; prefer `exec` unless you measured a need. In these modes ZenitCast sets no session state (it skips its
  `SET plan_cache_mode`), so nothing leaks to other clients of the pooler. A test
  (`internal/store/migrate_schema_test.go`) checks that the URL parameter takes effect.
- **Migrations** need no direct connection: the migration lock is a row in the `goose_lock` table with a lease and
  heartbeat (not a session advisory lock), so it is released correctly behind a transaction pooler. If a replica dies
  while migrating, the next one takes over after the 30s lease.
- **Own schema behind PgBouncer:** PgBouncer rejects `search_path` as a startup parameter unless it is listed in
  `track_extra_parameters` (PgBouncer 1.20 or newer). Alternatively leave it out of the URL and set it on the role:
  `ALTER ROLE zenitcast SET search_path = zenitcast;`. Never put `search_path` into `ignore_startup_parameters`:
  PgBouncer would then drop it silently and ZenitCast would migrate into `public`.
- Size `pool_max_conns` against the pooler's `default_pool_size`, not against PostgreSQL's `max_connections`.

### Publishing connections and private networks

The connectors (Mastodon, Bluesky, Discord, LinkedIn, X, Reddit, Meta) check every connection on the connected socket
address, like the source fetches below: loopback, link-local (including `169.254.169.254`), unspecified, multicast
and known cloud metadata addresses are always refused, so an account's instance URL cannot be used to reach the
server itself or the cloud metadata service. Private LAN addresses (RFC 1918, `fc00::/7`, `100.64.0.0/10`) are
allowed, so a self-hosted Mastodon instance on your network keeps working; there is no switch to block them.
A refused connection fails the post permanently with „Die Adresse des Servers ist nicht erlaubt (lokale oder interne
Adresse).“ Connections to an HTTP proxy from `HTTPS_PROXY`/`HTTP_PROXY` are not checked; the proxy decides.

### Source fetches and private networks

Admins configure the URLs that sources fetch, so the app makes HTTP requests to addresses chosen in the UI. The app
always refuses connections to loopback, link-local (including `169.254.169.254`), unspecified, multicast and known
cloud metadata addresses, checked on the connected socket, so redirects and changing DNS answers are covered too.
Private ranges are allowed by default because intranet feeds are a normal use case, for example your own offers or
status endpoint running as a Service in the same cluster.

Set `ZENITCAST_SOURCES_BLOCK_PRIVATE=true` when all sources are on the internet. Then an admin account (or an attacker
who took one over) cannot use sources to probe internal HTTP services such as the Kubernetes
API or admin panels on private addresses. The trade-off: feeds on private addresses, including in-cluster Services,
stop working and their polls fail with "address not allowed". Requests through an HTTP proxy from `HTTPS_PROXY`/
`HTTP_PROXY` are not checked by the app; the proxy decides. Egress NetworkPolicies or firewall rules are a useful
second layer either way. The Kubernetes NetworkPolicies allow the app only outbound HTTPS (443); an intranet feed on
another port needs an additional egress rule (`networkPolicy.extraEgress` in the Helm chart).

## Generating the encryption key

```sh
openssl rand -base64 32
# or, without openssl:
head -c 32 /dev/urandom | base64
```

Store the key in a secret manager. **Without it, encrypted values (platform tokens, webhook URLs, OAuth secrets, CLI
tokens) cannot be decrypted**; back it up separately from the database.

**Rotation:**

1. Set the new key as `ZENITCAST_ENCRYPTION_KEY` and the previous one as `ZENITCAST_ENCRYPTION_KEY_OLD` on every app
   instance and restart them.
2. At every start with `ZENITCAST_ENCRYPTION_KEY_OLD` set, the app re-encrypts all stored values (platform
   credentials, OAuth client secrets, CLI tokens, Mastodon apps) that are not yet on the new key and logs
   `encryption key rotation done` with the counts (`secrets`, `accounts`, `failed`). Values are tagged with a key
   version, so old and new values can coexist meanwhile. Instances that still run with only the old key cannot read
   values that were already rotated, so restart all app instances in one go (a rolling update is fine; expect
   decryption errors on old pods until they are replaced).
3. Check the result, or finish it by hand, with `zenitcast admin rotate-keys` (needs `ZENITCAST_DATABASE_URL`,
   `ZENITCAST_ENCRYPTION_KEY` and `ZENITCAST_ENCRYPTION_KEY_OLD`). It prints the counts and exits with 0 only when
   every value is on the new key; a second run reports `0` re-encrypted values.
4. Remove `ZENITCAST_ENCRYPTION_KEY_OLD` and restart the app. Keep a backup of the old key until a database backup
   taken after the rotation exists.

```sh
docker compose exec app zenitcast admin rotate-keys                                     # Compose
kubectl -n zenitcast exec deploy/zenitcast-app -- zenitcast admin rotate-keys           # Helm / install.sh, release zenitcast
kubectl -n zenitcast exec deploy/app -- zenitcast admin rotate-keys                     # deploy/k8s manifests
```

**Rotation with the Helm chart.** The chart keeps both keys in its Secret (`encryption-key`, `encryption-key-old`)
and passes them to the app. Back up the Secret first (see [Kubernetes Secret](#kubernetes-secret)), then:

```sh
old="$(kubectl -n zenitcast get secret zenitcast -o jsonpath='{.data.encryption-key}')"
new="$(openssl rand -base64 32 | tr -d '\n' | base64 | tr -d '\n')"
# 1. the current key becomes encryption-key-old, a new key becomes encryption-key
kubectl -n zenitcast patch secret zenitcast --type merge \
  -p "{\"data\":{\"encryption-key-old\":\"$old\",\"encryption-key\":\"$new\"}}"
# 2. restart: the app re-encrypts all values with the new key at start
kubectl -n zenitcast rollout restart deploy/zenitcast-app deploy/zenitcast-worker
kubectl -n zenitcast rollout status deploy/zenitcast-app
# 3. finish and verify (exit code 1 if a value could not be re-encrypted)
kubectl -n zenitcast exec deploy/zenitcast-app -- zenitcast admin rotate-keys
# 4. remove the old key and restart again
kubectl -n zenitcast patch secret zenitcast --type json -p '[{"op":"remove","path":"/data/encryption-key-old"}]'
kubectl -n zenitcast rollout restart deploy/zenitcast-app deploy/zenitcast-worker
kubectl -n zenitcast exec deploy/zenitcast-app -- zenitcast admin check-key
```

`data` values are base64 of the key, which itself is base64 of 32 random bytes, hence the second `base64`. With
`secrets.existingSecret` patch that Secret instead. Back up the Secret again afterwards. The
[chart README](../deploy/helm/zenitcast/README.md#key-rotation-with-the-chart) has the same steps.

### Encryption key check

Every stored value carries the version of the key that encrypted it. At start the app compares these versions with
`ZENITCAST_ENCRYPTION_KEY` (and `ZENITCAST_ENCRYPTION_KEY_OLD` during a rotation). If stored values need a key that
is not configured, typically a database restored without its key or a regenerated Secret, the app:

- logs one ERROR `stored secrets use an encryption key that is not configured; /readyz reports
  encryption_key=mismatch ...` with the configured versions and the number of values per version,
- keeps running but is **not ready**: `GET /readyz` answers 503 with `"encryption_key":"mismatch"` in `checks`, so
  Kubernetes sends it no traffic, `helm test` fails and `install.sh` points to `check-key`.

`zenitcast admin check-key` shows the details and changes nothing; it exits 1 on a mismatch:

```sh
docker compose exec app zenitcast admin check-key                                       # Compose
kubectl -n zenitcast exec deploy/zenitcast-app -- zenitcast admin check-key             # Helm / install.sh
```

It prints the current and old key version and, per stored key version, how many values use it, labelled `current
key`, `old key` or `unknown key`. Fix a mismatch by configuring the key the data was encrypted with (restore the matching
`.env` or Secret backup), not by generating a new one: values under an unknown key cannot be decrypted.

## Reverse proxy and client IP

ZenitCast uses the client IP for the login and setup rate limits, the audit log and the request log. By default it
uses the address of the direct peer. Behind a reverse proxy or ingress controller, set `ZENITCAST_TRUSTED_PROXIES`
to the addresses the proxy connects from (for example the pod network of the ingress controller, or the Docker
network of the proxy container); otherwise all clients share the proxy's address and its rate limit.
`X-Forwarded-For` is only read when the direct peer is in that list, and the right-most address that is not a
trusted proxy wins, so clients cannot spoof their IP by sending the header themselves. Never list ranges that
clients can connect from directly.

Defaults of the shipped deployments: the Helm chart with an Ingress trusts the private ranges
`10.0.0.0/8,172.16.0.0/12,192.168.0.0/16` unless `trustedProxies` is set (see [Helm](#helm)); `setup.sh --domain`
sets the compose subnet (`ZENITCAST_SUBNET`, the Caddy container connects from it); everything else trusts no proxy.

Login attempts are limited per client IP (10 at once, then one every 30 seconds) and per username across all IPs
(20 at once, then one per minute; unknown usernames are limited the same way so the limit does not reveal which
accounts exist). A successful login gives back only its own attempt. Password checks (Argon2id, 64 MiB each) run at
most `max(GOMAXPROCS, 2)` at a time; a login that finds no free slot within 2 seconds is answered with
`429 rate_limited` and `Retry-After: 2` instead of queueing without bound, and does not count as an attempt. The
limits are kept in memory per instance.

## Images built by GitHub

The pipeline ([`.github/workflows/pipeline.yml`](../.github/workflows/pipeline.yml)) builds the release images
(`vX.Y.Z`, `latest`) and an image for every commit pushed to `main`, `develop` and `release/**`, once all checks
of that commit have passed. Image and chart are public: pulls need no login. The image is multi-arch (amd64, arm64), carries an
SBOM and SLSA provenance, is signed with cosign (keyless) and is only tagged after signing:

| Commit on | Tags |
|---|---|
| `main` | `edge`, `sha-<7-char commit>` |
| a tag `vX.Y.Z` | `vX.Y.Z`, `X.Y` (highest patch of that minor version), `latest` (highest stable version) |
| `develop` | `develop`, `sha-<7-char commit>` |
| `release/X.Y` | `release-X.Y`, `sha-<7-char commit>` |

`edge` and branch tags move with every commit (only while the commit is still the head of its branch); `sha-…` tags
never change. Use `sha-…` in Kubernetes and Helm, so a pod restart never pulls different code, and a moving tag only
where you update by hand (Compose with `pull`).
Pull requests (including those from forks) are built, never published.

Verify an image:

```sh
cosign verify ghcr.io/zenit-hosting-de/zenitcast:edge \
  --certificate-identity-regexp '^https://github.com/Zenit-Hosting-de/ZenitCast/\.github/workflows/pipeline\.yml@refs/heads/' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

Using a built image:

- **Compose:** `setup.sh --version edge` (or a branch or `sha-…` tag), or set `ZENITCAST_VERSION` in `.env`, then
  `docker compose pull && docker compose up -d`.
- **Kubernetes manifests:** after `kubectl apply -f deploy/k8s/`, point both Deployments at the image (or do the
  same in your Kustomize overlay):

  ```sh
  TAG=sha-1234567
  # deploy/k8s manifests
  kubectl -n zenitcast set image deploy/app app=ghcr.io/zenit-hosting-de/zenitcast:$TAG        # deploy/k8s
  kubectl -n zenitcast set image deploy/worker worker=ghcr.io/zenit-hosting-de/zenitcast:$TAG  # deploy/k8s
  kubectl -n zenitcast rollout status deploy/app deploy/worker                                 # deploy/k8s
  ```

- **Helm chart of the same commit (one command):** next to every image, the workflow publishes the Helm chart of
  that commit, signed with cosign (keyless), to `oci://ghcr.io/zenit-hosting-de/charts/zenitcast`. Its default
  values pin the image by digest and install the bundled PostgreSQL and Valkey, so one command gives a running
  instance:

  ```sh
  helm install zenitcast oci://ghcr.io/zenit-hosting-de/charts/zenitcast \
    --version 0.3.0-edge.123 -n zenitcast --create-namespace
  ```

  The version is `<chart version>-<edge or branch>.<run number>` (branch with every character other than
  `A-Z a-z 0-9 -` replaced by `-`), e.g. `0.3.0-develop.57`. The exact command for a commit is
  in the summary of its pipeline run (Actions → Pipeline → the run → Summary). These are semver pre-releases, so
  Helm only picks them with `--version` or `--devel`; `helm install … --devel` (without `--version`) installs the
  newest one, `helm show chart oci://ghcr.io/zenit-hosting-de/charts/zenitcast --devel` shows which that is. Upgrade
  with `helm upgrade zenitcast oci://ghcr.io/zenit-hosting-de/charts/zenitcast --version <new> -n zenitcast
  --reset-then-reuse-values --server-side=false` (recommended on Helm 4; see [Helm](#helm)).
  Verify the chart:

  ```sh
  cosign verify ghcr.io/zenit-hosting-de/charts/zenitcast:0.3.0-edge.123 \
    --certificate-identity-regexp '^https://github.com/Zenit-Hosting-de/ZenitCast/\.github/workflows/pipeline\.yml@refs/heads/' \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com
  ```

- **Helm, release chart with a built image:** `--set image.tag=sha-1234567`.
  For a moving tag such as `edge` also set `--set image.pullPolicy=Always`. Every published chart pins its image by
  digest; to run another tag with it, also set `--set image.digest=`.

The images use the same database migrations as releases. Moving from a branch image back to an older release is a
rollback and needs the backup from before the update (see [Updates and rollback](#updates-and-rollback)).

## Docker Compose

Files: [`deploy/compose/compose.json`](../deploy/compose/compose.json),
[`deploy/compose/example.env`](../deploy/compose/example.env),
[`deploy/compose/Caddyfile`](../deploy/compose/Caddyfile) and the guided
[`deploy/compose/setup.sh`](../deploy/compose/setup.sh). Step by step in German: [Schnellstart](QUICKSTART.md#ein-host-mit-docker-compose).

```sh
mkdir zenitcast && cd zenitcast && curl -fsSL https://raw.githubusercontent.com/Zenit-Hosting-de/ZenitCast/main/deploy/compose/setup.sh | bash -s -- --dir .
```

`setup.sh` needs Docker Compose 2.20 or newer, `curl` and `openssl`. It downloads `compose.json`, `example.env` and
the `Caddyfile` of the chosen release (in a checkout it uses the checkout's files and downloads nothing), creates
`.env` with mode 600 and fills the empty secrets (`ZENITCAST_ENCRYPTION_KEY`, `POSTGRES_PASSWORD`,
`ZENITCAST_SETUP_KEY`); secrets that are already set are never replaced. It pins `ZENITCAST_VERSION` to the newest
`vX.Y.Z` on ghcr.io (`edge` with a notice while there is none; never a downgrade), runs `docker compose pull` and
`up -d`, waits for `/readyz` (`ZENITCAST_SETUP_WAIT`, default 180 s) and prints the `/setup` address and the setup
key. A fresh `.env` is refused when the volume `zenitcast_postgres-data` already exists, because new keys would not
open the stored data. Options (`--help`): `--domain HOST`, `--port N`, `--version TAG`, `--external-db`
(URLs asked or taken from `ZENITCAST_DATABASE_URL`/`ZENITCAST_REDIS_URL`), `--dir DIR`, `--yes`, and the actions
`--status` and `--backup`. Running it again updates the installation: database backup first (a stopped bundled
PostgreSQL is started for it; a failed dump aborts), then the newest release.

`.env` holds `COMPOSE_FILE=compose.json` and `COMPOSE_PROFILES`, so plain `docker compose up -d`, `docker compose
logs app` and so on work in that directory without `-f` or `--profile`. Profiles:

| Profile | Starts | Use |
|---|---|---|
| `deps` (default) | PostgreSQL 17 and Redis | bundled databases; empty `COMPOSE_PROFILES` (and set `ZENITCAST_DATABASE_URL`, `ZENITCAST_REDIS_URL`) to use your own |
| `proxy` | Caddy 2 on ports 80 and 443 | HTTPS for `ZENITCAST_DOMAIN` with a Let's Encrypt certificate; `COMPOSE_PROFILES=deps,proxy` |

Manual setup without the script: `cp example.env .env`, fill in `ZENITCAST_ENCRYPTION_KEY`
(`openssl rand -base64 32`), `POSTGRES_PASSWORD` (`openssl rand -hex 24`, required by the compose file) and
`ZENITCAST_SETUP_KEY`, then `docker compose up -d`. Compose checks `POSTGRES_PASSWORD` even when the `deps`
profile is off: with an external database, set any non-empty dummy value. An existing bundled database that was
created without `POSTGRES_PASSWORD` (older releases fell back to `zenitcast`) keeps that password: set
`POSTGRES_PASSWORD=zenitcast`, not a new random value, because PostgreSQL only applies the variable when it creates
the volume.

`POSTGRES_PASSWORD` is inserted into the database URL as is, so use URL-safe characters only (`openssl rand -hex 24`).
In your own `ZENITCAST_DATABASE_URL`, percent-encode reserved characters in the user name and password (`@` → `%40`,
`/` → `%2F`, `:` → `%3A`, `#` → `%23`, `?` → `%3F`); the start check reports an unparsable URL without quoting it, so
the password does not end up in the log.

### Network: loopback by default, Caddy or your own proxy

The app port is published as `${ZENITCAST_HTTP_BIND}:${ZENITCAST_HTTP_PORT}:8080`, by default
`127.0.0.1:8080`: the web UI is reachable on the host only (or through an SSH tunnel), never as plain HTTP on all
interfaces. Choose one way in front of it:

- **Bundled Caddy** (`setup.sh --domain cast.example.org`): sets `ZENITCAST_DOMAIN`,
  `ZENITCAST_PUBLIC_URL=https://cast.example.org`, `ZENITCAST_TRUSTED_PROXIES` to the compose subnet and adds `proxy`
  to `COMPOSE_PROFILES`. The DNS record must point to the host and ports 80 and 443 must be reachable.
- **Your own reverse proxy on the host:** keep the loopback bind and proxy to `127.0.0.1:8080`. It connects from the
  gateway of the compose network, so set `ZENITCAST_TRUSTED_PROXIES` to that address or to the subnet.
- **Plain HTTP on all interfaces** (tests only): `ZENITCAST_HTTP_BIND=0.0.0.0`. Installations from before this default
  that were reached from outside need this line, or a proxy, after the update.

The default network has the fixed subnet `ZENITCAST_SUBNET` (`172.28.83.0/24`), so `ZENITCAST_TRUSTED_PROXIES` can
name it (`ZENITCAST_TRUSTED_PROXIES=172.28.83.0/24`). Change it if it collides with a network of the host.

The proxy must forward WebSocket upgrades on `/api/ws/` (install and login consoles) and allow request bodies up to
17 MB (credential archives). Minimal nginx server block (TLS settings omitted):

```nginx
server {
    listen 443 ssl;
    server_name cast.example.org;
    client_max_body_size 17m;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
    location /api/ws/ {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_read_timeout 3600s;
    }
}
```

The compose file runs app and worker read-only with `/tmp` as tmpfs, drops all capabilities and mounts the named
volume `zenitcast-data` at `/data` on the worker only; `./presets` is mounted read-only at `/data/presets` in both
(extra presets, see [Installing and logging in the CLIs](#installing-and-logging-in-the-clis)). Caddy also runs
read-only with only `NET_BIND_SERVICE`.

Update: run `setup.sh` again, or change `ZENITCAST_VERSION` in `.env` after a backup (see
[Backup and restore](#backup-and-restore)), then `docker compose pull && docker compose up -d`.

### Stop grace period

The app runs the scheduler. On shutdown (SIGTERM) it does not abort a publish that is already talking to a platform:
the platform has usually posted already, and an aborted call would be retried and could post twice. One connector call
is bounded by the publish timeout (60s, `schedule.DefaultPublishTimeout`), followed by a few database updates. The
shipped deployments therefore give the app **90s** before it is killed: `stop_grace_period: 90s` in the compose file,
`terminationGracePeriodSeconds: 90` in `30-deployment-app.json` and fixed in `deploy/helm/zenitcast/templates/deployment-app.yaml`
(not configurable via values; the worker keeps 60s). Do not lower the app's value below about 80s; a test
(`internal/schedule/deploy_grace_test.go`) checks the shipped files.

## Kubernetes

Manifests in [`deploy/k8s/`](../deploy/k8s) (JSON, applied with `kubectl apply -f`):

| File | Object |
|---|---|
| `00-namespace.json` | Namespace `zenitcast` (Pod Security Standard `restricted`) |
| `20-pvc.json` | PVC `zenitcast-data` (RWO, 5 Gi) for the worker |
| `30-deployment-app.json` | Deployment `app` (scalable, rolling update) |
| `31-deployment-worker.json` | Deployment `worker` (`replicas: 1`, `strategy: Recreate`) |
| `40-service.json` | Service `app` (port 80 → 8080) |
| `50-ingress.json` | Ingress with placeholder host `zenitcast.example.com` |
| `60-62-networkpolicy-*.json` | default deny; app: DNS, PostgreSQL, Redis, HTTPS; worker: DNS, Redis, HTTPS only; metrics port 9090 only from inside the cluster |
| `templates/secret.json` | Secret template **without values** (not applied by `kubectl apply -f deploy/k8s/`) |
| `templates/presets-configmap.json` | example ConfigMap `zenitcast-presets` with extra presets (optional, not applied by `kubectl apply -f deploy/k8s/`) |

Both pods run as uid 10001 with `runAsNonRoot`, `readOnlyRootFilesystem`, no capabilities, `RuntimeDefault` seccomp
and an `emptyDir` at `/tmp`. Probes: startup and liveness on `/healthz`, readiness on `/readyz`; the startup probe allows 600s because the app
runs migrations (and may wait up to 300s for another replica's migration lock) before it listens. Both serve
`/metrics` on the separate container port `metrics` (9090, `ZENITCAST_METRICS_ADDR`), which the NetworkPolicies
open only to in-cluster sources and which neither the Service nor the Ingress exposes.

Steps:

```sh
kubectl apply -f deploy/k8s/00-namespace.json

# Create the secret outside of git (or use Sealed Secrets / External Secrets / SOPS with templates/secret.json):
kubectl -n zenitcast create secret generic zenitcast \
  --from-literal=database-url='postgres://zenitcast:...@postgres.db.svc:5432/zenitcast?sslmode=require' \
  --from-literal=redis-url='redis://:...@redis.cache.svc:6379/0' \
  --from-literal=encryption-key="$(openssl rand -base64 32)" \
  --from-literal=setup-key="$(openssl rand -hex 24)"
# optional: --from-literal=github-token='github_pat_...'   (changelog source)

# Adjust before applying: image tag, ZENITCAST_PUBLIC_URL, Ingress host/TLS/class,
# ZENITCAST_TRUSTED_PROXIES (pod CIDR of your ingress controller, e.g. 10.244.0.0/16),
# NetworkPolicy destinations of your PostgreSQL and Redis.
kubectl apply -f deploy/k8s/
kubectl -n zenitcast rollout status deploy/app deploy/worker      # deploy/k8s manifests
```

For your own installation you only need to change the image tag, the public URL, the Ingress host and the Secret.
Keep these changes in your own GitOps repository (for example a Kustomize overlay that references this directory);
nothing installation-specific belongs in this repository.

The NetworkPolicies allow PostgreSQL (5432) and Redis (6379) to any in-cluster pod and private address ranges.
Narrow the `to` selectors to your actual instances. The worker needs outbound HTTPS to the LLM vendors and to the
CLI installers' download hosts.

The app can be scaled (`kubectl -n zenitcast scale deploy/app --replicas=2` for the deploy/k8s manifests,
`app.replicaCount` in the Helm chart when `app.persistence.enabled=false` or `app.persistence.existingClaim`
references a `ReadWriteMany` PVC); the scheduler claims entries with conditional updates, so posts are not
published twice. Do **not** scale the worker.

## Helm

The chart in [`deploy/helm/zenitcast`](../deploy/helm/zenitcast) installs ZenitCast with one command. Besides the
objects of the manifests above (app and worker Deployments, Service, NetworkPolicies, worker PVC, ServiceAccount,
optional Ingress and `PodMonitor`) it runs, by default, a single-instance PostgreSQL 17 (official image, PostgreSQL
License) and Valkey 8 (Redis-compatible, BSD-3-Clause) as StatefulSets and generates the Secret with the encryption
key, the setup key and the service passwords.

[`deploy/install.sh`](../deploy/install.sh) wraps it: it checks `kubectl`, `helm` (3.14+) and cluster access, creates
the namespace with the Pod Security Standard `restricted`, runs `helm upgrade --install --reset-then-reuse-values
--wait`, checks the result with `helm test`, and prints the URL (or the port-forward command), the setup key and
where the encryption key lives with the backup command. It writes no secrets to files. It needs no checkout:

```sh
curl -fsSL https://raw.githubusercontent.com/Zenit-Hosting-de/ZenitCast/main/deploy/install.sh | bash
```

With a terminal it asks for the namespace, the access mode, and for an Ingress the host and TLS, then shows a
summary with the equivalent non-interactive command and asks before installing. Answers are read from `/dev/tty`
(`ZENITCAST_INSTALL_TTY`), so this also works with `curl | bash`. Options answer the matching question in advance;
`-y`/`--yes` asks nothing and uses defaults, as does a run without a terminal (CI). To read the script first,
download it with `curl -fsSLO …`, read it, then run `bash install.sh`.

Access modes (the menu lists what the cluster has):

| Mode | Options | Address printed at the end |
|---|---|---|
| Ingress | `--domain HOST`, `--ingress-class NAME`, and one of `--cert-manager-issuer NAME`, `--tls-secret NAME`, `--tls-upstream`, `--no-tls` | `https://HOST` (`http://HOST` with `--no-tls`) |
| NodePort | `--service-type NodePort` and/or `--node-port N` (30000-32767) or `auto` | `http://<node ExternalIP, else InternalIP>:<port>` |
| LoadBalancer | `--service-type LoadBalancer` | `http://<external IP or hostname>` once assigned |
| none | `--no-ingress` with the default `--service-type ClusterIP` | the `kubectl port-forward` command |

- The menu offers each IngressClass of the cluster (the default class is preselected), then NodePort, LoadBalancer
  and none. For TLS it offers each cert-manager ClusterIssuer (marked "(not ready)" when it is not Ready), an
  existing TLS Secret, TLS terminated in front of the cluster, or no TLS.
- **TLS choice.** A new install with `--domain` and no TLS option takes the only Ready ClusterIssuer if there is
  exactly one (and names it in the summary); otherwise it stops with "choose TLS: ...". `--tls-upstream` is for TLS
  that ends in front of the cluster (e.g. a cloud load balancer): no TLS on the Ingress, public URL `https://HOST`.
  Before installing, a given issuer is checked (cert-manager missing or issuer unknown: abort; not Ready: warning),
  and `--tls-secret` warns if no Secret of type `kubernetes.io/tls` with that name exists. After the install the
  script waits for the cert-manager Certificate up to `ZENITCAST_INSTALL_CERT_WAIT` seconds (default 180); on a
  timeout it only warns and prints the Certificate message, `kubectl describe certificate` and the pending
  challenges (usually DNS).
- **IngressClass.** The class is always passed as `ingress.className`: `--ingress-class` (must exist), else on an
  upgrade the current class, else the cluster default class, else the only class (with a warning). With several
  classes and no default it warns and sets none. After the install it waits up to `ZENITCAST_INSTALL_LB_WAIT` seconds
  (default 120) for an Ingress address and warns if none appears.
- `--domain` sets `ingress.enabled=true`, `ingress.host` and `publicUrl` (`https://HOST`, `http://HOST` with
  `--no-tls`). TLS and class options need `--domain`; `--domain` cannot be combined with `--no-ingress`. On an
  upgrade with `--domain` but no TLS option, the TLS of the installed release is kept and decides the scheme: read
  from `helm get values`, a ClusterIssuer or TLS Secret gives `https://`, an Ingress without TLS gives `http://`
  (`https://` if its public URL already was https, i.e. TLS ends in front of the cluster). Explicit options win.
- `publicUrl` always follows the access mode, also on upgrades and with `--reconfigure`, so no stale
  `https://old-host` of an earlier Ingress stays behind. Without an Ingress and without `--public-url`, the access
  mode `none` resets it to the chart default (`http://localhost:8080`); `--no-ingress` alone on an upgrade keeps a
  NodePort or LoadBalancer and its address. A `publicUrl` in a `--values` file counts like `--public-url`. With
  NodePort and LoadBalancer the address is known only after the install: the script then sets `publicUrl` to
  `http://<node address>:<port>` or `http://<external address>` with a second `helm upgrade --reuse-values --set-string publicUrl=…` (with a terminal
  it asks `Set public URL to …? [Y/n]`; `--yes` sets it unless `--public-url` was given). If the address cannot be
  found (e.g. no LoadBalancer yet), it prints a ready command with `--public-url URL`; set it before connecting OAuth
  platforms, because the callbacks need it. A public URL of your own on an upgrade without access options is kept.
- Chart values behind the options: `ingress.*`, `publicUrl`, `service.type`, `service.nodePort`; see the
  [chart README](../deploy/helm/zenitcast/README.md#access).

Chart version: in a checkout the default is the checkout's chart. Otherwise the script takes the newest release
from `oci://ghcr.io/zenit-hosting-de/charts/zenitcast` and, while there is none, the newest pre-release (the same as
`--devel`, i.e. the newest `-edge` build of `main`). `--version X.Y.Z` picks a version; `--version` and `--devel`
cannot be combined. The version found is passed to Helm explicitly and shown in the summary.

Upgrades: when the release exists, a run is an upgrade with `--reset-then-reuse-values`, so earlier settings are
kept. The access questions are skipped and the access stays as it is, unless you pass access options or
`--reconfigure` (ask the access questions again).

Upgrades show "Chart: A -> B (app X -> Y)" in the summary and warn about a downgrade. Before `helm upgrade` the
script dumps the bundled PostgreSQL to `./zenitcast-NAMESPACE-YYYY-MM-DD-HHMM.dump` (mode 600, never overwritten;
with a terminal it asks, `--yes` dumps). `--backup FILE` chooses the file, `--no-backup` skips the dump; the two
cannot be combined. A failed or empty dump aborts the upgrade. With `--external-db` it prints a reminder to back up
the database yourself. `--dry-run` only prints the command.

If `helm upgrade --install` fails, the script prints a diagnosis and exits 1: pods and PVCs of the release, every pod
that is not Ready with its waiting reason (and the scheduling message of Pending pods), the last Warning events,
`helm history`, and the likely fix: a Pending PVC needs a StorageClass (`--values`), `ImagePullBackOff` needs
`--pull-secret`, `--image-tag` or `--devel`, `CrashLoopBackOff` means reading `kubectl logs deploy/zenitcast-app`,
and with an external database the NetworkPolicy egress (private ranges, ports 5432 and 6379). When `/readyz`
reports `"encryption_key":"mismatch"`, it points to `zenitcast admin check-key` (see
[Encryption key check](#encryption-key-check)).

**Interrupted releases.** A release left in `pending-install` is refused with the hint `helm uninstall zenitcast -n
NAMESPACE` (nothing was installed completely; the kept Secret and volumes stay); `pending-upgrade` or
`pending-rollback` is refused with `helm rollback zenitcast -n NAMESPACE`, which returns to the last deployed
revision. Then run the script again.

After every install or upgrade the script runs `helm test zenitcast -n NAMESPACE` (the app reports ready with database
and Valkey reachable). If it fails, the script prints the commands for the logs of the test pod and the app and exits
non-zero; `--skip-test` skips the check.

At the end it prints the address, the setup key (or "Setup already done" when an admin account exists), the OAuth
redirect URLs `<publicUrl>/api/oauth/{linkedin,x,reddit,meta}/callback` (Mastodon registers itself) with a warning
when an `http://` URL is not localhost, and the Secret backup command.

Status and removal (these take only `--namespace`, `--yes` and `--dry-run`):

- `--status` shows release, revision and state, chart and app version, the pods and the address of the web UI;
  it exits non-zero when the release is missing or not `deployed`.
- `--uninstall` runs `helm uninstall --wait` after a confirmation (`--yes` skips it; without a terminal `--yes` is
  required). It keeps the generated Secret (`helm.sh/resource-policy: keep`, holds the encryption key) and the PVCs
  of PostgreSQL and Valkey, lists them and prints the exact `kubectl` commands to back up and delete them. It also
  removes the leftover `helm test` pod.
- `--uninstall --purge` deletes that Secret, the PVCs and the namespace as well: all data is lost. With a terminal
  you confirm by typing the namespace name; without one, `--purge --yes` is needed (`--yes` alone never purges).
  System namespaces (`default`, `kube-*`) are never deleted, and neither is a namespace that holds anything else:
  another Helm release, pods or PVCs without the release label, or a Secret with an `encryption-key` that the chart
  did not generate (e.g. the `--external-db` Secret, which is never touched). A namespace without any ZenitCast
  release, Secret or volume is left alone.

```sh
./deploy/install.sh                                    # guided; bundled services
./deploy/install.sh --domain cast.example.org --ingress-class nginx --cert-manager-issuer letsencrypt --yes
./deploy/install.sh --service-type NodePort --node-port 30080 --yes
./deploy/install.sh --service-type LoadBalancer --yes
./deploy/install.sh --external-db zenitcast-prod       # managed PostgreSQL/Redis, see below
./deploy/install.sh --reconfigure                      # upgrade and choose the access again
./deploy/install.sh --status                           # release, versions, pods, address
./deploy/install.sh --uninstall                        # keeps Secret and database volumes
./deploy/install.sh --uninstall --purge                # removes everything, all data is lost
make install ARGS="--dry-run"                          # same via make; --help lists all options
```

Other options: `--namespace` (default `zenitcast`), `--public-url URL`, `--image-tag`, `--external-db SECRET`,
`--pull-secret`, `--values FILE`, `--backup FILE`, `--no-backup`, `--skip-test`, `--dry-run`. With Helm directly:

```sh
kubectl create namespace zenitcast
kubectl label namespace zenitcast pod-security.kubernetes.io/enforce=restricted
helm upgrade --install zenitcast deploy/helm/zenitcast -n zenitcast --reset-then-reuse-values --server-side=false --wait --timeout 10m
helm test zenitcast -n zenitcast --logs
kubectl -n zenitcast get secret zenitcast -o jsonpath='{.data.setup-key}' | base64 -d; echo
(umask 077; kubectl -n zenitcast get secret zenitcast -o json | jq 'del(.metadata.resourceVersion,.metadata.uid,.metadata.creationTimestamp,.metadata.managedFields)' > zenitcast-secret-backup.json)   # keep outside the cluster
```

Every pod meets the Pod Security Standard `restricted`. The bundled PostgreSQL accepts connections only from the app,
Valkey only from app and worker. Generated values are read back on every upgrade and never change; the Secret
(`helm.sh/resource-policy: keep`) and the PVCs of PostgreSQL and Valkey survive `helm uninstall` (and
`install.sh --uninstall`) on purpose. To remove them deliberately: `./deploy/install.sh --uninstall --purge`, or
`kubectl -n zenitcast delete secret zenitcast` and
`kubectl -n zenitcast delete pvc data-zenitcast-postgresql-0 data-zenitcast-redis-0` (always both: an old database
cannot be read with a new encryption key and password).

**Ingress defaults.** `ingress.nginxAnnotations` adds the ingress-nginx annotations for 17m request bodies and
one-hour timeouts on the login console WebSocket. The default `name` adds them when `ingress.className` contains
`nginx`; `install.sh` sets `true` or `false` from the controller of the chosen IngressClass. `auto` looks up the
controller (`k8s.io/ingress-nginx`) in the cluster and needs `get`/`list` on the cluster-scoped IngressClasses,
which a namespace admin lacks (helm then fails with "forbidden"); `true` or `false` force it. With an Ingress and an empty `trustedProxies`, the app trusts
`X-Forwarded-For` from `10.0.0.0/8,172.16.0.0/12,192.168.0.0/16`, where ingress controller pods usually run; set
`trustedProxies` to the pod CIDR of your controller to narrow it. Without an Ingress no proxy is trusted. Details:
[chart README](../deploy/helm/zenitcast/README.md#access).

**Discord HTTP Interactions.** For Discord slash commands and interactive review buttons, expose the app over a
public HTTPS Ingress with a valid TLS certificate (`ingress.enabled=true`, `ingress.host`, `ingress.tls.*`) and
configure `https://<host>/api/discord/interactions` as the Interactions Endpoint URL in the Discord Developer
Portal. The default Ingress rule (`/` Prefix) already forwards `POST /api/discord/interactions` to the app Service.
The route is public, stateless, CSRF-exempt, and verified via Ed25519 (`X-Signature-Ed25519` and
`X-Signature-Timestamp` against the stored Discord public key) — no session cookie is required. Do not gate
`/api/discord/interactions` behind extra SSO, forward-auth, or basic-auth Ingress annotations, and ensure
`trustedProxies` / `ZENITCAST_TRUSTED_PROXIES` matches your ingress controller so IP rate limiting (`120/min`,
burst `30`) sees the real peer IP. See [DISCORD_BOT.md](DISCORD_BOT.md) and [API.md](API.md) for payload and
security details.

**App media persistence (`app.persistence`) vs. S3 object storage.** Generated and uploaded AI media assets are
stored locally under `<dataDir>/media` by default (`backend: local`). Because Compose,
`deploy/k8s/30-deployment-app.json`, and default Helm (`app.persistence.enabled=false`) run `app` with a read-only
root filesystem and no writable `/data` volume, local media writes require either a writable `/data` mount or S3
object storage:

- **S3 object storage (recommended for multi-replica HA):** Configure `s3` (or `hybrid`) storage in the web UI so
  media persists across restarts and stays accessible from every replica while keeping `strategy: RollingUpdate`.
- **Optional app PVC (`app.persistence`):** Set `app.persistence.enabled=true` to mount a PVC at
  `app.persistence.mountPath` (default `/data`, passed as `ZENITCAST_DATA_DIR`). Supported keys in
  `values.schema.json` are `enabled`, `size` (default `5Gi`, ignored when `existingClaim` is set), `mountPath`,
  and `existingClaim`. There are no per-component `app.persistence.storageClass` or `app.persistence.accessModes`
  fields: the chart-managed PVC `<fullname>-app-data` always uses the top-level `storageClass` (cluster default
  when empty) and `ReadWriteOnce`. Enabling `app.persistence` switches the app Deployment to `strategy: Recreate`
  for safe `ReadWriteOnce` detachment/attachment. Without `existingClaim`, rendering fails when
  `app.replicaCount > 1`; to run multiple replicas with a PVC, supply an existing `ReadWriteMany` PVC via
  `app.persistence.existingClaim`. Like the worker PVC, `<fullname>-app-data` is deleted on `helm uninstall`.

The bundled services suit small installations. For production use a managed PostgreSQL (with its own backups) and
Redis/Valkey: create a Secret with `database-url`, `redis-url`, `encryption-key` (optional `setup-key`,
`github-token`), as for the plain manifests, and pass it with `--external-db` (chart values:
`postgresql.enabled=false`, `redis.enabled=false`, `secrets.existingSecret`). Narrow
`networkPolicy.postgresEgress` / `redisEgress` to your instances. With `helm template` or Argo CD, which cannot read
the Secret back, always use `secrets.existingSecret` instead of generated values. Chart 0.2 renamed or removed most
values of chart 0.1; the [chart README](../deploy/helm/zenitcast/README.md#upgrading-from-chart-01) lists the
mapping. An installation with a Secret created with kubectl keeps working: the chart never takes over a Secret it
did not create.

Backup and restore of the bundled PostgreSQL and the Secret, also into a new cluster: see
[Backup and restore](#backup-and-restore).

Upgrade with `./deploy/install.sh --version X.Y.Z` (or `helm upgrade ... --reset-then-reuse-values
--server-side=false`) after a database backup (see [Updates and rollback](#updates-and-rollback)).
`--reset-then-reuse-values` keeps your overrides while adopting the new chart's default `image.digest` and newly
added options; on **Helm 4**, `--server-side=false` avoids server-side apply (SSA) volume and field conflicts
during upgrades. The bundled PostgreSQL stays on major version 17; a new major version needs a dump and restore.

Every release also publishes the chart as a signed OCI artifact, with chart version `X.Y.Z` and the release image
pinned by digest:

```sh
cosign verify ghcr.io/zenit-hosting-de/charts/zenitcast:X.Y.Z \
  --certificate-identity-regexp '^https://github.com/Zenit-Hosting-de/ZenitCast/\.github/workflows/pipeline\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
helm upgrade --install zenitcast oci://ghcr.io/zenit-hosting-de/charts/zenitcast --version X.Y.Z -n zenitcast ...
```

The image tag defaults to the chart's `appVersion` (the published chart pins the image by digest instead). As in the
manifests, the worker gets no database URL and no encryption key.
All values are listed in the [chart README](../deploy/helm/zenitcast/README.md). CI runs `helm lint` and validates
the rendered output with `kubeconform`.

## Installing and logging in the CLIs

The image contains no LLM CLI. Install them in the UI under **LLM → Adapter** (admin only):

1. Click "Installieren", read the vendor's terms and confirm. The worker runs the preset's install command and puts
   the CLI into `/data/tools`. Output is streamed live.
2. Click "Anmelden". A terminal session (PTY) runs the preset's login command, e.g. `claude setup-token`. Follow the
   instructions and paste the code back into the console. The session ends after 10 minutes at the latest.
   `claude setup-token` stores no login data: it prints a long-lived token that you enter via "Token hinterlegen"
   (passed to the CLI as `CLAUDE_CODE_OAUTH_TOKEN`).
3. Alternatives: upload the CLI config directory as an archive ("Zugangsdaten hochladen"), or enter a long-lived
   token ("Token hinterlegen") if the CLI supports it. The app hands a stored token to the worker with every job and
   health probe (also after a worker restart); it is never written to the worker volume. The CLI gets it as
   `CLAUDE_CODE_OAUTH_TOKEN` for the `claude` preset and as `ZENITCAST_CLI_TOKEN` for every other preset.
4. The adapter state changes to `UP` once the health probe succeeds. While an adapter is `NOT_LOGGED_IN` or
   `UNREACHABLE`, the UI shows the reason of the last probe ("Letzte Prüfung", stored redacted and cut to 300
   characters) and the next step.

**Credential archives.** CLIs run with `HOME=/data/cli-home`. The preset field `credentials.dir` names the CLI's
config directory relative to that HOME; the archive replaces it:

| Preset | `credentials.dir` | Archive example | Lands in |
|---|---|---|---|
| `claude` | `.claude` | `tar czf claude.tgz -C ~ .claude` (or the content of `~/.claude`) | `/data/cli-home/.claude/` |
| `antigravity` | empty (open, see F7) | `tar czf agy.tgz -C ~ <config dirs>` with paths relative to `~` | merged into `/data/cli-home/` |

With an empty `credentials.dir` the archive is merged into HOME file by file (existing files of the same name are
replaced, nothing else is removed); entries below `.local/bin` are rejected. Absolute paths, `..`, links and special
files are always rejected, and the size and file count are limited. Unless `ZENITCAST_ALLOW_CUSTOM_COMMANDS=true` is
set, configuration files that make a CLI or shell run commands are dropped from the archive (e.g.
`.claude/settings.json`, `.claude/settings.local.json`, `.claude/plugins/`, `.claude.json`, `.gemini/settings.json`,
`.gemini/antigravity-cli/settings.json`, shell startup files, `.gitconfig`, `.curlrc` and `.wgetrc`). The target directory of the `antigravity` preset is
still open (F7) until the CLI's config location is confirmed. Changing `credentials.dir` in an adapter override counts
as a custom command (`ZENITCAST_ALLOW_CUSTOM_COMMANDS`).

Manual fallback:

```sh
docker compose exec worker claude                                # Compose
kubectl -n zenitcast exec -it deploy/zenitcast-worker -- claude  # Helm / install.sh, release zenitcast
kubectl -n zenitcast exec -it deploy/worker -- claude            # deploy/k8s manifests
```

Additional presets are JSON files (`<id>.json`) in `/data/presets/`. With separate app and worker containers the app
validates adapter configurations against its own `ZENITCAST_DATA_DIR/presets/`, so an extra preset must be present
in both. The deployment files therefore mount one shared, read-only presets directory at `/data/presets` in app and
worker (it hides `/data/presets` on the worker volume, so move files you put there before):

- **Compose:** the directory `deploy/compose/presets/` next to `compose.json` (bind mount, empty by default).
- **Kubernetes manifests:** the ConfigMap `zenitcast-presets`, mounted as `optional`, so the pods start without it.
  [`templates/presets-configmap.json`](../deploy/k8s/templates/presets-configmap.json) is an example; apply your own
  with `kubectl apply -f` or `kubectl -n zenitcast create configmap zenitcast-presets --from-file=my-cli.json`.
- **Helm:** `presets` (file name to JSON, rendered into a ConfigMap); default none.

Presets are read at startup: restart app and worker after changes. Without extra presets only the built-in ones are
available. Commands outside presets are rejected
unless `ZENITCAST_ALLOW_CUSTOM_COMMANDS=true` is set on app and worker, which allows anyone with admin access to the UI to run
arbitrary commands in the worker. Without it, adapters also cannot use `extraArgs`, override `invoke.args` or
`invoke.modelArg`, or add environment variables the preset does not define (values of defined ones, such as a pinned
version, may be changed).

Check the vendor's terms for automated, server-side use of the CLI before enabling an adapter (see README, legal
notes).

## Health and monitoring

| Endpoint | Purpose |
|---|---|
| `GET /healthz` | liveness: the process is running (independent of CLIs and limits) |
| `GET /readyz` | readiness: app checks PostgreSQL, Redis and the encryption key (`checks.encryption_key`: `ok`, `mismatch` or `unavailable`, see [Encryption key check](#encryption-key-check)); worker checks Redis. 503 when a check fails |
| `GET /metrics` | Prometheus metrics, e.g. `zenitcast_llm_calls_total`, `zenitcast_llm_duration_seconds` (on `ZENITCAST_METRICS_ADDR` when set) |
| `GET /api/health/llm` | per-adapter state (`UP`, `PAUSED`, `NOT_LOGGED_IN`, ...) |

The image's `HEALTHCHECK` runs `zenitcast healthcheck`, which queries the local `/healthz`.

`/api/health/llm` is public for monitoring, but anonymous callers get only the overall `status` (`UP`, `DEGRADED`,
`DOWN`) and `adapter` and `health` per adapter; the installed version, pause end and last probe time need a valid
session.

**Docker Compose:** `example.env` and `setup.sh` set `ZENITCAST_METRICS_ADDR=:9090`, so `/metrics` is served on port
9090 inside the compose network only (scrape `http://app:9090/metrics` and `http://worker:9090/metrics` from a
container on that network); `compose.json` does not publish the port. The bundled Caddy also answers `/metrics` and
`/metrics/*` with 404. When `setup.sh` adds the variable to an existing `.env`, it prints a warning; set
`ZENITCAST_METRICS_ADDR=` (empty) to keep `/metrics` on the web port, where Caddy still blocks it.

**Separate metrics port.** Set `ZENITCAST_METRICS_ADDR=:9090` (app and worker) to serve `/metrics` only on that
port. The main listener then answers `/metrics` with 404, so a reverse proxy or ingress in front of port 8080 can
no longer expose it by accident. Publish the metrics port only to the internal network and let Prometheus scrape it
there. The Kubernetes manifests already set it and name the container port `metrics`; example for the Prometheus
Operator:

```json
{
  "apiVersion": "monitoring.coreos.com/v1",
  "kind": "PodMonitor",
  "metadata": { "name": "zenitcast", "namespace": "zenitcast" },
  "spec": {
    "selector": { "matchLabels": { "app.kubernetes.io/name": "zenitcast" } },
    "podMetricsEndpoints": [ { "port": "metrics", "path": "/metrics" } ]
  }
}
```

Without the operator, annotate the pod templates with `prometheus.io/scrape: "true"` and `prometheus.io/port: "9090"`.
The NetworkPolicies allow port 9090 from every namespace; narrow that rule to your Prometheus namespace.

## Backup and restore

Back up the database **and** the encryption key, and keep them together: the dump without the key cannot decrypt the
stored tokens, and a different key makes the app unready (see [Encryption key check](#encryption-key-check)).

| What | Where | How |
|---|---|---|
| Database | PostgreSQL | `pg_dump -Fc`; restore with `pg_restore --clean --if-exists` (commands below) |
| Encryption key | Compose: `.env`; Helm: the Secret `zenitcast`; otherwise your secret store | back it up separately; the database dump is useless for secrets without it |
| CLI installations and logins | worker volume `/data` | volume snapshot, or `tar` of `/data/cli-home` and `/data/presets` (CLIs in `/data/tools` can be reinstalled from the UI) |
| Configuration | database | additionally exportable as one JSON file in the UI (Einstellungen → Export) |

Redis only holds queues, caches and short-lived state; it is rebuilt from PostgreSQL on start and does not need a
backup. Treat the worker volume as sensitive: it contains the CLIs' login credentials.

### Docker Compose

In the installation directory (the bundled PostgreSQL, profile `deps`):

```sh
docker compose exec -T postgres sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc' > zenitcast-$(date +%F).dump
cp .env zenitcast-$(date +%F).env      # the key belongs to the dump; keep both private
```

`setup.sh --backup` does the same: it writes `backups/zenitcast-<date>.dump` and a copy of `.env` (both mode 600 in a
mode 700 directory) and removes a partial dump. Every run of `setup.sh` on an existing installation (an update) makes
this backup first. Restore, with the `.env` that belongs to the dump in place:

```sh
docker compose stop app
docker compose exec -T postgres sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists' < zenitcast-2026-12-09.dump
docker compose start app
docker compose exec app zenitcast admin check-key
```

Worker volume:

```sh
docker compose stop worker
docker run --rm -v zenitcast_zenitcast-data:/data -v "$PWD":/backup debian:trixie-slim \
  tar czf /backup/zenitcast-data.tgz -C /data --exclude=./tools .
docker compose start worker
```

### Kubernetes Secret

With the Helm chart or `install.sh` the encryption key lives in the Secret `zenitcast` (release `zenitcast`). Back
it up right after the installation and keep the file outside the cluster:

```sh
(umask 077; kubectl -n zenitcast get secret zenitcast -o json | jq 'del(.metadata.resourceVersion,.metadata.uid,.metadata.creationTimestamp,.metadata.managedFields)' > zenitcast-secret-backup.json)
```

The `jq` filter removes the cluster-specific metadata, so `kubectl -n zenitcast apply -f zenitcast-secret-backup.json`
restores it in this or a new cluster. `install.sh` and the chart notes print the same command (without `jq`,
`install.sh` prints a `go-template` export to `zenitcast-secret-backup.env` and a `kubectl create secret generic
--from-env-file` restore instead).

### Bundled PostgreSQL in Kubernetes

`install.sh` dumps it before every upgrade (see [Helm](#helm)). By hand:

```sh
kubectl -n zenitcast exec zenitcast-postgresql-0 -- \
  sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc' > zenitcast.dump
```

Restore into the running instance: stop the app, restore, bring back the same replica count:

```sh
replicas="$(kubectl -n zenitcast get deploy/zenitcast-app -o jsonpath='{.spec.replicas}')"
kubectl -n zenitcast scale deploy/zenitcast-app --replicas=0
kubectl -n zenitcast exec -i zenitcast-postgresql-0 -- \
  sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists' < zenitcast.dump
kubectl -n zenitcast scale deploy/zenitcast-app --replicas="$replicas"
```

### Restore to a new cluster

Needs both backups: `zenitcast-secret-backup.json` and `zenitcast.dump`. Install with the same release name as
before: the chart finds the Secret by its name and keeps its keys.

```sh
# 1. namespace and the old Secret (encryption key and database password)
kubectl create namespace zenitcast
kubectl label namespace zenitcast pod-security.kubernetes.io/enforce=restricted
kubectl -n zenitcast apply -f zenitcast-secret-backup.json
# 2. install with the same release name and options as before
curl -fsSL https://raw.githubusercontent.com/Zenit-Hosting-de/ZenitCast/main/deploy/install.sh | bash -s -- ...
# 3. stop the app, saving its replica count, and restore the dump
replicas="$(kubectl -n zenitcast get deploy/zenitcast-app -o jsonpath='{.spec.replicas}')"
kubectl -n zenitcast scale deploy/zenitcast-app --replicas=0
kubectl -n zenitcast exec -i zenitcast-postgresql-0 -- \
  sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists' < zenitcast.dump
# 4. start the app again with the saved replica count
kubectl -n zenitcast scale deploy/zenitcast-app --replicas="$replicas"
kubectl -n zenitcast rollout status deploy/zenitcast-app
# 5. check: /readyz must report "encryption_key":"ok", check-key must exit 0
kubectl -n zenitcast exec deploy/zenitcast-app -- curl -fsS http://127.0.0.1:8080/readyz; echo
kubectl -n zenitcast exec deploy/zenitcast-app -- zenitcast admin check-key
```

If `check-key` reports a mismatch, the Secret does not belong to the dump: apply the matching backup and restart the app
(`kubectl -n zenitcast rollout restart deploy/zenitcast-app`).

### External database and own schema

For a managed PostgreSQL use its own backups, or `pg_dump -Fc "$ZENITCAST_DATABASE_URL" > zenitcast.dump` and
`pg_restore --clean --if-exists -d ...`. With an own schema (`search_path` in `ZENITCAST_DATABASE_URL`), `pg_dump` and
`pg_restore` reject that URL (`invalid URI query parameter: "search_path"`). Give them the URL without `search_path`
and limit the dump to the schema, e.g. `pg_dump -Fc -n zenitcast "postgres://user:pass@db:5432/shared?sslmode=require"
> zenitcast.dump`; a restore with `--clean` then only touches the objects of that schema.

### Updates and rollback

Migrations only move forward in production. The app applies pending migrations on start, and the binary has no
command to undo them: the down sections of the migration files exist for the test suite only
(`MigrateDownAll`/`MigrateTo` in `internal/store`). An older version does not know the newer schema and is not tested
against it, so do not simply start the previous image after an update.

Rolling updates (several app replicas, Kubernetes `RollingUpdate`) rely on expand-only migrations: while the new
pods migrate and start, old pods keep serving on the migrated schema. Every migration therefore only adds (tables,
nullable or defaulted columns, indexes); dropping or renaming something the previous release reads happens in a
later release (see [DEVELOPMENT.md](DEVELOPMENT.md)).

Before every update:

1. Back up the database (`pg_dump -Fc`, see above; `setup.sh` and `install.sh` do it for the bundled PostgreSQL) and
   note the running version (`zenitcast version`).
2. Update the image tag (`ZENITCAST_VERSION`, the manifests or `image.tag`) and start the new version.

To go back, stop app and worker, restore the dump taken before the update into an empty database (or with
`pg_restore --clean --if-exists`), set the previous image tag and start again. Everything written after the backup
(new drafts, publications, audit entries) is lost, so roll back only if the new version cannot be fixed forward;
posts published in the meantime stay on the platforms. Keep the encryption key unchanged across the rollback.

## Left open on purpose: repository settings and platform approvals

These points cannot be settled in code. They need a setting in the GitHub repository or an approval by a platform,
and are left open on purpose:

| Topic | What is needed | Why |
|---|---|---|
| Default branch `main` | Repository settings → default branch `main`; protect `main`, `develop` (and `release/*`) with required status checks from `pipeline.yml`, no force pushes, no deletion | The pipeline runs on `main`, `develop` and `release/*`; Dependabot targets `develop`; the pipeline releases only tagged commits on `main` or `release/*` whose checks in the same run are green. Restrict who may push `v*` tags with a tag ruleset |
| CodeQL | Keep the CodeQL default setup on (Settings → Code security → CodeQL analysis); it needs a public repository or GitHub Advanced Security | `pipeline.yml` has no CodeQL job; a second, advanced CodeQL configuration would be rejected while the default setup is on |
| Commit signing | Ruleset "Require signed commits" on `main` and `release/*`; maintainers sign with SSH or GPG keys registered on GitHub | Only GitHub can enforce it; signed tags (`git tag -s`) are recommended but not checked by the pipeline |
| LinkedIn `rw_organization_admin` | Approval of the **Community Management API** for your LinkedIn app (LinkedIn Developer Portal → Products) | ZenitCast requests only `w_organization_social r_organization_social`. These and `rw_organization_admin` (page administration and statistics) are only granted after LinkedIn approved the app for the Community Management API; without the approval the connection fails with a scope error. ZenitCast does not work around this (no scraping, no browser automation) |
