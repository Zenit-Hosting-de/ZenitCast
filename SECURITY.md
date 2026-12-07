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

## Built-in protections

Operators can rely on the following defaults; the tests in `internal/web` and `internal/auth` cover them.

- **Sessions:** a fresh random session token and CSRF token on every login and setup (no session fixation), only
  the SHA-256 hash of the session token is stored, logout deletes the session, a password change or deactivation
  ends all sessions of the user. The cookie is `HttpOnly`, `SameSite=Lax` and, when `ZENITCAST_PUBLIC_URL` starts
  with `https://`, `Secure` and named `__Host-zc_session` (cannot be set by subdomains or plain HTTP).
- **CSRF:** every state-changing request with a session needs the `X-CSRF-Token` header (constant-time compare).
  In addition, every state-changing request and every WebSocket handshake whose `Origin` is not the public URL or
  the requested host, or whose `Sec-Fetch-Site` is `cross-site`, is rejected with 403 `csrf`. This also protects
  login and setup against login CSRF.
- **Passwords and keys:** argon2id, at least 12 characters (checked on the server), constant-time comparison of
  passwords, CSRF tokens and setup keys. The setup key only works while no user exists; afterwards generated key
  hashes are deleted. A generated setup key is written to the log exactly once.
- **Rate limits:** login (10 attempts, then 1 per 30 s) and setup (5, then 1 per minute) per client IP; IPv6
  clients are limited per /64. `X-Forwarded-For` is only honoured from configured trusted proxies (currently not
  configurable via the environment, so behind a reverse proxy all clients share the proxy's limit). The limits are
  kept in memory per app instance.
- **HTTP:** request bodies are capped (1 MiB JSON with unknown fields rejected, 16 MiB uploads), header read
  timeout 10 s, request read timeout 2 min, 64 KiB headers.
- **Headers:** a strict Content Security Policy (`script-src 'self'` plus the hash of the inline theme script; no
  `unsafe-inline`/`unsafe-eval` for scripts; `frame-ancestors 'none'`; API answers get `default-src 'none'`),
  `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: same-origin`, a restrictive
  `Permissions-Policy`, `Cross-Origin-Opener-Policy`/`-Resource-Policy: same-origin` and, for an `https://` public
  URL, `Strict-Transport-Security` (two years, without `includeSubDomains`). Styles allow `'unsafe-inline'` because
  Angular and zenit-ui set inline styles. API, health and metrics answers are `Cache-Control: no-store`; hashed
  frontend assets are cached for a year (`immutable`), `index.html` is revalidated.

## Deployment recommendations

- **Serve ZenitCast only over HTTPS** and set `ZENITCAST_PUBLIC_URL` to the `https://` address; this enables
  `Secure` cookies and HSTS. Terminate TLS at a reverse proxy that preserves the `Host` header.
- **Do not expose `/metrics` publicly.** It is served without authentication on the same listener as the UI (there
  is no separate metrics address) and reveals operational data: adapter health, queue sizes, counts of drafts and
  failures, request rates per route and Go runtime details. Block it at the reverse proxy or ingress (for example
  `location = /metrics { deny all; }` in nginx, or only route `/` paths other than `/metrics` in the ingress) and
  let Prometheus scrape the pod/container port directly from the internal network. The worker's listener
  (`/healthz`, `/readyz`, `/metrics`) must never be published. `/healthz` and `/readyz` reveal only up/down state.
- Keep `ZENITCAST_SETUP_KEY` unset after the first setup, or rotate it; it has no effect once setup is completed.
- Ship logs to a store with restricted access: they contain client IPs, usernames and, once, a generated setup key.
