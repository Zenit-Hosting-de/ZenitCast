# AI Media & MCP Integration

ZenitCast supports generating, uploading, managing, and publishing **images**, **videos**, **image-to-video** animations, and **100% optional audio** (TTS voiceovers, sound effects, and music) directly inside the draft review workflow. Media can be created via built-in **direct provider adapters** or any external **Model Context Protocol (MCP)** server.

## Overview

- **Images:** Text-to-image generation (`png`, `jpeg`, `webp`, `gif`) and manual uploads.
- **Video & Image-to-Video:** Text-to-video and animating an existing ready image asset (`mp4`, `webm`).
- **Optional Audio:** Text-to-speech (`tts`), sound effects (`sfx`), and music (`music`) in `mp3`, `wav`, `ogg`, `m4a`, or `aac`. Audio is **disabled by default** (`audioEnabledByDefault: false`), collapsed in the UI, and never required for image or video posts.
- **Optional `ffmpeg` Muxing:** When `ffmpeg` is installed on the host/container `PATH`, ZenitCast can combine a video asset with an audio track into a single MP4/muxed asset (`source: "mux"`). When `ffmpeg` is absent, ZenitCast degrades gracefully: image, video, and standalone audio generation continue to work normally, and the UI surfaces a clear informational notice that muxing is unavailable.
- **Storage & Streaming:** Assets are stored locally under `<ZENITCAST_DATA_DIR>/media`, verified by magic bytes, protected against path traversal and symlinks, and streamed via `GET /api/media/{id}` with HTTP `Range` support and `X-Content-Type-Options: nosniff`.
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
      "defaultImageModel": "",
      "defaultVideoModel": "",
      "defaultAudioModel": "",
      "defaultVoiceId": "",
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
    "image": ["gemini", "openai", "openart"],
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
    "retentionDays": 90,
    "brandVisualStyle": ""
  }
}
```

### Schema Limits & Defaults

| Field | Default | Allowed Range | Notes |
|---|---|---|---|
| `providers.<id>.timeoutSeconds` | `120` (video providers `300`, openai `180`) | `1..1800` | Per-request / polling timeout |
| `providers.<id>.allowPrivate` | `false` | boolean | Opt-in for RFC 1918 / private LAN targets only |
| `defaults.audioEnabledByDefault` | `false` | boolean | Keeps optional audio off by default |
| `defaults.autoMuxAudioWithVideo` | `false` | boolean | Automatically mux when video + audio are present and `ffmpeg` is available |
| `defaults.maxImageMB` | `16` | `1..256` | Image upload and generation cap |
| `defaults.maxVideoMB` | `200` | `1..2048` | Video upload and generation cap |
| `defaults.maxAudioMB` | `32` | `1..512` | Audio upload and generation cap |
| `defaults.maxAssetsPerDraft` | `12` | `1..100` | Maximum assets attached to one draft |
| `defaults.retentionDays` | `90` | `1..3650` | Retention window for media cleanup |
| `defaults.brandVisualStyle` | `""` | up to 2000 chars | Appended to LLM media prompt suggestions |
| `mcpServers` | `[]` | up to 64 items | External MCP server definitions |

---

## Direct Provider Setup

Built-in adapters live in `internal/media/provider/`. Trailing version segments such as `/v1` or `/v1beta` on `baseUrl` are normalized automatically so double paths like `/v1/v1` never occur.

| Provider ID | Display Name | Kinds | Default Base URL | Auth Header | Image-to-Video | Voices |
|---|---|---|---|---|---|---|
| `openart` | OpenArt | `image`, `video` | `https://api.openart.ai/v1` | `Authorization: Bearer <key>` | Yes | No |
| `gemini` | Google Gemini (Imagen & Veo) | `image`, `video` | `https://generativelanguage.googleapis.com/v1beta` | `x-goog-api-key: <key>` | Yes | No |
| `openai` | OpenAI & Compatible | `image`, `video`, `audio` (TTS) | `https://api.openai.com/v1` | `Authorization: Bearer <key>` | Yes | Yes (static list) |
| `elevenlabs` | ElevenLabs | `audio` (TTS, SFX) | `https://api.elevenlabs.io/v1` | `xi-api-key: <key>` | No | Yes (`/v1/voices`) |
| `custom` | Custom / ComfyUI / Webhook | `image`, `video`, `audio` | *(operator-supplied)* | Configurable (`Authorization: Bearer` default) | Yes | No |

