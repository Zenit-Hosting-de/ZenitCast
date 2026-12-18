import type { Page, Route } from '@playwright/test';

/**
 * In-memory mock of the REST API (docs/API.md), installed per page with
 * Playwright route interception. Only the endpoints the e2e tests need are
 * implemented; any other request is recorded in `unhandled` and answered 404.
 */

export const ADMIN_PASSWORD = 'sehr-geheimes-passwort';
export const SETUP_KEY = 'zc-setup-1234';
const CSRF = 'csrf-test-token';
const NOW = '2026-12-07T09:00:00Z';
const NEXT_SLOT = '2026-12-08T08:30:00Z';

interface User {
  id: string;
  username: string;
  displayName: string;
  role: 'ADMIN' | 'EDITOR' | 'REVIEWER';
  active: boolean;
  createdAt: string;
}

interface Draft {
  id: string;
  postId: string;
  platform: string;
  variantNo: number;
  adapter: string;
  text: string;
  hashtags: string[];
  linkUrl: string;
  status: string;
  version: number;
  approvedVersion?: number;
  selected: boolean;
  warnings: { code: string; message: string }[];
  createdAt: string;
  updatedAt: string;
  updatedBy: string;
}

interface ReviewEvent {
  id: string;
  draftId: string;
  actor: string;
  action: string;
  fromStatus: string;
  toStatus: string;
  comment: string;
  draftVersion: number;
  createdAt: string;
}

export interface MockOptions {
  /** Start with setup still required and no user. */
  setupRequired?: boolean;
  /** Start logged in as a user (default role: ADMIN). */
  loggedIn?: boolean;
  /** Role of the initially logged-in user. */
  role?: 'ADMIN' | 'EDITOR' | 'REVIEWER';
  /** Add a second Mastodon variant (draft-2) and an X draft over the limit (draft-3). */
  variants?: boolean;
}

/** Saved text of the X draft: 281 of 280 characters once link and hashtag are added. */
export const X_TEXT = `${'Plane einmal, ZenitCast postet zur besten Zeit. '.repeat(5)}Mehr: {{link}}`;

export interface MockState {
  setupRequired: boolean;
  user: User | null;
  users: User[];
  drafts: Draft[];
  events: ReviewEvent[];
  /** Server validation per draft id, as returned in GET /drafts/{id}. */
  validation: Record<string, { code: string; message: string }[]>;
  schedule: { id: string; draftId: string; plannedAt: string; status: string; createdAt: string }[];
  /** Regenerate requests the mock accepted, in order. */
  regenerated: { draftId: string; hint: string }[];
  configs: { key: string; version: number; data: unknown; updatedBy: string; updatedAt: string }[];
  adapters: {
    id: string;
    displayName: string;
    preset: string;
    enabled: boolean;
    state: { adapter: string; health: string; updatedAt: string; installedVersion?: string };
    vendor: { name: string; termsUrl: string };
  }[];
  accounts: {
    id: string;
    platform: string;
    displayName: string;
    settings: Record<string, unknown>;
    status: string;
    tokenExpiresAt?: string;
    createdAt: string;
  }[];
  /** OAuth apps per platform; the secret is never returned. */
  oauthClients: Record<string, { clientId: string; clientSecret: string }>;
  sources: {
    id: string;
    type: string;
    name: string;
    config: Record<string, unknown>;
    enabled: boolean;
    pollInterval: number;
    autoGenerateIdeas: boolean;
    autoApprove: boolean;
    defaultCampaignId?: string;
    targetPlatforms: string[];
    lastPolledAt?: string;
    lastError?: string;
  }[];
  /** Write-only access keys per source id (context feeds); never returned by the API. */
  sourceKeys: Record<string, string>;
  /** Stored background knowledge per source id: the snapshot of the last successful poll. */
  sourceContexts: Record<
    string,
    {
      entries: { id: string; title: string; text: string; url?: string; validUntil?: string }[];
      updatedAt: string;
    }
  >;
  /** Bodies of mutating requests, keyed by "METHOD /path". */
  requests: { method: string; path: string; body: unknown; csrf: string | null }[];
  media: {
    id: string;
    draftId: string;
    kind: 'image' | 'video' | 'audio';
    status: 'queued' | 'generating' | 'ready' | 'failed';
    source: 'ai' | 'mcp' | 'upload' | 'mux';
    provider?: string;
    model?: string;
    mcpServerId?: string;
    mcpTool?: string;
    prompt?: string;
    negativePrompt?: string;
    altText: string;
    transcript?: string;
    aspectRatio?: string;
    voiceId?: string;
    audioMode?: 'none' | 'tts' | 'sfx' | 'music';
    sourceAssetId?: string;
    attachedAudioAssetId?: string;
    mimeType?: string;
    sizeBytes: number;
    width?: number;
    height?: number;
    durationMs?: number;
    selected: boolean;
    sortOrder: number;
    error?: string;
    costHint?: string;
    jobId?: string;
    createdAt: string;
    updatedAt: string;
  }[];
  mediaProviders: {
    id: string;
    displayName: string;
    enabled: boolean;
    configured: boolean;
    kinds: ('image' | 'video' | 'audio')[];
    models: string[];
    aspectRatios: string[];
    maxDurationSeconds: number;
    supportsImageToVideo: boolean;
    supportsVoices: boolean;
    allowPrivate: boolean;
    error?: string;
  }[];
  mediaProviderKeys: Record<string, string>;
  mcpServers: {
    id: string;
    name: string;
    enabled: boolean;
    transport: string;
    configured: boolean;
    healthy: boolean;
    message: string;
    probedAt?: string;
    tools: {
      name: string;
      description: string;
      kind: 'image' | 'video' | 'audio';
      allowed: boolean;
    }[];
    allowedTools: string[];
    allowPrivate: boolean;
  }[];
  mcpServerSecrets: Record<string, unknown>;
  ffmpegAvailable: boolean;
  storageStatus: {
    backend: 'local' | 's3' | 'hybrid';
    configured: boolean;
    bucket?: string;
    endpoint?: string;
    region?: string;
    prefix?: string;
    retentionDays: number;
    localMirror?: boolean;
    healthy?: boolean;
    message?: string;
  };
  storageCredentials: { accessKeyId: string; secretAccessKey: string; sessionToken?: string } | null;
  googleOAuthStatus: {
    connected: boolean;
    email?: string;
    displayName?: string;
    authMode: 'oauth' | 'api-key' | 'none';
    clientConfigured: boolean;
    redirectUri: string;
    gcpProjectId?: string;
    gcpLocation?: string;
    expiresAt?: string;
    models: { image: string[]; video: string[] };
  };
  googleOAuthClient: {
    clientId: string;
    clientSecret?: string;
    gcpProjectId?: string;
    gcpLocation?: string;
  } | null;
  autopilotStatus: {
    enabled: boolean;
    dailyTime: string;
    timezone: string;
    lookbackDays: number;
    maxPostsPerDay: number;
    targetPlatforms: string[];
    preferredMediaKind: 'auto' | 'none' | 'image' | 'video' | 'audio';
    includeAudio: boolean;
    autoApprove: boolean;
    autoSchedule: boolean;
    nextRunAt?: string;
  };
  autopilotRuns: {
    id: string;
    runDate: string;
    trigger: 'schedule' | 'manual';
    status: 'running' | 'completed' | 'skipped' | 'failed';
    ideaId?: string;
    postId?: string;
    draftIds?: string[];
    mediaAssetIds?: string[];
    selectedMediaKind?: string;
    summary?: string;
    error?: string;
    triggeredBy?: string;
    startedAt: string;
    finishedAt?: string;
  }[];
  unhandled: string[];
}

const IDEA = {
  id: 'idea-1',
  title: 'Neue Funktion: Zeitslots',
  angle: 'Was Zeitslots für Redaktionen bringen',
  notes: '',
  status: 'ACCEPTED',
  origin: 'LLM',
  createdBy: 'system',
  createdAt: NOW,
};
const POST = {
  id: 'post-1',
  ideaId: 'idea-1',
  targetUrl: 'https://example.org/blog/zeitslots',
  createdAt: NOW,
};

function admin(): User {
  return {
    id: 'user-admin',
    username: 'admin',
    displayName: 'Ada Admin',
    role: 'ADMIN',
    active: true,
    createdAt: NOW,
  };
}

