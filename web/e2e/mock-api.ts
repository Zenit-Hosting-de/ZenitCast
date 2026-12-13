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
  /** Start logged in as the admin. */
  loggedIn?: boolean;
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
    syncHealth?: {
      status: 'healthy' | 'degraded' | 'error' | 'idle';
      usingFallback: boolean;
      consecutiveFailures: number;
      totalSyncs: number;
      totalErrors: number;
      totalFallbackSyncs: number;
      totalDeduplicated: number;
      lastSuccessAt?: string;
      lastFallbackAt?: string;
      lastDurationMs?: number;
    };
  }[];
  campaigns: {
    id: string;
    slug: string;
    name: string;
    description: string;
    startsAt?: string;
    endsAt?: string;
    active: boolean;
  }[];
  campaignTemplates: {
    id: string;
    name: string;
    slugPrefix: string;
    category: string;
    description: string;
    defaultDurationDays: number;
    recommendedPlatforms: string[];
    hashtags: string[];
    promptHints: string;
    matchTags: string[];
  }[];
  campaignSuggestions: {
    id: string;
    sourceId: string;
    sourceItemId: string;
    templateId: string;
    templateName: string;
    suggestedName: string;
    suggestedSlug: string;
    description: string;
    reason: string;
    tags: string[];
    status: 'PENDING' | 'ACCEPTED' | 'DISMISSED';
    campaignId?: string;
    createdAt: string;
    resolvedAt?: string;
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

function initialState(options: MockOptions): MockState {
  const setupRequired = options.setupRequired ?? false;
  return {
    accounts: [],
    oauthClients: {},
    sources: [],
    campaigns: [],
    campaignTemplates: [
      {
        id: 'gameserver-launch',
        name: 'GameServer-Launch',
        slugPrefix: 'gameserver-launch',
        category: 'Launch',
        description: 'Neues GameServer-Produkt oder Spiel-Support ankündigen.',
        defaultDurationDays: 14,
        recommendedPlatforms: ['discord', 'mastodon', 'bluesky', 'x'],
        hashtags: ['GameServer', 'ZenitHosting', 'Gaming'],
        promptHints: 'Hebe Performance, DDoS-Schutz und sofortige Bereitstellung hervor.',
        matchTags: ['gameserver', 'launch', 'release'],
      },
      {
        id: 'promo-rabatt',
        name: 'Promo/Rabatt',
        slugPrefix: 'promo',
        category: 'Promo',
        description: 'Zeitlich begrenzte Rabattaktion oder Sonderangebot bewerben.',
        defaultDurationDays: 7,
        recommendedPlatforms: ['discord', 'mastodon', 'bluesky', 'x'],
        hashtags: ['Angebot', 'Rabatt', 'ZenitHosting'],
        promptHints: 'Nenne Rabattcode, Laufzeit und konkrete Ersparnis klar.',
        matchTags: ['promo', 'rabatt', 'discount', 'sale'],
      },
      {
        id: 'feature-release',
        name: 'Feature-Release',
        slugPrefix: 'feature',
        category: 'Produkt',
        description: 'Neue Funktion im Panel oder der Infrastruktur vorstellen.',
        defaultDurationDays: 10,
        recommendedPlatforms: ['mastodon', 'bluesky', 'linkedin', 'discord'],
        hashtags: ['Feature', 'Update', 'ZenitHosting'],
        promptHints: 'Erkläre den direkten Nutzen für Admins und Spieler.',
        matchTags: ['feature', 'update', 'changelog'],
      },
      {
        id: 'tech-tipp',
        name: 'Tech-Tipp',
        slugPrefix: 'tech-tipp',
        category: 'Wissen',
        description: 'Praxisnahen Technik-Tipp zu Server-Tuning, Mods oder Backups teilen.',
        defaultDurationDays: 30,
        recommendedPlatforms: ['mastodon', 'bluesky', 'linkedin'],
        hashtags: ['TechTipp', 'ServerAdmin', 'ZenitHosting'],
        promptHints: 'Gib einen konkreten, sofort umsetzbaren Tipp.',
        matchTags: ['tipp', 'guide', 'tutorial', 'tech'],
      },
      {
        id: 'status-uptime',
        name: 'Status/Uptime-Highlight',
        slugPrefix: 'uptime',
        category: 'Vertrauen',
        description: 'Verfügbarkeit, Wartungsabschluss oder Infrastruktur-Meilenstein teilen.',
        defaultDurationDays: 7,
        recommendedPlatforms: ['mastodon', 'bluesky', 'x'],
        hashtags: ['Uptime', 'Status', 'ZenitHosting'],
        promptHints: 'Betone Transparenz, Zuverlässigkeit und konkrete Messwerte.',
        matchTags: ['status', 'uptime', 'maintenance'],
      },
    ],
    campaignSuggestions: [
      {
        id: 'sug-1',
        sourceId: 'src-hosting',
        sourceItemId: 'item-1',
        templateId: 'gameserver-launch',
        templateName: 'GameServer-Launch',
        suggestedName: 'Hytale Dedicated Server Launch',
        suggestedSlug: 'gameserver-launch-hytale',
        description: 'Neue GameServer-Instanzen mit NVMe-Storage und DDoS-Schutz.',
        reason: 'Passender Feed-Eintrag im Zenit-Hosting Kontext-Feed erkannt.',
        tags: ['gameserver', 'launch'],
        status: 'PENDING',
        createdAt: NOW,
      },
    ],
    sourceKeys: {},
    sourceContexts: {},
    setupRequired,
    user: options.loggedIn && !setupRequired ? admin() : null,
    users: setupRequired ? [] : [admin()],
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
        fallbackRssUrl: {
          type: 'string',
          title: 'RSS-2.0-Fallback-URL',
          description: 'Optionaler RSS-2.0-Feed, falls der JSON-Kontext-Feed nicht erreichbar ist.',
          pattern: '^https?://\\S+$',
          maxLength: 2048,
        },
        autoSuggestCampaigns: {
          type: 'boolean',
          title: 'Kampagnen automatisch vorschlagen',
          description: 'Erzeugt aus passenden Feed-Einträgen automatisch Kampagnen-Vorschläge.',
          default: false,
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
    if (src.syncHealth) {
      view['syncHealth'] = src.syncHealth;
    } else if (src.lastPolledAt) {
      view['syncHealth'] = {
        status: 'healthy',
        usingFallback: false,
        consecutiveFailures: 0,
        totalSyncs: 1,
        totalErrors: 0,
        totalFallbackSyncs: 0,
        totalDeduplicated: 0,
        lastSuccessAt: src.lastPolledAt,
        lastDurationMs: 120,
      };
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
          id: 'meta',
          displayName: 'Meta',
          capabilities: { maxLength: 2200, supportsImages: true, supportsVideo: true },
          auth: 'oauth',
        },
        {
          id: 'reddit',
          displayName: 'Reddit',
          capabilities: { maxLength: 40000 },
          auth: 'oauth',
        },
        {
          id: 'tiktok',
          displayName: 'TikTok',
          capabilities: { maxLength: 2200, supportsImages: true, supportsVideo: true },
          auth: 'oauth',
        },
        {
          id: 'x',
          displayName: 'X',
          capabilities: { maxLength: 280, linkLength: 23 },
          auth: 'oauth',
        },
        {
          id: 'youtube',
          displayName: 'YouTube Shorts',
          capabilities: { maxLength: 5000 },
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
      const account = state.accounts.find((a) => a.id === m![1]);
      return json(route, {
        ok: true,
        message: 'Verbindung funktioniert.',
        status: account?.status ?? 'connected',
        accountName: account?.displayName ?? '',
        tokenExpiresAt: account?.tokenExpiresAt,
        canRefresh: account ? account.platform !== 'discord' : true,
        needsRefresh: account?.status === 'expired',
        checkedAt: NOW,
      });
    }
    if ((m = path.match(/^\/accounts\/([^/]+)\/refresh$/)) && method === 'POST') {
      const account = state.accounts.find((a) => a.id === m![1]);
      if (!account) {
        return error(route, 404, 'not_found', 'Konto nicht gefunden.');
      }
      if (account.platform === 'discord') {
        return json(route, {
          ok: false,
          refreshed: false,
          message: 'Webhooks haben keinen Token zum Erneuern.',
          status: account.status,
        });
      }
      account.status = 'connected';
      account.tokenExpiresAt = new Date(Date.now() + 60 * 24 * 60 * 60 * 1000).toISOString();
      return json(route, {
        ok: true,
        refreshed: true,
        message: 'Token erneuert.',
        status: account.status,
        tokenExpiresAt: account.tokenExpiresAt,
      });
    }
    if (key === 'POST /accounts/verify-all') {
      return json(route, {
        results: state.accounts.map((a) => ({
          accountId: a.id,
          platform: a.platform,
          displayName: a.displayName,
          ok: a.status !== 'error',
          message: a.status === 'error' ? 'Verbindung fehlgeschlagen.' : 'Verbindung funktioniert.',
          status: a.status,
          accountName: a.displayName,
          tokenExpiresAt: a.tokenExpiresAt,
          canRefresh: a.platform !== 'discord',
          needsRefresh: a.status === 'expired',
          checkedAt: NOW,
        })),
      });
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
        src.syncHealth = {
          status: 'healthy',
          usingFallback: false,
          consecutiveFailures: 0,
          totalSyncs: (src.syncHealth?.totalSyncs ?? 0) + 1,
          totalErrors: src.syncHealth?.totalErrors ?? 0,
          totalFallbackSyncs: src.syncHealth?.totalFallbackSyncs ?? 0,
          totalDeduplicated: (src.syncHealth?.totalDeduplicated ?? 0) + 2,
          lastSuccessAt: NOW,
          lastDurationMs: 145,
        };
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
      const existing = method === 'PATCH' ? state.sources.find((x) => x.id === id) : undefined;
      const source = {
        ...existing,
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
      if (method === 'POST' && action === 'subtitles') {
        const script = typeof b['script'] === 'string' && b['script'].trim() ? b['script'].trim() : draft.text;
        const format = b['format'] === 'vtt' ? 'vtt' : 'srt';
        const srt = `1\n00:00:00,000 --> 00:00:03,000\n${script}\n`;
        const vtt = `WEBVTT\n\n00:00:00.000 --> 00:00:03.000\n${script}\n`;
        return json(route, {
          srt,
          vtt,
          cueCount: 1,
          burnedIn: false,
          ...(b['burnIn'] ? { fallbackReason: 'ffmpeg_not_found' } : {}),
          ffmpegAvailable: false,
          subtitleAttachment: {
            format,
            filename: `${draft.id}.${format}`,
            content: format === 'vtt' ? vtt : srt,
          },
        });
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
    // Campaigns, templates and feed suggestions
    if (key === 'GET /campaigns') {
      return json(route, state.campaigns);
    }
    if (key === 'POST /campaigns') {
      const slug = String(b['slug'] ?? '').trim();
      if (state.campaigns.some((c) => c.slug === slug)) {
        return error(route, 409, 'conflict', 'Dieser Slug wird bereits verwendet.');
      }
      const campaign = {
        id: `camp-${state.campaigns.length + 1}`,
        slug,
        name: String(b['name'] ?? ''),
        description: String(b['description'] ?? ''),
        startsAt: typeof b['startsAt'] === 'string' ? b['startsAt'] : undefined,
        endsAt: typeof b['endsAt'] === 'string' ? b['endsAt'] : undefined,
        active: b['active'] !== false,
      };
      state.campaigns.push(campaign);
      return json(route, campaign, 201);
    }
    if (key === 'GET /campaigns/templates') {
      return json(route, state.campaignTemplates);
    }
    if (key === 'POST /campaigns/from-template') {
      const tpl = state.campaignTemplates.find((t) => t.id === b['templateId']);
      if (!tpl) {
        return error(route, 404, 'not_found', 'Template nicht gefunden.');
      }
      const slug = String(b['slug'] ?? tpl.slugPrefix).trim();
      if (state.campaigns.some((c) => c.slug === slug)) {
        return error(route, 409, 'conflict', 'Dieser Slug wird bereits verwendet.');
      }
      const campaign = {
        id: `camp-${state.campaigns.length + 1}`,
        slug,
        name: String(b['name'] || tpl.name),
        description: String(b['description'] ?? tpl.description),
        startsAt: typeof b['startsAt'] === 'string' ? b['startsAt'] : undefined,
        endsAt: typeof b['endsAt'] === 'string' ? b['endsAt'] : undefined,
        active: b['active'] !== false,
      };
      state.campaigns.push(campaign);
      if (typeof b['suggestionId'] === 'string' && b['suggestionId']) {
        const linked = state.campaignSuggestions.find((s) => s.id === b['suggestionId']);
        if (linked) {
          linked.status = 'ACCEPTED';
          linked.campaignId = campaign.id;
          linked.resolvedAt = NOW;
        }
      }
      return json(route, campaign, 201);
    }
    if (key === 'GET /campaigns/suggestions') {
      const status = url.searchParams.get('status');
      const items = status
        ? state.campaignSuggestions.filter((s) => s.status === status)
        : state.campaignSuggestions;
      return json(route, items);
    }
    if ((m = path.match(/^\/campaigns\/suggestions\/([^/]+)\/accept$/)) && method === 'POST') {
      const id = decodeURIComponent(m[1]);
      const sug = state.campaignSuggestions.find((s) => s.id === id);
      if (!sug) {
        return error(route, 404, 'not_found', 'Vorschlag nicht gefunden.');
      }
      if (sug.status !== 'PENDING') {
        return error(route, 409, 'conflict', 'Vorschlag wurde bereits bearbeitet.');
      }
      const slug = String(b['slug'] ?? sug.suggestedSlug).trim();
      if (state.campaigns.some((c) => c.slug === slug)) {
        return error(route, 409, 'conflict', 'Dieser Slug wird bereits verwendet.');
      }
      const campaign = {
        id: `camp-${state.campaigns.length + 1}`,
        slug,
        name: String(b['name'] || sug.suggestedName),
        description: String(b['description'] ?? sug.description),
        startsAt: typeof b['startsAt'] === 'string' ? b['startsAt'] : undefined,
        endsAt: typeof b['endsAt'] === 'string' ? b['endsAt'] : undefined,
        active: b['active'] !== false,
      };
      state.campaigns.push(campaign);
      sug.status = 'ACCEPTED';
      sug.campaignId = campaign.id;
      sug.resolvedAt = NOW;
      return json(route, { campaign, suggestion: sug });
    }
    if ((m = path.match(/^\/campaigns\/suggestions\/([^/]+)\/dismiss$/)) && method === 'POST') {
      const id = decodeURIComponent(m[1]);
      const sug = state.campaignSuggestions.find((s) => s.id === id);
      if (!sug) {
        return error(route, 404, 'not_found', 'Vorschlag nicht gefunden.');
      }
      if (sug.status !== 'PENDING') {
        return error(route, 409, 'conflict', 'Vorschlag wurde bereits bearbeitet.');
      }
      sug.status = 'DISMISSED';
      sug.resolvedAt = NOW;
      return json(route, sug);
    }
    if ((m = path.match(/^\/campaigns\/([^/]+)$/)) && method === 'PATCH') {
      const camp = state.campaigns.find((c) => c.id === m![1]);
      if (!camp) {
        return error(route, 404, 'not_found', 'Kampagne nicht gefunden.');
      }
      if (typeof b['name'] === 'string') camp.name = b['name'];
      if (typeof b['slug'] === 'string') camp.slug = b['slug'];
      if (typeof b['description'] === 'string') camp.description = b['description'];
      if (typeof b['active'] === 'boolean') camp.active = b['active'];
      return json(route, camp);
    }
    if ((m = path.match(/^\/campaigns\/([^/]+)$/)) && method === 'DELETE') {
      state.campaigns = state.campaigns.filter((c) => c.id !== m![1]);
      return noContent(route);
    }

    // Pages that only need a list to render (empty states).
    if (['GET /ideas', 'GET /schedule', 'GET /slots'].includes(key)) {
      return json(route, []);
    }
    if (key === 'GET /analytics/performance') {
      const days = Number(url.searchParams.get('days') ?? 30);
      const platform = url.searchParams.get('platform') ?? '';
      return json(route, {
        windowDays: days,
        platform,
        generatedAt: NOW,
        summary: {
          totalPosts: 3,
          totalImpressions: 4200,
          totalLikes: 190,
          totalComments: 24,
          totalShares: 16,
          totalClicks: 85,
          avgEngagementRate: 5.5,
        },
        byPlatform: [
          {
            platform: platform || 'youtube',
            posts: 3,
            impressions: 4200,
            likes: 190,
            comments: 24,
            shares: 16,
            clicks: 85,
            avgScore: 86.2,
            avgEngagementRate: 5.5,
          },
        ],
        byHookPattern: [
          {
            pattern: 'question',
            label: 'Frage-Hook',
            posts: 2,
            avgScore: 88.0,
            avgEngagementRate: 5.8,
            exampleHook: 'Warum sparen Zeitslots jede Woche eine Stunde?',
          },
        ],
        byPostingTime: [
          {
            weekday: 2,
            hour: 18,
            posts: 2,
            avgScore: 87.5,
            avgEngagementRate: 5.7,
          },
        ],
        byMediaFormat: [
          {
            format: 'short_video',
            label: '9:16 Video',
            posts: 3,
            avgScore: 86.2,
            avgEngagementRate: 5.5,
          },
        ],
        topPosts: [
          {
            publicationId: 'pub-1',
            draftId: 'draft-1',
            platform: platform || 'youtube',
            ideaTitle: IDEA.title,
            hookExcerpt: 'Warum sparen Zeitslots jede Woche eine Stunde?',
            hookPattern: 'Frage-Hook',
            mediaFormat: '9:16 Video',
            publishedAt: NOW,
            impressions: 2400,
            likes: 110,
            comments: 14,
            shares: 10,
            clicks: 50,
            score: 91.0,
            engagementRate: 5.6,
          },
        ],
        learnings: ['Frage-Hooks erzielen die höchste Interaktionsrate.'],
        promptPreview: 'Top-Learnings:\n- Bevorzuge prägnante Frage-Hooks.',
      });
    }
    if (key === 'GET /users') {
      return json(route, state.users);
    }
    if (key === 'GET /audit') {
      return json(route, []);
    }

    // Autopilot
    if (key === 'GET /autopilot/status') {
      const relIso = (offsetMs: number) => new Date(Date.now() + offsetMs).toISOString();
      return json(route, {
        enabled: true,
        workerAlive: true,
        schedulerRunning: true,
        updatedAt: relIso(-15_000),
        summary: {
          healthyAccounts: Math.max(1, state.accounts.filter((a) => a.status === 'connected').length),
          expiringAccounts: 1,
          expiredOrErrorAccounts: 0,
          scheduledCount: state.schedule.filter((s) => s.status === 'PLANNED').length,
          retryQueueCount: 1,
          failedCount: 1,
          activeRateLimits: 0,
        },
        tokenRefresh: {
          enabled: true,
          leadTimeSeconds: 3600,
          lastRunAt: relIso(-300_000),
          refreshedCount: 2,
          failedCount: 0,
          expiringSoonCount: 1,
        },
        platformHealth: [
          {
            accountId: 'acc-demo-1',
            platform: 'mastodon',
            displayName: '@zenit@social.example',
            status: 'connected',
            tokenExpiresAt: relIso(7 * 24 * 3600_000),
            expiresInSeconds: 7 * 24 * 3600,
            refreshSupported: true,
          },
          {
            accountId: 'acc-demo-2',
            platform: 'tiktok',
            displayName: '@zenitcast',
            status: 'expiring',
            tokenExpiresAt: relIso(45 * 60_000),
            expiresInSeconds: 45 * 60,
            refreshSupported: true,
            lastRefreshedAt: relIso(-12 * 3600_000),
          },
        ],
        rateLimits: [],
        retryQueue: [
          {
            entryId: 'sched-retry-demo',
            draftId: 'draft-1',
            platform: 'x',
            excerpt: 'Autopilot Smart-Retry Demo',
            attempt: 1,
            maxAttempts: 5,
            nextRetryAt: relIso(10 * 60_000),
            rateLimited: false,
            errorCode: 'timeout',
            lastError: 'Netzwerk-Timeout beim Senden',
          },
        ],
        failedPublications: [
          {
            entryId: 'sched-fail-demo',
            draftId: 'draft-1',
            platform: 'linkedin',
            excerpt: 'Fehlgeschlagener LinkedIn-Beitrag',
            plannedAt: relIso(-30 * 60_000),
            attempts: 3,
            lastError: 'API antwortete mit 502',
            canRetry: true,
          },
        ],
      });
    }
    if (key === 'POST /autopilot/token-refresh') {
      const relIso = (offsetMs: number) => new Date(Date.now() + offsetMs).toISOString();
      const accountId = typeof b['accountId'] === 'string' ? b['accountId'] : 'acc-demo-2';
      return json(route, {
        checked: typeof b['accountId'] === 'string' ? 1 : 2,
        refreshed: 1,
        failed: 0,
        results: [
          {
            accountId,
            platform: accountId === 'acc-demo-1' ? 'mastodon' : 'tiktok',
            displayName: accountId === 'acc-demo-1' ? '@zenit@social.example' : '@zenitcast',
            status: 'refreshed',
            tokenExpiresAt: relIso(30 * 24 * 3600_000),
          },
        ],
      });
    }
    if (key === 'POST /autopilot/crosspost') {
      const platforms = Array.isArray(b['platforms']) ? (b['platforms'] as string[]) : [];
      return json(route, {
        ideaId: 'idea-crosspost-1',
        postId: 'post-crosspost-1',
        jobIds: platforms.map((_, i) => `job-cp-${i + 1}`),
        platforms: platforms.map((p) => ({
          platform: p,
          mediaFormat: p === 'tiktok' || p === 'meta' ? 'vertical-9x16' : 'feed-post',
          aspectRatio: p === 'tiktok' || p === 'meta' ? '9:16' : undefined,
        })),
        autoApprove: b['autoApprove'] === true,
        autoSchedule: b['autoSchedule'] === true,
      });
    }
    if (key === 'POST /autopilot/retry-failed') {
      const entryIds = Array.isArray(b['entryIds'])
        ? (b['entryIds'] as string[])
        : ['sched-fail-demo'];
      return json(route, { retried: entryIds, failed: [] });
    }

    state.unhandled.push(key);
    return error(route, 404, 'not_found', `Nicht im Mock: ${key}`);
  });

  return state;
}