### OpenArt (API + MCP)

Supports text-to-image (`flux-1.1-pro`, `sdxl`, `photorealistic`), text-to-video (`kling-1.6`, `runway-gen3`, `minimax-video-01`), and image-to-video (max duration 10 s).

Store the API key via `PUT /api/media/providers/openart/key` (or on `/media-ai`), then enable OpenArt in the `media` config. You can optionally also connect an OpenArt MCP server:

```json
{
  "providers": {
    "openart": {
      "enabled": true,
      "baseUrl": "https://api.openart.ai/v1",
      "defaultImageModel": "flux-1.1-pro",
      "defaultVideoModel": "kling-1.6",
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

Supports TTS (`POST /v1/text-to-speech/{voiceId}`), sound effects (`POST /v1/sound-generation`), and live voice listing (`GET /v1/voices`). Built-in audio models: `eleven_multilingual_v2` (default for TTS), `eleven_flash_v2_5`, `eleven_turbo_v2_5`. Max SFX duration: 22 s.

Store the API key via `PUT /api/media/providers/elevenlabs/key`. Music generation (`audioMusic`) can be served through an ElevenLabs MCP server if exposed by your MCP endpoint:

```json
{
  "providers": {
    "elevenlabs": {
      "enabled": true,
      "baseUrl": "https://api.elevenlabs.io/v1",
      "defaultAudioModel": "eleven_multilingual_v2",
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

### Google Gemini (Imagen & Veo)

Supports image generation (`imagen-3.0-generate-002`, `gemini-2.5-flash-image`), text-to-video, and image-to-video (`veo-2.0-generate-001`, max duration 8 s) using the `x-goog-api-key` header.

- Imagen models use `:predict`; Gemini image models use `:generateContent`.
- Supported aspect ratios: `1:1`, `4:3`, `3:4`, `16:9`, `9:16`.

Store the API key via `PUT /api/media/providers/gemini/key`:

```json
{
  "providers": {
    "gemini": {
      "enabled": true,
      "baseUrl": "https://generativelanguage.googleapis.com/v1beta",
      "defaultImageModel": "imagen-3.0-generate-002",
      "defaultVideoModel": "veo-2.0-generate-001",
      "timeoutSeconds": 300,
      "allowPrivate": false
    }
  }
}
```

### OpenAI & Compatible Gateways (LiteLLM, OpenRouter, fal.ai)

The `openai` adapter targets `/v1/images/generations`, `/v1/videos/generations`, and `/v1/audio/speech` (TTS only). Built-in models:

- **Image:** `gpt-image-1` (default), `dall-e-3`
- **Video:** `sora-2` (default), `sora` (max duration 20 s; supports image-to-video)
- **Audio (TTS):** `gpt-4o-mini-tts` (default), `tts-1`, `tts-1-hd`
- **Static Voices:** `alloy` (default), `nova`, `shimmer`, `echo`, `onyx`, `fable`

To point at an OpenAI-compatible gateway such as **LiteLLM**, **OpenRouter**, or a compatible **fal.ai** proxy, override `baseUrl` and default models, and store the gateway key via `PUT /api/media/providers/openai/key`:

```json
{
  "providers": {
    "openai": {
      "enabled": true,
      "baseUrl": "https://litellm.example.org/v1",
      "defaultImageModel": "gpt-image-1",
      "defaultVideoModel": "sora-2",
      "defaultAudioModel": "gpt-4o-mini-tts",
      "defaultVoiceId": "nova",
      "timeoutSeconds": 180,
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

1. **Discover tools:** Admins run `POST /api/mcp/servers/{id}/probe` (or click **Prüfen** on `/media-ai`). Discovered tools are cached (default TTL 5 min) and classified by `toolMappings` and heuristics.
2. **Allowlist tools:** Add exact tool names to `allowedTools`. Tools not in `allowedTools` are shown in the UI as blocked and **cannot** be called.
3. **Map arguments:** `toolMappings` maps ZenitCast's canonical generation fields onto each MCP tool's JSON input schema:
   - `kind`: `"image"`, `"video"`, or `"audio"` (required)
   - `promptArg`, `imageArg`, `modelArg`, `aspectRatioArg`, `durationArg`, `voiceArg`
   - `extraArgs`: static JSON object merged into every call
4. **Route by fallback list:** In `routing`, reference either a built-in provider ID (e.g. `"gemini"`) or an MCP tool using the syntax **`mcp:<serverId>:<toolName>`**:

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

---

## Security Model

### 1. Strict `allowedTools` Allowlist (Default-Deny)

`Client.CallTool` enforces `allowedTools` **before** opening any network connection or spawning any subprocess.

- **Empty `allowedTools` = ALL tool calls blocked** (returns `403` `tool_not_allowed`).
- Exact tool-name match required; wildcards are not allowed.

### 2. SSRF Protection (`netguard.Guard`)

Every outgoing HTTP client in `internal/mcp` and `internal/media/provider` wraps its `http.Transport` with `netguard.Guard`, checking the **resolved socket IP address** at dial time (covering DNS rebinding and redirects):

- **Always blocked** (cannot be bypassed by config): loopback (`127.0.0.0/8`, `::1`), link-local (`169.254.0.0/16`, `fe80::/10`, including AWS/GCP/Azure metadata `169.254.169.254`), unspecified (`0.0.0.0`, `::`), multicast, `0.0.0.0/8`, `100.100.100.200`, and `fd00:ec2::254`.
- **Blocked by default (`allowPrivate: false`):** RFC 1918 private networks (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`), RFC 4193 (`fc00::/7`), and RFC 6598 (`100.64.0.0/10`).
- **Opt-in (`allowPrivate: true`):** Allows private LAN addresses only; loopback, link-local, and metadata endpoints remain blocked.

### 3. Encrypted Vault, RBAC & Redaction

- **AES-256-GCM Vault:** Provider API keys are stored under scope `media.provider` (AAD `secret:media.provider:<providerId>`) and MCP secrets under scope `media.mcp` (AAD `secret:media.mcp:<serverId>`). Key rotation (`ZENITCAST_ENCRYPTION_KEY_OLD`) covers both scopes automatically.
- **Write-only ADMIN-only API:** Only `ADMIN` users can set/delete keys, set/delete MCP secrets, or probe MCP servers. Secrets are never returned by any endpoint (only booleans such as `configured`).
- **Audit Logging:** Setting/deleting keys, setting/deleting MCP secrets, and probing MCP servers write audit entries (`media.provider_key`, `mcp.secret`, `mcp.probe`) containing only metadata (`set`, `hasToken`, `headerCount`, `envCount`, `healthy`, `toolCount`), never secret values.
- **Redaction:** `ProviderConfig.String()`, `ProviderError`, and MCP error/status messages redact configured secrets before logging or returning to callers.

### 4. Storage Validation & Safe Serving

- **Magic-byte MIME Verification:** `media.DetectMIME` inspects file signatures (PNG, JPEG, GIF, WebP, MP4, WebM, WAV, Ogg, MP3, M4A, AAC) and rejects mismatched or unrecognized payloads (`422 unsupported_mime`).
- **Per-kind Size Caps:** Enforced during generation, MCP extraction, upload, and storage (`maxImageMB`, `maxVideoMB`, `maxAudioMB`; defaults 16 / 200 / 32 MiB).
- **Path-traversal Protection:** `LocalStorage` rejects empty keys, NUL bytes, backslashes, absolute paths, Windows drive prefixes, `.` / `..` segments, and symlinks escaping `<ZENITCAST_DATA_DIR>/media`. Writes are atomic (temp file + sync + rename).
- **Safe HTTP Streaming:** `GET /api/media/{id}` sets `X-Content-Type-Options: nosniff`, `Cache-Control: private, max-age=3600`, and serves via `http.ServeContent` for native HTTP `Range` video/audio seeking.

### 5. Stdio Subprocess Isolation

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
- **Graceful Fallback:** When `ffmpeg` is not installed:
  - `GET /api/media/capabilities` returns `"ffmpegAvailable": false`.
  - Video and standalone audio generation continue to succeed without error.
  - Both `/media-ai` and the Media Studio show an informational notice explaining that muxing is disabled until `ffmpeg` is installed.

---

## Platform Publishing Media Support

Exact limits enforced by the connectors in `internal/publish/*`:

| Platform | Max Items | Allowed Kinds | Connector Limits & Notes |
|---|---|---|---|
| **Bluesky** | `4` | `image`, `video` | Up to 4 images (**max 1,000,000 bytes each**) **or** exactly 1 video (**max 100 MiB**). Mixing images and video is rejected. |
| **Mastodon** | `4` | `image`, `video`, `audio` | Up to 4 attachments via Mastodon media API; polls processing status automatically. |
| **Discord** | `10` | `image`, `video`, `audio` | Up to 10 multipart file attachments per webhook message. |
| **Meta (Facebook Page)** | `1` | `image`, `video` | Single photo (`/{pageId}/photos` with `alt_text_custom`) or video (`/{pageId}/videos`). |
| **Meta (Instagram)** | `1` | `image`, `video` | Single image or video container (falls back to account `imageUrl` when no draft media is attached). |
| **LinkedIn** | `1` | `image` | Single image attachment on organization page posts. |
| **X** | `0` | *(none)* | Direct media upload is not implemented in the current OAuth 2.0 scope; attached media produces a `media-unsupported` validation issue. |
| **Reddit** | `0` | *(none)* | Image/media upload is not implemented; text and link posts only. |

---

## Web UI (Angular 22 + `zenit-ui`)

- **Media Studio (`web/src/app/shared/media-studio.ts`):** Embedded inside the Review Editor for each draft. Provides:
  - Tabs: **Bild**, **Video**, and **Audio (optional)** (audio controls are collapsed and disabled by default).
  - Provider / MCP tool selector (`provider:<id>` or `mcp:<serverId>:<tool>`).
  - LLM-assisted prompt & alt-text suggestion (`POST /api/drafts/{id}/media/prompt`).
  - **Image-to-Video** animation from any ready image asset (`Ausgangsbild (optional)`).
  - Optional voice selection for TTS providers (`GET /api/media/providers/{id}/voices`), optional audio attachment, and optional `ffmpeg` muxing toggle.
  - Direct drag/file upload, inline preview, alt-text editing, asset selection, ordering, and deletion.
  - Live status polling (`2.5 s`) while assets are `queued` or `generating`.
- **Admin Page (`/media-ai`, `web/src/app/pages/media-ai.ts`):** Shows:
  - `ffmpeg` availability banner when absent.
  - All direct providers with status badges (`Aktiv`/`Deaktiviert`, `Konfiguriert`/`Kein Schlüssel`, `Private Adressen erlaubt`) and write-only API key management (ADMIN only).
  - All configured MCP servers with probe button (**Prüfen**), discovered tool list showing allowlist status and classified kind, and write-only secret management (`token`, `headers`, `env`) for ADMIN users.