function userForRole(role: 'ADMIN' | 'EDITOR' | 'REVIEWER'): User {
  if (role === 'EDITOR') {
    return {
      id: 'user-editor',
      username: 'editor',
      displayName: 'Eva Editor',
      role: 'EDITOR',
      active: true,
      createdAt: NOW,
    };
  }
  if (role === 'REVIEWER') {
    return {
      id: 'user-reviewer',
      username: 'reviewer',
      displayName: 'Rita Reviewer',
      role: 'REVIEWER',
      active: true,
      createdAt: NOW,
    };
  }
  return admin();
}

function initialState(options: MockOptions): MockState {
  const setupRequired = options.setupRequired ?? false;
  const activeUser =
    options.loggedIn && !setupRequired ? userForRole(options.role ?? 'ADMIN') : null;
  const users = setupRequired
    ? []
    : activeUser && activeUser.role !== 'ADMIN'
      ? [admin(), activeUser]
      : [admin()];
  return {
    accounts: [],
    oauthClients: {},
    sources: [],
    sourceKeys: {},
    sourceContexts: {},
    setupRequired,
    user: activeUser,
    users,
    drafts: [
      {
        id: 'draft-1',
        postId: POST.id,
        platform: 'mastodon',
        variantNo: 1,
        adapter: 'claude',
        text: 'Mit Zeitslots plant ZenitCast Posts automatisch zur besten Zeit.',
        hashtags: ['zenitcast', 'social'],
        linkUrl: 'https://example.org/blog/zeitslots?utm_source=mastodon',
        status: 'IN_REVIEW',
        version: 1,
        selected: true,
        warnings: [],
        createdAt: NOW,
        updatedAt: NOW,
        updatedBy: 'system',
      },
      ...(options.variants ? variantDrafts() : []),
    ],
    events: [],
    validation: options.variants
      ? {
          'draft-3': [
            {
              code: 'too-long',
              message:
                'Der Beitrag ist 281 Zeichen lang, X erlaubt höchstens 280 (Links zählen 23, CJK-Zeichen und Emoji doppelt). Kürze ihn um 1 Zeichen.',
            },
          ],
        }
      : {},
    schedule: [],
    regenerated: [],
    // Real keys (domain.Config*), listed by key like the server does.
    configs: [
      {
        key: 'general',
        version: 3,
        data: { timezone: 'Europe/Berlin', language: 'de', llmLogRetentionDays: 90 },
        updatedBy: 'admin',
        updatedAt: NOW,
      },
      { key: 'llm', version: 1, data: { adapters: {} }, updatedBy: 'admin', updatedAt: NOW },
    ],
    adapters: [
      {
        id: 'claude',
        displayName: 'Claude Code',
        preset: 'claude-code',
        enabled: true,
        state: { adapter: 'claude', health: 'NOT_INSTALLED', updatedAt: NOW },
        vendor: { name: 'Anthropic', termsUrl: 'https://example.org/terms' },
      },
      {
        id: 'codex',
        displayName: 'Codex CLI',
        preset: 'codex',
        enabled: true,
        state: { adapter: 'codex', health: 'UP', installedVersion: '1.2.3', updatedAt: NOW },
        vendor: { name: 'OpenAI', termsUrl: 'https://example.org/terms-codex' },
      },
    ],
    requests: [],
    media: [],
    mediaProviders: [
      {
        id: 'openai',
        displayName: 'OpenAI Media',
        enabled: true,
        configured: true,
        kinds: ['image', 'audio'],
        models: ['gpt-image-1', 'gpt-4o-mini-tts'],
        aspectRatios: ['1:1', '16:9'],
        maxDurationSeconds: 0,
        supportsImageToVideo: false,
        supportsVoices: true,
        allowPrivate: false,
      },
      {
        id: 'gemini',
        displayName: 'Google Imagen / Veo',
        enabled: true,
        configured: true,
        kinds: ['image', 'video'],
        models: ['imagen-3', 'veo-3'],
        aspectRatios: ['16:9', '9:16', '1:1'],
        maxDurationSeconds: 8,
        supportsImageToVideo: true,
        supportsVoices: false,
        allowPrivate: false,
      },
      {
        id: 'elevenlabs',
        displayName: 'ElevenLabs Audio',
        enabled: true,
        configured: false,
        kinds: ['audio'],
        models: ['eleven_multilingual_v2'],
        aspectRatios: [],
        maxDurationSeconds: 30,
        supportsImageToVideo: false,
        supportsVoices: true,
        allowPrivate: false,
      },
    ],
    mediaProviderKeys: { openai: 'mock-key', gemini: 'mock-key' },
    mcpServers: [
      {
        id: 'mcp-studio',
        name: 'Studio MCP',
        enabled: true,
        transport: 'http',
        configured: true,
        healthy: true,
        message: 'Bereit',
        probedAt: NOW,
        tools: [
          {
            name: 'generate_poster',
            description: 'Erzeugt ein Social-Media-Poster',
            kind: 'image',
            allowed: true,
          },
          {
            name: 'animate_clip',
            description: 'Animiert ein Ausgangsbild zu einem Kurzvideo',
            kind: 'video',
            allowed: false,
          },
        ],
        allowedTools: ['generate_poster'],
        allowPrivate: true,
      },
    ],
    mcpServerSecrets: { 'mcp-studio': { token: 'mock-token' } },
    ffmpegAvailable: false,
    storageStatus: {
      backend: 'hybrid',
      configured: true,
      bucket: 'zenitcast-media',
      endpoint: 'https://s3.example.org',
      region: 'eu-central-1',
      prefix: 'prod/',
      retentionDays: 90,
      localMirror: true,
      healthy: true,
      message: 'Speicher bereit',
    },
    storageCredentials: { accessKeyId: 'AKIA-MOCK', secretAccessKey: 'mock-secret' },
    googleOAuthStatus: {
      connected: true,
      email: 'flow@example.org',
      displayName: 'Zenit Flow',
      authMode: 'oauth',
      clientConfigured: true,
      redirectUri: 'http://localhost:4200/api/media/google/oauth/callback',
      gcpProjectId: 'zenit-gcp',
      gcpLocation: 'us-central1',
      expiresAt: NOW,
      models: {
        image: [
          'gemini-2.5-flash-image',
          'gemini-3-pro-image-preview',
          'gemini-nano-banana-3',
          'imagen-3.0-generate-002',
        ],
        video: ['veo-3.1-generate-preview', 'veo-3.0-generate-001', 'veo-2.0-generate-001'],
      },
    },
    googleOAuthClient: {
      clientId: 'mock-google-client-id',
      clientSecret: 'mock-google-secret',
      gcpProjectId: 'zenit-gcp',
      gcpLocation: 'us-central1',
    },
    autopilotStatus: {
      enabled: true,
      dailyTime: '08:30',
      timezone: 'Europe/Berlin',
      lookbackDays: 60,
      maxPostsPerDay: 1,
      targetPlatforms: ['mastodon', 'bluesky'],
      preferredMediaKind: 'auto',
      includeAudio: false,
      autoApprove: false,
      autoSchedule: false,
      nextRunAt: '2026-12-08T07:30:00Z',
    },
    autopilotRuns: [
      {
        id: 'run-1',
        runDate: '2026-12-07',
        trigger: 'schedule',
        status: 'completed',
        ideaId: IDEA.id,
        postId: POST.id,
        draftIds: ['draft-1'],
        selectedMediaKind: 'image',
        summary: 'Tagesbeitrag mit Bild erfolgreich als Entwurf erstellt.',
        startedAt: '2026-12-07T07:30:00Z',
        finishedAt: '2026-12-07T07:31:05Z',
      },
    ],
    unhandled: [],
  };
}

function variantDrafts(): Draft[] {
  const base = {
    postId: POST.id,
    status: 'DRAFT',
    version: 1,
    selected: false,
    warnings: [],
    createdAt: NOW,
    updatedAt: NOW,
    updatedBy: 'system',
  };
  return [
    {
      ...base,
      id: 'draft-2',
      platform: 'mastodon',
      variantNo: 2,
      adapter: 'codex',
      text: 'Posts zur besten Zeit, ohne Wecker: ZenitCast füllt deine Zeitslots.',
      hashtags: ['zenitcast'],
      linkUrl: 'https://example.org/blog/zeitslots?utm_source=mastodon&utm_content=v2',
    },
    {
      ...base,
      id: 'draft-3',
      platform: 'x',
      variantNo: 1,
      adapter: 'claude',
      text: X_TEXT,
      hashtags: ['zenitcast'],
      linkUrl:
        'https://example.org/blog/zeitslots?utm_source=x&utm_medium=social&utm_campaign=launch',
      status: 'IN_REVIEW',
      selected: true,
    },
  ];
}

