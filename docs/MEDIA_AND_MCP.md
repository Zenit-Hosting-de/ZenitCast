# AI Media & MCP Integration

ZenitCast supports generating, uploading, managing, and publishing **images**, **videos**, **image-to-video** animations, and **100% optional audio** (TTS voiceovers, sound effects, and music) directly inside the draft review workflow. Media can be created via built-in **direct provider adapters** or any external **Model Context Protocol (MCP)** server.

> **Backend Data & Setup Reference (German):** For a single copy-paste guide covering every environment variable, Vault scope, OAuth callback URL, scope list, S3 option, and optimal default, see [docs/BACKEND_DATA_GUIDE.md](BACKEND_DATA_GUIDE.md).

## Overview

- **Images:** Text-to-image generation (`png`, `jpeg`, `webp`, `gif`) and manual uploads.
- **Video & Image-to-Video:** Text-to-video and animating an existing ready image asset (`mp4`, `webm`).
- **Optional Audio:** Text-to-speech (`tts`), sound effects (`sfx`), and music (`music`) in `mp3`, `wav`, `ogg`, `m4a`, or `aac`. Audio is **disabled by default** (`audioEnabledByDefault: false`), collapsed in the UI, and never required for image or video posts.
- **Optional `ffmpeg` Muxing:** When `ffmpeg` is installed on the host/container `PATH`, ZenitCast can combine a video asset with an audio track into a single MP4/muxed asset (`source: "mux"`). When `ffmpeg` is absent, ZenitCast degrades gracefully: image, video, and standalone audio generation continue to work normally, and the UI surfaces a clear informational notice that muxing is unavailable.
- **Storage & Streaming:** Assets are stored locally under `<ZENITCAST_DATA_DIR>/media`, inspected in pure Go via `InspectMedia` (magic bytes, dimensions/duration, SVG/HTML/script XSS rejection, and decompression-bomb caps), protected against path traversal and symlinks, and streamed via `GET /api/media/{id}` with HTTP `Range`, `ETag` / `304 Not Modified`, `Cache-Control: private, no-cache`, `X-Content-Type-Options: nosniff`, and `Content-Security-Policy: default-src 'none'; sandbox`.
- **Cross-Platform Separation:** `internal/media` and `internal/mcp` have zero dependency on `internal/llm` or `internal/settings`, so they compile cleanly across Linux and Windows.

---

## Configuration (`media` document)

Media providers, external MCP servers, fallback routing, and safety defaults live in the versioned PostgreSQL configuration document **`media`**.

- **Defaults:** [`defaults/config/media.json`](../defaults/config/media.json)
- **JSON Schema:** [`defaults/schemas/config/media.schema.json`](../defaults/schemas/config/media.schema.json) (draft 2020-12)
- **Editing:** `GET/PUT /api/config/media` (admin only) or in the Web UI under **Einstellungen**.

