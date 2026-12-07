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
2. Fork the repository and create a branch from `main`.
3. Make your change with tests (see below) and update `CHANGELOG.md` under **Unreleased** if users will notice it.
4. Open a pull request. CI must be green (formatting, vet, staticcheck, tests, frontend build, Docker build,
   license check, secret scan).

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

See [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md) for the local setup. In short:

```sh
make fmt vet test            # unit tests; integration tests skip without services
make deps-up                 # local PostgreSQL and Redis via Docker Compose
make test-integration        # all tests against them
make web-install web-test    # frontend tests
```

- Every change in behaviour needs a test. LLM adapters are tested against `tools/fakecli`, never against real CLIs.
  Platform connectors are tested against `httptest` servers, never against real platforms.
- Integration tests read `ZENITCAST_TEST_DATABASE_URL` and `ZENITCAST_TEST_REDIS_URL` and skip when they are unset.
  Use a separate PostgreSQL schema and Redis key prefix per test so tests can run in parallel.
- Inject a clock instead of calling `time.Now()` in code that schedules or expires things.

## Dependencies

Only dependencies under permissive licenses (MIT, BSD, ISC, Apache-2.0 and similar) are accepted; CI checks Go and
npm dependencies. Prefer the standard library and keep the dependency list short.

## License of contributions

ZenitCast is licensed under the [MIT License](LICENSE). By submitting a contribution you agree that it is licensed
under the same license and that you have the right to submit it. The name and logo "Zenit-Hosting" are not covered by
the license.