/** GET /sources/types, as the server builds it from the plugins' schemas. */
const SOURCE_TYPES = [
  {
    type: 'changelog',
    schema: {
      title: 'Changelog / Releases',
      type: 'object',
      properties: {
        mode: {
          type: 'string',
          title: 'Art',
          enum: ['feed', 'github'],
          default: 'feed',
          description: 'feed: JSON Feed, Atom oder RSS. github: Releases eines GitHub-Repositorys.',
        },
        url: { type: 'string', title: 'Feed-Adresse', pattern: '^https?://\\S+$' },
        repository: {
          type: 'string',
          title: 'GitHub-Repository',
          description: 'Im Format owner/repo, z. B. golang/go.',
          pattern: '^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$',
        },
        includePrereleases: { type: 'boolean', title: 'Vorabversionen übernehmen', default: false },
      },
      if: { required: ['mode'], properties: { mode: { const: 'github' } } },
      then: { required: ['repository'] },
      else: { required: ['url'] },
    },
  },
  {
    type: 'context',
    schema: {
      $schema: 'https://json-schema.org/draft/2020-12/schema',
      title: 'Kontext-Feed (JSON)',
      description:
        'JSON-Endpunkt eines anderen Systems im Format „ZenitCast Kontext-Feed v1“ (siehe docs/CONTEXT_FEED.md). „items“ werden zu Ideen, „context“ ist Hintergrundwissen für die Prompts. Ein optionaler Zugangsschlüssel wird als Bearer-Token und nur über HTTPS gesendet.',
      type: 'object',
      required: ['url'],
      additionalProperties: false,
      properties: {
        url: {
          type: 'string',
          title: 'URL des Kontext-Feeds',
          pattern: '^https?://\\S+$',
          maxLength: 2048,
        },
        initialItems: {
          type: 'integer',
          title: 'Einträge beim ersten Abruf',
          description:
            'Wie viele der neuesten Einträge beim ersten Abruf zu Ideen werden. Ältere Einträge gelten als bekannt.',
          minimum: 0,
          maximum: 100,
          default: 3,
        },
        maxItems: {
          type: 'integer',
          title: 'Höchstens neue Einträge pro Abruf',
          minimum: 1,
          maximum: 200,
          default: 20,
        },
        timeoutSeconds: {
          type: 'integer',
          title: 'Zeitlimit des Abrufs (Sekunden)',
          minimum: 1,
          maximum: 30,
          default: 30,
        },
      },
    },
  },
  { type: 'manual', schema: { title: 'Manuelle Ideen', type: 'object' } },
  {
    type: 'offers',
    schema: {
      title: 'Angebote (JSON)',
      type: 'object',
      required: ['url'],
      properties: {
        url: { type: 'string', title: 'Adresse der Angebotsliste', pattern: '^https?://\\S+$' },
      },
    },
  },
  {
    type: 'rss',
    schema: {
      title: 'RSS- oder Atom-Feed',
      type: 'object',
      required: ['url'],
      properties: {
        url: { type: 'string', title: 'Feed-Adresse', pattern: '^https?://\\S+$' },
        initialItems: {
          type: 'integer',
          title: 'Einträge beim ersten Abruf',
          minimum: 0,
          maximum: 100,
          default: 3,
        },
      },
    },
  },
  {
    type: 'status',
    schema: {
      title: 'Statusseite',
      description:
        'Statusseite mit Statuspage-kompatibler JSON-API. Erzeugt Einträge für neue und behobene Störungen.',
      type: 'object',
      required: ['url'],
      properties: {
        url: { type: 'string', title: 'Adresse der Statusseite', pattern: '^https?://\\S+$' },
        minImpact: {
          type: 'string',
          title: 'Mindest-Schweregrad',
          enum: ['none', 'minor', 'major', 'critical'],
          default: 'none',
        },
        includeResolved: {
          type: 'boolean',
          title: 'Behobene Störungen melden',
          description: 'Zusätzlich einen Eintrag erzeugen, sobald eine Störung behoben ist.',
          default: true,
        },
        maxItems: {
          type: 'integer',
          title: 'Höchstens neue Einträge pro Abruf',
          minimum: 1,
          maximum: 200,
          default: 20,
        },
      },
    },
  },
];

/** defaults/schemas/config/general.schema.json */
const GENERAL_SCHEMA = {
  title: 'Allgemein',
  type: 'object',
  additionalProperties: false,
  properties: {
    timezone: { type: 'string', minLength: 1, maxLength: 64 },
    language: { type: 'string', pattern: '^[a-zA-Z]{2,3}(-[a-zA-Z0-9]{2,8})*$' },
    llmLogRetentionDays: { type: 'integer', minimum: 1, maximum: 3650 },
    auditLogRetentionDays: { type: 'integer', minimum: 30, maximum: 3650 },
  },
};

/** Background knowledge a context feed delivers on poll: one active, one expired entry. */
const CONTEXT_ENTRIES = [
  {
    id: 'ctx-wartung',
    title: 'Wartungsfenster im Dezember',
    text: 'Am 14.12. von 02:00 bis 04:00 Uhr werden die Gameserver in Frankfurt gewartet.',
    url: 'https://status.example.com/wartung',
    validUntil: '2099-12-14T04:00:00Z',
  },
  {
    id: 'ctx-aktion',
    title: 'Herbstaktion',
    text: '20 % Rabatt auf alle Minecraft-Server bis Ende Oktober.',
    validUntil: '2026-10-31T23:59:59Z',
  },
];

/** Source types that accept an access key (source.SupportsAccessKey). */
const KEY_TYPES = new Set(['context']);

/** A source as the server returns it (web.sourceView): never the key, only whether one is set. */
function sourceView(state: MockState, src: MockState['sources'][number]): Record<string, unknown> {
  const view: Record<string, unknown> = { ...src, accessKeySet: !!state.sourceKeys[src.id] };
  if (src.type === 'context') {
    const ctx = state.sourceContexts[src.id];
    view['contextCount'] = (ctx?.entries ?? []).filter(contextActive).length;
    if (ctx) {
      view['contextUpdatedAt'] = ctx.updatedAt;
    }
  }
  return view;
}

function contextActive(e: { validUntil?: string }): boolean {
  return !e.validUntil || Date.parse(e.validUntil) > Date.now();
}

/**
 * Checks the write-only accessKey of a source request like web.resolveAccessKey.
 * Returns the error message, or the key change: a string sets, '' removes (null in the
 * request), undefined keeps (absent or blank).
 */
function resolveAccessKey(
  body: Record<string, unknown>,
  type: string,
  url: string,
  stored: boolean,
): { error: string } | { change: string | undefined } {
  let change: string | undefined;
  if ('accessKey' in body) {
    const key = String(body['accessKey'] ?? '').trim();
    if (!key && body['accessKey'] !== null) {
      // A blank string keeps the stored key; only null removes it.
      return resolveAccessKey({}, type, url, stored);
    }
    if (key) {
      if (!KEY_TYPES.has(type)) {
        return { error: 'Dieser Quellentyp unterstützt keinen Zugangsschlüssel.' };
      }
      if (key.length > 4096) {
        return { error: 'Der Zugangsschlüssel ist zu lang (höchstens 4096 Zeichen).' };
      }
      if (!/^[\x21-\x7e]+$/.test(key)) {
        return {
          error:
            'Der Zugangsschlüssel darf nur sichtbare ASCII-Zeichen ohne Leerzeichen enthalten.',
        };
      }
    }
    change = key;
  }
  const hasKey = change === undefined ? stored : change !== '';
  if (hasKey && !url.startsWith('https://')) {
    return {
      error:
        'Ein Zugangsschlüssel wird nur über HTTPS gesendet. Verwende eine https://-Adresse oder entferne den Schlüssel.',
    };
  }
  return { change };
}

function json(route: Route, body: unknown, status = 200): Promise<void> {
  return route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) });
}

function noContent(route: Route): Promise<void> {
  return route.fulfill({ status: 204, body: '' });
}

function error(
  route: Route,
  status: number,
  code: string,
  message: string,
  details?: unknown,
): Promise<void> {
  return json(route, { error: { code, message, ...(details ? { details } : {}) } }, status);
}

