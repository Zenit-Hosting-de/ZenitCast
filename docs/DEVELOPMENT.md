# Development

## Prerequisites

- Go (version from `go.mod`)
- Node.js 24 and npm (frontend in `web/`)
- Docker with Compose (for local PostgreSQL and Redis), or your own PostgreSQL 15+ and Redis 7+
- `make` (optional; every target is a short command you can also run by hand, see `make help`)

No LLM CLI and no LLM API key is needed for development: adapter tests use the fake CLI in `tools/fakecli`.

## Repository layout

| Path | Content |
|---|---|
| `cmd/zenitcast` | main binary: roles `app`, `worker`, `all`; subcommands `migrate`, `healthcheck`, `admin`, `version` |
| `internal/` | backend packages (see [ARCHITECTURE.md](ARCHITECTURE.md), section 3) |
| `internal/web/dist` | frontend build output, embedded into the binary |
| `web/` | Angular frontend with zenit-ui |
| `defaults/` | embedded default configuration, schemas, presets, prompts, examples |
| `deploy/` | Docker Compose setup (`compose/`), Kubernetes manifests (`k8s/`), Helm chart (`helm/zenitcast/`), guided installer (`install.sh`), and scenario tests (`test/`) |

## Local PostgreSQL and Redis

With Docker, `make deps-up` starts two throwaway containers bound to `127.0.0.1`:

```sh
make deps-up      # postgres:17-alpine on 5432 (trust auth, database zenitcast_test), redis:7-alpine on 6379
make deps-down    # removes both containers (and their data)
```

Any existing PostgreSQL and Redis work as well. Create a database for tests (`createdb zenitcast_test`) and one for
running the app (`createdb zenitcast`).

## Running tests

```sh
make test                 # go test -race ./... ; integration tests are skipped
make test-integration     # with the services below
```

Integration tests read two environment variables and call `t.Skip` when they are unset:

| Variable | Example |
|---|---|
| `ZENITCAST_TEST_DATABASE_URL` | `postgres://postgres@127.0.0.1:5432/zenitcast_test?sslmode=disable` |
| `ZENITCAST_TEST_REDIS_URL` | `redis://127.0.0.1:6379` |

```sh
export ZENITCAST_TEST_DATABASE_URL='postgres://postgres@127.0.0.1:5432/zenitcast_test?sslmode=disable'
export ZENITCAST_TEST_REDIS_URL='redis://127.0.0.1:6379'
go test -race -count=1 ./...
go test -run TestScheduler ./internal/schedule/   # a single package or test
```

Rules for tests:

- **PostgreSQL:** use `internal/store/storetest`. `storetest.New(t)` creates a fresh, migrated schema with a random
  name and drops it in `t.Cleanup`, so tests and packages can run in parallel against the same database.
- **Redis:** use a unique key prefix per test (for example `"test:" + t.Name() + ":" + random`) and delete the keys
  in `t.Cleanup`. Pure unit tests can use `miniredis` instead of a real Redis.
- **LLM adapters:** run the real `CLIAdapter` against `tools/fakecli`, never against real CLIs.
- **Connectors:** test against `net/http/httptest` servers, never against real platforms.
- **Time:** inject a clock; do not call `time.Now()` directly in scheduling logic.

- **Migrations:** every file in `internal/store/migrations` needs a working `-- +goose Down` section, because
  `TestMigrateUpDownUp` runs all of them down and up again. Down migrations are for tests only; production rollback
  means restoring the backup taken before the update (see DEPLOYMENT.md, "Updates and rollback").
- **Expand-only migrations:** the `-- +goose Up` section must leave a schema that the previous release can still read
  and write, because during a rolling update old app pods keep running on the migrated database. Add tables, indexes
  and columns that are nullable or have a default (e.g. `00015_adapter_probe_message.sql`: `text NOT NULL DEFAULT
  ''`). Never drop, rename or retype a column or table that the previous release uses, and never add a `NOT NULL`
  column without a default; do that in a later release, once no running version reads the old shape.
- **Indexes on large tables:** a plain `CREATE INDEX` inside the migration transaction blocks writes to the table
  until it is built. Migrations up to `00016_account_campaign_fk_indexes.sql` do that, which is fine for the table
  sizes so far. Future index migrations on tables that can be large in production (`publication`, `platform_draft`,
  `idea`, `source_item`, `llm_call`, `audit_log`, ...) should start the file with `-- +goose NO TRANSACTION` and use
  `CREATE INDEX CONCURRENTLY IF NOT EXISTS` (and `DROP INDEX CONCURRENTLY IF EXISTS` in the Down section). Keep such a
  file to index statements only, because nothing in it runs in a transaction. A failed concurrent build leaves an
  `INVALID` index that `IF NOT EXISTS` would skip, so drop it before retrying.

Linting:

```sh
make fmt vet lint         # gofmt, go vet, staticcheck
```

Frontend tests:

```sh
cd web
npm ci
npm test
```

## Running the app locally

All roles in one process (`ZENITCAST_ROLE=all` is the default):

```sh
export ZENITCAST_DATABASE_URL='postgres://postgres@127.0.0.1:5432/zenitcast?sslmode=disable'
export ZENITCAST_REDIS_URL='redis://127.0.0.1:6379/0'
export ZENITCAST_REDIS_PREFIX='zc-dev:'
export ZENITCAST_ENCRYPTION_KEY="$(openssl rand -base64 32)"   # keep it stable if you want to keep secrets
export ZENITCAST_PUBLIC_URL='http://localhost:4200'
export ZENITCAST_SETUP_KEY='dev-setup-key'
export ZENITCAST_DATA_DIR="$PWD/tmp/data"
export ZENITCAST_LOG_FORMAT=text ZENITCAST_LOG_LEVEL=debug
make run                  # go run ./cmd/zenitcast
```

