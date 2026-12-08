# Contributing to ZenitCast

Thanks for your interest in improving ZenitCast! This document explains how to propose changes.

## Ground rules

- Be respectful; our [Code of Conduct](CODE_OF_CONDUCT.md) applies everywhere in the project.
- Report security issues privately, never in public issues (see [SECURITY.md](SECURITY.md)).
- Keep the project principles intact: LLM access only through logged-in agent CLIs (no LLM API keys), publishing
  only through official platform APIs, nothing published without human approval by default.
- No proprietary software in the repository or image. Do not add LLM CLIs to the Dockerfile.
- No vendor- or installation-specific values in code (hostnames, webhooks, brand texts). Neutral defaults go to
  `defaults/`, brand examples to `defaults/examples/`.
- Code, comments, commit messages and documentation are in English. UI copy is German and uses the informal "du".

## Workflow

1. For larger changes, open an issue first so we can agree on the approach.
2. Fork the repository and create a branch from `develop`; open the pull request against `develop`.
3. Make your change with tests (see below) and update `CHANGELOG.md` under **Unreleased** if users will notice it.
4. Open a pull request. CI must be green (formatting, vet, staticcheck, tests, govulncheck, frontend lint, tests,
   npm audit and end-to-end tests, hadolint and Docker build, actionlint, license check, secret scan).

## Commit messages

We use [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/):

```
feat(publish): add Bluesky connector
fix(llm): detect usage limit in stderr of agy
docs: explain key rotation
test(schedule): cover DST switch for RRULE
chore(deps): bump pgx to v5.13.1
```

Common types: `feat`, `fix`, `docs`, `test`, `refactor`, `perf`, `chore`, `ci`, `build`. Mark breaking changes with
`!` (`feat(api)!: ...`) and a `BREAKING CHANGE:` footer. Pull requests are usually squash-merged, so the PR title
should follow the same format.

## Development and tests

See [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md) for the local setup. Common tasks are Make targets (`make help` lists
all of them; each is a short command you can also run by hand):

| Target | What it does |
|---|---|
| `make build` | Build `bin/zenitcast` with version and commit ldflags (embeds whatever is in `internal/web/dist`) |
| `make web` | Install frontend dependencies if needed and build the frontend into `internal/web/dist` |
| `make build-all` | `make web`, then `make build` |
| `make run` | Run the role from `ZENITCAST_ROLE` (default `all`); needs the `ZENITCAST_*` environment variables |
| `make test` | Go unit tests with the race detector; integration tests skip without services |
| `make test-integration` | All Go tests against the local PostgreSQL and Redis from `make deps-up` |
| `make web-test` | Frontend unit tests |
| `make e2e` | Playwright end-to-end tests against the mock API (`E2E_CHROMIUM=/path/to/chrome` for a local browser) |
| `make lint` | gofmt check, `go vet`, staticcheck |
| `make lint-web` | ESLint and Stylelint |
| `make lint-ci` | actionlint for the workflows, hadolint for the Dockerfile |
| `make vuln` | govulncheck (known vulnerabilities in reachable Go code) |
| `make docker` | Build the container image for the local platform |
| `make deps-up` / `make deps-down` | Start / remove throwaway PostgreSQL and Redis containers |

A typical round before opening a pull request:

```sh
make deps-up                       # local PostgreSQL and Redis containers
make lint test-integration         # Go
make lint-web web-test e2e         # frontend
```

- Every change in behaviour needs a test. LLM adapters are tested against `tools/fakecli`, never against real CLIs.
  Platform connectors are tested against `httptest` servers, never against real platforms.
- Integration tests read `ZENITCAST_TEST_DATABASE_URL` and `ZENITCAST_TEST_REDIS_URL` and skip when they are unset.
  Use a separate PostgreSQL schema and Redis key prefix per test so tests can run in parallel.
- Inject a clock instead of calling `time.Now()` in code that schedules or expires things.

## Dependencies

Only dependencies under permissive licenses (MIT, BSD, ISC, Apache-2.0 and similar) are accepted; CI checks Go and
npm dependencies. Prefer the standard library and keep the dependency list short.

## CI and supply chain

- Third-party GitHub Actions are pinned to full commit SHAs with the version as a comment
  (`uses: owner/action@<sha> # vX.Y.Z`). Dependabot updates the SHA and the comment together; do not replace a
  pin with a tag.
- Tool versions used in CI (staticcheck, govulncheck, actionlint, hadolint) are set in
  `.github/workflows/pipeline.yml` and mirrored in the `Makefile`. The Go version of the workflows (`GO_VERSION`, latest patch of the minor
  version) and the `golang` image tag in the `Dockerfile` follow the minor version in `go.mod`.
- `npm audit` fails the build for high or critical advisories in runtime dependencies, which ship in the bundle.
  Advisories in build tooling are reported but do not fail the build.

## Releases

Maintainers release by moving the **Unreleased** entries of `CHANGELOG.md` to a new version section
(`## [1.2.0] - YYYY-MM-DD`) and pushing a tag `v1.2.0` on `main`. The pipeline (`.github/workflows/pipeline.yml`) runs all checks for the
tag and then:

- builds the multi-arch image (`linux/amd64`, `linux/arm64`), pushes it to `ghcr.io/<owner>/zenitcast` with OCI
  labels, SBOM and SLSA provenance attestations, and signs the digest with cosign (keyless, GitHub OIDC);
- builds `-trimpath` Linux binaries for amd64 and arm64 with version and commit set, writes `SHA256SUMS` and signs
  it with cosign;
- creates the GitHub release with the notes of that version from `CHANGELOG.md` and the verification commands.

Tags with a suffix (`v1.2.0-rc.1`) become pre-releases and do not move the `latest` image tag.

## License of contributions

ZenitCast is licensed under the [MIT License](LICENSE). By submitting a contribution you agree that it is licensed
under the same license and that you have the right to submit it. The name and logo "Zenit-Hosting" are not covered by
the license.