/** Installs the mock on the page and returns its live state for assertions. */
export async function mockApi(page: Page, options: MockOptions = {}): Promise<MockState> {
  const state = initialState(options);

  await page.routeWebSocket(/\/api\/ws\/sessions\//, (ws) => {
    ws.send(JSON.stringify({ type: 'output', text: 'Lade CLI herunter …\n' }));
    ws.send(JSON.stringify({ type: 'output', text: 'Installiert: Version 1.0.0\n' }));
    ws.send(JSON.stringify({ type: 'exit', code: 0 }));
  });

  await page.route(/\/api\//, async (route) => {
    const request = route.request();
    const url = new URL(request.url());
    const path = url.pathname.replace(/^\/api/, '');
    const method = request.method();
    let body: unknown = undefined;
    if (method !== 'GET' && request.postData()) {
      try {
        body = request.postDataJSON();
      } catch {
        body = request.postData();
      }
    }
    if (method !== 'GET') {
      state.requests.push({
        method,
        path,
        body,
        csrf: (await request.headerValue('x-csrf-token')) ?? null,
      });
    }
    const b = (body ?? {}) as Record<string, unknown>;
    const key = `${method} ${path}`;
    let m: RegExpMatchArray | null;

    // Setup and auth
    if (key === 'GET /setup/status') {
      return json(route, { setupRequired: state.setupRequired });
    }
    if (key === 'POST /setup') {
      if (!state.setupRequired) {
        return error(route, 409, 'setup_completed', 'Die Einrichtung ist bereits abgeschlossen.');
      }
      if (b['setupKey'] !== SETUP_KEY) {
        return error(route, 401, 'invalid_setup_key', 'Der Setup-Key ist falsch.');
      }
      const user: User = {
        ...admin(),
        username: String(b['username']),
        displayName: String(b['displayName']),
      };
      state.setupRequired = false;
      state.users = [user];
      state.user = user;
      return noContent(route);
    }
    if (key === 'POST /auth/login') {
      const user = state.users.find((u) => u.username === b['username']);
      if (!user || b['password'] !== ADMIN_PASSWORD) {
        return error(route, 401, 'invalid_credentials', 'Benutzername oder Passwort ist falsch.');
      }
      state.user = user;
      return json(route, { user, csrfToken: CSRF });
    }
    if (key === 'POST /auth/logout') {
      state.user = null;
      return noContent(route);
    }
    if (key === 'GET /auth/me') {
      return state.user
        ? json(route, { user: state.user, csrfToken: CSRF })
        : error(route, 401, 'unauthorized', 'Nicht angemeldet.');
    }

    // Everything below requires a session and, for writes, the CSRF token.
    if (!state.user) {
      return error(route, 401, 'unauthorized', 'Nicht angemeldet.');
    }
    if (method !== 'GET' && (await request.headerValue('x-csrf-token')) !== CSRF) {
      return error(route, 403, 'csrf', 'CSRF-Token fehlt.');
    }

    if (key === 'GET /dashboard') {
      return json(route, {
        pendingReview: state.drafts.filter((d) => d.status === 'IN_REVIEW').length,
        scheduledNext: state.schedule.map((s) => ({
          ...s,
          draft: state.drafts.find((d) => d.id === s.draftId),
        })),
        failed: 0,
        adapters: state.adapters,
        recentPublications: [],
        newIdeas: 0,
        // All PLANNED and DUE entries (store.DashboardCounts).
        scheduled: state.schedule.filter((s) => s.status === 'PLANNED' || s.status === 'DUE')
          .length,
        failedEntries: 0,
        publishedLastWeek: 0,
        runningJobs: 0,
        failedJobs: 0,
        workerAlive: true,
      });
    }
    if (key === 'GET /platforms') {
      return json(route, [
        {
          id: 'bluesky',
          displayName: 'Bluesky',
          capabilities: { maxLength: 300 },
          auth: 'app-password',
        },
        {
          id: 'linkedin',
          displayName: 'LinkedIn',
          capabilities: { maxLength: 3000 },
          auth: 'oauth',
        },
        {
          id: 'mastodon',
          displayName: 'Mastodon',
          capabilities: { maxLength: 500, linkLength: 23 },
          auth: 'oauth',
        },
        {
          id: 'reddit',
          displayName: 'Reddit',
          capabilities: { maxLength: 40000 },
          auth: 'oauth',
        },
        {
          id: 'x',
          displayName: 'X',
          capabilities: { maxLength: 280, linkLength: 23 },
          auth: 'oauth',
        },
        { id: 'discord', displayName: 'Discord', capabilities: {}, auth: 'webhook' },
      ]);
    }

    // Accounts and OAuth apps
    if (key === 'GET /accounts') {
      return json(route, state.accounts);
    }
    if (key === 'POST /accounts') {
      const credentials = (b['credentials'] ?? {}) as Record<string, string>;
      if (b['platform'] === 'bluesky') {
        if (credentials['appPassword'] !== 'abcd-efgh-ijkl-mnop') {
          return error(route, 422, 'connect_failed', 'Handle oder App-Passwort ist falsch.');
        }
      } else if (b['platform'] !== 'discord') {
        return error(route, 422, 'invalid', 'Diese Plattform wird per OAuth verbunden.');
      }
      const account = {
        id: `acc-${state.accounts.length + 1}`,
        platform: String(b['platform']),
        displayName: String(b['displayName'] || credentials['identifier']),
        settings: (b['settings'] ?? {}) as Record<string, unknown>,
        status: 'connected',
        createdAt: NOW,
      };
      state.accounts.push(account);
      return json(route, account, 201);
    }
    if ((m = path.match(/^\/accounts\/oauth\/([^/]+)\/start$/)) && method === 'POST') {
      // Simulates the provider round trip: the callback redirects back to /accounts.
      const platform = m[1];
      if (platform !== 'mastodon' && !state.oauthClients[platform]) {
        return error(
          route,
          422,
          'oauth_failed',
          'Für diese Plattform ist keine OAuth-App hinterlegt.',
        );
      }
      state.accounts.push({
        id: `acc-${state.accounts.length + 1}`,
        platform,
        displayName: String(b['displayName'] || platform),
        settings: (b['settings'] ?? {}) as Record<string, unknown>,
        status: 'connected',
        createdAt: NOW,
      });
      return json(route, { authorizeUrl: `/accounts?connected=${platform}` });
    }
    if ((m = path.match(/^\/accounts\/([^/]+)\/test$/)) && method === 'POST') {
      return json(route, { ok: true, message: 'Verbindung funktioniert.' });
    }
    if ((m = path.match(/^\/accounts\/([^/]+)$/)) && method === 'DELETE') {
      state.accounts = state.accounts.filter((a) => a.id !== m![1]);
      return noContent(route);
    }
    if ((m = path.match(/^\/platforms\/([^/]+)\/oauth-client$/))) {
      const platform = m[1];
      const redirectUri = `https://cast.example.com/api/oauth/${platform}/callback`;
      const cur = state.oauthClients[platform] ?? { clientId: '', clientSecret: '' };
      if (method === 'PUT') {
        if (!String(b['clientId'] ?? '').trim()) {
          return error(route, 422, 'invalid', 'Gib die Client-ID ein.');
        }
        state.oauthClients[platform] = {
          clientId: String(b['clientId']),
          clientSecret:
            typeof b['clientSecret'] === 'string' ? b['clientSecret'] : cur.clientSecret,
        };
      }
      const c = state.oauthClients[platform] ?? cur;
      return json(route, {
        clientId: c.clientId,
        configured: !!(c.clientId && c.clientSecret),
        redirectUri,
      });
    }

    // Sources
    if (key === 'GET /sources') {
      return json(
        route,
        state.sources.map((x) => sourceView(state, x)),
      );
    }
    if ((m = path.match(/^\/sources\/([^/]+)\/context$/)) && method === 'GET') {
      const ctx = state.sourceContexts[m[1]];
      return json(route, {
        entries: (ctx?.entries ?? []).map((e) => ({ ...e, active: contextActive(e) })),
        updatedAt: ctx?.updatedAt ?? null,
      });
    }
    if ((m = path.match(/^\/sources\/([^/]+)\/items$/)) && method === 'GET') {
      return json(route, []);
    }
    if (key === 'GET /sources/types') {
      return json(route, SOURCE_TYPES);
    }
    if ((m = path.match(/^\/sources\/([^/]+)\/poll$/)) && method === 'POST') {
      const src = state.sources.find((x) => x.id === m![1]);
      if (src?.type === 'context') {
        // A successful poll replaces the stored snapshot.
        src.lastPolledAt = NOW;
        state.sourceContexts[src.id] = { entries: CONTEXT_ENTRIES, updatedAt: NOW };
      }
      return json(route, { newItems: 3 });
    }
    if ((m = path.match(/^\/sources\/([^/]+)$/)) && method === 'DELETE') {
      const id = m[1];
      state.sources = state.sources.filter((x) => x.id !== id);
      delete state.sourceKeys[id];
      delete state.sourceContexts[id];
      return noContent(route);
    }
    if (
      key === 'POST /sources' ||
      ((m = path.match(/^\/sources\/([^/]+)$/)) && method === 'PATCH')
    ) {
      const config = (b['config'] ?? {}) as Record<string, unknown>;
      const type =
        method === 'POST' ? String(b['type']) : state.sources.find((x) => x.id === m![1])?.type;
      if (method === 'PATCH' && 'type' in b) {
        return error(route, 422, 'invalid', 'Der Typ lässt sich nicht ändern.');
      }
      if (type === 'status' && typeof config['url'] !== 'string') {
        return error(route, 422, 'invalid', 'Die Konfiguration ist ungültig: url fehlt.');
      }
      const id = method === 'POST' ? `src-${state.sources.length + 1}` : m![1];
      const keyResult = resolveAccessKey(
        b,
        String(type),
        String(config['url'] ?? ''),
        !!state.sourceKeys[id],
      );
      if ('error' in keyResult) {
        return error(route, 422, 'invalid', 'Prüfe deine Eingaben.', [
          { path: 'accessKey', message: keyResult.error },
        ]);
      }
      if (keyResult.change) {
        state.sourceKeys[id] = keyResult.change;
      } else if (keyResult.change === '') {
        delete state.sourceKeys[id];
      }
      const source = {
        id,
        type: String(type),
        name: String(b['name']),
        config,
        enabled: b['enabled'] !== false,
        pollInterval: Number(b['pollInterval'] ?? 0),
        autoGenerateIdeas: b['autoGenerateIdeas'] !== false,
        autoApprove: b['autoApprove'] === true,
        targetPlatforms: (b['targetPlatforms'] ?? []) as string[],
      };
      state.sources = [...state.sources.filter((x) => x.id !== source.id), source];
      return json(route, sourceView(state, source), method === 'POST' ? 201 : 200);
    }

    // Drafts and review
    if (key === 'GET /drafts') {
      const status = url.searchParams.get('status');
      const platform = url.searchParams.get('platform');
      const matching = state.drafts.filter(
        (d) => (!status || d.status === status) && (!platform || d.platform === platform),
      );
      if (url.searchParams.get('view') === 'summary') {
        // Like listDrafts with view=summary: short rows and whether more match than limit.
        const limit = Number(url.searchParams.get('limit') ?? 100);
        const text = (t: string) => ([...t].length > 100 ? [...t].slice(0, 100).join('') + '…' : t);
        return json(route, {
          items: matching.slice(0, limit).map((d) => ({
            id: d.id,
            postId: d.postId,
            platform: d.platform,
            variantNo: d.variantNo,
            adapter: d.adapter,
            status: d.status,
            version: d.version,
            selected: d.selected,
            excerpt: text(d.text),
            warningCount: d.warnings.length,
            updatedAt: d.updatedAt,
            ideaId: IDEA.id,
            ideaTitle: IDEA.title,
          })),
          hasMore: matching.length > limit,
        });
      }
      return json(
        route,
        matching.map((d) => ({ ...d, post: POST, idea: IDEA })),
      );
    }
    if ((m = path.match(/^\/drafts\/([^/]+)(?:\/(\w+))?$/))) {
      const draft = state.drafts.find((d) => d.id === m![1]);
      if (!draft) {
        return error(route, 404, 'not_found', 'Entwurf nicht gefunden.');
      }
      const action = m[2];
      const event = (actionName: string, to: string, comment = '') => {
        state.events.push({
          id: `ev-${state.events.length + 1}`,
          draftId: draft.id,
          actor: state.user!.username,
          action: actionName,
          fromStatus: draft.status,
          toStatus: to,
          comment,
          draftVersion: draft.version,
          createdAt: NOW,
        });
        draft.status = to;
      };
      if (method === 'GET' && !action) {
        return json(route, {
          draft,
          post: POST,
          idea: IDEA,
          // Like getDraft: the other drafts of this post and platform, without this one.
          variants: state.drafts.filter(
            (d) => d.postId === draft.postId && d.platform === draft.platform && d.id !== draft.id,
          ),
          events: state.events.filter((e) => e.draftId === draft.id),
          validation: state.validation[draft.id] ?? [],
        });
      }
      const versionConflict = () =>
        error(
          route,
          409,
          'version_conflict',
          'Der Datensatz wurde inzwischen geändert. Lade ihn neu.',
        );
      const invalidTransition = () =>
        error(
          route,
          409,
          'invalid_transition',
          'Dieser Schritt ist im aktuellen Status nicht möglich.',
        );
      if (method === 'PATCH' && !action) {
        // review.Edit: a non-zero version must match the current one.
        if (
          typeof b['version'] === 'number' &&
          b['version'] !== 0 &&
          b['version'] !== draft.version
        ) {
          return versionConflict();
        }
        if (typeof b['text'] === 'string') draft.text = b['text'];
        if (Array.isArray(b['hashtags'])) draft.hashtags = b['hashtags'] as string[];
        if (typeof b['linkUrl'] === 'string') draft.linkUrl = b['linkUrl'];
        draft.version += 1;
        draft.updatedBy = state.user.username;
        if (draft.status === 'APPROVED' || draft.status === 'SCHEDULED') draft.status = 'IN_REVIEW';
        // The fixture texts are only too long before the first edit.
        delete state.validation[draft.id];
        return json(route, draft);
      }
      if (method === 'POST' && action === 'select') {
        for (const d of state.drafts) {
          if (d.postId === draft.postId && d.platform === draft.platform) {
            d.selected = d.id === draft.id;
          }
        }
        return json(route, draft);
      }
      if (method === 'POST' && action === 'approve') {
        if (draft.status !== 'IN_REVIEW') {
          return invalidTransition();
        }
        if (typeof b['version'] === 'number' && b['version'] !== draft.version) {
          return versionConflict();
        }
        event('approve', 'APPROVED', typeof b['comment'] === 'string' ? b['comment'] : '');
        draft.approvedVersion = draft.version;
        return json(route, draft);
      }
      // review.UnscheduleVersion: withdraws approval and plan, the draft goes back to DRAFT.
      const unschedule = (comment: string) => {
        if (!['APPROVED', 'SCHEDULED', 'FAILED'].includes(draft.status)) {
          return invalidTransition();
        }
        if (typeof b['version'] === 'number' && b['version'] !== draft.version) {
          return versionConflict();
        }
        event('unschedule', 'DRAFT', comment);
        delete draft.approvedVersion;
        for (const e of state.schedule) {
          if (e.draftId === draft.id && e.status === 'PLANNED') e.status = 'CANCELLED';
        }
        return undefined;
      };
      if (method === 'POST' && action === 'reject') {
        const comment = typeof b['comment'] === 'string' ? b['comment'].trim() : '';
        if (!comment) {
          return error(route, 422, 'invalid', 'Gib eine Begründung an.');
        }
        if (draft.status !== 'IN_REVIEW') {
          return invalidTransition();
        }
        if (typeof b['version'] === 'number' && b['version'] !== draft.version) {
          return versionConflict();
        }
        event('reject', 'REJECTED', comment);
        delete draft.approvedVersion;
        return json(route, draft);
      }
      if (method === 'POST' && action === 'unschedule') {
        const failed = unschedule(typeof b['comment'] === 'string' ? b['comment'] : '');
        return failed ?? json(route, draft);
      }
      if (method === 'POST' && action === 'regenerate') {
        // PrepareRegenerate: an approved, scheduled or failed draft needs resetApproval.
        if (draft.status === 'PUBLISHING' || draft.status === 'PUBLISHED') {
          return invalidTransition();
        }
        if (['APPROVED', 'SCHEDULED', 'FAILED'].includes(draft.status)) {
          if (b['resetApproval'] !== true) {
            return error(
              route,
              409,
              'reset_required',
              'Neu erzeugen hebt die Freigabe und die Planung auf. Bestätige das ausdrücklich.',
            );
          }
          const failed = unschedule('Neu erzeugen: Freigabe und Planung aufgehoben');
          if (failed) {
            return failed;
          }
        }
        state.regenerated.push({ draftId: draft.id, hint: String(b['hint'] ?? '') });
        return json(route, { jobId: `job-regen-${state.regenerated.length}` });
      }
      if (method === 'POST' && action === 'schedule') {
        if (draft.status !== 'APPROVED') {
          return error(route, 409, 'not_approved', 'Die aktuelle Version ist nicht freigegeben.');
        }
        const plannedAt = b['useNextSlot'] ? NEXT_SLOT : String(b['plannedAt']);
        const entry = {
          id: `sched-${state.schedule.length + 1}`,
          draftId: draft.id,
          plannedAt,
          status: 'PLANNED',
          createdAt: NOW,
        };
        state.schedule.push(entry);
        event('schedule', 'SCHEDULED');
        return json(route, [entry]);
      }
    }
    if (key === 'GET /slots/next') {
      return json(route, { plannedAt: NEXT_SLOT });
    }

    // LLM
    if (key === 'GET /llm/adapters') {
      return json(route, state.adapters);
    }
    if (key === 'GET /llm/stats') {
      return json(route, [
        {
          adapter: 'codex',
          calls: 12,
          success: 11,
          errors: 1,
          limit: 0,
          timeouts: 0,
          avgDurationMs: 8400,
        },
      ]);
    }
    if (key === 'GET /llm/jobs' || key === 'GET /llm/calls') {
      return json(route, []);
    }
    if ((m = path.match(/^\/llm\/adapters\/([^/]+)\/install$/)) && method === 'POST') {
      if (b['acceptTerms'] !== true) {
        return error(route, 422, 'invalid', 'Die Nutzungsbedingungen müssen akzeptiert werden.');
      }
      const adapter = state.adapters.find((a) => a.id === m![1]);
      if (adapter) {
        adapter.state = { ...adapter.state, health: 'NOT_LOGGED_IN', installedVersion: '1.0.0' };
      }
      return json(route, { sessionId: 'session-install-1' });
    }

    // Configuration, users, audit
    if (key === 'GET /config') {
      return json(route, state.configs);
    }
    if ((m = path.match(/^\/config\/([^/]+)\/schema$/))) {
      return json(route, GENERAL_SCHEMA);
    }
    if ((m = path.match(/^\/config\/([^/]+)\/history$/))) {
      const doc = state.configs.find((c) => c.key === m![1]);
      return json(
        route,
        doc
          ? [
              {
                version: doc.version,
                changedBy: doc.updatedBy,
                changedAt: doc.updatedAt,
                comment: 'Startwert',
              },
            ]
          : [],
      );
    }
    if ((m = path.match(/^\/config\/([^/]+)$/))) {
      const doc = state.configs.find((c) => c.key === m![1]);
      if (!doc) {
        return error(route, 404, 'not_found', 'Dokument nicht gefunden.');
      }
      if (method === 'GET') {
        return json(route, doc);
      }
      if (method === 'PUT') {
        if (b['version'] !== doc.version) {
          return error(
            route,
            409,
            'version_conflict',
            'Der Datensatz wurde inzwischen geändert. Lade ihn neu.',
          );
        }
        const data = (b['data'] ?? {}) as Record<string, unknown>;
        // A subset of settings/validate.go for "general": dotted paths, sorted.
        const details: { path: string; message: string }[] = [];
        if (doc.key === 'general') {
          for (const k of Object.keys(data).sort()) {
            const v = data[k];
            if (!(k in GENERAL_SCHEMA.properties)) {
              details.push({ path: k, message: 'Unbekanntes Feld.' });
            } else if (k === 'llmLogRetentionDays' && typeof v === 'number' && v < 1) {
              details.push({ path: k, message: 'Muss mindestens 1 sein.' });
            } else if (k === 'language' && !/^[a-zA-Z]{2,3}(-[a-zA-Z0-9]{2,8})*$/.test(String(v))) {
              details.push({ path: k, message: 'Ungültiges Format.' });
            }
          }
        }
        if (details.length) {
          return error(route, 422, 'invalid', 'Die Konfiguration ist ungültig.', details);
        }
        doc.data = data;
        doc.version += 1;
        return json(route, doc);
      }
    }
    // Pages that only need a list to render (empty states).
    if (['GET /ideas', 'GET /schedule', 'GET /slots', 'GET /campaigns'].includes(key)) {
      return json(route, []);
    }
    if (key === 'GET /users') {
      return json(route, state.users);
    }
    if (key === 'GET /audit') {
      return json(route, []);
    }

    // Media Studio, AI Providers & MCP (15 endpoints)
    if (key === 'GET /media/capabilities') {
      return json(route, {
        providers: state.mediaProviders,
        mcpServers: state.mcpServers,
        ffmpegAvailable: state.ffmpegAvailable,
      });
    }
    if ((m = path.match(/^\/drafts\/([^/]+)\/media\/prompt$/)) && method === 'POST') {
      const kind = String(b['kind'] ?? 'image');
      return json(route, {
        prompt:
          kind === 'video'
            ? 'Ruhige Kamerafahrt über ein modernes Redaktionsboard mit Zeitslots'
            : kind === 'audio'
              ? 'Plane einmal, ZenitCast postet zur besten Zeit.'
              : 'Minimalistische Editorial-Grafik eines digitalen Redaktionskalenders',
        negativePrompt: kind === 'audio' ? undefined : 'Wasserzeichen, unscharf',
        altText:
          kind === 'video'
            ? 'Animiertes Redaktionsboard mit Zeitslots'
            : kind === 'audio'
              ? 'Voiceover über ZenitCast Zeitslots'
              : 'Minimalistische Grafik eines Redaktionskalenders',
        aspectRatio: '16:9',
        voiceoverScript: b['includeVoiceover']
          ? 'Plane deine Beiträge einmal und überlass Zeitslots den Rest.'
          : undefined,
        durationSeconds: kind === 'video' ? 5 : undefined,
      });
    }
    if ((m = path.match(/^\/drafts\/([^/]+)\/media\/generate$/)) && method === 'POST') {
      const draftId = m[1];
      const kind = String(b['kind'] ?? 'image') as 'image' | 'video' | 'audio';
      const isMuxOnly =
        Boolean(b['muxWithVideo']) &&
        Boolean(b['sourceAssetId']) &&
        Boolean(b['attachAudioAssetId']) &&
        !String(b['prompt'] ?? '').trim();
      if (!isMuxOnly && !String(b['prompt'] ?? '').trim()) {
        return error(route, 422, 'invalid', 'Prompt darf nicht leer sein.');
      }
      const id = `media-${state.media.length + 1}`;
      const asset = {
        id,
        draftId,
        kind,
        status: 'ready' as const,
        source: isMuxOnly
          ? ('mux' as const)
          : b['mcpServerId']
            ? ('mcp' as const)
            : ('ai' as const),
        provider: b['provider'] ? String(b['provider']) : undefined,
        model: b['model'] ? String(b['model']) : undefined,
        mcpServerId: b['mcpServerId'] ? String(b['mcpServerId']) : undefined,
        mcpTool: b['mcpTool'] ? String(b['mcpTool']) : undefined,
        prompt: b['prompt'] ? String(b['prompt']) : undefined,
        negativePrompt: b['negativePrompt'] ? String(b['negativePrompt']) : undefined,
        altText: b['altText'] ? String(b['altText']) : '',
        aspectRatio: b['aspectRatio'] ? String(b['aspectRatio']) : undefined,
        sourceAssetId: b['sourceAssetId'] ? String(b['sourceAssetId']) : undefined,
        attachedAudioAssetId: b['attachAudioAssetId'] ? String(b['attachAudioAssetId']) : undefined,
        audioMode: b['audioMode'] as 'none' | 'tts' | 'sfx' | 'music' | undefined,
        voiceId: b['voiceId'] ? String(b['voiceId']) : undefined,
        mimeType: kind === 'image' ? 'image/png' : kind === 'video' ? 'video/mp4' : 'audio/mpeg',
        sizeBytes: 4096,
        width: kind === 'audio' ? undefined : 1280,
        height: kind === 'audio' ? undefined : 720,
        durationMs: kind === 'image' ? undefined : 5000,
        selected: true,
        sortOrder: state.media.length,
        jobId: `job-${id}`,
        createdAt: NOW,
        updatedAt: NOW,
      };
      state.media.push(asset);
      return json(route, { asset, jobId: asset.jobId }, 202);
    }
    if ((m = path.match(/^\/drafts\/([^/]+)\/media\/upload$/)) && method === 'POST') {
      const draftId = m[1];
      const id = `media-${state.media.length + 1}`;
      const asset = {
        id,
        draftId,
        kind: 'image' as const,
        status: 'ready' as const,
        source: 'upload' as const,
        altText: 'Hochgeladenes Bild',
        mimeType: 'image/png',
        sizeBytes: 2048,
        width: 800,
        height: 600,
        selected: true,
        sortOrder: state.media.length,
        createdAt: NOW,
        updatedAt: NOW,
      };
      state.media.push(asset);
      return json(route, asset, 201);
    }
    if ((m = path.match(/^\/drafts\/([^/]+)\/media$/)) && method === 'GET') {
      const draftId = m[1];
      const items = state.media
        .filter((a) => a.draftId === draftId)
        .sort((a, b) =>
          a.sortOrder !== b.sortOrder
            ? a.sortOrder - b.sortOrder
            : a.createdAt.localeCompare(b.createdAt),
        );
      return json(route, { items });
    }
    if ((m = path.match(/^\/media\/providers\/([^/]+)\/key$/))) {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen API-Schlüssel ändern.');
      }
      const id = m[1];
      const provider = state.mediaProviders.find((p) => p.id === id);
      if (!provider) {
        return error(route, 404, 'not_found', 'Provider nicht gefunden.');
      }
      if (method === 'PUT') {
        state.mediaProviderKeys[id] = String(b['apiKey'] ?? '');
        provider.configured = true;
        return noContent(route);
      }
      if (method === 'DELETE') {
        delete state.mediaProviderKeys[id];
        provider.configured = false;
        return noContent(route);
      }
    }
    if ((m = path.match(/^\/media\/providers\/([^/]+)\/voices$/)) && method === 'GET') {
      return json(route, {
        voices: [
          { id: 'alloy', name: 'Alloy', language: 'de-DE' },
          { id: 'nova', name: 'Nova', language: 'de-DE' },
        ],
      });
    }
    if ((m = path.match(/^\/media\/([^/]+)$/))) {
      const id = m[1];
      const asset = state.media.find((a) => a.id === id);
      if (!asset) {
        return error(route, 404, 'not_found', 'Medium nicht gefunden.');
      }
      if (method === 'GET') {
        // 1x1 transparent PNG so <img> renders cleanly without console errors.
        const png = Buffer.from(
          'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=',
          'base64',
        );
        return route.fulfill({
          status: 200,
          contentType: asset.mimeType ?? 'image/png',
          body: png,
        });
      }
      if (method === 'PATCH') {
        if ('altText' in b) {
          asset.altText = String(b['altText'] ?? '');
        }
        if ('selected' in b) {
          asset.selected = Boolean(b['selected']);
        }
        if ('sortOrder' in b && typeof b['sortOrder'] === 'number') {
          asset.sortOrder = b['sortOrder'];
        }
        asset.updatedAt = NOW;
        return json(route, asset);
      }
      if (method === 'DELETE') {
        state.media = state.media.filter((a) => a.id !== id);
        return noContent(route);
      }
    }
    if (key === 'GET /mcp/servers') {
      return json(route, { servers: state.mcpServers });
    }
    if ((m = path.match(/^\/mcp\/servers\/([^/]+)\/probe$/)) && method === 'POST') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen MCP-Server prüfen.');
      }
      const server = state.mcpServers.find((s) => s.id === m![1]);
      if (!server) {
        return error(route, 404, 'not_found', 'MCP-Server nicht gefunden.');
      }
      server.healthy = true;
      server.message = 'Verbindung erfolgreich geprüft';
      server.probedAt = NOW;
      return json(route, server);
    }
    if ((m = path.match(/^\/mcp\/servers\/([^/]+)\/secret$/))) {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen MCP-Secrets ändern.');
      }
      const id = m[1];
      const server = state.mcpServers.find((s) => s.id === id);
      if (!server) {
        return error(route, 404, 'not_found', 'MCP-Server nicht gefunden.');
      }
      if (method === 'PUT') {
        state.mcpServerSecrets[id] = b;
        server.configured = true;
        return noContent(route);
      }
      if (method === 'DELETE') {
        delete state.mcpServerSecrets[id];
        server.configured = false;
        return noContent(route);
      }
    }

    // Media storage (S3 / local / hybrid)
    if (key === 'GET /media/storage/status') {
      return json(route, state.storageStatus);
    }
    if (key === 'POST /media/storage/test') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen den Speicher testen.');
      }
      state.storageStatus.healthy = true;
      state.storageStatus.message = 'S3-Bucket erreichbar';
      return json(route, {
        ok: true,
        backend: state.storageStatus.backend,
        latencyMs: 42,
        message: 'S3-Bucket erreichbar',
      });
    }
    if (key === 'PUT /media/storage/credentials') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen Zugangsdaten speichern.');
      }
      state.storageCredentials = {
        accessKeyId: String(b['accessKeyId'] ?? ''),
        secretAccessKey: String(b['secretAccessKey'] ?? ''),
        sessionToken: b['sessionToken'] ? String(b['sessionToken']) : undefined,
      };
      state.storageStatus.configured = true;
      return noContent(route);
    }
    if (key === 'DELETE /media/storage/credentials') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen Zugangsdaten löschen.');
      }
      state.storageCredentials = null;
      state.storageStatus.configured = false;
      return noContent(route);
    }

    // Google Flow (single-account OAuth / API-Key for Nano Banana & Veo)
    if (key === 'GET /media/google/oauth/status') {
      return json(route, state.googleOAuthStatus);
    }
    if (key === 'PUT /media/google/oauth/client') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen den Google OAuth-Client ändern.');
      }
      const clientId = String(b['clientId'] ?? '').trim();
      if (!clientId) {
        return error(route, 422, 'invalid', 'Client ID darf nicht leer sein.');
      }
      const prevSecret = state.googleOAuthClient?.clientSecret;
      state.googleOAuthClient = {
        clientId,
        clientSecret: b['clientSecret'] ? String(b['clientSecret']) : prevSecret,
        gcpProjectId: b['gcpProjectId'] ? String(b['gcpProjectId']) : undefined,
        gcpLocation: b['gcpLocation'] ? String(b['gcpLocation']) : undefined,
      };
      state.googleOAuthStatus.clientConfigured = true;
      state.googleOAuthStatus.gcpProjectId = state.googleOAuthClient.gcpProjectId;
      state.googleOAuthStatus.gcpLocation = state.googleOAuthClient.gcpLocation;
      return json(route, {
        clientId,
        configured: true,
        redirectUri: state.googleOAuthStatus.redirectUri,
      });
    }
    if (key === 'POST /media/google/oauth/start') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen Google OAuth starten.');
      }
      return json(route, {
        authorizeUrl: 'http://localhost:4200/media-ai?google=connected',
      });
    }
    if (key === 'GET /media/google/oauth/callback') {
      state.googleOAuthStatus.connected = true;
      state.googleOAuthStatus.authMode = 'oauth';
      return route.fulfill({
        status: 302,
        headers: { Location: '/media-ai?google=connected' },
      });
    }
    if (key === 'DELETE /media/google/oauth') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen das Google-Konto trennen.');
      }
      state.googleOAuthStatus.connected = false;
      state.googleOAuthStatus.authMode = 'none';
      state.googleOAuthStatus.email = undefined;
      state.googleOAuthStatus.displayName = undefined;
      state.googleOAuthStatus.expiresAt = undefined;
      return noContent(route);
    }
    if ((m = path.match(/^\/drafts\/([^/]+)\/media\/google-flow$/)) && method === 'POST') {
      const draftId = m[1];
      const imagePrompt = String(b['imagePrompt'] ?? '').trim();
      const videoPrompt = String(b['videoPrompt'] ?? '').trim();
      if (!imagePrompt || !videoPrompt) {
        return error(route, 422, 'invalid', 'Bild-Prompt und Video-Prompt sind erforderlich.');
      }
      const kfId = `media-${state.media.length + 1}`;
      const vidId = `media-${state.media.length + 2}`;
      const jobId = `job-flow-${state.media.length + 1}`;
      const keyframeAsset = {
        id: kfId,
        draftId,
        kind: 'image' as const,
        status: 'ready' as const,
        source: 'ai' as const,
        provider: 'gemini',
        model: b['imageModel'] ? String(b['imageModel']) : 'gemini-2.5-flash-image',
        prompt: imagePrompt,
        negativePrompt: b['negativePrompt'] ? String(b['negativePrompt']) : undefined,
        altText: b['altText'] ? String(b['altText']) : 'Google Flow Keyframe',
        aspectRatio: b['aspectRatio'] ? String(b['aspectRatio']) : '16:9',
        sourceAssetId: b['referenceAssetId'] ? String(b['referenceAssetId']) : undefined,
        mimeType: 'image/png',
        sizeBytes: 4096,
        width: 1280,
        height: 720,
        selected: false,
        sortOrder: state.media.length,
        jobId,
        createdAt: NOW,
        updatedAt: NOW,
      };
      const videoAsset = {
        id: vidId,
        draftId,
        kind: 'video' as const,
        status: 'ready' as const,
        source: 'ai' as const,
        provider: 'gemini',
        model: b['videoModel'] ? String(b['videoModel']) : 'veo-3.1-generate-preview',
        prompt: videoPrompt,
        negativePrompt: b['negativePrompt'] ? String(b['negativePrompt']) : undefined,
        altText: b['altText'] ? String(b['altText']) : 'Google Flow Video',
        aspectRatio: b['aspectRatio'] ? String(b['aspectRatio']) : '16:9',
        sourceAssetId: kfId,
        mimeType: 'video/mp4',
        sizeBytes: 8192,
        width: 1280,
        height: 720,
        durationMs: typeof b['durationSeconds'] === 'number' ? b['durationSeconds'] * 1000 : 5000,
        selected: true,
        sortOrder: state.media.length + 1,
        jobId,
        createdAt: NOW,
        updatedAt: NOW,
      };
      state.media.push(keyframeAsset, videoAsset);
      return json(route, { keyframeAsset, videoAsset, jobId }, 202);
    }

    // Insights & Autopilot
    if (key === 'GET /insights/posts') {
      const days = Number(url.searchParams.get('days') ?? 60);
      const platformFilter = url.searchParams.get('platform') || undefined;
      const limit = Number(url.searchParams.get('limit') ?? 15);
      const allPosts = [
        {
          publicationId: 'pub-1',
          draftId: 'draft-1',
          platform: 'mastodon',
          externalUrl: 'https://mastodon.example/@zenitcast/1',
          publishedAt: '2026-12-06T08:00:00Z',
          textSnippet: 'Mit Zeitslots plant ZenitCast Posts automatisch zur besten Zeit.',
          mediaKind: 'image',
          provider: 'openai',
          model: 'gpt-image-1',
          hashtags: ['zenitcast', 'social'],
          impressions: 5200,
          reach: 4100,
          likes: 210,
          shares: 48,
          comments: 29,
          clicks: 95,
          score: 94.5,
          engagementRate: 0.073,
        },
        {
          publicationId: 'pub-2',
          draftId: 'draft-1',
          platform: 'bluesky',
          externalUrl: 'https://bsky.app/profile/zenitcast/post/2',
          publishedAt: '2026-12-04T16:00:00Z',
          textSnippet: 'Kurzvideo: So beschleunigst du die Redaktionsplanung.',
          mediaKind: 'video',
          provider: 'gemini',
          model: 'veo-3',
          hashtags: ['release', 'zenitcast'],
          impressions: 3800,
          reach: 3200,
          likes: 150,
          shares: 30,
          comments: 18,
          clicks: 62,
          score: 88.2,
          engagementRate: 0.068,
        },
      ];
      const topPosts = allPosts
        .filter((p) => !platformFilter || p.platform === platformFilter)
        .slice(0, limit);
      const totalPosts = topPosts.length;
      const totalImpressions = topPosts.reduce((s, p) => s + p.impressions, 0);
      const totalEngagements = topPosts.reduce(
        (s, p) => s + p.likes + p.shares + p.comments + p.clicks,
        0,
      );
      const avgScore = totalPosts
        ? topPosts.reduce((s, p) => s + p.score, 0) / totalPosts
        : 0;
      const byPlatform = ['mastodon', 'bluesky']
        .filter((plat) => !platformFilter || plat === platformFilter)
        .map((plat) => {
          const rows = topPosts.filter((p) => p.platform === plat);
          return {
            platform: plat,
            posts: rows.length,
            impressions: rows.reduce((s, p) => s + p.impressions, 0),
            engagements: rows.reduce((s, p) => s + p.likes + p.shares + p.comments + p.clicks, 0),
            avgScore: rows.length ? rows.reduce((s, p) => s + p.score, 0) / rows.length : 0,
            avgEngagementRate: rows.length
              ? rows.reduce((s, p) => s + p.engagementRate, 0) / rows.length
              : 0,
          };
        })
        .filter((r) => r.posts > 0);
      const byMediaKind = ['image', 'video']
        .map((kind) => {
          const rows = topPosts.filter((p) => p.mediaKind === kind);
          return {
            mediaKind: kind,
            posts: rows.length,
            impressions: rows.reduce((s, p) => s + p.impressions, 0),
            engagements: rows.reduce((s, p) => s + p.likes + p.shares + p.comments + p.clicks, 0),
            avgScore: rows.length ? rows.reduce((s, p) => s + p.score, 0) / rows.length : 0,
            avgEngagementRate: rows.length
              ? rows.reduce((s, p) => s + p.engagementRate, 0) / rows.length
              : 0,
          };
        })
        .filter((r) => r.posts > 0);
      const byProvider = ['openai', 'gemini']
        .map((prov) => {
          const rows = topPosts.filter((p) => p.provider === prov);
          return {
            provider: prov,
            posts: rows.length,
            impressions: rows.reduce((s, p) => s + p.impressions, 0),
            engagements: rows.reduce((s, p) => s + p.likes + p.shares + p.comments + p.clicks, 0),
            avgScore: rows.length ? rows.reduce((s, p) => s + p.score, 0) / rows.length : 0,
          };
        })
        .filter((r) => r.posts > 0);
      return json(route, {
        windowDays: days,
        platform: platformFilter,
        generatedAt: NOW,
        totalPosts,
        totalImpressions,
        totalEngagements,
        avgScore,
        topPosts,
        byPlatform,
        byMediaKind,
        byProvider,
        topHashtags: [
          { tag: 'zenitcast', posts: totalPosts, avgScore, totalEngagements },
        ],
        bestTimes: [{ weekday: 2, hour: 9, posts: totalPosts, avgScore }],
        dailyTrend: totalPosts
          ? [
              {
                date: '2026-12-06',
                posts: totalPosts,
                impressions: totalImpressions,
                engagements: totalEngagements,
                avgScore,
              },
            ]
          : [],
        recommendations: totalPosts
          ? [
              'Beiträge mit Bild erreichen den höchsten Ø Beliebtheits-Score (94,5).',
              'Dienstags um 09:00 Uhr funktioniert besonders gut.',
            ]
          : [],
      });
    }
    if (key === 'GET /autopilot/status') {
      return json(route, {
        ...state.autopilotStatus,
        lastRun: state.autopilotRuns[0],
        recentRuns: state.autopilotRuns.slice(0, 20),
      });
    }
    if (key === 'GET /autopilot/runs') {
      const limit = Number(url.searchParams.get('limit') ?? 20);
      return json(route, { items: state.autopilotRuns.slice(0, limit) });
    }
    if (key === 'POST /autopilot/run') {
      if (state.user.role === 'REVIEWER') {
        return error(
          route,
          403,
          'forbidden',
          'Nur Redaktion und Admins dürfen den Autopiloten auslösen.',
        );
      }
      const mediaKind = String(b['mediaKind'] ?? 'auto');
      const topicHint = typeof b['topicHint'] === 'string' ? b['topicHint'].trim() : '';
      const run = {
        id: `run-${state.autopilotRuns.length + 1}`,
        runDate: '2026-12-07',
        trigger: 'manual' as const,
        status: 'completed' as const,
        ideaId: IDEA.id,
        postId: POST.id,
        draftIds: ['draft-1'],
        selectedMediaKind: mediaKind === 'auto' ? 'image' : mediaKind,
        summary: topicHint
          ? `Manueller Lauf zu „${topicHint}“ erfolgreich abgeschlossen.`
          : 'Manueller Lauf erfolgreich abgeschlossen.',
        triggeredBy: state.user.username,
        startedAt: NOW,
        finishedAt: NOW,
      };
      state.autopilotRuns.unshift(run);
      return json(route, { run }, 202);
    }

    state.unhandled.push(key);
    return error(route, 404, 'not_found', `Nicht im Mock: ${key}`);
  });

  return state;
}
