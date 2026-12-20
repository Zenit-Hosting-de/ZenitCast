# Security policy

## Supported versions

Security fixes are made for the latest minor release. Please update to the newest `vX.Y.Z` image before reporting.
Until the first release tag exists, only the newest build of `main` (image tag `edge`) is supported; name the
`sha-<commit>` tag you run in the report.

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

Release images are signed with cosign (keyless) by the pipeline in GitHub Actions:

```sh
cosign verify ghcr.io/zenit-hosting-de/zenitcast:vX.Y.Z \
  --certificate-identity-regexp '^https://github.com/Zenit-Hosting-de/ZenitCast/\.github/workflows/pipeline\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

Images built from `main` (`edge`, `sha-<commit>`), the only ones before the first release, are signed the same way
with a branch identity: use `@refs/heads/` instead of `@refs/tags/v` in the regular expression (see "Images built by
GitHub" in [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md#images-built-by-github)).

## Built-in protections

Operators can rely on the following defaults; the tests in `internal/web` and `internal/auth` cover them.

- **Sessions:** a fresh random session token and CSRF token on every login and setup (no session fixation), only
  the SHA-256 hash of the session token is stored, logout deletes the session, a login ends the session of the
  cookie the browser still sent, a password change or deactivation ends all sessions of the user. The cookie is `HttpOnly`, `SameSite=Lax` and, when `ZENITCAST_PUBLIC_URL` starts
  with `https://`, `Secure` and named `__Host-zc_session` (cannot be set by subdomains or plain HTTP).
- **CSRF:** every state-changing request with a session needs the `X-CSRF-Token` header (constant-time compare).
  In addition, every state-changing request and every WebSocket handshake whose `Origin` is not the public URL or
  the requested host, or whose `Sec-Fetch-Site` is `cross-site`, is rejected with 403 `csrf`. This also protects
  login and setup against login CSRF. `POST /api/discord/interactions` is exempt from the session CSRF token check
  and is instead protected by Ed25519 signature verification (`X-Signature-Ed25519` + `X-Signature-Timestamp` against
  the stored public key), a 5-minute replay window, a 256 KiB request body cap, and a per-IP rate limit (120/min,
  burst 30).
- **Passwords and keys:** argon2id, at least 12 characters (checked on the server), constant-time comparison of
  passwords, CSRF tokens and setup keys. The setup key only works while no user exists; afterwards generated key
  hashes are deleted. A generated setup key is written to the log exactly once.
- **Rate limits:** login (10 attempts, then 1 per 30 s) and setup (5, then 1 per minute) per client IP; IPv6
  clients are limited per /64. `X-Forwarded-For` is only honoured when the direct peer is listed in
  `ZENITCAST_TRUSTED_PROXIES` (comma-separated IPs/CIDRs, empty by default = no proxy trusted); then the right-most
  address that is not a trusted proxy is the client IP. Without it, all clients behind a reverse proxy share the
  proxy's limit. The limits are kept in memory per app instance.
- **Source fetches (SSRF):** connections of source plugins (RSS, status, offers, changelog) to loopback,
  link-local (including `169.254.169.254`), unspecified, multicast and known cloud metadata addresses are refused on
  the connected socket, also after redirects. Private ranges (RFC 1918, `fc00::/7`, `100.64.0.0/10`) are allowed by
  default so intranet feeds work, e.g. the operator's own offers or status endpoint inside the cluster. Set
  `ZENITCAST_SOURCES_BLOCK_PRIVATE=true` to refuse them as well (see the deployment recommendations).
- **HTTP:** request bodies are capped (1 MiB JSON with unknown fields rejected, 16 MiB + 64 KiB multipart overhead
  for credential archive uploads, and `media.defaults.maxVideoMB` — default 200 MiB — + 64 KiB multipart overhead
  for draft media uploads, overridable via `Options.MaxMediaUploadBytes`), header read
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
- **Do not expose `/metrics` publicly.** It is served without authentication and reveals operational data: adapter
  health, queue sizes, counts of drafts and failures, request rates per route and Go runtime details. Set
  `ZENITCAST_METRICS_ADDR` (e.g. `:9090`, the Kubernetes manifests do) so that it is only served on a separate port
  that you keep on the internal network; the UI listener then answers `/metrics` with 404. Without it, `/metrics` is
  on the same listener as the UI: block it at the reverse proxy or ingress (for example
  `location = /metrics { deny all; }` in nginx) and let Prometheus scrape the pod/container port directly from the
  internal network.
- **Behind a reverse proxy, set `ZENITCAST_TRUSTED_PROXIES`** to the addresses the proxy connects from, and only
  those. Listing networks that clients can reach the app from directly lets them choose their IP for the rate limits
  and the audit log. The worker's listener
  (`/healthz`, `/readyz`, `/metrics`) must never be published. `/healthz` and `/readyz` reveal only up/down state.
- **Set `ZENITCAST_SOURCES_BLOCK_PRIVATE=true` if no source feed lives on a private network.** By default an admin
  can point a source at any private address and use the app to reach internal HTTP services (the fetched content
  ends up in ideas and error messages). Blocking private ranges closes that path but breaks intranet feeds,
  including in-cluster Services. Restricting the app's egress with NetworkPolicies or a firewall helps in both modes.
- **Keep the web UI port private.** The compose file publishes it on `127.0.0.1` only (`ZENITCAST_HTTP_BIND`); put
  HTTPS in front of it (the `proxy` profile or your own proxy) instead of publishing plain HTTP on all interfaces.
- **Back up the encryption key together with the database.** The app refuses readiness (`/readyz`
  `encryption_key: mismatch`) when stored values need a key that is not configured; `zenitcast admin check-key`
  shows which key versions are in use.
- Keep `ZENITCAST_SETUP_KEY` unset after the first setup, or rotate it; it has no effect once setup is completed.
- Ship logs to a store with restricted access: they contain client IPs, usernames and, once, a generated setup key.
