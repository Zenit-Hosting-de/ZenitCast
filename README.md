# ZenitCast

ZenitCast turns your own content (blog posts, changelogs, status updates, offers, manual ideas) into social media
posts. It drafts them with **logged-in agent CLIs** such as Claude Code or the Antigravity CLI, lets humans review
and approve every post, publishes on schedule through **official platform APIs** and collects the results.

- **Sources:** RSS/Atom feeds, changelogs and GitHub releases, status pages, JSON offers, manual ideas and
  context feeds: a JSON format defined by ZenitCast that other systems (e.g. your hosting backend) expose and
  ZenitCast polls, optionally with an access key. Their items become ideas, their background knowledge is added to
  the prompts ([docs/CONTEXT_FEED.md](docs/CONTEXT_FEED.md), German).
- **Ideas and drafts:** generated per platform, optionally as two variants side by side.
- **AI Media & MCP:** generate or upload images, videos, image-to-video animations, and strictly optional audio (TTS/SFX/music) via direct providers (OpenArt, unified single-account **Google Flow (Nano Banana & Veo 2/3/3.1)** via OAuth 2.0 + PKCE / Gemini API / Vertex AI, OpenAI & compatible gateways, ElevenLabs, custom/ComfyUI webhooks) or external MCP servers (Streamable HTTP, SSE, Stdio) with strict allowlists, SSRF protection, encrypted Vault storage, automatic selection of the first ready asset (with `Wird mitgesendet` / `Nicht ausgewählt` badges, unselected-media warning in Discord preview, and broken-image fallback), and graceful optional `ffmpeg` muxing ([docs/MEDIA_AND_MCP.md](docs/MEDIA_AND_MCP.md)).
- **S3 Object Storage, Insights & Daily Autopilot:** store media with pure-Go AWS SigV4 S3-compatible storage (`local`, `s3`, or `hybrid` with automatic 60-day retention cleanup; Compose, `deploy/k8s/30-deployment-app.json`, and default Helm with `app.persistence.enabled=false` run `app` with a read-only root filesystem and no writable `/data` volume, so local media requires a writable `/data` mount or S3), analyze 60-day post popularity across platforms/media kinds/hashtags/best times (including Discord zero-impression guidance), and run an idempotent review-first daily autopilot ([docs/MEDIA_AND_MCP.md](docs/MEDIA_AND_MCP.md)).
- **Style & Autonomy Studio (`/studio`):** import your brand style (palette, visual mood, tone, hashtags, rules) from Instagram/social accounts or sample captions, apply curated **Optimal Defaults** (review-first autopilot, 60-day retention, `4:5` Instagram / `16:9` elsewhere, optional audio off), and search/filter the live backend data guide (status filter, copyable callback URLs & OAuth scopes) ([docs/BACKEND_DATA_GUIDE.md](docs/BACKEND_DATA_GUIDE.md), German).
- **Review queue:** nothing is published without approval. An approval is bound to exactly one version of a draft, with `Ctrl+S` / `Cmd+S` (`Strg+S`) quick save, **bulk approve** for `IN_REVIEW` drafts (`POST /api/drafts/bulk-approve`), **bulk discard** for `NEW` ideas (`POST /api/ideas/bulk-discard`), a **universal multi-platform live preview** (with unselected-media warning & 1-click copy), and a published confirmation banner (`Auf Plattform öffnen`).
- **Command Palette & Sources:** jump anywhere with **`Ctrl+K` / `⌘K`** (role-aware fuzzy navigation), monitor source health with clickable status pills (`Alle`, `Aktiv`, `Fehler`, `Pausiert`), and trigger **Poll All** (`POST /api/sources/poll-all`).
- **Media Studio polish:** full-size accessible **Lightbox** preview, 1-click **Alt-Text from Prompt**, and automatic **aspect-ratio badges** (`16:9`, `4:5`, `1:1`, etc.).
- **Scheduling:** instant publish (`Sofort` / `Jetzt veröffentlichen`), time slots per platform and account, recurring posts (RRULE), list and day-grouped calendar views (**Liste** / **Kalender**) with timeframe filters (`Alle` / `Heute` / `Nächste 7 Tage`) and quick move presets (`+1 Tag`, `+2 Stunden`, `Nächster freier Slot`), retries and idempotent publishing.
- **Insights, Campaigns & Audit exports:** semantic CSS bar charts / progress bars, campaign phase filters, audit category chips, and formula-safe CSV/JSON exports.
- **Platforms:** Mastodon, Bluesky, LinkedIn company pages, X, Reddit, **Facebook Pages & Instagram 1-Click** (zero manual ID lookup, AES-256-GCM Redis discovery session, optional single-account auto-connect, inline account settings, and automatic HMAC-signed short-lived media URLs with PNG/GIF→JPEG conversion — [docs/INSTAGRAM_ONE_CLICK.md](docs/INSTAGRAM_ONE_CLICK.md), German), and **Discord** (default **Discord Bot** wizard with 1-click invite, channel permission badges, inline bot settings, rich embeds, alt-text, CTA buttons, announcement auto-crosspost, forum/auto-threads with smart auto-title & link-safe rune truncation, metrics, `/zenitcast` slash commands `status`/`queue`/`next`/`idea`/`help`, and automatic + interactive review cards via `OnDraftSubmitted` → `NotifyDraftReady`, plus full legacy webhook compatibility — [docs/DISCORD_BOT.md](docs/DISCORD_BOT.md), German), all through their official APIs.
- **Observability:** Prometheus `/metrics` including `zenitcast_discord_interactions_total{kind,outcome}` and `zenitcast_media_auto_select_total{source}`.
- **Measurement:** platform metrics as snapshots plus UTM-tagged links for your analytics system.
- **Web UI** in German, built with [zenit-ui](https://github.com/KianHelmrich12/zenit-ui), embedded in a single Go binary.

ZenitCast is open source under the [MIT License](LICENSE).

## Install

Pick one path. Both generate all secrets, start ZenitCast and print the address and the setup key for the first
admin account.

**Single host (Docker Compose).** Needs Docker with Compose v2.20 or newer, `curl` and `openssl`:

```sh
mkdir zenitcast && cd zenitcast && curl -fsSL https://raw.githubusercontent.com/Zenit-Hosting-de/ZenitCast/main/deploy/compose/setup.sh | bash -s -- --dir .
```

The web UI listens on `http://127.0.0.1:8080` of that host; add `--domain cast.example.org` for HTTPS through the
bundled Caddy proxy. Step by step (German): [Schnellstart: ein Host mit Docker
Compose](docs/QUICKSTART.md#ein-host-mit-docker-compose).

**Kubernetes.** Needs `kubectl` with access to the cluster and `helm` 3.14 or newer:

```sh
curl -fsSL https://raw.githubusercontent.com/Zenit-Hosting-de/ZenitCast/main/deploy/install.sh | bash
```

Step by step (German): [Schnellstart: Kubernetes in einem Schritt](docs/QUICKSTART.md#kubernetes-in-einem-schritt).

Then publish a first post in about five minutes: [Erster Post](docs/QUICKSTART.md#erster-post-discord-ca-5-minuten).

> **Before the first release.** There is no `v*` release tag yet. Until there is, `setup.sh` runs the `edge` image
> (the newest build of `main`) and says so, and `install.sh` installs the newest pre-release chart (the same as
> `--devel`). For a fixed state pin a `sha-<commit>` image tag (`--version sha-1234567` for `setup.sh`,
> `--image-tag` for `install.sh`); see [Images built by GitHub](docs/DEPLOYMENT.md#images-built-by-github).

## Screenshots

| Overview | Review with character counter and variants |
|---|---|
| ![Overview](docs/images/overview.png) | ![Review](docs/images/review.png) |
| **Schedule** | **Accounts** |
| ![Schedule](docs/images/schedule.png) | ![Accounts](docs/images/accounts.png) |
| **Sources** | **LLM adapters** |
| ![Sources](docs/images/sources.png) | ![LLM adapters](docs/images/llm.png) |

Demo data for the fictional brand "Demo Hosting"; the UI is in German.

## Principles

1. **CLI, not API.** Text is generated by agent CLIs that run as subprocesses in the worker and are logged in with
   the operator's own account. ZenitCast contains **no LLM API keys** and calls no LLM API directly. CLIs run in an
   empty sandbox directory with a whitelisted environment and tools disabled; `--dangerously-skip-permissions` is
   always rejected.
2. **Nothing without approval.** Every post goes through the review queue. Auto-approval can be enabled per source
   and is off by default.
3. **Official APIs only.** Publishing and metrics use official APIs, OAuth and webhooks. No browser automation, no
   scraping.
4. **One image, configured in the UI.** Infrastructure (database, Redis, encryption key) comes from environment
   variables. Everything else (adapters, brand voice, platforms, prompts) is edited in the web UI and stored as
   versioned JSON documents in PostgreSQL.
5. **No proprietary software in the image.** The LLM CLIs are not shipped. Operators install them through the UI,
   directly from the vendor.

## Architecture in short

One image, two roles (`ZENITCAST_ROLE`):

| Role | Does | Needs |
|---|---|---|
| `app` | Web UI, REST API, configuration, sources, pipeline, review, scheduler, publishing, metrics | PostgreSQL, Redis, encryption key |
| `worker` | LLM job queue, CLI adapters, CLI installation and login sessions | Redis and a persistent volume (`/data`) only |
| `all` | both in one process, for simple test installations (without the isolation) | everything |

The worker deliberately gets no database credentials, no encryption key and no OAuth tokens. See
[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) (German) for the full design and [docs/API.md](docs/API.md) for the REST
contract.

## First setup

On first start, without any user, the instance is in **setup mode** and only `/setup` is reachable.

1. Take the setup key. Both installers print it at the end. Later you find it in `.env` as `ZENITCAST_SETUP_KEY`
   (Compose) or in the Secret: `kubectl -n zenitcast get secret zenitcast -o jsonpath='{.data.setup-key}' | base64 -d`
   (Helm and `install.sh`, release `zenitcast`). If no key was configured at all, the app generated one and logged
   it **once**: `docker compose logs app | grep -i "setup key"`.
2. Open `/setup` under your public URL, enter the key and create the first admin account.
3. Setup mode ends for good; the key is worthless afterwards, even if the variable stays set.

For admins the overview then shows the panel "Erste Schritte" (connect an LLM CLI, connect a platform account, optionally add
a source, approve and schedule a first draft) until the required steps are done.

Further users (roles admin, editor, reviewer) are created by an admin in the UI. Lost all admin access? Run
`zenitcast admin reset --user <name>` inside the app container (add `--password-stdin` to read the new
password from stdin, e.g. in scripts). All sessions of that user are ended.

### Installing and logging in the CLIs

The image contains no LLM CLI. In the UI, go to **LLM → Adapter**:

1. **Install:** the UI shows the vendor and a link to its terms. You confirm that the software is downloaded from the
   vendor and that the vendor's terms apply (this is logged). The worker runs the preset's official install command;
   the CLI lands on the worker volume (`/data/tools`) and survives restarts and image updates. Output streams live into
   the UI.
2. **Log in:** "Anmelden" starts the preset's login command in a terminal session that is streamed to the browser.
   Paste codes there as the CLI asks. CLIs that store their own login write it to `/data/cli-home`. Claude Code's
   `claude setup-token` stores nothing: it prints a long-lived token, which you enter via "Token hinterlegen"
   (encrypted in the database, passed to the CLI as `CLAUDE_CODE_OAUTH_TOKEN`). Alternative: upload the CLI's config
   directory as an archive (for CLIs that only log in via a browser redirect to `localhost`).
3. A health probe checks right away whether the adapter is ready. The overview shows each adapter as
   `UP`, `PAUSED`, `NOT_LOGGED_IN`, `NOT_INSTALLED`, `UNREACHABLE` or `DISABLED`.

Without the UI you can still use the CLI directly:

```sh
docker compose exec worker claude                                # Compose
kubectl -n zenitcast exec -it deploy/zenitcast-worker -- claude  # Helm / install.sh, release zenitcast
kubectl -n zenitcast exec -it deploy/worker -- claude            # deploy/k8s manifests
```

Usage limits are detected automatically: the adapter pauses until the reset time and the router falls back to the
next adapter.

## Configuration

| Where | What |
|---|---|
| Environment variables | Infrastructure and secrets: `ZENITCAST_ROLE`, `ZENITCAST_DATABASE_URL`, `ZENITCAST_REDIS_URL`, `ZENITCAST_ENCRYPTION_KEY`, `ZENITCAST_PUBLIC_URL`, ... Every variable also has a `..._FILE` variant that reads the value from a file (Docker/Kubernetes secrets). |
| Web UI (stored in PostgreSQL) | LLM adapters and routing, brand voice, platform rules, prompt templates, general settings (time zone, language, retention), sources, accounts, time slots, campaigns. Every document has a JSON schema, a form and a JSON editor, a version history and export/import. |

The full variable reference is in [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md#environment-variables). Neutral defaults
ship in [`defaults/`](defaults); a brand-voice example lives in `defaults/examples/`.

## Deployment

- **Docker Compose, one command:** [`deploy/compose/setup.sh`](deploy/compose/setup.sh) downloads
  [`compose.json`](deploy/compose/compose.json), writes `.env` with generated secrets, starts app, worker, PostgreSQL
  and Redis and prints the setup key. Run it again to update (it backs up the database first); `--backup`,
  `--status` and `--domain` (HTTPS through the bundled Caddy proxy) are described with `--help`.
- **Kubernetes** (own namespace `zenitcast`): [`deploy/k8s/`](deploy/k8s)
- **Kubernetes, one command** (app, worker, bundled PostgreSQL and Valkey, generated secrets): the guided installer
  asks for namespace, access (Ingress class from the cluster, NodePort, LoadBalancer or port-forward), domain and
  TLS:

  ```sh
  curl -fsSL https://raw.githubusercontent.com/Zenit-Hosting-de/ZenitCast/main/deploy/install.sh | bash
  ```

  Step by step in German: [Schnellstart](docs/QUICKSTART.md#kubernetes-in-einem-schritt); options with `--help`
  (TLS: `--cert-manager-issuer`, `--tls-secret`, `--no-tls` or `--tls-upstream`; upgrades dump the bundled
  PostgreSQL first),
  chart docs in [`deploy/helm/zenitcast`](deploy/helm/zenitcast/README.md). For production, use a managed
  PostgreSQL (`--external-db <secret>`).
- Images: `ghcr.io/zenit-hosting-de/zenitcast` for `linux/amd64` and `linux/arm64`, signed with cosign (keyless)
  and published with an SBOM. Releases get the tags `vX.Y.Z`, `X.Y` and `latest`; every green commit on `main`
  gets `edge` and `sha-<commit>` (the only tags until the first release).

Details, backups and key rotation: [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md). Local development:
[docs/DEVELOPMENT.md](docs/DEVELOPMENT.md).
User guide (German): [docs/USER_GUIDE.md](docs/USER_GUIDE.md). Operator legal notes (German):
[docs/LEGAL.md](docs/LEGAL.md).

## Legal notes

> This is not legal advice.

- **The LLM CLIs are not part of ZenitCast.** Claude Code is proprietary software of Anthropic; the redistribution
  terms of the Antigravity CLI (Google) are unclear. Neither is shipped in the image or the repository. Operators
  install them themselves, directly from the vendor, and accept the vendor's terms in doing so. ZenitCast only invokes
  the installed CLIs.
- **Check the vendor terms for automated use.** Whether automated, server-side use of a CLI with a subscription login
  (instead of a commercial API agreement) is permitted is governed by the terms of Anthropic and Google respectively.
  Every operator must check this for their own use. Prompts, including your source content, are sent to the
  respective LLM vendor.
- **Official platform APIs only.** ZenitCast publishes and reads metrics only via official APIs, OAuth and webhooks.
  The platforms' developer terms (app registration, rate limits, labelling of automated content where required) are
  the operator's responsibility.
- **Trademark.** The name and logo "Zenit-Hosting" are not covered by the MIT License. The logo is not part of this
  repository, and the Zenit-Hosting brand voice is included only as an example configuration. Forks and derived
  products must not give the impression that they come from or are endorsed by Zenit-Hosting.

## Contributing and security

Contributions are welcome, see [CONTRIBUTING.md](CONTRIBUTING.md) and our [Code of Conduct](CODE_OF_CONDUCT.md).
Please report vulnerabilities privately as described in [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE) © Zenit-Hosting. Third-party Go dependency licenses are listed in `THIRD_PARTY_NOTICES.csv`, generated with `go-licenses report` and published as a GitHub release asset.
