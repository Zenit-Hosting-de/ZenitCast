# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Architecture and REST API design documents.
- Go module with shared domain types and embedded defaults (schemas, CLI presets, prompts).
- Container image build (multi-stage, non-root, no LLM CLIs included), Docker Compose and Kubernetes manifests.
- GitHub Actions for CI (Go, frontend, Docker build, license check, secret scan), CodeQL and signed multi-arch
  releases with SBOM; Dependabot configuration.
- Hardened CI and release supply chain: actions pinned to commit SHAs, job timeouts, govulncheck, npm audit,
  Playwright end-to-end tests, hadolint and actionlint in CI; releases sign the image digest and the binary
  checksums with cosign (keyless) and attach SBOM and provenance attestations; grouped weekly Dependabot updates
  with a cooldown; Makefile targets `web`, `e2e`, `lint-ci` and `vuln`.
- Container image runs with a read-only root file system (writable `/data` volume and `/tmp` only).
- Project documentation: README, contributing guide, security policy, code of conduct, deployment and development
  guides.

[Unreleased]: https://github.com/Zenit-Hosting-de/ZenitCast/commits/main