The API listens on `:8080`. Without a frontend build the embedded UI is empty; use the dev server below, or run
`make build-all` to build the frontend into `internal/web/dist` and embed it.

## Frontend dev server

```sh
cd web
npm ci
npm start                 # ng serve on http://localhost:4200
```

The dev server proxies `/api` to `http://localhost:8080` via `web/proxy.conf.json` (including the WebSocket
endpoints under `/api/ws`, with `"ws": true`). `/healthz`, `/readyz` and `/metrics` are not proxied: query them on
`:8080` directly. Session cookies work because the browser only talks to `localhost:4200`. Set `ZENITCAST_PUBLIC_URL=http://localhost:4200` so OAuth
callbacks and links point at the dev server.

A production build (`npm run build`) writes to `internal/web/dist`, which the Go binary embeds.

## Building the image

```sh
make docker               # docker build with VERSION/COMMIT build args
docker run --rm ghcr.io/zenit-hosting-de/zenitcast:$(git describe --tags --always) version
```

The Dockerfile builds the frontend in a Node stage, the binary in a Go stage (`CGO_ENABLED=0`, `-trimpath`, version
via `-ldflags "-X main.version=... -X main.commit=..."`) and copies it into a Debian slim runtime with
`ca-certificates`, `tini`, `curl`, `git`, `bash` and Node.js. It never contains LLM CLIs.

## Dependencies

- Add Go modules with `go get module@version`; only permissive licenses (MIT, BSD, ISC, Apache-2.0).
- CI checks licenses with `go-licenses` and `license-checker-rseidelsohn`.
- Dependabot opens weekly update PRs for Go, npm, GitHub Actions and the Docker base images.

## Branches

| Branch | Purpose | Published by the pipeline |
|---|---|---|
| `develop` | integration branch; feature branches and Dependabot open their pull requests here | image `develop`, chart `<version>-develop.<run>` |
| `main` | stable state; only `develop` (or a hotfix) is merged in, releases are tagged here | image `edge`, chart `<version>-edge.<run>` |
| `release/X.Y` | backports for an older minor version | image `release-X.Y` |

Feature branches are short-lived and deleted after merging; pull requests from them are checked, never published.

## Releases

1. Move the entries under **Unreleased** in `CHANGELOG.md` to a new `## [X.Y.Z] - YYYY-MM-DD` section.
2. Raise the pinned image version in the deployment files to `vX.Y.Z`: `deploy/k8s/30-deployment-app.json`,
   `deploy/k8s/31-deployment-worker.json`, the `ZENITCAST_VERSION` default in `deploy/compose/compose.json`,
   `deploy/compose/example.env` and `appVersion` in `deploy/helm/zenitcast/Chart.yaml`.
   `.github/scripts/check-deploy-version.sh vX.Y.Z` must pass.
3. Merge `develop` into `main` and wait until the pipeline is green for that commit.
4. Tag that commit and push the tag: `git tag vX.Y.Z && git push origin vX.Y.Z`.

The pipeline (`.github/workflows/pipeline.yml`) then runs all checks again for the tag and:

- **plan (release gate):** the tag is `vMAJOR.MINOR.PATCH[-PRERELEASE]`; the tagged commit is on `main` (or on a
  `release/*` branch, for backports); for stable tags the deployment files pin this version. It also decides the
  moving tags: `latest` (image) and "Latest release" (GitHub) only for the highest stable version, `X.Y` only for
  the highest patch of its minor version. A backport such as `v1.2.5` after `v1.3.0` therefore gets `v1.2.5` and
  `1.2`, never `latest`. Prereleases get only `vX.Y.Z-...`.
- **checks:** Go, Frontend, E2E, Lint and Container scan (Trivy) (CodeQL runs separately as GitHub's default setup); nothing is published unless all of them pass for exactly the
  tagged commit, and the Helm install test on kind must pass before the chart and the release.
- **image:** multi-arch image pushed by digest, signed with cosign (keyless), one SBOM per platform attested, then
  tagged.
- **binaries:** `zenitcast-linux-<arch>` with one SBOM each and `THIRD_PARTY_NOTICES.csv`.
- **chart:** the Helm chart packaged with chart version `X.Y.Z`, `appVersion` `vX.Y.Z` and the image pinned by
  digest, pushed as OCI artifact to `oci://ghcr.io/zenit-hosting-de/charts/zenitcast` and signed with cosign.
- **release:** GitHub release with the changelog section as notes, install and verify commands. Assets: binaries,
  `zenitcast-linux-<arch>.spdx.json` (binary SBOM), `zenitcast-image-linux-<arch>.spdx.json` (image SBOM), the chart
  `.tgz`, `THIRD_PARTY_NOTICES.csv`, and `SHA256SUMS` over all of them with its keyless signature
  `SHA256SUMS.sigstore.json`.

Backports: branch `release/X.Y` from the last `vX.Y.*` tag, protect it like `main` (the pipeline runs on
pushes to `release/**`), merge the fix there, raise the pinned version on that branch and tag as above.

The Dockerfile pins its base images by tag and digest; Dependabot (docker ecosystem) proposes new digests weekly.
The release part of the pipeline cannot be run locally; it is checked with `actionlint` (pipeline job "Lint").