All secrets (provider API keys, MCP bearer tokens, custom headers, and stdio environment variables) are **never** placed in the `media` JSON document. They are stored write-only in the encrypted Vault via the dedicated admin endpoints (see [Security Model](#security-model)).

### Default Structure

```json
{
  "providers": {
    "openart": {
      "enabled": false,
      "baseUrl": "https://api.openart.ai/v1",
      "defaultImageModel": "",
      "defaultVideoModel": "",
      "defaultAudioModel": "",
      "defaultVoiceId": "",
      "timeoutSeconds": 300,
      "allowPrivate": false
    },
    "gemini": {
      "enabled": false,
      "baseUrl": "https://generativelanguage.googleapis.com/v1beta",
      "defaultImageModel": "gemini-nano-banana-3",
      "defaultVideoModel": "veo-3.1-generate-preview",
      "defaultAudioModel": "",
      "defaultVoiceId": "",
      "gcpProjectId": "",
      "gcpLocation": "",
      "timeoutSeconds": 300,
      "allowPrivate": false
    },
    "openai": {
      "enabled": false,
      "baseUrl": "https://api.openai.com/v1",
      "defaultImageModel": "",
      "defaultVideoModel": "",
      "defaultAudioModel": "",
      "defaultVoiceId": "",
      "timeoutSeconds": 180,
      "allowPrivate": false
    },
    "elevenlabs": {
      "enabled": false,
      "baseUrl": "https://api.elevenlabs.io/v1",
      "defaultAudioModel": "",
      "defaultVoiceId": "",
      "timeoutSeconds": 120,
      "allowPrivate": false
    },
    "antigravity": {
      "enabled": false,
      "defaultImageModel": "auto",
      "timeoutSeconds": 240,
      "allowPrivate": false
    },
    "custom": {
      "enabled": false,
      "baseUrl": "",
      "defaultImageModel": "",
      "defaultVideoModel": "",
      "defaultAudioModel": "",
      "defaultVoiceId": "",
      "timeoutSeconds": 120,
      "allowPrivate": false
    }
  },
  "mcpServers": [],
  "routing": {
    "image": ["gemini", "antigravity", "openai", "openart"],
    "video": ["gemini", "openart", "openai"],
    "imageToVideo": ["openart", "gemini"],
    "audioTts": ["elevenlabs", "openai"],
    "audioSfx": ["elevenlabs"],
    "audioMusic": ["elevenlabs"]
  },
  "defaults": {
    "aspectRatios": {
      "meta": "4:5",
      "instagram": "4:5",
      "facebook": "16:9",
      "x": "16:9",
      "linkedin": "16:9",
      "mastodon": "16:9",
      "bluesky": "16:9",
      "discord": "16:9",
      "reddit": "16:9"
    },
    "audioEnabledByDefault": false,
    "autoMuxAudioWithVideo": false,
    "maxImageMB": 16,
    "maxVideoMB": 200,
    "maxAudioMB": 32,
    "maxAssetsPerDraft": 12,
    "retentionDays": 60,
    "brandVisualStyle": ""
  },
  "storage": {
    "backend": "local",
    "retentionDays": 60,
    "s3": {
      "endpoint": "",
      "region": "eu-central-1",
      "bucket": "",
      "prefix": "zenitcast/media",
      "pathStyle": true,
      "allowPrivate": false,
      "timeoutSeconds": 60,
      "localMirror": true
    }
  },
  "autopilot": {
    "enabled": false,
    "dailyTime": "09:00",
    "lookbackDays": 60,
    "maxPostsPerDay": 1,
    "targetPlatforms": [],
    "preferredMediaKind": "auto",
    "useImportedStyle": true,
    "includeAudio": false,
    "autoApprove": false,
    "autoSchedule": false
  }
}
```

### Schema Limits & Defaults

| Field | Default | Allowed Range | Notes |
|---|---|---|---|
| `providers.<id>.timeoutSeconds` | `120` (video providers `300`, `antigravity` `240`, `openai` `180`) | `1..1800` | Per-request / polling timeout |
| `providers.<id>.allowPrivate` | `false` | boolean | Opt-in for RFC 1918 / private LAN targets only |
| `defaults.audioEnabledByDefault` | `false` | boolean | Keeps optional audio off by default |
| `defaults.autoMuxAudioWithVideo` | `false` | boolean | Automatically mux when video + audio are present and `ffmpeg` is available |
| `defaults.maxImageMB` | `16` | `1..256` | Image upload and generation cap |
| `defaults.maxVideoMB` | `200` | `1..2048` | Video upload and generation cap |
| `defaults.maxAudioMB` | `32` | `1..512` | Audio upload and generation cap |
| `defaults.maxAssetsPerDraft` | `12` | `1..100` | Maximum assets attached to one draft |
| `defaults.retentionDays` | `60` | `1..3650` | Retention window for media cleanup (fallback when `storage.retentionDays` is unset) |
| `defaults.brandVisualStyle` | `""` | up to 2000 chars | Appended to LLM media prompt suggestions |
| `storage.backend` | `"local"` | `"local"`, `"s3"`, `"hybrid"` | Active media storage backend |
| `storage.retentionDays` | `60` | `1..3650` | Automatic 60-day retention across S3 and local storage |
| `autopilot.dailyTime` | `"09:00"` | `HH:MM` | Wall-clock daily run time in configured timezone (`Europe/Berlin` default) |
| `autopilot.lookbackDays` | `60` | `1..365` | Insights lookback window used when picking the winning media kind |
| `autopilot.preferredMediaKind` | `"auto"` | `"auto"`, `"none"`, `"image"`, `"video"`, `"audio"` | `"auto"` chooses the top-performing kind from the 60-day report |
| `autopilot.useImportedStyle` | `true` | boolean | Passes tone, writing style, signature hashtags, and do-rules from `brandStyle` into daily autopilot planning |
| `brandStyle` | *(omitted)* | `BrandStyleProfile` object | Imported visual & editorial style profile (colors, color roles, layout, typography, video style, prompt guides, format counts, vision metadata, tone, hashtags, rules, top samples) |
| `mcpServers` | `[]` | up to 64 items | External MCP server definitions |

### Brand Style (`brandStyle`), `useImportedStyle` & `OptimalMediaConfig()`

- **`brandStyle` (`domain.BrandStyleProfile`):** Stored optionally in the versioned `media` document under `media.brandStyle`. Captures `sourceAccountId`, `sourcePlatform`, `sourceHandle`, `sampleCount`, `analyzedImages`, `imageCount`, `videoCount`, `carouselCount`, `visualStyle`, `colorPalette`, `colorRoles` (`background`, `surface`, `accent`, `text`), `lightingMood`, `composition`, `layoutPattern`, `graphicStyle`, `typographyStyle`, `textOverlayStyle`, `backgroundStyle`, `videoStyle`, `visualElements`, `imagePromptGuide`, `videoPromptGuide`, `visionAnalyzedImages`, `visionProvider`, `preferredAspectRatio`, `preferredMediaKind`, `tone`, `writingStyle`, `emojiUsage`, `ctaStyle`, `signatureHashtags`, `doRules`, `dontRules`, `topSamples` (with per-sample `aspectRatio`, `isReel`, `slideCount`), and `importedAt`. Import previews run via `POST /api/media/style/import` (accepts `useVision`, default `true`; Instagram Business/Creator recommended with carousel children & reel metadata; Bluesky, Mastodon, and manual captions/notes also supported) and persist via `PUT /api/media/style`. `GET /api/media/style` exposes `visionReady` and `visionProvider`.
- **Vision-AI analysis & fallback:** When `useVision` is enabled, Stil-Import 2.0 selects the first configured vision provider in order — **Gemini (`gemini-3-flash-preview`) via API key**, **Google OAuth Vertex AI (`gemini-3-flash-preview`)**, or **OpenAI (`gpt-5-mini`)** — and records `visionAnalyzedImages` and `visionProvider` (also audited on `media.style.import`). If no vision provider is configured or the call fails, analysis falls back automatically to local pure-Go layout & color extraction.
- **Photorealism & Reel-Cinematic Preset Engine (`visualPreset`, `reelMode`):** Both single-step generation (`POST /api/drafts/{id}/media/generate`) and 2-stage Reel & Flow (`POST /api/drafts/{id}/media/google-flow`) support a shared preset engine via `visualPreset` (e.g., photorealistic editorial / cinematic lighting, lens, color grading, and anti-AI-artifact directives) and `reelMode: true` (locks vertical `9:16` Reel framing, motion pacing, and hook-friendly composition). Saved `brandStyle` details (including `colorRoles`, layout/typography cues, `imagePromptGuide`, `videoPromptGuide`, tone, rules, and signature hashtags) are injected directly into `defaults/prompts/media_prompt.txt` for on-demand Nano Banana / Veo / Antigravity prompts and into `autopilotPlanner` during daily autonomous planning.
- **Automatic Legacy Model Upgrade:** When loading existing `media` configuration documents or handling generation requests, deprecated/legacy model IDs are transparently mapped to their modern equivalents (e.g. `gemini-nano-banana-3`, `veo-3.1-generate-preview`, `gpt-image-2.6-sunburst`, `gpt-realtime-2.1-mini`, `flux-3-pro`, `kling-4.5-preview`, `eleven_v3`) so older configs keep running without manual migration.
- **`autopilot.useImportedStyle`:** Enabled by default (`true`) in `OptimalMediaConfig()`. When `brandStyle` is present, saving via `PUT /api/media/style` with `applyToDefaults: true` also copies `visualStyle` to `defaults.brandVisualStyle` and valid `preferredAspectRatio` to `defaults.aspectRatios.meta`/`.instagram`; `applyToAutopilot: true` enables `useImportedStyle` and applies valid `preferredMediaKind`.
- **`settings.OptimalMediaConfig()` (`internal/settings/media.go`):** Curated baseline returned by `GET /api/media/settings` (`optimalDefaults`) and applied by `PUT /api/media/settings` with `resetToOptimal: true` (preserving existing `brandStyle` and `defaults.brandVisualStyle`): Google Flow defaults (`gemini-nano-banana-3` & `veo-3.1-generate-preview`), platform-native aspect ratios (`4:5` Meta/Instagram, `16:9` elsewhere), `audioEnabledByDefault: false`, `retentionDays: 60`, `storage.backend: "local"` (ready for `hybrid` S3 in `eu-central-1`, prefix `zenitcast/media`, `localMirror: true`), and review-first daily autopilot (`enabled: false`, `dailyTime: "09:00"`, `lookbackDays: 60`, `maxPostsPerDay: 1`, `preferredMediaKind: "auto"`, `useImportedStyle: true`, `includeAudio: false`, `autoApprove: false`, `autoSchedule: false`).
- **Studio UI (`/studio`, „Stil & Autonomie“):** Interactive 4-tab control center (`Übersicht & Assistent`, `Stil-Import (Instagram & Konten)`, `Optimal-Konfiguration`, `Backend-Daten & Anleitung`) backed by `GET /api/media/setup-guide`, `GET/PUT /api/media/style`, `POST /api/media/style/import`, and `GET/PUT /api/media/settings`.

---

## Direct Provider Setup

Built-in adapters live in `internal/media/provider/`. Trailing version segments such as `/v1` or `/v1beta` on `baseUrl` are normalized automatically so double paths like `/v1/v1` never occur.

| Provider ID | Display Name | Kinds | Default Base URL | Auth Header | Image-to-Video | Voices |
|---|---|---|---|---|---|---|
| `openart` | OpenArt | `image`, `video` | `https://api.openart.ai/v1` | `Authorization: Bearer <key>` | Yes | No |
| `gemini` | Google Flow (Nano Banana & Veo) | `image`, `video` | `https://generativelanguage.googleapis.com/v1beta` | `Authorization: Bearer <token>` (OAuth) / `x-goog-api-key: <key>` (Fallback) | Yes | No |
| `openai` | OpenAI & Compatible | `image`, `video`, `audio` (TTS) | `https://api.openai.com/v1` | `Authorization: Bearer <key>` | Yes | Yes (static list) |
| `elevenlabs` | ElevenLabs | `audio` (TTS, SFX) | `https://api.elevenlabs.io/v1` | `xi-api-key: <key>` | No | Yes (`/v1/voices`) |
| `antigravity` | Antigravity CLI (`agy`) | `image` | *(local/worker CLI)* | CLI login (`/data/cli-home`, no API key) | No | No |
| `custom` | Custom / ComfyUI / Webhook | `image`, `video`, `audio` | *(operator-supplied)* | Configurable (`Authorization: Bearer` default) | Yes | No |

- **Bounded Retries & Safe Fallback:** Provider HTTP calls (`internal/media/provider/http.go`) retry transient `429`/`502`/`503`/`504` responses at most **2 times** (`250 ms` base backoff, honoring numeric `Retry-After` capped at `10 s`) for **idempotent methods only** (`GET`, `HEAD`, `OPTIONS`, `PUT`, `DELETE`). Non-idempotent `POST` generation calls are never blindly retried to avoid duplicate billing.
- **Transparent `CostHint` Annotations:** Every provider response attaches a concise non-dollar `CostHint` so operators can trace which backend generated an asset: `openart:<model>`, `gemini:<model>`, `openai:<model>`, `elevenlabs:tts` / `elevenlabs:sfx`, and `stub:free` (or `<provider>:<model>` / `<provider>:<kind>` via `enrichOutput`).
- **Live-Provider-Test (`POST /api/media/providers/{id}/test`, nur `ADMIN`):** Führt eine Live-Konnektivitäts- und Authentifizierungsprüfung aus und liefert `{ provider, ok, authMode?, latencyMs, message, models? }` zurück — ohne jemals API-Keys, Tokens oder andere Geheimnisse auszugeben.

### OpenArt (API + MCP)

Supports text-to-image (`flux-3-pro`), text-to-video (`kling-4.5-preview`), and image-to-video (max duration 10 s).

Store the API key via `PUT /api/media/providers/openart/key` (or on `/media-ai`), then enable OpenArt in the `media` config. You can optionally also connect an OpenArt MCP server:

```json
{
  "providers": {
    "openart": {
      "enabled": true,
      "baseUrl": "https://api.openart.ai/v1",
      "defaultImageModel": "flux-3-pro",
      "defaultVideoModel": "kling-4.5-preview",
      "timeoutSeconds": 300,
      "allowPrivate": false
    }
  },
  "mcpServers": [
    {
      "id": "openart-mcp",
      "name": "OpenArt MCP",
      "enabled": true,
      "transport": "streamable-http",
      "url": "https://mcp.example.org/openart",
      "allowedTools": ["generate_image", "generate_video"],
      "toolMappings": {
        "generate_image": {
          "kind": "image",
          "promptArg": "prompt",
          "modelArg": "model",
          "aspectRatioArg": "aspect_ratio"
        },
        "generate_video": {
          "kind": "video",
          "promptArg": "prompt",
          "imageArg": "image_url",
          "durationArg": "duration_seconds"
        }
      },
      "timeoutSeconds": 300,
      "allowPrivate": false
    }
  ]
}
```

### ElevenLabs (API TTS/SFX/Voices + MCP)

Supports TTS (`POST /v1/text-to-speech/{voiceId}`), sound effects (`POST /v1/sound-generation`), and live voice listing (`GET /v1/voices`). Built-in audio models: `eleven_v3` (default for TTS), `eleven_v4`, `eleven_flash_v2_5`. Max SFX duration: 22 s.

Store the API key via `PUT /api/media/providers/elevenlabs/key`. Music generation (`audioMusic`) can be served through an ElevenLabs MCP server if exposed by your MCP endpoint:

```json
{
  "providers": {
    "elevenlabs": {
      "enabled": true,
      "baseUrl": "https://api.elevenlabs.io/v1",
      "defaultAudioModel": "eleven_v3",
      "defaultVoiceId": "21m00Tcm4TlvDq8ikWAM",
      "timeoutSeconds": 120,
      "allowPrivate": false
    }
  },
  "mcpServers": [
    {
      "id": "elevenlabs-mcp",
      "name": "ElevenLabs MCP",
      "enabled": true,
      "transport": "stdio",
      "command": "elevenlabs-mcp",
      "args": [],
      "allowedTools": ["text_to_speech", "sound_effect"],
      "toolMappings": {
        "text_to_speech": {
          "kind": "audio",
          "promptArg": "text",
          "voiceArg": "voice_id",
          "modelArg": "model_id"
        },
        "sound_effect": {
          "kind": "audio",
          "promptArg": "text",
          "durationArg": "duration_seconds"
        }
      },
      "timeoutSeconds": 120,
      "allowPrivate": false
    }
  ]
}
```

Set the MCP server's `ELEVENLABS_API_KEY` via `PUT /api/mcp/servers/elevenlabs-mcp/secret` with `{"env": {"ELEVENLABS_API_KEY": "..."}}`.

### Google Flow (Nano Banana & Veo) — Ein Google-Konto

> **Transparent note:** The `flow.google.com` consumer web UI does not offer an official public REST API. ZenitCast deliberately does **not** scrape cookies or automate browser sessions. Instead, it uses the **official Google OAuth 2.0 (Authorization Code + PKCE S256) / Gemini API / Vertex AI** stack so a **single connected Google account** powers **both** Nano Banana image generation and Veo video / image-to-video generation.

#### Supported Models

| Stage / Kind | Model ID | Notes |
|---|---|---|
| **Nano Banana (Bild)** | `gemini-nano-banana-3` | **Default** (`:generateContent`, supports optional reference image) |
| **Nano Banana (Bild)** | `gemini-3-pro-image` | High-quality Gemini image model (`:generateContent`) |
| **Nano Banana (Bild)** | `gemini-3.1-flash-image` | Fast Gemini image model (`:generateContent`) |
| **Veo (Video / Image-to-Video)** | `veo-3.1-generate-preview` | **Default** (`:predictLongRunning`, optional native `generateAudio`) |
| **Veo (Video / Image-to-Video)** | `veo-3.1-fast-generate-preview` | Fast Veo 3.1 (`:predictLongRunning`, optional native `generateAudio`) |
| **Gemini Omni (Video)** | `gemini-omni-1.2-flash` | Multimodal fast video generation |

- Supported aspect ratios: `1:1`, `4:3`, `3:4`, `16:9`, `9:16`. Max duration: `8 s`.
- **Automatic Endpoint Routing:** When an OAuth access token **and** `gcpProjectId` are configured with the default Gemini base URL, requests route to Vertex AI (`https://<gcpLocation>-aiplatform.googleapis.com/v1/projects/<gcpProjectId>/locations/<gcpLocation>/publishers/google/models/<model>:<action>`, default location `us-central1`) using `Authorization: Bearer` and `x-goog-user-project`, and poll long-running Veo jobs via `:fetchPredictOperation`. Otherwise, requests target the Gemini API (`https://generativelanguage.googleapis.com/v1beta/models/<model>:<action>`) and poll via `GET /v1beta/<operationName>`.

#### Google Cloud Console Setup (Step by Step)

1. Open the Google Cloud Console and select (or create) your project.
2. Enable the **Generative Language API** (and, if using Vertex AI routing, the **Vertex AI API**).
3. Configure the **OAuth consent screen** and create an **OAuth 2.0 Client ID** of type **Web application**.
4. Add the exact authorized redirect URI:
   ```text
   ${ZENITCAST_PUBLIC_URL}/api/media/google/oauth/callback
   ```
5. In ZenitCast under **`/media-ai`** (admin only), save `clientId`, `clientSecret`, and optionally `gcpProjectId` and `gcpLocation` (`PUT /api/media/google/oauth/client`).
6. Click **Google-Konto verbinden** (`POST /api/media/google/oauth/start`). Nach erfolgreichem Google-Flow-OAuth-Login wird `providers.gemini.enabled` automatisch auf `true` gesetzt (nicht-fatal, falls das Konfigurations-Update fehlschlägt). ZenitCast requests the following scopes with `access_type=offline`, `prompt=consent`, and PKCE `S256`:
   - `openid`
   - `email`
   - `profile`
   - `https://www.googleapis.com/auth/cloud-platform`
   - `https://www.googleapis.com/auth/generative-language`
7. **Fallback (Single API Key):** Alternatively, you can skip OAuth and store a single Google AI Studio API key via `PUT /api/media/providers/gemini/key` (also on `/media-ai`). If both an OAuth token and an API key exist, the OAuth token takes precedence.

OAuth endpoints (`internal/media/provider/google_oauth.go`):
- Authorization: `https://accounts.google.com/o/oauth2/v2/auth`
- Token exchange & refresh: `https://oauth2.googleapis.com/token`
- User info: `https://openidconnect.googleapis.com/v1/userinfo`

```json
{
  "providers": {
    "gemini": {
      "enabled": true,
      "baseUrl": "https://generativelanguage.googleapis.com/v1beta",
      "defaultImageModel": "gemini-nano-banana-3",
      "defaultVideoModel": "veo-3.1-generate-preview",
      "gcpProjectId": "",
      "gcpLocation": "us-central1",
      "timeoutSeconds": 300,
      "allowPrivate": false
    }
  }
}
```

#### 1-Click Multi-Provider 2-Stage Pipeline (`Reel & Flow`: `Keyframe → Image-to-Video`)

`POST /api/drafts/{id}/media/google-flow` orchestrates both stages from a single request (`internal/media/google_flow.go`). It supports **multi-provider routing** so you can combine e.g. **`keyframeProvider: "antigravity"`** (or `"gemini"`, `"openai"`, `"openart"`) for Stage 1 with **`videoProvider: "gemini"` (Veo 3.1)** or **`"openart"` (Kling 4.5)** for Stage 2, plus **`visualPreset`** (photorealism / cinematic preset engine) and **`reelMode: true`** (defaults aspect ratio to **`9:16`**):

1. Validates the draft has room for **2 assets** (`maxAssetsPerDraft`) and optionally loads a ready image `referenceAssetId` belonging to the same draft.
2. Immediately creates two linked `MediaAsset` rows sharing a `jobId` and returns **`202 Accepted`**:
   - **`keyframeAsset`** (`kind: "image"`, `status: "generating"`, `selected: false`, `provider`: `keyframeProvider` or `"gemini"`, `sourceAssetId`: optional `referenceAssetId`).
   - **`videoAsset`** (`kind: "video"`, `status: "queued"`, `selected: true`, `provider`: `videoProvider` or `"gemini"`, `sourceAssetId`: `keyframeAsset.id`).
3. **Stage 1 (Keyframe):** Applies the active `visualPreset` / `reelMode` directives and generates the keyframe image via `keyframeProvider` (default `"gemini"` / `gemini-nano-banana-3`, or `"antigravity"` via `agy CLI`, `"openai"` / `gpt-image-2.6-sunburst`, `"openart"` / `flux-3-pro`), optionally conditioned on the reference image, stores it, and marks `keyframeAsset` as `ready`.
4. **Stage 2 (Image-to-Video):** Marks `videoAsset` as `generating`, passes the Stage-1 keyframe to `videoProvider` (default `"gemini"` / `veo-3.1-generate-preview` or `"openart"` / `kling-4.5-preview`) with the `videoPrompt` (plus optional `generateAudio: true` for Veo-3.1 native audio), stores the resulting clip, marks `videoAsset` as `ready`, and re-syncs draft media.
5. **Graceful Stage-2 Error Handling:** If Stage 1 fails, both assets are marked `failed`. If Stage 2 fails after Stage 1 succeeded, **only** `videoAsset` is marked `failed` — the generated keyframe remains **`ready`** and usable for the draft (or for a retry).

#### Security & Token Lifecycle

- **Encrypted AES-256-GCM Vault Scopes:** OAuth client credentials and optional GCP project routing live under `media.google.oauth.client` (name `"default"`), and user tokens/profile metadata live under `media.google.oauth.token` (name `"default"`). Both are automatically covered by key rotation (`ZENITCAST_ENCRYPTION_KEY_OLD`).
- **Silent Mutex-Serialized Auto-Refresh:** `RefreshableGoogleOAuth` (`internal/web/vault.go`) checks token expiry before use. When the access token is empty or expires within **2 minutes** (and a refresh token is present), it acquires a mutex, re-reads the Vault to share concurrent renewals, refreshes via `oauth2.googleapis.com/token`, preserves the existing refresh token/profile if omitted by Google, and persists the renewed token encrypted at rest.
- **Single-Use PKCE State with Session Binding:** `POST /api/media/google/oauth/start` stores the PKCE verifier sealed with the keyring (AAD `google-oauth:<state>`) in Redis under `<prefix>google:oauth:state:<sha256(state)>` along with the initiating admin's `sessionId` and `userId`. The callback consumes it atomically via `GetDel` and rejects mismatches with `session_mismatch` or `invalid_state`.
- **`netguard` SSRF Protection & Redaction:** All Google OAuth and Gemini/Vertex HTTP clients use `netguard.Guard`. `GoogleOAuthClient.String()`/`GoString()`, `GoogleOAuthToken.String()`/`GoString()`, `redactSecrets`, and `ProviderError` ensure client secrets, codes, verifiers, and tokens never appear in logs or responses.

### OpenAI & Compatible Gateways (LiteLLM, OpenRouter, fal.ai)

The `openai` adapter targets `/v1/images/generations`, `/v1/videos/generations`, and `/v1/audio/speech` (TTS only). Built-in models:

- **Image:** `gpt-image-2.6-sunburst` (default), `gpt-image-2.6-flare`
- **Audio (TTS / Realtime):** `gpt-realtime-2.1-mini` (default)
- **Vision-AI (Stil-Import 2.0):** `gpt-5-mini` (default OpenAI vision model)
- **Static Voices:** `alloy` (default), `nova`, `shimmer`, `echo`, `onyx`, `fable`

To point at an OpenAI-compatible gateway such as **LiteLLM**, **OpenRouter**, or a compatible **fal.ai** proxy, override `baseUrl` and default models, and store the gateway key via `PUT /api/media/providers/openai/key`:

```json
{
  "providers": {
    "openai": {
      "enabled": true,
      "baseUrl": "https://litellm.example.org/v1",
      "defaultImageModel": "gpt-image-2.6-sunburst",
      "defaultAudioModel": "gpt-realtime-2.1-mini",
      "defaultVoiceId": "nova",
      "timeoutSeconds": 180,
      "allowPrivate": false
    }
  }
}
```

### Antigravity CLI (`agy` — Nano Banana Image Generation)

Uses the installed **`agy` CLI** (`image-generator` subagent / Nano Banana) to generate images without any API key or Vault secret — it reuses the shared CLI authentication stored under **`/data/cli-home`** (installed and logged in via **`/llm`**).

- **Split `app` + `worker` (Kubernetes) vs. Standalone:** In split deployments, `app` dispatches **`CmdMediaImage`** (and **`CmdProbe`**) over Redis to `worker`, reading `llm_adapter_state` for non-blocking readiness status. In standalone/dev setups, it falls back to **`LocalAntigravityRunner`**.
- **Safe CLI Invocation:** Model `"auto"` (default) omits `--model`; ZenitCast **never** passes `--dangerously-skip-permissions`. Explicit high-tier model choices include `gemini-4-neon-high`, `gemini-4-carbon-high`, `gemini-helium-high`, and `gemini-4-hydrogen-high`.
- **Security Containment:** Each run executes inside a dedicated `0700` temporary sandbox with strict symlink/path containment inside both the sandbox and the conversation `brain/<uuid>` directory, enforces a **`16 MiB`** output limit, validates image magic bytes, automatically cleans up generated brain files, and sanitizes errors/paths before returning or logging them.
- **Reference Images (`sourceAssetId`):** `POST /api/drafts/{id}/media/generate` forwards `sourceAssetId` for **`image`** mode as well (in addition to image-to-video and muxing).

```json
{
  "providers": {
    "antigravity": {
      "enabled": true,
      "defaultImageModel": "auto",
      "timeoutSeconds": 240,
      "allowPrivate": false
    }
  }
}
```

### Self-Hosted / ComfyUI / Webhook (`custom`)

The `custom` adapter integrates self-hosted pipelines, ComfyUI gateways, or custom HTTP webhooks for `image`, `video`, `imageToVideo`, and `audio` (default paths: `/generate/image`, `/generate/video`, `/generate/audio`, max duration 60 s).

> **Private network opt-in:** Outgoing requests to private RFC 1918 / RFC 4193 / RFC 6598 LAN addresses are **blocked by default**. For an internal server (for example `http://10.0.10.25:8188`), explicitly set `"allowPrivate": true`. Loopback (`127.0.0.1`, `::1`), link-local (`169.254.169.254`), and cloud metadata endpoints **always** remain blocked even with `allowPrivate: true`.

```json
{
  "providers": {
    "custom": {
      "enabled": true,
      "baseUrl": "http://10.0.10.25:8188",
      "defaultImageModel": "flux-schnell",
      "timeoutSeconds": 180,
      "allowPrivate": true
    }
  }
}
```

Optional API keys are stored via `PUT /api/media/providers/custom/key` and sent as `Authorization: Bearer <key>` by default.

---

## External MCP Servers

ZenitCast ships a lightweight, dependency-free MCP client (`internal/mcp`, protocol version `2025-03-26`) speaking JSON-RPC 2.0.

### Supported Transports

| Transport | Value | Required Config | Notes |
|---|---|---|---|
| Streamable HTTP | `"streamable-http"` | `url` | Uses `netguard.Guard` HTTP client; supports bearer token and custom headers via Vault |
| Server-Sent Events | `"sse"` | `url` | Uses `netguard.Guard` HTTP client; supports bearer token and custom headers via Vault |
| Stdio Subprocess | `"stdio"` | `command`, optional `args` | Isolated subprocess with whitelisted env, bounded stderr tail (64 KiB), and process-group shutdown |

### Tool Mappings & Routing

1. **Discover tools:** Admins run `POST /api/mcp/servers/{id}/probe` (or click **Prüfen** / **Alle MCP-Server testen** on `/media-ai`). Discovered tools are cached (default TTL 5 min) and classified by `toolMappings` and heuristics.
   - `ServerStatus` includes optional diagnostic metadata populated on probe: `protocolVersion`, `serverName`, `serverVersion`, and `latencyMs`.
2. **Allowlist tools:** Add exact tool names to `allowedTools`. Tools not in `allowedTools` are shown in the UI as blocked and **cannot** be called.
3. **Validate required arguments:** After enforcing `allowedTools` (`ErrToolNotAllowed`), `Client.CallTool` runs `ValidateToolArgs` against the cached tool's `inputSchema.required` array and rejects missing or `nil` arguments with `ErrInvalidArgs` before opening a remote call.
4. **Map arguments:** `toolMappings` maps ZenitCast's canonical generation fields onto each MCP tool's JSON input schema:
   - `kind`: `"image"`, `"video"`, or `"audio"` (required)
   - `promptArg`, `imageArg`, `modelArg`, `aspectRatioArg`, `durationArg`, `voiceArg`
   - `extraArgs`: static JSON object merged into every call
5. **Route by fallback list:** In `routing`, reference either a built-in provider ID (e.g. `"gemini"`) or an MCP tool using the syntax **`mcp:<serverId>:<toolName>`**:

```json
{
  "routing": {
    "image": ["mcp:openart-mcp:generate_image", "gemini", "openai"],
    "video": ["gemini", "openart"],
    "imageToVideo": ["mcp:openart-mcp:generate_video", "openart", "gemini"],
    "audioTts": ["elevenlabs", "openai"],
    "audioSfx": ["elevenlabs"],
    "audioMusic": ["mcp:elevenlabs-mcp:music_generate"]
  }
}
```

### Transport Resilience

- **Stale Streamable HTTP Session Re-init:** If a `streamable-http` request receives HTTP `404` or `410` for an active `Mcp-Session-Id`, the client transparently re-runs `initialize` + `notifications/initialized` once and retries the call with the new session ID.
- **Idempotent Retries Only:** Both `streamable-http` and `sse` retry transient `429`/`502`/`503`/`504` responses at most **2 times** (`100 ms` base backoff, honoring numeric or HTTP-date `Retry-After` capped at `5 s`) **only for idempotent JSON-RPC methods** (`initialize`, `tools/list`, and `notifications/initialized`). Potentially paid `tools/call` requests are never blindly retried.

---

## S3 Object Storage & 60-Tage-Aufbewahrung

ZenitCast supports three storage backends configured under `storage` in the `media` document:

- **`local` (default):** Stores assets on disk under `<ZENITCAST_DATA_DIR>/media`.
  - *Kubernetes persistence note:* In `deploy/k8s/`, the `zenitcast-data` RWO PVC (`5Gi`) is mounted only on `worker`. In the Helm chart (`deploy/helm/zenitcast/values.yaml`), `app.persistence.enabled` defaults to `false` (keep disabled for `replicaCount > 1` unless `existingClaim` references a `ReadWriteMany` PVC; enabling it switches the Deployment strategy to `Recreate` for safe `ReadWriteOnce` mounting). Use `backend: "s3"` for stateless multi-replica `app` deployments without shared PVCs.
- **`s3`:** Stores assets directly in any S3-compatible object store using a **pure-Go AWS Signature Version 4** signer (`internal/media/s3_sigv4.go`, `AWS4-HMAC-SHA256`, no external SDK dependency) supporting both **Path-Style** (`pathStyle: true`) and **Virtual-Host-Style** (`pathStyle: false`) addressing. Objects larger than 4 MiB spill to a temporary file during `Open` and are removed on `Close`.
  - *Bounded retries (`internal/media/s3_storage.go`):* Transient `429`/`502`/`503`/`504` responses are retried at most **2 times** (`maxS3Retries = 2`, `250 ms` base exponential backoff; numeric `Retry-After` capped at `5 s`) **only** when the request body is absent or rewindable via `GetBody`. Each retry is re-signed with fresh SigV4 headers.
- **`hybrid`:** Uses S3 as the durable primary backend and `LocalStorage` as a transparent read/write mirror (cache hits avoid S3 round-trips and supply local filesystem paths for `ffmpeg` muxing).

### Provider Examples

Store the S3 credentials (`accessKeyId`, `secretAccessKey`, optional `sessionToken`) write-only via `PUT /api/media/storage/credentials` (or on `/media-ai`). Never place credentials in the `media` JSON document.

**AWS S3 (Virtual-Host-Style):**

```json
{
  "storage": {
    "backend": "s3",
    "retentionDays": 60,
    "s3": {
      "endpoint": "https://s3.eu-central-1.amazonaws.com",
      "region": "eu-central-1",
      "bucket": "my-zenitcast-media",
      "prefix": "zenitcast/media",
      "pathStyle": false,
      "allowPrivate": false,
      "timeoutSeconds": 60,
      "localMirror": true
    }
  }
}
```

**MinIO (Self-Hosted LAN, Path-Style + Private Network Opt-In):**

```json
{
  "storage": {
    "backend": "hybrid",
    "retentionDays": 60,
    "s3": {
      "endpoint": "http://10.0.10.30:9000",
      "region": "us-east-1",
      "bucket": "zenitcast-media",
      "prefix": "zenitcast/media",
      "pathStyle": true,
      "allowPrivate": true,
      "timeoutSeconds": 60,
      "localMirror": true
    }
  }
}
```

**Cloudflare R2:**

```json
{
  "storage": {
    "backend": "s3",
    "retentionDays": 60,
    "s3": {
      "endpoint": "https://<account-id>.r2.cloudflarestorage.com",
      "region": "auto",
      "bucket": "zenitcast-media",
      "prefix": "zenitcast/media",
      "pathStyle": true,
      "allowPrivate": false,
      "timeoutSeconds": 60,
      "localMirror": true
    }
  }
}
```

**Hetzner Object Storage:**

```json
{
  "storage": {
    "backend": "hybrid",
    "retentionDays": 60,
    "s3": {
      "endpoint": "https://fsn1.your-objectstorage.com",
      "region": "fsn1",
      "bucket": "zenitcast-media",
      "prefix": "zenitcast/media",
      "pathStyle": false,
      "allowPrivate": false,
      "timeoutSeconds": 60,
      "localMirror": true
    }
  }
}
```

### Security, Validation, Probe & 60-Day Cleanup

- **Encrypted Vault (`media.storage`):** S3 credentials are stored write-only under Vault scope `media.storage` (name `"s3"`, AES-256-GCM with AAD). `S3Credentials.String()` / `GoString()` return `"[REDACTED]"`. `redactS3` strips raw and URL-/path-encoded keys/tokens, `Authorization` / `x-amz-security-token` headers, SigV4 query parameters (`x-amz-signature`, `x-amz-credential`, `x-amz-security-token`), and XML fields (`AccessKeyId`, `SignatureProvided`) from errors and logs. Transport errors are wrapped in `redactedError` so `errors.Is` matching (e.g., `context.Canceled`, `context.DeadlineExceeded`) continues to work without exposing unredacted strings.
- **`netguard` SSRF Protection:** `S3Storage` wraps its HTTP transport with `netguard.Guard`. Loopback (`127.0.0.0/8`, `::1`), link-local (`169.254.0.0/16`, `fe80::/10`), and cloud metadata endpoints are **always blocked**. RFC 1918 / RFC 4193 / RFC 6598 private networks are blocked unless `allowPrivate: true` is explicitly set (e.g., for LAN MinIO).
- **Pre-Upload Inspection:** `S3Storage.Put` runs `InspectMedia` (magic bytes, kind matching, SVG/HTML/script XSS rejection, and dimension/pixel bomb caps) **before** uploading any bytes to S3.
- **Connectivity Probe Round-Trip:** `POST /api/media/storage/test` (or **S3-Verbindung testen** on `/media-ai`) executes a lightweight `write → read → verify → delete` round-trip under `<prefix>/.zenitcast-probe/<uuid>` and returns `ok`, `backend`, `latencyMs`, and `message`.
- **Automatic 60-Day Retention:** Periodic housekeeping (`CleanupExpired`) uses `storage.retentionDays` (fallback `defaults.retentionDays`, fallback `DefaultRetentionDays = 60`) to delete expired `media_asset` rows and their backing objects, re-sync affected drafts, and sweep orphaned objects older than the cutoff via `DeleteOlderThan` on **both S3 and Local storage** (including local mirror files in `hybrid` mode).

---

## Post-Beliebtheitsanalyse & Täglicher Post (Autopilot)

### 60-Day Post Popularity Insights (`internal/analytics/insights.go`)

`InsightsService.Report` aggregates published post metrics over a configurable lookback window (default **`60` days**, clamped `1..365`, optional `platform` filter, top limit default `15`, clamped `1..100`).

- **Popularity Score Formula** (rounded to 2 decimals):
  ```
  score = likes × 1.0 + comments × 3.0 + shares × 4.0 + clicks × 2.0 + impressions × 0.01
  ```
- **Engagement Rate** (rounded to 4 decimals): `(likes + comments + shares + clicks) / impressions` (`0` when `impressions <= 0`).
- **Report Breakdowns (`PostInsightsReport`):**
  - `TopPosts`: highest-scoring posts with 140-rune text snippet, media kind, provider, model, and deduplicated hashtags.
  - `ByPlatform`: posts, impressions, engagements, `avgScore`, and `avgEngagementRate` per platform.
  - `ByMediaKind`: performance by primary media kind (`image`, `video`, `audio`, `mux`, or `text-only`).
  - `ByProvider`: performance by AI media provider.
  - `TopHashtags`: top `20` normalized hashtags (deduplicated per post).
  - `BestTimes`: top `10` weekday/hour slots (`weekday: 0..6`, `hour: 0..23`).
  - `DailyTrend`: chronological daily volume and `avgScore` series (`YYYY-MM-DD`).
  - `Recommendations`: deterministic **German** recommendations generated once at least `3` published posts with metrics exist (highlighting best media kind vs. text-only uplift, strongest platform, best time slot, and top hashtags).

### Idempotent Daily Autopilot (`internal/autopilot/`)

The daily autopilot polls every minute (`DefaultTick`) and runs at most once per calendar day per configured schedule:

- **Schedule & Idempotency:** Evaluates `dailyTime` (default `"09:00"`) in the configured IANA timezone (default `"Europe/Berlin"`, bundled via `time/tzdata`) and checks `HasScheduledAutopilotRunOnDate` so restarts or overlapping ticks never create duplicate scheduled runs for the same day.
- **Insights-Driven Media Selection (`preferredMediaKind: "auto"`):** Reads the 60-day insights report and calls `SelectBestMediaKind` (mapping `mux` → `video`). When at least `2` posts exist, it picks the highest-scoring media kind (skipping `text-only` unless text-only strictly outperforms rich media); with fewer than `2` posts it falls back to `"image"`. Explicit overrides (`"none"`, `"image"`, `"video"`, `"audio"`) are honored verbatim.
- **Safe Review-First Defaults:** `autoApprove: false` and `autoSchedule: false` leave generated drafts in review unless explicitly enabled. `includeAudio: false` keeps audio strictly optional.
- **Run History & Manual Trigger:** Every scheduled and manual run is persisted in PostgreSQL (`autopilot_run`, migration `00018_autopilot_runs.sql`). Editors can trigger a run manually via `POST /api/autopilot/run` (guarded by `ErrAlreadyRunning` → `409 already_running` and per-actor rate limiting).

---

## Security Model

### 1. Strict `allowedTools` Allowlist (Default-Deny)

`Client.CallTool` enforces `allowedTools` **before** opening any network connection or spawning any subprocess.

- **Empty `allowedTools` = ALL tool calls blocked** (returns `403` `tool_not_allowed`).
- Exact tool-name match required; wildcards are not allowed.

### 2. SSRF Protection (`netguard.Guard`)

Every outgoing HTTP client in `internal/mcp` and `internal/media/provider` wraps its `http.Transport` with `netguard.Guard`, checking the **resolved socket IP address** at dial time via `net.Dialer.Control` (covering DNS rebinding and redirects). `netguard.Canonical` strips IPv6 zone identifiers and unmaps IPv4-mapped, IPv4-translated (RFC 2765), deprecated IPv4-compatible (RFC 4291), and NAT64 (`64:ff9b::/96`) addresses before evaluation:

- **Always blocked** (cannot be bypassed by config): loopback (`127.0.0.0/8`, `::1`), link-local (`169.254.0.0/16`, `fe80::/10`, including AWS/GCP/Azure metadata `169.254.169.254`), unspecified (`0.0.0.0`, `::`), multicast, limited broadcast (`255.255.255.255`), `0.0.0.0/8`, `100.100.100.200`, and `fd00:ec2::254`.
- **Blocked by default (`allowPrivate: false`):** RFC 1918 private networks (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`), RFC 4193 (`fc00::/7`), and RFC 6598 (`100.64.0.0/10`).
- **Opt-in (`allowPrivate: true`):** Allows private LAN addresses only; loopback, link-local, and metadata endpoints remain blocked.

### 3. Encrypted Vault, RBAC & Redaction

- **AES-256-GCM Vault:** Provider API keys are stored under scope `media.provider` (AAD `secret:media.provider:<providerId>`), MCP secrets under scope `media.mcp` (AAD `secret:media.mcp:<serverId>`), S3 object storage credentials under scope `media.storage` (name `"s3"`, AAD `secret:media.storage:s3`), and Google Flow OAuth credentials under scopes `media.google.oauth.client` and `media.google.oauth.token` (name `"default"`). Key rotation (`ZENITCAST_ENCRYPTION_KEY_OLD`) covers all of these scopes automatically.
- **Write-only ADMIN-only API:** Only `ADMIN` users can set/delete keys, configure/start/disconnect Google Flow OAuth, set/delete MCP secrets, set/delete S3 storage credentials, test S3 storage, or probe MCP servers. Secrets are never returned by any endpoint (only booleans such as `configured` / `connected`).
- **Audit Logging:** Setting/deleting keys, managing Google Flow OAuth and starting Google Flow jobs, setting/deleting MCP secrets, probing MCP servers, managing S3 credentials, and testing storage write audit entries (`media.provider_key`, `media.google_oauth.client`, `media.google_oauth.start`, `media.google_oauth.connect`, `media.google_oauth.delete`, `media.google_flow.start`, `mcp.secret`, `mcp.probe`, `media.storage.credentials`, `media.storage.test`) containing only metadata (`set`, `secretChanged`, `hasProject`, `connected`, `hasToken`, `hasSessionToken`, `headerCount`, `envCount`, `healthy`, `ok`, `latencyMs`, `toolCount`), never secret values.
- **Redaction:** `ProviderConfig.String()`, `ProviderError`, and MCP error/status messages redact configured secrets before logging or returning to callers.

### 4. Storage Validation & Safe Serving

- **Magic-byte Inspection & XSS/Bomb Guards (`InspectMedia`):** `media.InspectMedia` rejects empty or truncated payloads (`< 3` bytes) with `ErrInvalidMedia`, scans the first **`4096` bytes** (`unsafePrefixScanBytes`, after stripping any UTF-8 BOM and leading whitespace) for active markup payloads (`<svg`, `<?xml` containing `<svg`, `<!doctype html`, `<html`, `<script`, `<iframe`), verifies file signatures (PNG, JPEG, GIF, WebP, MP4, WebM, WAV, Ogg, MP3, M4A, AAC), extracts image dimensions and WAV/MP4 duration in pure Go without decoding full streams, and rejects mismatched or unrecognized payloads (`422 unsupported_mime`). Active markup and oversized image headers (**`MaxImageDimension = 16384`**, **`MaxImagePixels = 100_000_000`**) are rejected with `ErrUnsafeMedia`.
- **Serialized Auto-Selection (`hasSelectedReadyAsset` + `autoSelectMu`):** Both uploads and completed asynchronous generation jobs acquire `autoSelectMu` before calling `hasSelectedReadyAsset(ctx, draftID, excludeID)`. An asset is automatically marked `selected: true` only when the draft has no other `ready` + `selected` asset, preventing duplicate auto-selection during concurrent uploads or generations.
- **Per-kind Size Caps:** Enforced during generation, MCP extraction, upload, and storage (`maxImageMB`, `maxVideoMB`, `maxAudioMB`; defaults 16 / 200 / 32 MiB).
- **Path-traversal Protection:** `LocalStorage` rejects empty keys, NUL bytes, backslashes, absolute paths, Windows drive prefixes, `.` / `..` segments, and symlinks escaping `<ZENITCAST_DATA_DIR>/media`. Writes are atomic (temp file + sync + rename).
- **Hardened HTTP Streaming & Missing-File `404`:** `GET /api/media/{id}` sets `X-Content-Type-Options: nosniff`, `Content-Security-Policy: default-src 'none'; sandbox`, `Cache-Control: private, no-cache`, and a quoted `ETag` (from the asset's `SHA256`), serving via `http.ServeContent` for native HTTP `Range` seeking and `304 Not Modified` revalidation. When a backing local or S3 object is missing (`os.ErrNotExist`), `OpenAsset` wraps `os.ErrNotExist` and `GET /api/media/{id}` returns HTTP **`404`** (`not_found`).

### 5. HTTP Rate Limits

Per-actor (falling back to client IP when unauthenticated) bounded-memory token-bucket limiters protect expensive media and MCP endpoints:

- **`POST /api/drafts/{id}/media/generate` & `POST /api/drafts/{id}/media/prompt`:** `20` requests/min, burst `6`.
- **`POST /api/drafts/{id}/media/google-flow`, `POST /api/mcp/servers/{id}/probe` & `POST /api/media/storage/test`:** `10` requests/min, burst `3`.
- **`POST /api/autopilot/run`:** `6` requests/min, burst `2`.
- Exceeding a limit returns **`429 rate_limited`** with a **`Retry-After`** header (seconds).
- In tests or trusted internal deployments, rate limiting can be disabled via `web.Options.DisableMediaRateLimit`.

### 6. Stdio Subprocess Isolation

When running an MCP server with `transport: "stdio"`:

- **Whitelisted Environment:** `mcp.BuildEnv` clears the inherited environment and allows only baseline OS variables (`PATH`, `HOME`, `LANG`, `TZ`, `TMPDIR`, `TEMP`; on Windows also `USERPROFILE`, `TMP`, `SystemRoot`, `PATHEXT`, `COMSPEC`) plus explicit secrets from the Vault. Explicit overrides cannot replace `PATH`, `HOME`, or `USERPROFILE`.
- **Bounded stderr:** stderr is captured in a ring/tail buffer capped at `64 KiB` (`DefaultMaxStderrBytes`).
- **Clean Shutdown:** Subprocesses run in their own process group and are terminated cleanly with a `2 s` grace period on close.

---

## Optional `ffmpeg` Audio + Video Muxing

Muxing is handled by `internal/media.Muxer` (`internal/media/mux.go`):

- Resolves `ffmpeg` lazily from `PATH` via `exec.LookPath("ffmpeg")`.
- Invokes `ffmpeg` as a **pure argv list** (no shell) requiring absolute paths (preventing flag injection via leading `-`):
  ```
  ffmpeg -y -i <videoPath> -i <audioPath> -c:v copy -c:a aac -shortest <outPath>
  ```
- Timeout: `2 minutes` per mux operation with a `2 s` kill grace period and bounded `16 KiB` stderr tail.
- **Standalone Mux-Only Mode:** Existing ready video and audio assets belonging to the same draft can be combined without calling any AI provider by calling `POST /api/drafts/{id}/media/generate` with:
  ```json
  {
    "kind": "video",
    "muxWithVideo": true,
    "sourceAssetId": "<ready-video-uuid>",
    "attachAudioAssetId": "<ready-audio-uuid>",
    "prompt": ""
  }
  ```
  When `ffmpeg` is absent, standalone mux-only requests fail immediately with **`422 ffmpeg_unavailable`** (`ErrFFmpegUnavailable`).
- **Graceful Fallback:** When `ffmpeg` is not installed:
  - `GET /api/media/capabilities` returns `"ffmpegAvailable": false`.
  - Video and standalone audio generation continue to succeed without error.
  - Both `/media-ai` and the Media Studio show an informational notice explaining that muxing is disabled until `ffmpeg` is installed.

---

## Lifecycle: Crash Recovery, Retention & Orphan Sweep

- **Crash Recovery (`RecoverStuckJobs` / `FailStuckMediaAssets`):** At startup and on each periodic housekeeping tick (`1 h` default), ZenitCast marks any `queued` or `generating` media asset older than **`15 minutes`** (`mediaStuckJobAge`) as `failed` so interrupted jobs never hang indefinitely.
- **Retention Cleanup (`CleanupExpired`):** Periodic housekeeping deletes expired media assets and their backing objects based on `storage.retentionDays` (fallback `defaults.retentionDays`, default `60`), re-syncs affected drafts' `media` JSON snapshots, and removes orphaned objects older than the cutoff across **both S3 and Local storage** via `DeleteOlderThan`.
- **Orphan Sweep (`LocalStorage.SweepOrphans`):** Removes unreferenced files from `<ZENITCAST_DATA_DIR>/media` older than the provided grace duration when they are absent from the active key set.

---

## End-to-End Scheduled Publishing & Pre-Publish Validation

- **Scheduled Publishing (`schedule.Config.MediaLoader`):** Immediately before calling `conn.Publish(...)`, the scheduler loads selected, ready media assets (including raw bytes) via `MediaLoader` and populates `publish.PostContent.Media`. If a selected asset is missing or unreadable on disk, publishing **fails permanently without posting** (`publish.CodeInvalidContent`), preventing accidental text-only posts.
- **Pre-Publish Validation (`internal/pipeline/validate.go`):** `Validate` and `ValidateLocal` pass the draft's selected media metadata to each platform connector's media validator and additionally emit a **`missing-alt-text`** warning for every selected `image` or `video` whose `altText` is blank.

---

## Observability (Prometheus Metrics)

`Service.RegisterMetrics` (`internal/media/metrics.go`) registers five collectors on the Prometheus registry served at `/metrics`:

| Metric | Type | Labels | Description |
|---|---|---|---|
| `zenitcast_media_generations_total` | Counter | `kind`, `source`, `status` | Total asynchronous media generation jobs |
| `zenitcast_media_generation_duration_seconds` | Histogram | `kind`, `source` | Duration of media generation jobs in seconds (`prometheus.DefBuckets`) |
| `zenitcast_media_uploads_total` | Counter | `kind`, `status` | Total local media uploads |
| `zenitcast_mcp_tool_calls_total` | Counter | `server`, `status` | Total MCP media tool calls |
| `zenitcast_media_mux_total` | Counter | `status` | Total FFmpeg audio/video mux attempts |

### Aktivitäts-Protokoll & Live-Stream (SSE)

- **`GET /api/media/logs`:** Liefert aktuelle, begrenzte In-Memory-Einträge (`MediaActivityEntry`) der Mediengenerierung inkl. `progressPct` (`{"items": MediaActivityEntry[]}`). Optionale Query-Filter: `draftId`, `status`, `kind` und `limit` (`1..100`).
- **`GET /api/media/logs/stream`:** Server-Sent Events (SSE) Live-Stream für `MediaActivityEntry`-Ereignisse mit `15 s`-Keepalive, begrenzt auf `64` gleichzeitige Abonnenten. Die UI schaltet bei fehlender oder unterbrochener SSE-Verbindung automatisch auf Polling zurück.

---

## Platform Publishing Media Support

Exact limits enforced by the connectors in `internal/publish/*`:

| Platform | Max Items | Allowed Kinds | Connector Limits & Notes |
|---|---|---|---|
| **Bluesky** | `4` | `image`, `video` | Up to 4 images (**max `1,000,000` bytes / 1 MB each**) **or** exactly 1 video (**max 100 MiB**). Mixing images and video is rejected. Sends optional `aspectRatio` (`width`, `height`) on image and video embeds when known. |
| **Mastodon** | `4` | `image`, `video`, `audio` | Up to 4 attachments via Mastodon media API; polls processing status with a bounded timeout (`DefaultMediaPollAttempt = 10`, `DefaultMediaPollEvery = 2s`). |
| **Discord** | `10` | `image`, `video`, `audio` | Up to 10 multipart file attachments per webhook message, **max 25 MiB (`25 << 20` bytes) per file**. |
| **Meta (Facebook Page)** | `1` | `image`, `video` | Single photo (`/{pageId}/photos` with `alt_text_custom`) or video (`/{pageId}/videos`) via **binary upload**. |
| **Meta (Instagram)** | `1` | `image`, `video` | Single image or Reel container; **requires a public `https://` URL** and rejects raw binary uploads (`IssueMediaInvalid` / `CodeInvalidContent`). |
| **LinkedIn** | `1` | `image` | Single image attachment on organization page posts. |
| **X** | `0` | *(none)* | Direct media upload is not implemented in the current OAuth 2.0 scope; attached media produces a `media-unsupported` validation issue. |
| **Reddit** | `0` | *(none)* | Text/link API only; attached media is rejected with `IssueMediaUnsupported`. |

---

## Web UI (Angular 22 + `zenit-ui`)

- **Media Studio (`web/src/app/shared/media-studio.ts`):** Embedded inside the Review Editor for each draft. Provides:
  - Tabs: **Bild**, **Video**, **Reel & Flow (2-Stufen)**, and **Audio (optional)** (audio controls are collapsed and disabled by default).
  - **Reel & Flow (2-Stufen):** 1-click multi-provider 2-stage pipeline with selectable `keyframeProvider` (including **`Antigravity (agy CLI)`**), `videoProvider` (Veo 3.1 / Kling 4.5), shared **`visualPreset`** (photorealism / cinematic presets), **`reelMode`** (`9:16` vertical Reel mode), keyframe prompt, video motion prompt, optional reference image, and optional Veo-3.1 native audio.
  - Provider / MCP tool selector (`provider:<id>` or `mcp:<serverId>:<tool>`).
  - LLM-assisted prompt & alt-text suggestion (`POST /api/drafts/{id}/media/prompt`).
  - **Image-to-Video** animation from any ready image asset (`Ausgangsbild (optional)`).
  - Optional voice selection for TTS providers (`GET /api/media/providers/{id}/voices`), optional audio attachment, and standalone **Mit Audio zusammenführen** muxing on ready video assets.
  - Drag-and-drop file upload zone, inline preview, alt-text editing, **Alt-Text fehlt** warning badge, **X ausgewählt für Post** summary badge, gallery reordering (**Nach oben** / **Nach unten**), **Erneut versuchen** on failed assets, and deletion.
  - Live status polling (`2.5 s`) while assets are `queued` or `generating`, automatically refreshing draft validation on changes.
  - **Live-Generierungs-Timeline & „Schnelltest-Bild“:** Zeigt den Fortschritt in Prozent (`progressPct`), einen Versuchszähler sowie ein aufklappbares Protokoll (über SSE `GET /api/media/logs/stream` mit automatischem Polling-Fallback auf `GET /api/media/logs`). Über den 1-Klick-Workflow **„Schnelltest-Bild“** lässt sich direkt im Media Studio ein schnelles Testbild auslösen.
- **Admin Page (`/media-ai`, `web/src/app/pages/media-ai.ts`):** Shows:
  - KPI summary strip (active direct providers, configured MCP servers, allowed/discovered MCP tools, FFmpeg muxing status) and quick link **Medien-Konfiguration öffnen** (`/settings`).
  - `ffmpeg` availability banner when absent.
  - All direct providers with status badges (`Aktiv`/`Deaktiviert`, `Konfiguriert`/`Kein Schlüssel`, `Private Adressen erlaubt`), direkten Aktivieren/Deaktivieren-Schaltern (`ADMIN`-only), Live-Provider-Test (`POST /api/media/providers/{id}/test`, `ADMIN`-only) und write-only API-Key-Verwaltung (`ADMIN`-only).
  - All configured MCP servers with bulk **Alle MCP-Server testen** probe, per-server **Prüfen** button, live **Tools filtern** input, expandable `inputSchema` inspector, allowlist status & classified kind, and write-only secret management (`token`, `headers`, `env`) for ADMIN users.
- **Studio (`/studio`):** Ergänzt direkte Aktivieren/Deaktivieren-Schalter für KI-Medien-Provider (`ADMIN`-only) neben dem Stil-Import und der Optimal-Konfiguration.
- **Einstellungen (`/settings`):** Vollständige visuelle Konfigurationsoberfläche für alle Konfigurationsdokumente (`general`, `brand`, `llm`, `media`, `platforms`, `prompts`) mit Live-Feldsuche, Modell-Voreinstellungen (Presets), Provider-/Plattform-Status-Badges, Ansichtsmodus-Umschalter und Hinweis-Badge für ungespeicherte Änderungen — live synchronisiert mit dem Raw-JSON-Editor.
