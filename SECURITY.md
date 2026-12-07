# Security policy

## Supported versions

Security fixes are made for the latest minor release. Please update to the newest `vX.Y.Z` image before reporting.

## Reporting a vulnerability

**Please do not report security vulnerabilities in public issues, discussions or pull requests.**

Report them privately via GitHub's
[private vulnerability reporting](https://github.com/Zenit-Hosting-de/ZenitCast/security/advisories/new)
("Security" tab → "Report a vulnerability"). Please include:

- the affected version or commit,
- a description of the issue and its impact,
- steps to reproduce or a proof of concept,
- any ideas for a fix.

Never include real tokens, webhook URLs, setup keys or CLI login data in a report.

We aim to acknowledge reports within 5 working days, keep you informed about the progress and publish a fix and a
GitHub security advisory once the issue is resolved. We are happy to credit you in the advisory if you wish.

## Scope

In scope are the code in this repository, the published images `ghcr.io/zenit-hosting-de/zenitcast` and the
deployment manifests. Of particular interest:

- authentication, setup key handling, sessions and CSRF protection,
- escaping the worker sandbox or running commands that are not part of a preset,
- leaking secrets (tokens, OAuth secrets, encryption key) to logs, the frontend or the worker,
- publishing content without a valid approval.

Out of scope are vulnerabilities in the third-party LLM CLIs themselves (report them to their vendors) and issues
that require an already compromised admin account or host.

## Verifying images

Release images are signed with cosign (keyless) in GitHub Actions:

```sh
cosign verify ghcr.io/zenit-hosting-de/zenitcast:vX.Y.Z \
  --certificate-identity-regexp 'https://github.com/Zenit-Hosting-de/ZenitCast/' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```
