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

function tinySilentWavBytes(): Buffer {
  const sampleRate = 22050;
  const numChannels = 1;
  const bitsPerSample = 16;
  const numSamples = 220;
  const dataSize = numSamples * numChannels * (bitsPerSample / 8);
  const buf = Buffer.alloc(44 + dataSize);
  buf.write('RIFF', 0, 'ascii');
  buf.writeUInt32LE(36 + dataSize, 4);
  buf.write('WAVE', 8, 'ascii');
  buf.write('fmt ', 12, 'ascii');
  buf.writeUInt32LE(16, 16);
  buf.writeUInt16LE(1, 20);
  buf.writeUInt16LE(numChannels, 22);
  buf.writeUInt32LE(sampleRate, 24);
  buf.writeUInt32LE(sampleRate * numChannels * (bitsPerSample / 8), 28);
  buf.writeUInt16LE(numChannels * (bitsPerSample / 8), 32);
  buf.writeUInt16LE(bitsPerSample, 34);
  buf.write('data', 36, 'ascii');
  buf.writeUInt32LE(dataSize, 40);
  return buf;
}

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
  accountId?: string;
  platform: string;
  variantNo: number;
  adapter: string;
  text: string;
  hashtags: string[];
  linkUrl: string;
  options?: Record<string, unknown>;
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

export interface MockIdea {
  id: string;
  sourceItemId?: string;
  campaignId?: string;
  title: string;
  angle: string;
  notes: string;
  status: 'NEW' | 'ACCEPTED' | 'DISCARDED';
  origin: 'LLM' | 'MANUAL';
  llmJobId?: string;
  createdBy: string;
  createdAt: string;
}

interface MockBulkFailure {
  id: string;
  code: string;
  message: string;
}

interface MockPollAllSourceItem {
  sourceId: string;
  name: string;
  newItems: number;
  error?: string;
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
  /** Pre-configure the Discord Bot state (defaults to false). */
  discordBotConfigured?: boolean;
  /** Include a sample Discord draft (draft-discord) in the drafts list. */
  discordDraft?: boolean;
  /** Include Meta (Instagram & Facebook) in GET /platforms. */
  metaEnabled?: boolean;
  /** Pre-configure the Meta OAuth app state (defaults to false). */
  metaAppConfigured?: boolean;
  /** Whether signed HTTPS media URLs are ready in GET /api/meta/instagram/status (defaults to true). */
  metaPublicMediaReady?: boolean;
  /** Pre-seed a connected Instagram Business Meta account matching the discovery fixture. */
  metaAccounts?: boolean;
}

/** Saved text of the X draft: 281 of 280 characters once link and hashtag are added. */
export const X_TEXT = `${'Plane einmal, ZenitCast postet zur besten Zeit. '.repeat(5)}Mehr: {{link}}`;

export interface MockState {
  setupRequired: boolean;
  user: User | null;
  users: User[];
  ideas: MockIdea[];
  drafts: Draft[];
  events: ReviewEvent[];
  /** Server validation per draft id, as returned in GET /drafts/{id}. */
  validation: Record<string, { code: string; message: string }[]>;
  /** Published external URL per draft id, returned as DraftDetail.publishedUrl. */
  publishedUrls: Record<string, string>;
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
    stage?: string;
    progressPct?: number;
    createdAt: string;
    updatedAt: string;
  }[];
  mediaProviders: {
    id: string;
    displayName: string;
    enabled: boolean;
    configured: boolean;
    authType?: 'api-key' | 'oauth' | 'cli' | 'none';
    kinds: ('image' | 'video' | 'audio')[];
    models: string[] | Record<string, string[]>;
    aspectRatios: string[];
    maxDurationSeconds?: number;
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
  piperStatus: {
    installed: boolean;
    binaryPath?: string;
    arch?: string;
    defaultVoiceId: string;
    voices: {
      id: string;
      name: string;
      language: string;
      gender: string;
      quality: string;
      description: string;
      installed: boolean;
      sizeBytes: number;
    }[];
    installing: boolean;
    error?: string;
  };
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
  storageCredentials: {
    accessKeyId: string;
    secretAccessKey: string;
    sessionToken?: string;
  } | null;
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
    eventId?: string;
    summary?: string;
    error?: string;
    triggeredBy?: string;
    startedAt: string;
    finishedAt?: string;
  }[];
  upcomingEvents: MockUpcomingEvent[];
  voiceoverAudioModes: {
    assetId: string;
    audioMode: 'voiceover' | 'voiceover_bed';
    provider: string;
    voiceId: string;
  }[];
  brandStyle: {
    profile?: MockBrandStyleProfile;
    brandVisualStyle: string;
    accounts: MockStyleImportAccount[];
    visionReady?: boolean;
    visionProvider?: string;
  };
  discordBot: MockDiscordBotState;
  /** Write-only Discord bot secrets; never returned by any API endpoint. */
  discordBotSecrets: { botToken: string; publicKey: string };
  discordGuilds: MockDiscordGuild[];
  discordChannelsByGuild: Record<string, MockDiscordChannel[]>;
  metaEnabled: boolean;
  metaPublicMediaReady: boolean;
  metaDiscoverPages: MockMetaDiscoverPageFixture[];
  mediaConfigVersion: number;
  mediaConfig: MockMediaConfigDoc;
  communityConfigVersion: number;
  communityConfig: MockCommunityConfig;
  communityVouchers: MockCommunityVoucher[];
  communityVoucherClaims: MockCommunityVoucherClaim[];
  communityFaqs: MockCommunityFAQ[];
  communityActivity: MockCommunityInteractionLog[];
  unhandled: string[];
}

export interface MockUpcomingEvent {
  id: string;
  slug: string;
  title: string;
  source: 'seasonal' | 'zenit-hosting' | 'merged';
  kind: 'holiday' | 'promotion' | 'campaign' | 'broadcast' | 'game_release' | 'status';
  theme: string;
  status: 'today' | 'active' | 'upcoming';
  startsAt: string;
  endsAt: string;
  daysUntil: number;
  leadDays: number;
  priority: number;
  badge: string;
  dateLabel: string;
  visualAccent: string;
  voiceoverMood: string;
  summary: string;
  contentAngle: string;
  suggestedTopicHint: string;
  suggestedHashtags: string[];
  hasPromo: boolean;
  promoCode?: string;
  discountLabel?: string;
  url?: string;
  campaignSlug?: string;
  facts?: string[];
}

export interface MockCommunityVoucher {
  id: string;
  slug: string;
  title: string;
  description?: string;
  codeMode: 'shared' | 'unique_pool';
  sharedCode?: string;
  codePool?: string[];
  discountLabel: string;
  redeemUrl?: string;
  maxClaims: number;
  claimedCount: number;
  perUserLimit: number;
  cooldownSeconds: number;
  startsAt?: string;
  endsAt?: string;
  active: boolean;
  createdAt: string;
  updatedAt: string;
}

export interface MockCommunityVoucherClaim {
  id: string;
  voucherId: string;
  voucherSlug: string;
  platform: string;
  externalUserId: string;
  username: string;
  codeIssued: string;
  dmSent: boolean;
  dmFallback: boolean;
  createdAt: string;
}

export interface MockCommunityFAQ {
  id: string;
  slug: string;
  topic: string;
  question: string;
  answer: string;
  keywords: string[];
  actionLabel: string;
  actionUrl: string;
  priority: number;
  active: boolean;
  hitCount: number;
  createdAt: string;
  updatedAt: string;
}

export interface MockCommunityInteractionLog {
  id: string;
  platform: string;
  kind: string;
  action: string;
  externalUserId: string;
  username: string;
  channelId: string;
  refId: string;
  outcome: string;
  detail: string;
  latencyMs: number;
  createdAt: string;
}

export interface MockCommunityConfig {
  enabled: boolean;
  welcomeDmTemplate: string;
  discord: {
    enabled: boolean;
    autoReactionsDefault: string[];
    autoThreadDefault: boolean;
    showHelpButtonDefault: boolean;
    showFeedbackButtonDefault: boolean;
    defaultVoucherSlug: string;
    helpIntro: string;
    tariffsIntro: string;
    publicCommandsEnabled: boolean;
    perUserCooldownSeconds: number;
    dmFallbackEphemeral: boolean;
    footerText: string;
  };
  instagram: {
    enabled: boolean;
    autoReplyEnabled: boolean;
    commentKeywords: string[];
    dmIntro: string;
    optInNotice: string;
  };
  dmTemplates: {
    voucher: string;
    faq: string;
    welcome: string;
    supportConfirm: string;
  };
  support: {
    escalationChannelId: string;
    ticketPrefix: string;
    responseSla: string;
    supportUrl: string;
    includeLiveContext: boolean;
    includeBrandProducts: boolean;
  };
  backend: {
    enabled: boolean;
    baseUrl: string;
    syncIntervalMinutes: number;
    syncUtmCampaigns: boolean;
    allowLocalVouchers: boolean;
    timeoutSeconds: number;
    allowPrivate: boolean;
  };
}

export interface MockMetaDiscoverPageFixture {
  pageId: string;
  pageName: string;
  hasInstagram: boolean;
  instagramUserId?: string;
  instagramUsername?: string;
  instagramName?: string;
  profilePictureUrl?: string;
  followersCount?: number;
  mediaCount?: number;
  initiallyConnectedInstagram?: boolean;
}

export interface MockDiscordBotUser {
  id: string;
  username: string;
  globalName?: string;
  avatarUrl?: string;
}

export interface MockDiscordGuild {
  id: string;
  name: string;
  iconUrl?: string;
  owner?: boolean;
  permissions?: string;
}

export interface MockDiscordChannel {
  id: string;
  name: string;
  type: 'text' | 'announcement' | 'forum';
  parentName?: string;
  topic?: string;
  canSend: boolean;
  canEmbed: boolean;
  canAttachFiles: boolean;
  canCreateThreads: boolean;
  canCrosspost: boolean;
  missingPermissions: string[];
  availableTags?: { id: string; name: string; emoji?: string }[];
}

export interface MockDiscordBotState {
  configured: boolean;
  applicationId: string;
  botUser?: MockDiscordBotUser;
  interactionsConfigured: boolean;
  inviteUrl?: string;
  reviewGuildId?: string;
  reviewChannelId?: string;
  allowedDiscordRoleIds: string[];
  allowedDiscordUserIds: string[];
  defaultEmbedColor?: string;
  allowEveryoneMentions: boolean;
  guildCount: number;
  commandsSyncedAt?: string;
  lastError?: string;
}

interface MockBrandStyleSample {
  id: string;
  mediaType: string;
  permalink?: string;
  captionPreview?: string;
  likes?: number;
  comments?: number;
  timestamp?: string;
  aspectRatio?: string;
  isReel?: boolean;
  slideCount?: number;
}

interface MockBrandStyleProfile {
  sourceAccountId?: string;
  sourcePlatform?: string;
  sourceHandle?: string;
  sampleCount: number;
  analyzedImages: number;
  imageCount?: number;
  videoCount?: number;
  carouselCount?: number;
  visualStyle: string;
  colorPalette: string[];
  colorRoles?: Record<string, string>;
  lightingMood?: string;
  composition?: string;
  layoutPattern?: string;
  graphicStyle?: string;
  typographyStyle?: string;
  textOverlayStyle?: string;
  backgroundStyle?: string;
  videoStyle?: string;
  visualElements?: string[];
  imagePromptGuide?: string;
  videoPromptGuide?: string;
  visionAnalyzedImages?: number;
  visionProvider?: string;
  preferredAspectRatio?: string;
  preferredMediaKind?: string;
  tone?: string;
  writingStyle?: string;
  emojiUsage?: string;
  ctaStyle?: string;
  signatureHashtags: string[];
  doRules: string[];
  dontRules: string[];
  topSamples: MockBrandStyleSample[];
  importedAt: string;
}

interface MockStyleImportAccount {
  id: string;
  platform: string;
  target?: string;
  displayName: string;
  handle?: string;
  status: string;
  recommended?: boolean;
}

interface MockMediaConfigDoc {
  providers: Record<
    string,
    {
      enabled: boolean;
      baseUrl?: string;
      defaultImageModel?: string;
      defaultVideoModel?: string;
      defaultAudioModel?: string;
      defaultVoiceId?: string;
      gcpProjectId?: string;
      gcpLocation?: string;
      timeoutSeconds: number;
      allowPrivate: boolean;
    }
  >;
  mcpServers: Record<string, unknown>[];
  routing: {
    image: string[];
    video: string[];
    imageToVideo: string[];
    audioTts: string[];
    audioSfx: string[];
    audioMusic: string[];
  };
  defaults: {
    aspectRatios: Record<string, string>;
    audioEnabledByDefault: boolean;
    autoMuxAudioWithVideo: boolean;
    reelAudioMode?: '' | 'voiceover' | 'voiceover_bed' | 'silence' | 'ambient';
    defaultVoiceId?: string;
    maxImageMB: number;
    maxVideoMB: number;
    maxAudioMB: number;
    maxAssetsPerDraft: number;
    retentionDays: number;
    brandVisualStyle: string;
  };
  storage: {
    backend: 'local' | 's3' | 'hybrid';
    retentionDays: number;
    s3: {
      endpoint: string;
      region: string;
      bucket: string;
      prefix: string;
      pathStyle: boolean;
      allowPrivate: boolean;
      timeoutSeconds: number;
      localMirror: boolean;
    };
  };
  autopilot: {
    enabled: boolean;
    dailyTime: string;
    lookbackDays: number;
    maxPostsPerDay: number;
    targetPlatforms: string[];
    preferredMediaKind: 'auto' | 'none' | 'image' | 'video' | 'audio';
    useImportedStyle: boolean;
    includeAudio: boolean;
    autoApprove: boolean;
    autoSchedule: boolean;
  };
  brandStyle?: MockBrandStyleProfile;
}

function optimalMediaConfig(): MockMediaConfigDoc {
  return {
    providers: {
      openart: {
        enabled: false,
        baseUrl: 'https://api.openart.ai/v1',
        defaultImageModel: 'flux-3-pro',
        defaultVideoModel: 'kling-4.5-preview',
        defaultAudioModel: '',
        defaultVoiceId: '',
        timeoutSeconds: 300,
        allowPrivate: false,
      },
      gemini: {
        enabled: false,
        baseUrl: 'https://generativelanguage.googleapis.com/v1beta',
        defaultImageModel: 'gemini-nano-banana-3',
        defaultVideoModel: 'veo-3.1-generate-preview',
        defaultAudioModel: '',
        defaultVoiceId: '',
        gcpProjectId: '',
        gcpLocation: 'us-central1',
        timeoutSeconds: 300,
        allowPrivate: false,
      },
      openai: {
        enabled: false,
        baseUrl: 'https://api.openai.com/v1',
        defaultImageModel: 'gpt-image-2.6-sunburst',
        defaultVideoModel: '',
        defaultAudioModel: 'gpt-realtime-2.1-mini',
        defaultVoiceId: '',
        timeoutSeconds: 180,
        allowPrivate: false,
      },
      elevenlabs: {
        enabled: false,
        baseUrl: 'https://api.elevenlabs.io/v1',
        defaultAudioModel: 'eleven_v3',
        defaultVoiceId: '',
        timeoutSeconds: 120,
        allowPrivate: false,
      },
      antigravity: {
        enabled: false,
        defaultImageModel: 'auto',
        timeoutSeconds: 240,
        allowPrivate: false,
      },
      piper: {
        enabled: true,
        defaultAudioModel: 'de_DE-thorsten-high',
        defaultVoiceId: 'de_DE-thorsten-high',
        timeoutSeconds: 120,
        allowPrivate: false,
      },
      custom: {
        enabled: false,
        baseUrl: '',
        defaultImageModel: '',
        defaultVideoModel: '',
        defaultAudioModel: '',
        defaultVoiceId: '',
        timeoutSeconds: 120,
        allowPrivate: false,
      },
    },
    mcpServers: [],
    routing: {
      image: ['gemini', 'antigravity', 'openai', 'openart'],
      video: ['gemini', 'openart', 'openai'],
      imageToVideo: ['openart', 'gemini'],
      audioTts: ['elevenlabs', 'openai', 'piper'],
      audioSfx: ['elevenlabs'],
      audioMusic: ['elevenlabs'],
    },
    defaults: {
      aspectRatios: {
        meta: '4:5',
        instagram: '4:5',
        facebook: '16:9',
        x: '16:9',
        linkedin: '16:9',
        mastodon: '16:9',
        bluesky: '16:9',
        discord: '16:9',
        reddit: '16:9',
      },
      audioEnabledByDefault: false,
      autoMuxAudioWithVideo: false,
      reelAudioMode: 'voiceover',
      defaultVoiceId: 'de_DE-thorsten-high',
      maxImageMB: 16,
      maxVideoMB: 200,
      maxAudioMB: 32,
      maxAssetsPerDraft: 12,
      retentionDays: 60,
      brandVisualStyle: '',
    },
    storage: {
      backend: 'local',
      retentionDays: 60,
      s3: {
        endpoint: '',
        region: 'eu-central-1',
        bucket: '',
        prefix: 'zenitcast/media',
        pathStyle: true,
        allowPrivate: false,
        timeoutSeconds: 60,
        localMirror: true,
      },
    },
    autopilot: {
      enabled: false,
      dailyTime: '09:00',
      lookbackDays: 60,
      maxPostsPerDay: 1,
      targetPlatforms: ['mastodon', 'bluesky'],
      preferredMediaKind: 'auto',
      useImportedStyle: true,
      includeAudio: false,
      autoApprove: false,
      autoSchedule: false,
    },
  };
}

function buildInitialMediaConfig(): MockMediaConfigDoc {
  const cfg = optimalMediaConfig();
  cfg.providers['gemini'].enabled = true;
  cfg.providers['gemini'].gcpProjectId = 'zenit-gcp';
  cfg.providers['gemini'].gcpLocation = 'us-central1';
  cfg.storage = {
    backend: 'hybrid',
    retentionDays: 60,
    s3: {
      endpoint: 'https://s3.example.org',
      region: 'eu-central-1',
      bucket: 'zenitcast-media',
      prefix: 'prod/',
      pathStyle: true,
      allowPrivate: false,
      timeoutSeconds: 60,
      localMirror: true,
    },
  };
  cfg.autopilot = {
    enabled: true,
    dailyTime: '08:30',
    lookbackDays: 60,
    maxPostsPerDay: 1,
    targetPlatforms: ['mastodon', 'bluesky'],
    preferredMediaKind: 'auto',
    useImportedStyle: true,
    includeAudio: false,
    autoApprove: false,
    autoSchedule: false,
  };
  return cfg;
}

function buildImportedStyleProfile(
  account: MockStyleImportAccount | undefined,
  styleNotes: string,
  manualCaptions: string[],
  useVision = true,
): MockBrandStyleProfile {
  if (!account && manualCaptions.length > 0) {
    return {
      sourcePlatform: 'manual',
      sourceHandle: 'manuell',
      sampleCount: manualCaptions.length,
      analyzedImages: 0,
      visualStyle:
        styleNotes ||
        'Moderner, aufgeräumter Tech-Editorial-Stil mit klaren Flächen und hohem Kontrast.',
      colorPalette: ['#0F172A', '#2563EB', '#38BDF8', '#10B981', '#F8FAFC'],
      lightingMood: 'Klar & ausgewogen',
      composition: 'Ruhige Bildaufteilung mit Fokus auf Produkt und Typografie',
      preferredAspectRatio: '4:5',
      preferredMediaKind: 'image',
      tone: 'Direkt & per Du',
      writingStyle: 'Kompakte Sätze mit klarem Nutzenfokus',
      emojiUsage: 'Sparsam',
      ctaStyle: 'Frage oder kurzer Link-Hinweis',
      signatureHashtags: ['zenitcast', 'hosting', 'cloud', 'devtools'],
      doRules: ['Klaren Nutzen im ersten Satz nennen', 'Ruhigen Hintergrund mit Fokus nutzen'],
      dontRules: ['Keine überladenen Textblöcke', 'Keine grellen Neon-Effekte'],
      topSamples: manualCaptions.slice(0, 5).map((cap, idx) => ({
        id: `manual-${idx + 1}`,
        mediaType: 'text',
        captionPreview: cap.slice(0, 120),
        timestamp: NOW,
      })),
      importedAt: NOW,
    };
  }

  return {
    sourceAccountId: account?.id ?? '11111111-1111-4111-8111-111111111111',
    sourcePlatform: account?.platform ?? 'meta',
    sourceHandle: account?.handle ?? '@zenit.hosting',
    sampleCount: 12,
    analyzedImages: 10,
    imageCount: 5,
    videoCount: 4,
    carouselCount: 3,
    visualStyle:
      styleNotes ||
      'Kühler, kontrastreicher Cloud-Editorial-Stil mit klaren blauen Akzenten, aufgeräumten Produktansichten und ruhiger Typografie.',
    colorPalette: ['#0F172A', '#1D4ED8', '#38BDF8', '#14B8A6', '#E2E8F0'],
    colorRoles: {
      background: '#0F172A',
      surface: '#1E293B',
      accent: '#38BDF8',
      text: '#F8FAFC',
    },
    lightingMood: 'Dunkel & kontrastreich',
    composition: 'Hochformat-Karten mit klarer Mitte und großzügigem Rand',
    layoutPattern:
      'Zentrierte Produkt- oder Titelkarte mit großzügigem Weißraum und 3-teiliger Struktur',
    graphicStyle: 'Cleanes Flat-UI / Glassmorphism-Overlays mit feinen Cyan-Akzentlinien',
    typographyStyle: 'Geometrische Sans-Serif, fett gesetzte Headline, ruhiger Fließtext',
    textOverlayStyle: 'Kurze 4–6-Wort-Hook oben links oder zentriert mit hohem Kontrast',
    backgroundStyle: 'Dunkler Verlauf in Tiefblau (#0F172A) mit subtilen Raster- und Lichtakzenten',
    videoStyle: 'Dynamische 9:16-Reels mit schnellem Einstieg, UI-Zooms und ruhigen Übergängen',
    visualElements: [
      'UI-Mockup-Karten',
      'Cyan-Highlight-Badges',
      'Dezente Grid-Linien',
      'Klare Icons',
    ],
    imagePromptGuide:
      'Erstelle eine aufgeräumte 4:5 Tech-Editorial-Grafik auf tiefblauem Hintergrund (#0F172A) mit Slate-Flächen (#1E293B), feinen Cyan-Akzenten (#38BDF8) und klarem Raum für eine kurze Überschrift.',
    videoPromptGuide:
      'Erzeuge einen ruhigen, modernen 9:16-Reel-Clip im dunklen Cloud-Editorial-Look mit sanften Kamerafahrten über minimalistische UI-Karten, dezentem Cyan-Leuchten und klarem Kontrast.',
    ...(useVision ? { visionAnalyzedImages: 6, visionProvider: 'gemini' } : {}),
    preferredAspectRatio: '4:5',
    preferredMediaKind: 'video',
    tone: 'Direkt, freundlich & per Du',
    writingStyle: 'Kurze Hook-Zeile, 2–3 prägnante Nutzenpunkte',
    emojiUsage: 'Sparsam',
    ctaStyle: 'Direkter Link- & Kommentar-Impuls',
    signatureHashtags: ['zenithosting', 'cloud', 'devops', 'performance', 'socialmedia'],
    doRules: [
      '4:5 Hochformat für Reels und Feed-Grafiken bevorzugen',
      'Kühles Tiefblau (#0F172A) mit cyanfarbenen Akzenten kombinieren',
      'Kurze, aktive Sätze per Du im Einstieg verwenden',
    ],
    dontRules: [
      'Keine überladenen Collagen mit mehr als zwei Fokus-Elementen',
      'Keine aggressiven Werbe-Versprechen oder durchgehende Großschreibung',
      'Keine mehr als 5 Hashtags pro Beitrag stapeln',
    ],
    topSamples: [
      {
        id: 'ig-1',
        mediaType: 'video',
        isReel: true,
        aspectRatio: '9:16',
        permalink: 'https://instagram.com/p/zenit-reel-1',
        captionPreview: 'So deployen wir neue Server-Cluster in unter 60 Sekunden.',
        likes: 412,
        comments: 38,
        timestamp: '2026-12-05T10:00:00Z',
      },
      {
        id: 'ig-2',
        mediaType: 'image',
        aspectRatio: '4:5',
        permalink: 'https://instagram.com/p/zenit-post-2',
        captionPreview: '3 Performance-Tipps für dein Hosting-Setup.',
        likes: 298,
        comments: 21,
        timestamp: '2026-12-02T14:30:00Z',
      },
      {
        id: 'ig-3',
        mediaType: 'carousel',
        aspectRatio: '4:5',
        slideCount: 4,
        permalink: 'https://instagram.com/p/zenit-carousel-3',
        captionPreview: 'Checklist: In 4 Slides zu schnelleren Ladezeiten.',
        likes: 240,
        comments: 19,
        timestamp: '2026-11-30T11:15:00Z',
      },
    ],
    importedAt: NOW,
  };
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
  const metaEnabled = Boolean(
    options.metaEnabled || options.metaAppConfigured || options.metaAccounts,
  );
  const metaInitialAccounts: MockState['accounts'] = options.metaAccounts
    ? [
        {
          id: 'acc-meta-existing',
          platform: 'meta',
          displayName: 'ZenitCast (@zenitcast.app)',
          settings: {
            target: 'instagram',
            pageId: '100100200300402',
            pageName: 'ZenitCast App',
            instagramUserId: '178414000000002',
            instagramUsername: 'zenitcast.app',
            imageUrl: 'https://cdn.example.org/ig/zenitcast.jpg',
          },
          status: 'connected',
          createdAt: NOW,
        },
      ]
    : [];
  const discordInitialAccounts: MockState['accounts'] =
    options.discordDraft && options.discordBotConfigured
      ? [
          {
            id: 'acc-discord-bot',
            platform: 'discord',
            displayName: 'Zenit Hosting Community · #ankuendigungen',
            settings: {
              guildId: '900100200300400501',
              guildName: 'Zenit Hosting Community',
              channelId: '800100200300400002',
              channelName: 'ankuendigungen',
              channelType: 'announcement',
              useEmbed: true,
              autoCrosspost: true,
              autoThread: true,
              ctaLabel: 'Mehr erfahren',
            },
            status: 'connected',
            createdAt: NOW,
          },
        ]
      : [];
  return {
    accounts: [...discordInitialAccounts, ...metaInitialAccounts],
    oauthClients: options.metaAppConfigured
      ? { meta: { clientId: 'meta-app-123456', clientSecret: 'mock-meta-secret' } }
      : {},
    sources: [],
    sourceKeys: {},
    sourceContexts: {},
    setupRequired,
    user: activeUser,
    users,
    ideas: [],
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
      ...(options.discordDraft ? [discordDraftFixture(options.discordBotConfigured ?? false)] : []),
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
    publishedUrls: {},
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
        models: ['gpt-image-2.6-sunburst', 'gpt-image-2.6-flare', 'gpt-realtime-2.1-mini'],
        aspectRatios: ['1:1', '16:9'],
        maxDurationSeconds: 0,
        supportsImageToVideo: false,
        supportsVoices: true,
        allowPrivate: false,
      },
      {
        id: 'gemini',
        displayName: 'Google Nano Banana / Veo',
        enabled: true,
        configured: true,
        kinds: ['image', 'video'],
        models: [
          'gemini-nano-banana-3',
          'gemini-3-pro-image',
          'gemini-3.1-flash-image',
          'veo-3.1-generate-preview',
          'veo-3.1-fast-generate-preview',
          'gemini-omni-1.2-flash',
        ],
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
        models: ['eleven_v3', 'eleven_v4', 'eleven_flash_v2_5'],
        aspectRatios: [],
        maxDurationSeconds: 30,
        supportsImageToVideo: false,
        supportsVoices: true,
        allowPrivate: false,
      },
      {
        id: 'antigravity',
        displayName: 'Antigravity (agy CLI)',
        enabled: true,
        configured: true,
        authType: 'cli',
        kinds: ['image'],
        models: {
          image: [
            'auto',
            'gemini-4-neon-high',
            'gemini-4-carbon-high',
            'gemini-helium-high',
            'gemini-4-hydrogen-high',
          ],
        },
        aspectRatios: ['1:1', '4:5', '5:4', '16:9', '9:16', '4:3', '3:4', '3:2', '2:3'],
        supportsImageToVideo: false,
        supportsVoices: false,
        allowPrivate: false,
      },
      {
        id: 'piper',
        displayName: 'Piper (Lokale KI-Stimme DE)',
        enabled: true,
        configured: true,
        authType: 'none',
        kinds: ['audio'],
        models: {
          audio: [
            'de_DE-thorsten-high',
            'de_DE-thorsten-medium',
            'de_DE-thorsten_emotional-medium',
            'de_DE-kerstin-low',
          ],
        },
        aspectRatios: [],
        maxDurationSeconds: 120,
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
    piperStatus: {
      installed: true,
      binaryPath: '/data/tools/piper/piper/piper',
      arch: 'amd64',
      defaultVoiceId: 'de_DE-thorsten-high',
      installing: false,
      voices: [
        {
          id: 'de_DE-thorsten-high',
          name: 'Thorsten — Studio-Qualität',
          language: 'de',
          gender: 'male',
          quality: 'high',
          description: 'Natürliche deutsche Studio-Stimme für Reels und Ankündigungen.',
          installed: true,
          sizeBytes: 113895201,
        },
        {
          id: 'de_DE-thorsten-medium',
          name: 'Thorsten — Schnell',
          language: 'de',
          gender: 'male',
          quality: 'medium',
          description: 'Kompakte, schnelle deutsche Stimme.',
          installed: false,
          sizeBytes: 63221984,
        },
        {
          id: 'de_DE-thorsten_emotional-medium',
          name: 'Thorsten — Dynamisch',
          language: 'de',
          gender: 'male',
          quality: 'medium',
          description: 'Ausdrucksstarke deutsche Stimme für dynamische Clips.',
          installed: false,
          sizeBytes: 76766131,
        },
        {
          id: 'de_DE-kerstin-low',
          name: 'Kerstin — Klar & kompakt',
          language: 'de',
          gender: 'female',
          quality: 'low',
          description: 'Klare weibliche deutsche Stimme mit geringem Ressourcenbedarf.',
          installed: false,
          sizeBytes: 63104526,
        },
      ],
    },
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
        image: ['gemini-nano-banana-3', 'gemini-3-pro-image', 'gemini-3.1-flash-image'],
        video: [
          'veo-3.1-generate-preview',
          'veo-3.1-fast-generate-preview',
          'gemini-omni-1.2-flash',
        ],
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
    upcomingEvents: initialUpcomingEvents(),
    voiceoverAudioModes: [],
    brandStyle: {
      brandVisualStyle: '',
      visionReady: true,
      visionProvider: 'gemini',
      accounts: [
        {
          id: '11111111-1111-4111-8111-111111111111',
          platform: 'meta',
          target: 'instagram',
          displayName: 'Zenit Hosting Instagram',
          handle: '@zenit.hosting',
          status: 'connected',
          recommended: true,
        },
        {
          id: '22222222-2222-4222-8222-222222222222',
          platform: 'bluesky',
          displayName: 'ZenitCast Bluesky',
          handle: 'zenitcast.bsky.social',
          status: 'connected',
          recommended: false,
        },
      ],
    },
    mediaConfigVersion: 1,
    mediaConfig: buildInitialMediaConfig(),
    ...initialCommunityMock(),
    ...initialDiscordMock(options.discordBotConfigured ?? false),
    metaEnabled,
    metaPublicMediaReady: options.metaPublicMediaReady ?? true,
    metaDiscoverPages: initialMetaDiscoverPages(),
    unhandled: [],
  };
}

function initialUpcomingEvents(): MockUpcomingEvent[] {
  return [
    {
      id: 'merged:ostern-2027',
      slug: 'ostern',
      title: 'Zenit-Hosting Oster-Aktion',
      source: 'merged',
      kind: 'promotion',
      theme: 'easter',
      status: 'active',
      startsAt: '2026-12-07T00:00:00Z',
      endsAt: '2026-12-10T22:59:59Z',
      daysUntil: 0,
      leadDays: 10,
      priority: 98,
      badge: 'Oster-Aktion',
      dateLabel: '28.–29. März 2027',
      visualAccent: '#10b981',
      voiceoverMood: 'event_festive',
      summary:
        'Offizielle Zenit-Hosting Oster-Aktion mit 20 % Rabatt auf neue Gameserver- und VPS-Tarife.',
      contentAngle:
        'Kombiniere frische Oster-Grüße mit dem verifizierten Rabattcode OSTERN26 für 20 % Rabatt.',
      suggestedTopicHint: 'Zenit-Hosting Oster-Aktion: 20 % Rabatt mit Code OSTERN26',
      suggestedHashtags: ['#ZenitHosting', '#Ostern', '#Gameserver', '#Angebot'],
      hasPromo: true,
      promoCode: 'OSTERN26',
      discountLabel: '20 % Rabatt',
      url: 'https://zenit-hosting.de/ostern',
      campaignSlug: 'ostern-2026',
      facts: ['20 % Rabatt mit Code OSTERN26', 'NVMe-Speicher & DDoS-Schutz inklusive'],
    },
    {
      id: 'seasonal:silvester-2026',
      slug: 'silvester',
      title: 'Silvester',
      source: 'seasonal',
      kind: 'holiday',
      theme: 'newyear',
      status: 'upcoming',
      startsAt: '2026-12-31T00:00:00Z',
      endsAt: '2026-12-31T22:59:59Z',
      daysUntil: 1,
      leadDays: 5,
      priority: 88,
      badge: 'Silvester',
      dateLabel: '31. Dez. 2026',
      visualAccent: '#f59e0b',
      voiceoverMood: 'event_festive',
      summary:
        'Jahreswechsel mit Rückblick auf Community-Highlights und stabile Server über Silvester.',
      contentAngle:
        'Jahresrückblick und Neujahrswünsche aus dem Hosting-Alltag — ohne erfundene Rabatte.',
      suggestedTopicHint: 'Silvester-Rückblick: Danke an die Zenit-Hosting Community',
      suggestedHashtags: ['#Silvester', '#ZenitHosting', '#Community'],
      hasPromo: false,
    },
    {
      id: 'seasonal:neujahr-2027',
      slug: 'neujahr',
      title: 'Neujahr',
      source: 'seasonal',
      kind: 'holiday',
      theme: 'newyear',
      status: 'upcoming',
      startsAt: '2027-01-01T00:00:00Z',
      endsAt: '2027-01-01T22:59:59Z',
      daysUntil: 2,
      leadDays: 4,
      priority: 82,
      badge: 'Neujahr',
      dateLabel: '1. Jan. 2027',
      visualAccent: '#38bdf8',
      voiceoverMood: 'event_festive',
      summary: 'Start ins neue Jahr mit frischen Projekten, Gameservern und schnellen Deployments.',
      contentAngle:
        'Ausblick auf das neue Jahr und schnelle Projektstarts ohne Einrichtungsstress.',
      suggestedTopicHint: 'Neujahr 2027: Neue Projekte direkt auf NVMe-Servern starten',
      suggestedHashtags: ['#Neujahr', '#ZenitHosting', '#Hosting'],
      hasPromo: false,
    },
    {
      id: 'zenit:game-release-mc-122',
      slug: 'game-release-minecraft-122',
      title: 'Zenit-Hosting Game-Release: Minecraft 1.22',
      source: 'zenit-hosting',
      kind: 'game_release',
      theme: 'gaming',
      status: 'upcoming',
      startsAt: '2026-12-12T10:00:00Z',
      endsAt: '2026-12-12T22:59:59Z',
      daysUntil: 5,
      leadDays: 7,
      priority: 92,
      badge: 'Game-Release',
      dateLabel: '12. Dez. 2026',
      visualAccent: '#8b5cf6',
      voiceoverMood: 'reel_energetic',
      summary:
        'Sofort startklare Minecraft-1.22-Templates mit 1-Klick-Update im Zenit-Hosting Panel.',
      contentAngle:
        'Zeige den schnellen Update-Start für Spielgruppen mit DDoS-Schutz und automatischen Backups.',
      suggestedTopicHint: 'Minecraft 1.22 Release: Sofort startklar bei Zenit Hosting',
      suggestedHashtags: ['#Minecraft', '#GameRelease', '#ZenitHosting'],
      hasPromo: false,
      url: 'https://zenit-hosting.de/gameserver/minecraft',
      facts: ['1-Klick-Update im Panel', 'Automatische Backups vor jedem Patch'],
    },
    {
      id: 'seasonal:weihnachten-2026',
      slug: 'weihnachten',
      title: 'Weihnachten',
      source: 'seasonal',
      kind: 'holiday',
      theme: 'christmas',
      status: 'upcoming',
      startsAt: '2026-12-24T00:00:00Z',
      endsAt: '2026-12-26T22:59:59Z',
      daysUntil: 18,
      leadDays: 10,
      priority: 90,
      badge: 'Weihnachten',
      dateLabel: '24.–26. Dez. 2026',
      visualAccent: '#ef4444',
      voiceoverMood: 'event_festive',
      summary:
        'Weihnachtsgrüße für die Community und entspannte Gaming-Sessions über die Feiertage.',
      contentAngle:
        'Ruhige Feiertagsgrüße mit Fokus auf verlässlichen 24/7-Betrieb und persönlichen Support.',
      suggestedTopicHint: 'Frohe Weihnachten von Zenit Hosting',
      suggestedHashtags: ['#Weihnachten', '#ZenitHosting', '#Gaming'],
      hasPromo: false,
    },
  ];
}

function initialMetaDiscoverPages(): MockMetaDiscoverPageFixture[] {
  return [
    {
      pageId: '100100200300401',
      pageName: 'Zenit Hosting GmbH',
      hasInstagram: true,
      instagramUserId: '178414000000001',
      instagramUsername: 'zenit.hosting',
      instagramName: 'Zenit Hosting',
      profilePictureUrl: 'https://cdn.example.org/ig/zenit-hosting.jpg',
      followersCount: 14800,
      mediaCount: 124,
      initiallyConnectedInstagram: false,
    },
    {
      pageId: '100100200300402',
      pageName: 'ZenitCast App',
      hasInstagram: true,
      instagramUserId: '178414000000002',
      instagramUsername: 'zenitcast.app',
      instagramName: 'ZenitCast',
      profilePictureUrl: 'https://cdn.example.org/ig/zenitcast.jpg',
      followersCount: 6200,
      mediaCount: 48,
      initiallyConnectedInstagram: true,
    },
    {
      pageId: '100100200300403',
      pageName: 'Zenit Blog Archiv',
      hasInstagram: false,
      initiallyConnectedInstagram: false,
    },
  ];
}

function metaInstagramStatusView(state: MockState): Record<string, unknown> {
  const metaClient = state.oauthClients['meta'];
  const appConfigured = Boolean(metaClient?.clientId && metaClient?.clientSecret);
  const metaAccounts = state.accounts
    .filter((a) => a.platform === 'meta')
    .map((a) => {
      const target: 'instagram' | 'page' =
        a.settings['target'] === 'instagram' ? 'instagram' : 'page';
      return {
        id: a.id,
        displayName: a.displayName,
        target,
        pageId: String(a.settings['pageId'] ?? ''),
        pageName:
          typeof a.settings['pageName'] === 'string' && a.settings['pageName']
            ? a.settings['pageName']
            : undefined,
        instagramUserId:
          typeof a.settings['instagramUserId'] === 'string' && a.settings['instagramUserId']
            ? a.settings['instagramUserId']
            : undefined,
        instagramUsername:
          typeof a.settings['instagramUsername'] === 'string' && a.settings['instagramUsername']
            ? a.settings['instagramUsername']
            : undefined,
        imageUrl:
          typeof a.settings['imageUrl'] === 'string' && a.settings['imageUrl']
            ? a.settings['imageUrl']
            : undefined,
        status: a.status,
      };
    });
  return {
    appConfigured,
    ...(metaClient?.clientId ? { appId: metaClient.clientId } : {}),
    redirectUri: 'https://cast.example.com/api/oauth/meta/callback',
    publicMediaReady: state.metaPublicMediaReady,
    ...(state.metaPublicMediaReady ? { publicUrl: 'https://cast.example.com' } : {}),
    connectedInstagramCount: metaAccounts.filter((a) => a.target === 'instagram').length,
    connectedFacebookCount: metaAccounts.filter((a) => a.target === 'page').length,
    accounts: metaAccounts,
  };
}

function discordDraftFixture(withBotAccount: boolean): Draft {
  return {
    id: 'draft-discord',
    postId: POST.id,
    ...(withBotAccount ? { accountId: 'acc-discord-bot' } : {}),
    platform: 'discord',
    variantNo: 1,
    adapter: 'claude',
    text: 'Neu bei ZenitCast: Plane deine Community-Updates jetzt direkt in Discord.\nAlle wichtigen Neuerungen findest du im verlinkten Beitrag.',
    hashtags: ['zenitcast', 'discord'],
    linkUrl: 'https://example.org/blog/zeitslots?utm_source=discord',
    status: 'IN_REVIEW',
    version: 1,
    selected: true,
    warnings: [],
    createdAt: NOW,
    updatedAt: NOW,
    updatedBy: 'system',
  };
}

const DISCORD_BOT_USER: MockDiscordBotUser = {
  id: '123456789012345678',
  username: 'ZenitCast Bot',
  globalName: 'ZenitCast',
};

function buildDiscordInviteUrl(appId: string): string {
  return `https://discord.com/oauth2/authorize?client_id=${encodeURIComponent(appId)}&scope=bot%20applications.commands&permissions=309237771328`;
}

function initialCommunityMock(): Pick<
  MockState,
  | 'communityConfigVersion'
  | 'communityConfig'
  | 'communityVouchers'
  | 'communityVoucherClaims'
  | 'communityFaqs'
  | 'communityActivity'
> {
  const vouchers: MockCommunityVoucher[] = [
    {
      id: 'voucher-1',
      slug: 'winter-2026',
      title: 'Winter-Aktion 2026',
      description: 'Community-Rabatt auf alle Gameserver- und VServer-Tarife.',
      codeMode: 'shared',
      sharedCode: 'WINTER2026',
      discountLabel: '15 % Rabatt',
      redeemUrl: 'https://zenit-hosting.de/aktionen/winter',
      maxClaims: 200,
      claimedCount: 18,
      perUserLimit: 1,
      cooldownSeconds: 30,
      active: true,
      createdAt: NOW,
      updatedAt: NOW,
    },
    {
      id: 'voucher-2',
      slug: 'starter-pool',
      title: 'Starter-Guthaben Pool',
      description: 'Einmalige Test-Codes für neue Community-Mitglieder.',
      codeMode: 'unique_pool',
      codePool: ['START-DEMO-001', 'START-DEMO-002', 'START-DEMO-003'],
      discountLabel: '5 € Guthaben',
      redeemUrl: 'https://zenit-hosting.de/start',
      maxClaims: 0,
      claimedCount: 2,
      perUserLimit: 1,
      cooldownSeconds: 60,
      active: true,
      createdAt: NOW,
      updatedAt: NOW,
    },
  ];
  const claims: MockCommunityVoucherClaim[] = [
    {
      id: 'claim-1',
      voucherId: 'voucher-1',
      voucherSlug: 'winter-2026',
      platform: 'discord',
      externalUserId: '555000111222333444',
      username: 'lena.dev',
      codeIssued: 'WINTER2026',
      dmSent: true,
      dmFallback: false,
      createdAt: NOW,
    },
    {
      id: 'claim-2',
      voucherId: 'voucher-2',
      voucherSlug: 'starter-pool',
      platform: 'discord',
      externalUserId: '555000111222333555',
      username: 'max_ops',
      codeIssued: 'START-DEMO-000',
      dmSent: false,
      dmFallback: true,
      createdAt: NOW,
    },
  ];
  const faqs: MockCommunityFAQ[] = [
    {
      id: 'faq-1',
      slug: 'tarife-gameserver',
      topic: 'Tarife',
      question: 'Welche Gameserver-Tarife bietet Zenit-Hosting?',
      answer:
        'Unsere Gameserver starten mit NVMe-Speicher, DDoS-Schutz und automatischen Backups. Du kannst jederzeit flexibel hoch- oder herunterskalieren.',
      keywords: ['tarif', 'preis', 'gameserver', 'minecraft'],
      actionLabel: 'Tarife ansehen',
      actionUrl: 'https://zenit-hosting.de/gameserver',
      priority: 100,
      active: true,
      hitCount: 42,
      createdAt: NOW,
      updatedAt: NOW,
    },
    {
      id: 'faq-2',
      slug: 'support-zeiten',
      topic: 'Support',
      question: 'Wie schnell antwortet der Support?',
      answer:
        'Unser Team antwortet in der Regel innerhalb von 24 Stunden. Über /zenitcast support erstellst du direkt ein Ticket im Kanal.',
      keywords: ['support', 'hilfe', 'ticket', 'kontakt'],
      actionLabel: 'Zum Support',
      actionUrl: 'https://zenit-hosting.de/support',
      priority: 80,
      active: true,
      hitCount: 27,
      createdAt: NOW,
      updatedAt: NOW,
    },
  ];
  const activity: MockCommunityInteractionLog[] = [
    {
      id: 'act-1',
      platform: 'discord',
      kind: 'voucher',
      action: 'claim',
      externalUserId: '555000111222333444',
      username: 'lena.dev',
      channelId: '800100200300400002',
      refId: 'winter-2026',
      outcome: 'dm_sent',
      detail: 'Gutschein per DM zugestellt',
      latencyMs: 145,
      createdAt: NOW,
    },
    {
      id: 'act-2',
      platform: 'discord',
      kind: 'faq',
      action: 'hilfe',
      externalUserId: '555000111222333555',
      username: 'max_ops',
      channelId: '800100200300400002',
      refId: 'tarife-gameserver',
      outcome: 'ok',
      detail: 'FAQ-Treffer angezeigt (Thema: Tarife)',
      latencyMs: 42,
      createdAt: NOW,
    },
    {
      id: 'act-3',
      platform: 'discord',
      kind: 'voucher',
      action: 'claim',
      externalUserId: '555000111222333555',
      username: 'max_ops',
      channelId: '800100200300400002',
      refId: 'starter-pool',
      outcome: 'fallback',
      detail: 'DMs deaktiviert – ephemeral angezeigt',
      latencyMs: 210,
      createdAt: NOW,
    },
  ];
  const config: MockCommunityConfig = {
    enabled: true,
    welcomeDmTemplate:
      'Hey {{user}}, willkommen bei {{title}}! Schön, dass du da bist. Alle Infos und Links findest du hier: {{url}}\n\n{{footer}}',
    discord: {
      enabled: true,
      autoReactionsDefault: ['🔥', '🚀', '❤️'],
      autoThreadDefault: false,
      showHelpButtonDefault: true,
      showFeedbackButtonDefault: true,
      defaultVoucherSlug: 'winter-2026',
      helpIntro:
        'Hey! Hast du eine Frage zu unseren Gameservern, VServern oder Webhosting? Schreib uns einfach kurz dein Anliegen.',
      tariffsIntro:
        'Hier findest du die wichtigsten Infos zu unseren aktuellen Tarifen und Paketen bei Zenit-Hosting.',
      publicCommandsEnabled: true,
      perUserCooldownSeconds: 15,
      dmFallbackEphemeral: true,
      footerText: 'ZenitCast Community · Zenit-Hosting',
    },
    instagram: {
      enabled: false,
      autoReplyEnabled: false,
      commentKeywords: ['rabatt', 'code', 'gutschein', 'preis', 'hilfe', 'support', 'tarif'],
      dmIntro:
        'Hey {{user}}, danke für deinen Kommentar! Hier kommen die gewünschten Infos zu {{title}}.',
      optInNotice:
        'Automatische Instagram-Antworten sind ein Opt-in und müssen vor dem Aktivieren ausdrücklich freigegeben werden.',
    },
    dmTemplates: {
      voucher:
        'Hey {{user}}, hier ist dein Gutschein für {{title}}: {{discount}} mit dem Code `{{code}}`.\nHier einlösen: {{url}}\n\n{{footer}}',
      faq: 'Hey {{user}}, hier sind die wichtigsten Infos zu {{title}}.\nMehr Details findest du unter: {{url}}\n\n{{footer}}',
      welcome:
        'Hey {{user}}, willkommen bei {{title}}! Schön, dass du Teil der Community bist. Starte direkt hier: {{url}}\n\n{{footer}}',
      supportConfirm:
        'Hey {{user}}, wir haben deine Anfrage zu {{title}} erhalten und melden uns so schnell wie möglich bei dir. Status & Infos: {{url}}\n\n{{footer}}',
    },
    support: {
      escalationChannelId: '800100200300400099',
      ticketPrefix: 'ZC',
      responseSla: 'in der Regel innerhalb von 24 Stunden',
      supportUrl: 'https://zenit-hosting.de/support',
      includeLiveContext: true,
      includeBrandProducts: true,
    },
    backend: {
      enabled: true,
      baseUrl: '',
      syncIntervalMinutes: 15,
      syncUtmCampaigns: true,
      allowLocalVouchers: true,
      timeoutSeconds: 10,
      allowPrivate: false,
    },
  };
  return {
    communityConfigVersion: 1,
    communityConfig: config,
    communityVouchers: vouchers,
    communityVoucherClaims: claims,
    communityFaqs: faqs,
    communityActivity: activity,
  };
}

function initialDiscordMock(
  configured: boolean,
): Pick<
  MockState,
  'discordBot' | 'discordBotSecrets' | 'discordGuilds' | 'discordChannelsByGuild'
> {
  const discordGuilds: MockDiscordGuild[] = [
    {
      id: '900100200300400501',
      name: 'Zenit Hosting Community',
      owner: true,
      permissions: '8',
    },
    {
      id: '900100200300400502',
      name: 'ZenitCast Redaktion',
      owner: false,
      permissions: '309237771328',
    },
  ];
  const baseChannels: MockDiscordChannel[] = [
    {
      id: '800100200300400001',
      name: 'allgemein',
      type: 'text',
      parentName: 'Community',
      topic: 'Allgemeine Diskussionen und Updates',
      canSend: true,
      canEmbed: true,
      canAttachFiles: true,
      canCreateThreads: true,
      canCrosspost: false,
      missingPermissions: [],
    },
    {
      id: '800100200300400002',
      name: 'ankuendigungen',
      type: 'announcement',
      parentName: 'News',
      topic: 'Offizielle Release-Ankündigungen',
      canSend: true,
      canEmbed: true,
      canAttachFiles: true,
      canCreateThreads: true,
      canCrosspost: false,
      missingPermissions: ['Manage Messages'],
    },
    {
      id: '800100200300400003',
      name: 'produkt-updates',
      type: 'forum',
      parentName: 'Community',
      topic: 'Forum für neue Features und Changelogs',
      canSend: true,
      canEmbed: true,
      canAttachFiles: true,
      canCreateThreads: true,
      canCrosspost: false,
      missingPermissions: [],
      availableTags: [
        { id: 'tag-release', name: 'Release', emoji: '🚀' },
        { id: 'tag-tipp', name: 'Tipp', emoji: '💡' },
      ],
    },
    {
      id: '800100200300400004',
      name: 'archiv-gesperrt',
      type: 'text',
      parentName: 'Archiv',
      topic: 'Nur lesen',
      canSend: false,
      canEmbed: false,
      canAttachFiles: false,
      canCreateThreads: false,
      canCrosspost: false,
      missingPermissions: ['Send Messages', 'Embed Links', 'Attach Files'],
    },
  ];
  const appId = '123456789012345678';
  return {
    discordBot: configured
      ? {
          configured: true,
          applicationId: appId,
          botUser: DISCORD_BOT_USER,
          interactionsConfigured: true,
          inviteUrl: buildDiscordInviteUrl(appId),
          reviewGuildId: discordGuilds[0].id,
          reviewChannelId: baseChannels[0].id,
          allowedDiscordRoleIds: ['700100200300400001'],
          allowedDiscordUserIds: [],
          defaultEmbedColor: '#5865F2',
          allowEveryoneMentions: false,
          guildCount: discordGuilds.length,
        }
      : {
          configured: false,
          applicationId: '',
          interactionsConfigured: false,
          allowedDiscordRoleIds: [],
          allowedDiscordUserIds: [],
          allowEveryoneMentions: false,
          guildCount: 0,
        },
    discordBotSecrets: configured
      ? { botToken: 'mock-discord-bot-token', publicKey: 'a'.repeat(64) }
      : { botToken: '', publicKey: '' },
    discordGuilds,
    discordChannelsByGuild: {
      [discordGuilds[0].id]: baseChannels,
      [discordGuilds[1].id]: baseChannels.map((ch, idx) => ({
        ...ch,
        id: `81010020030040000${idx + 1}`,
      })),
    },
  };
}

function discordBotStatusView(state: MockState): Record<string, unknown> {
  const s = state.discordBot;
  if (!s.configured) {
    return {
      configured: false,
      interactionsConfigured: false,
    };
  }
  return {
    configured: true,
    botUser: s.botUser,
    applicationId: s.applicationId,
    interactionsConfigured: s.interactionsConfigured,
    inviteUrl: s.inviteUrl,
    reviewGuildId: s.reviewGuildId || undefined,
    reviewChannelId: s.reviewChannelId || undefined,
    allowedDiscordRoleIds: s.allowedDiscordRoleIds,
    allowedDiscordUserIds: s.allowedDiscordUserIds,
    defaultEmbedColor: s.defaultEmbedColor || undefined,
    allowEveryoneMentions: s.allowEveryoneMentions,
    guildCount: s.guildCount,
    commandsSyncedAt: s.commandsSyncedAt || undefined,
    lastError: s.lastError || undefined,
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
  return !e.validUntil || Date.parse(e.validUntil) > Date.parse(NOW);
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

const ALLOWED_SCHEDULE_FIELDS = new Set([
  'plannedAt',
  'useNextSlot',
  'immediate',
  'rrule',
  'until',
  'maxCount',
]);

const MAX_BULK_IDS = 50;

function parseBulkIds(
  route: Route,
  rawBody: unknown,
): { ok: true; ids: string[] } | { ok: false; response: Promise<void> } {
  if (rawBody === null || typeof rawBody !== 'object' || Array.isArray(rawBody)) {
    return {
      ok: false,
      response: error(route, 400, 'bad_request', 'Die Anfrage enthält kein gültiges JSON.'),
    };
  }
  const obj = rawBody as Record<string, unknown>;
  for (const field of Object.keys(obj)) {
    if (field !== 'ids') {
      return {
        ok: false,
        response: error(route, 400, 'bad_request', 'Die Anfrage enthält kein gültiges JSON.'),
      };
    }
  }
  const rawIds = obj['ids'];
  if (!Array.isArray(rawIds)) {
    return {
      ok: false,
      response: error(route, 400, 'bad_request', 'Die Anfrage enthält kein gültiges JSON.'),
    };
  }
  if (rawIds.length < 1 || rawIds.length > MAX_BULK_IDS) {
    return {
      ok: false,
      response: error(route, 422, 'invalid', 'Prüfe deine Eingaben.', [
        { path: 'ids', message: `Gib 1 bis ${MAX_BULK_IDS} IDs an.` },
      ]),
    };
  }
  const seen = new Set<string>();
  const ids: string[] = [];
  for (const item of rawIds) {
    if (typeof item !== 'string' || !item.trim()) {
      return {
        ok: false,
        response: error(route, 422, 'invalid', 'Prüfe deine Eingaben.', [
          { path: 'ids', message: 'Alle IDs müssen nicht-leere Zeichenketten sein.' },
        ]),
      };
    }
    const id = item.trim();
    if (!seen.has(id)) {
      seen.add(id);
      ids.push(id);
    }
  }
  return { ok: true, ids };
}

function hasSelectedReadyAsset(state: MockState, draftId: string, excludeId?: string): boolean {
  return state.media.some(
    (a) => a.draftId === draftId && a.id !== excludeId && a.selected && a.status === 'ready',
  );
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
  let insightsLastSyncedAt = '2026-12-07T08:45:00Z';
  const seq = {
    account: state.accounts.length,
    source: state.sources.length,
    event: state.events.length,
    schedule: state.schedule.length,
    media: state.media.length,
    run: state.autopilotRuns.length,
    voucher: state.communityVouchers.length,
    faq: state.communityFaqs.length,
    claim: state.communityVoucherClaims.length,
    activity: state.communityActivity.length,
  };
  const nextId = (kind: keyof typeof seq, prefix: string): string => {
    seq[kind] += 1;
    return `${prefix}-${seq[kind]}`;
  };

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
        ...(state.metaEnabled
          ? [
              {
                id: 'meta',
                displayName: 'Meta',
                capabilities: { maxLength: 2200 },
                auth: 'oauth',
              },
            ]
          : []),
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
        id: nextId('account', 'acc'),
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
        id: nextId('account', 'acc'),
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
      const removed = state.accounts.find((a) => a.id === m![1]);
      state.accounts = state.accounts.filter((a) => a.id !== m![1]);
      if (removed?.platform === 'meta' && removed.settings['target'] === 'instagram') {
        const pageId = removed.settings['pageId'];
        const discoverPage = state.metaDiscoverPages.find((p) => p.pageId === pageId);
        if (discoverPage) {
          discoverPage.initiallyConnectedInstagram = false;
        }
      }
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
            typeof b['clientSecret'] === 'string' && b['clientSecret'] !== ''
              ? b['clientSecret']
              : cur.clientSecret,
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
    // Placed before /sources/:id catch-all routes.
    if (key === 'POST /sources/poll-all') {
      if (state.user.role !== 'EDITOR' && state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Redaktion und Admins dürfen Quellen abrufen.');
      }
      const enabledSources = state.sources.filter((s) => s.enabled);
      const results: MockPollAllSourceItem[] = [];
      let failed = 0;
      let newItems = 0;
      for (const src of enabledSources) {
        if (src.lastError) {
          failed += 1;
          results.push({
            sourceId: src.id,
            name: src.name,
            newItems: 0,
            error: src.lastError,
          });
          continue;
        }
        src.lastPolledAt = NOW;
        if (src.type === 'context') {
          state.sourceContexts[src.id] = { entries: CONTEXT_ENTRIES, updatedAt: NOW };
        }
        const count = 3;
        newItems += count;
        results.push({
          sourceId: src.id,
          name: src.name,
          newItems: count,
        });
      }
      return json(route, {
        polled: enabledSources.length,
        failed,
        newItems,
        results,
      });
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
      const existing = method === 'PATCH' ? state.sources.find((x) => x.id === m![1]) : undefined;
      if (method === 'PATCH' && !existing) {
        return error(route, 404, 'not_found', 'Quelle nicht gefunden.');
      }
      if (method === 'PATCH' && 'type' in b) {
        return error(route, 422, 'invalid', 'Der Typ lässt sich nicht ändern.');
      }
      const config = ('config' in b ? (b['config'] ?? {}) : (existing?.config ?? {})) as Record<
        string,
        unknown
      >;
      const type = method === 'POST' ? String(b['type']) : existing!.type;
      if (type === 'status' && typeof config['url'] !== 'string') {
        return error(route, 422, 'invalid', 'Die Konfiguration ist ungültig: url fehlt.');
      }
      const id = method === 'POST' ? nextId('source', 'src') : m![1];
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
        name: 'name' in b ? String(b['name']) : (existing?.name ?? ''),
        config,
        enabled: 'enabled' in b ? b['enabled'] !== false : (existing?.enabled ?? true),
        pollInterval:
          'pollInterval' in b ? Number(b['pollInterval'] ?? 0) : (existing?.pollInterval ?? 0),
        autoGenerateIdeas:
          'autoGenerateIdeas' in b
            ? b['autoGenerateIdeas'] !== false
            : (existing?.autoGenerateIdeas ?? true),
        autoApprove:
          'autoApprove' in b ? b['autoApprove'] === true : (existing?.autoApprove ?? false),
        ...(existing?.defaultCampaignId !== undefined
          ? { defaultCampaignId: existing.defaultCampaignId }
          : {}),
        targetPlatforms: ('targetPlatforms' in b
          ? (b['targetPlatforms'] ?? [])
          : (existing?.targetPlatforms ?? [])) as string[],
        ...(existing?.lastPolledAt !== undefined ? { lastPolledAt: existing.lastPolledAt } : {}),
        ...(existing?.lastError !== undefined ? { lastError: existing.lastError } : {}),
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
    // Placed before /drafts/:id catch-all route.
    if (key === 'POST /drafts/bulk-approve') {
      if (state.user.role !== 'REVIEWER' && state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Freigabe und Admins dürfen Entwürfe freigeben.');
      }
      const parsed = parseBulkIds(route, body);
      if (!parsed.ok) {
        return parsed.response;
      }
      const approved: string[] = [];
      const failed: MockBulkFailure[] = [];
      for (const id of parsed.ids) {
        const draft = state.drafts.find((d) => d.id === id);
        if (!draft) {
          failed.push({ id, code: 'not_found', message: 'Entwurf nicht gefunden.' });
          continue;
        }
        if (draft.status !== 'IN_REVIEW') {
          failed.push({
            id,
            code: 'invalid_transition',
            message: 'Dieser Schritt ist im aktuellen Status nicht möglich.',
          });
          continue;
        }
        const fromStatus = draft.status;
        draft.version += 1;
        draft.status = 'APPROVED';
        draft.approvedVersion = draft.version;
        draft.updatedAt = NOW;
        draft.updatedBy = state.user.username;
        state.events.push({
          id: nextId('event', 'ev'),
          draftId: draft.id,
          actor: state.user.username,
          action: 'approve',
          fromStatus,
          toStatus: 'APPROVED',
          comment: '',
          draftVersion: draft.version,
          createdAt: NOW,
        });
        approved.push(draft.id);
      }
      return json(route, { approved, failed });
    }
    if ((m = path.match(/^\/drafts\/([^/]+)(?:\/([\w-]+))?$/)) && m[2] !== 'media') {
      const draft = state.drafts.find((d) => d.id === m![1]);
      if (!draft) {
        return error(route, 404, 'not_found', 'Entwurf nicht gefunden.');
      }
      const action = m[2];
      const event = (actionName: string, to: string, comment = '') => {
        if (actionName === 'approve' || actionName === 'reject' || actionName === 'unschedule') {
          draft.version += 1;
          draft.updatedAt = NOW;
          draft.updatedBy = state.user!.username;
        }
        state.events.push({
          id: nextId('event', 'ev'),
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
        const rawPublishedUrl =
          draft.id in state.publishedUrls
            ? state.publishedUrls[draft.id]
            : draft.status === 'PUBLISHED'
              ? `https://example.org/posts/${encodeURIComponent(draft.id)}`
              : undefined;
        const publishedUrl = rawPublishedUrl?.trim() || undefined;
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
          ...(publishedUrl ? { publishedUrl } : {}),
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
      if (method === 'POST' && action === 'ai-comment') {
        const comment = typeof b['comment'] === 'string' ? b['comment'].trim() : '';
        const target = typeof b['target'] === 'string' ? b['target'] : 'image';
        if (!comment) {
          return error(route, 422, 'invalid', 'Gib einen KI-Kommentar ein.');
        }
        const label =
          target === 'video'
            ? 'Reel'
            : target === 'text'
              ? 'Text'
              : target === 'both'
                ? 'Text & Bild'
                : 'Bild';
        const now = new Date().toISOString();
        const ev: ReviewEvent = {
          id: `ev-ai-${Date.now()}`,
          draftId: draft.id,
          actor: state.user?.username || 'editor',
          action: 'ai_comment',
          fromStatus: draft.status,
          toStatus: draft.status,
          comment: `[${label}] ${comment}`,
          draftVersion: draft.version,
          createdAt: now,
        };
        state.events.push(ev);
        let asset: MockState['media'][number] | undefined;
        if (target === 'image' || target === 'video' || target === 'both') {
          asset = {
            id: `asset-ai-${Date.now()}`,
            draftId: draft.id,
            kind: target === 'video' ? 'video' : 'image',
            status: 'queued',
            source: 'ai',
            provider: typeof b['provider'] === 'string' ? b['provider'] : 'social-card',
            prompt: comment,
            altText: comment.slice(0, 120),
            mimeType: target === 'video' ? 'video/mp4' : 'image/png',
            sizeBytes: 0,
            selected: false,
            sortOrder: state.media.length,
            jobId: `job-ai-${Date.now()}`,
            createdAt: now,
            updatedAt: now,
          };
          state.media.push(asset);
        }
        return json(
          route,
          {
            target,
            comment,
            promptUsed: comment,
            ...(asset ? { asset } : {}),
            ...(target === 'text' || target === 'both'
              ? { textJobId: `job-ai-${Date.now()}` }
              : {}),
            event: ev,
          },
          202,
        );
      }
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
        if (b['options'] && typeof b['options'] === 'object' && !Array.isArray(b['options'])) {
          draft.options = structuredClone(b['options'] as Record<string, unknown>);
        } else if (b['options'] === null) {
          delete draft.options;
        }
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
          if (e.draftId === draft.id && (e.status === 'PLANNED' || e.status === 'DUE')) {
            e.status = 'CANCELLED';
          }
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
        if (
          body !== undefined &&
          (body === null || typeof body !== 'object' || Array.isArray(body))
        ) {
          return error(route, 400, 'bad_request', 'Die Anfrage enthält kein gültiges JSON.');
        }
        for (const field of Object.keys(b)) {
          if (!ALLOWED_SCHEDULE_FIELDS.has(field)) {
            return error(route, 400, 'bad_request', 'Die Anfrage enthält kein gültiges JSON.');
          }
        }
        if ('useNextSlot' in b && typeof b['useNextSlot'] !== 'boolean') {
          return error(route, 400, 'bad_request', 'Die Anfrage enthält kein gültiges JSON.');
        }
        if ('immediate' in b && typeof b['immediate'] !== 'boolean') {
          return error(route, 400, 'bad_request', 'Die Anfrage enthält kein gültiges JSON.');
        }
        if ('rrule' in b && typeof b['rrule'] !== 'string') {
          return error(route, 400, 'bad_request', 'Die Anfrage enthält kein gültiges JSON.');
        }
        if ('plannedAt' in b && b['plannedAt'] !== null && typeof b['plannedAt'] !== 'string') {
          return error(route, 400, 'bad_request', 'Die Anfrage enthält kein gültiges JSON.');
        }
        if ('until' in b && b['until'] !== null && typeof b['until'] !== 'string') {
          return error(route, 400, 'bad_request', 'Die Anfrage enthält kein gültiges JSON.');
        }
        if ('maxCount' in b && b['maxCount'] !== null) {
          if (typeof b['maxCount'] !== 'number' || !Number.isInteger(b['maxCount'])) {
            return error(route, 400, 'bad_request', 'Die Anfrage enthält kein gültiges JSON.');
          }
          if (b['maxCount'] < 1) {
            return error(route, 422, 'invalid', 'Prüfe deine Eingaben.', [
              { path: 'maxCount', message: 'Die Anzahl muss mindestens 1 sein.' },
            ]);
          }
        }
        const immediate = b['immediate'] === true;
        const rrule = typeof b['rrule'] === 'string' ? b['rrule'].trim() : '';
        if (immediate && rrule !== '') {
          return error(
            route,
            422,
            'invalid',
            'Sofortveröffentlichung kann nicht mit einer Wiederholungsregel kombiniert werden.',
          );
        }
        if (draft.status !== 'APPROVED' && draft.status !== 'SCHEDULED') {
          return error(route, 409, 'not_approved', 'Die aktuelle Version ist nicht freigegeben.');
        }
        let plannedAt: string;
        let status: 'PLANNED' | 'DUE';
        if (immediate) {
          plannedAt = NOW;
          status = 'DUE';
        } else if (b['useNextSlot'] || b['plannedAt'] === undefined || b['plannedAt'] === null) {
          plannedAt = NEXT_SLOT;
          status = 'PLANNED';
        } else {
          const rawPlannedAt = String(b['plannedAt']);
          if (Number.isNaN(Date.parse(rawPlannedAt))) {
            return error(route, 400, 'bad_request', 'Die Anfrage enthält kein gültiges JSON.');
          }
          plannedAt = rawPlannedAt;
          status = 'PLANNED';
        }
        const entry = {
          id: nextId('schedule', 'sched'),
          draftId: draft.id,
          plannedAt,
          status,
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
    // Ideas (bulk-discard placed before any /ideas/:id catch-all routes).
    if (key === 'GET /ideas') {
      const status = url.searchParams.get('status');
      const limitParam = url.searchParams.get('limit');
      const limit = limitParam !== null ? Number(limitParam) : undefined;
      const matching = state.ideas.filter((idea) => !status || idea.status === status);
      return json(
        route,
        limit !== undefined && Number.isFinite(limit) && limit >= 0
          ? matching.slice(0, limit)
          : matching,
      );
    }
    if (key === 'POST /ideas/bulk-discard') {
      if (state.user.role !== 'EDITOR' && state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Redaktion und Admins dürfen Ideen verwerfen.');
      }
      const parsed = parseBulkIds(route, body);
      if (!parsed.ok) {
        return parsed.response;
      }
      const discarded: string[] = [];
      const failed: MockBulkFailure[] = [];
      for (const id of parsed.ids) {
        const idea = state.ideas.find((i) => i.id === id);
        if (!idea) {
          failed.push({ id, code: 'not_found', message: 'Idee nicht gefunden.' });
          continue;
        }
        if (idea.status !== 'NEW') {
          failed.push({
            id,
            code: 'invalid_transition',
            message: 'Dieser Schritt ist im aktuellen Status nicht möglich.',
          });
          continue;
        }
        idea.status = 'DISCARDED';
        discarded.push(idea.id);
      }
      return json(route, { discarded, failed });
    }
    // Pages that only need a list to render (empty states).
    if (['GET /schedule', 'GET /slots', 'GET /campaigns'].includes(key)) {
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
      const id = nextId('media', 'media');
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
        selected: !hasSelectedReadyAsset(state, draftId),
        sortOrder: state.media.length,
        jobId: `job-${id}`,
        createdAt: NOW,
        updatedAt: NOW,
      };
      state.media.push(asset);
      return json(route, { asset, jobId: asset.jobId }, 202);
    }
    if ((m = path.match(/^\/drafts\/([^/]+)\/media\/google-flow$/)) && method === 'POST') {
      const draftId = m[1];
      const imagePrompt = String(b['imagePrompt'] ?? '').trim();
      const videoPrompt = String(b['videoPrompt'] ?? '').trim();
      if (!imagePrompt || !videoPrompt) {
        return error(route, 422, 'invalid', 'Bild-Prompt und Video-Prompt sind erforderlich.');
      }
      const keyframeProvider = b['keyframeProvider'] ? String(b['keyframeProvider']) : 'gemini';
      const videoProvider = b['videoProvider'] ? String(b['videoProvider']) : 'gemini';
      const reelMode = Boolean(b['reelMode']);
      const aspectRatio = b['aspectRatio'] ? String(b['aspectRatio']) : reelMode ? '9:16' : '16:9';
      const width = aspectRatio === '9:16' ? 720 : 1280;
      const height = aspectRatio === '9:16' ? 1280 : 720;
      const defaultImageModel =
        keyframeProvider === 'antigravity'
          ? 'auto'
          : keyframeProvider === 'openai'
            ? 'gpt-image-2.6-sunburst'
            : keyframeProvider === 'openart'
              ? 'flux-3-pro'
              : 'gemini-nano-banana-3';
      const defaultVideoModel =
        videoProvider === 'openart' ? 'kling-4.5-preview' : 'veo-3.1-generate-preview';
      const visualPreset = b['visualPreset'] ? String(b['visualPreset']) : undefined;
      const kfId = nextId('media', 'media');
      const vidId = nextId('media', 'media');
      const jobId = `job-flow-${seq.media}`;
      const keyframeAsset = {
        id: kfId,
        draftId,
        kind: 'image' as const,
        status: 'ready' as const,
        source: 'ai' as const,
        provider: keyframeProvider,
        model: b['imageModel'] ? String(b['imageModel']) : defaultImageModel,
        prompt: imagePrompt,
        negativePrompt: b['negativePrompt'] ? String(b['negativePrompt']) : undefined,
        altText: b['altText'] ? String(b['altText']) : 'Google Flow Keyframe',
        aspectRatio,
        sourceAssetId: b['referenceAssetId'] ? String(b['referenceAssetId']) : undefined,
        mimeType: 'image/png',
        sizeBytes: 4096,
        width,
        height,
        selected: false,
        sortOrder: state.media.length,
        jobId,
        ...(visualPreset ? { stage: `ready:${visualPreset}` } : {}),
        createdAt: NOW,
        updatedAt: NOW,
      };
      const videoAsset = {
        id: vidId,
        draftId,
        kind: 'video' as const,
        status: 'ready' as const,
        source: 'ai' as const,
        provider: videoProvider,
        model: b['videoModel'] ? String(b['videoModel']) : defaultVideoModel,
        prompt: videoPrompt,
        negativePrompt: b['negativePrompt'] ? String(b['negativePrompt']) : undefined,
        altText: b['altText'] ? String(b['altText']) : 'Google Flow Video',
        aspectRatio,
        sourceAssetId: kfId,
        mimeType: 'video/mp4',
        sizeBytes: 8192,
        width,
        height,
        durationMs: typeof b['durationSeconds'] === 'number' ? b['durationSeconds'] * 1000 : 5000,
        selected: true,
        sortOrder: state.media.length + 1,
        jobId,
        ...(visualPreset ? { stage: `ready:${visualPreset}` } : {}),
        createdAt: NOW,
        updatedAt: NOW,
      };
      state.media.push(keyframeAsset, videoAsset);
      return json(route, { keyframeAsset, videoAsset, jobId }, 202);
    }
    if ((m = path.match(/^\/drafts\/([^/]+)\/media\/upload$/)) && method === 'POST') {
      const draftId = m[1];
      const id = nextId('media', 'media');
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
        selected: !hasSelectedReadyAsset(state, draftId),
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
      if (id === 'antigravity') {
        return error(
          route,
          400,
          'invalid_provider',
          'Antigravity verwendet die lokale agy CLI und benötigt keinen API-Schlüssel.',
        );
      }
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
    if ((m = path.match(/^\/media\/providers\/([^/]+)\/test$/)) && method === 'POST') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen Provider testen.');
      }
      const id = m[1];
      if (id === 'antigravity') {
        return json(route, {
          provider: 'antigravity',
          ok: true,
          authMode: 'cli',
          latencyMs: 120,
          message: 'Antigravity CLI (agy) bereit',
          models: [
            'auto',
            'gemini-4-hydrogen-medium',
            'gemini-4-carbon-medium',
            'gemini-4-neon-medium',
            'gemini-helium-medium',
          ],
        });
      }
      const provider = state.mediaProviders.find((p) => p.id === id);
      if (!provider) {
        return error(route, 404, 'not_found', 'Provider nicht gefunden.');
      }
      const authMode =
        provider.id === 'gemini' && state.googleOAuthStatus.connected
          ? state.googleOAuthStatus.authMode
          : provider.configured
            ? 'api-key'
            : 'none';
      const models = Array.isArray(provider.models)
        ? provider.models
        : Object.values(provider.models).flat();
      return json(route, {
        provider: provider.id,
        ok: true,
        authMode,
        latencyMs: 84,
        message: `${provider.displayName} erreichbar (${models.length} Modelle)`,
        models,
      });
    }
    if ((m = path.match(/^\/media\/providers\/([^/]+)\/account$/)) && method === 'GET') {
      const provider = state.mediaProviders.find((p) => p.id === m![1]);
      if (!provider) {
        return error(route, 404, 'not_found', 'Provider nicht gefunden.');
      }
      if (m[1] !== 'elevenlabs') {
        return error(
          route,
          422,
          'not_supported',
          'Dieser Anbieter liefert keine Kontostatus-Details.',
        );
      }
      if (!provider.configured) {
        return json(route, { provider: 'elevenlabs', connected: false });
      }
      return json(route, {
        provider: 'elevenlabs',
        connected: true,
        tier: 'creator',
        status: 'active',
        characterCount: 1600,
        characterLimit: 100000,
        remainingChars: 98400,
        nextResetAt: '2027-01-31T00:00:00Z',
        voiceLimit: 30,
      });
    }
    if ((m = path.match(/^\/media\/providers\/([^/]+)\/voices$/)) && method === 'GET') {
      if (m[1] === 'piper') {
        return json(route, {
          voices: state.piperStatus.voices.map((v) => ({
            id: v.id,
            name: v.name,
            language: v.language,
          })),
        });
      }
      if (m[1] === 'elevenlabs') {
        return json(route, {
          voices: [
            {
              id: 'eleven-lukas',
              name: 'Lukas — Studio (DE)',
              language: 'de',
              previewUrl: 'https://example.com/eleven-lukas.mp3',
            },
            {
              id: 'eleven-anna',
              name: 'Anna — Editorial (DE)',
              language: 'de',
              previewUrl: 'https://example.com/eleven-anna.mp3',
            },
          ],
        });
      }
      return json(route, {
        voices: [
          { id: 'alloy', name: 'Alloy', language: 'de-DE' },
          { id: 'nova', name: 'Nova', language: 'de-DE' },
        ],
      });
    }
    // Studio: Setup Guide, Brand Style Import & Optimal Settings (6 endpoints)
    if (key === 'GET /media/logs/stream') {
      return route.fulfill({
        status: 200,
        contentType: 'text/event-stream',
        headers: {
          'Cache-Control': 'no-cache',
          Connection: 'keep-alive',
        },
        body: ': ok\n\n',
      });
    }
    if (key === 'GET /media/logs') {
      const limit = Math.max(1, Math.min(100, Number(url.searchParams.get('limit') ?? 30)));
      const statusFilter = url.searchParams.get('status') || '';
      const kindFilter = url.searchParams.get('kind') || '';
      const draftIdFilter = url.searchParams.get('draftId') || '';
      const items = state.media
        .filter((a) => !statusFilter || a.status === statusFilter)
        .filter((a) => !kindFilter || a.kind === kindFilter)
        .filter((a) => !draftIdFilter || a.draftId === draftIdFilter)
        .slice(0, limit)
        .map((a) => {
          const progressPct =
            a.progressPct ??
            (a.status === 'ready'
              ? 100
              : a.status === 'generating'
                ? 55
                : a.status === 'queued'
                  ? 5
                  : 0);
          const stage =
            a.stage ??
            (a.status === 'failed'
              ? 'failed'
              : a.status === 'ready'
                ? 'ready'
                : a.status === 'queued'
                  ? 'queued'
                  : 'generating');
          return {
            assetId: a.id,
            draftId: a.draftId,
            kind: a.kind,
            status: a.status,
            source: a.source,
            stage,
            progressPct,
            provider: a.provider,
            model: a.model,
            error: a.error,
            durationMs: a.status === 'ready' ? 4200 : undefined,
            createdAt: a.createdAt,
            updatedAt: a.updatedAt,
            events: [
              {
                timestamp: a.createdAt,
                stage: 'queued',
                level: 'info',
                progressPct: 5,
                message: 'Auftrag in Warteschlange eingereiht',
              },
              {
                timestamp: a.updatedAt,
                stage,
                level: a.status === 'failed' ? 'error' : 'info',
                progressPct,
                message:
                  a.status === 'failed'
                    ? `Fehlgeschlagen: ${a.error ?? 'Unbekannter Fehler'}`
                    : a.status === 'ready'
                      ? 'Fertiggestellt in 4.2 s'
                      : a.status === 'queued'
                        ? 'Wartet auf freien Worker …'
                        : 'Anfrage an Anbieter gesendet – warte auf Antwort …',
                durationMs: a.status === 'ready' ? 4200 : undefined,
              },
            ],
          };
        });
      return json(route, { items });
    }
    if (key === 'GET /media/setup-guide') {
      const hasInstagram = state.brandStyle.accounts.some(
        (a) => a.platform === 'meta' && a.target === 'instagram' && a.status === 'connected',
      );
      const hasStyle = Boolean(state.brandStyle.profile || state.brandStyle.brandVisualStyle);
      const hasGoogle = state.googleOAuthStatus.connected;
      const hasS3 = state.storageStatus.configured && state.storageStatus.backend !== 'local';
      const autopilotReady = state.autopilotStatus.enabled;
      const autonomousReady = hasS3 && autopilotReady;
      const steps = [
        {
          id: 'account',
          title: 'Instagram / Social-Konto verbinden',
          status: hasInstagram ? 'ready' : 'action_needed',
          summary: hasInstagram
            ? 'Instagram-Business-Konto @zenit.hosting ist verbunden.'
            : 'Verbinde ein Instagram-Business- oder Bluesky-Konto für Stil-Import und Veröffentlichung.',
          route: '/accounts',
          optimalDefault: 'Instagram Professional + Bluesky',
        },
        {
          id: 'style',
          title: 'Markenstil importieren',
          status: hasStyle ? 'ready' : 'action_needed',
          summary: hasStyle
            ? 'Importiertes Farb- und Textprofil ist für KI-Prompts aktiv.'
            : 'Analysiere deine letzten Posts und übernimm Farben, Tonalität und Hashtags.',
          optimalDefault: 'Instagram-Analyse (12 Beiträge)',
        },
        {
          id: 'google',
          title: 'Google Flow (Bild- & Video-KI) verbinden',
          status: hasGoogle ? 'ready' : 'action_needed',
          summary: hasGoogle
            ? 'Google-Konto ist über OAuth 2.0 verbunden (Nano Banana & Veo aktiv).'
            : 'Verbinde ein Google-Konto für Nano Banana (Bilder) und Veo 3.1 (Videos).',
          route: '/media-ai',
          optimalDefault: 'gemini-nano-banana-3 + veo-3.1-generate-preview',
        },
        {
          id: 'autonomous',
          title: 'S3 60-Tage-Speicher & Täglicher Autopilot',
          status: autonomousReady ? 'ready' : 'optional',
          summary: autonomousReady
            ? 'S3-Hybrid-Speicher (60 Tage) und täglicher Autopilot sind einsatzbereit.'
            : 'Optional: S3-Speicher und täglichen Autopilot für autonomen Betrieb aktivieren.',
          route: '/insights',
          optimalDefault: 'Hybrid-Speicher (60 Tage) + Review-First um 09:00',
        },
      ];
      const completedSteps = steps.filter((s) => s.status === 'ready').length;
      const totalSteps = steps.length;
      const readinessPercent = Math.round((completedSteps / totalSteps) * 100);
      return json(route, {
        readinessPercent,
        completedSteps,
        totalSteps,
        autonomousReady,
        steps,
        requirements: [
          {
            id: 'infra-public-url',
            category: 'infrastructure',
            name: 'Öffentliche Basis-URL',
            required: true,
            configured: true,
            source: 'env',
            keyName: 'ZENITCAST_PUBLIC_URL',
            whereToGet:
              'Deine HTTPS-Domain der ZenitCast-Installation (z. B. https://cast.example.com).',
            howBackendUsesIt:
              'Erzeugt OAuth-Redirect-URIs und öffentliche Medienlinks für Instagram/Meta.',
            optimalDefault: 'https://cast.example.com',
          },
          {
            id: 'infra-data-dir',
            category: 'infrastructure',
            name: 'Lokales Datenverzeichnis',
            required: true,
            configured: true,
            source: 'env',
            keyName: 'ZENITCAST_DATA_DIR',
            whereToGet: 'Server-Pfad mit Schreibrechten für den ZenitCast-Dienst.',
            howBackendUsesIt: 'Speichert lokale Medien-Spiegelkopien und temporäre Artefakte.',
            optimalDefault: '/var/lib/zenitcast',
          },
          {
            id: 'meta-oauth',
            category: 'instagram',
            name: 'Meta / Instagram OAuth-App',
            required: true,
            configured: hasInstagram,
            source: 'oauth',
            keyName: 'META_APP_ID / META_APP_SECRET',
            whereToGet: 'Meta for Developers → Eigene App → Facebook Login & Instagram Graph API.',
            howBackendUsesIt:
              'Liest Posts für den Stil-Import und veröffentlicht 4:5-Bilder/Reels.',
            optimalDefault: 'Instagram Professional Konto (4:5)',
            callbackUrl: 'https://cast.example.com/api/oauth/meta/callback',
            scopes: [
              'pages_show_list',
              'pages_read_engagement',
              'pages_manage_posts',
              'read_insights',
              'instagram_basic',
              'instagram_content_publish',
              'instagram_manage_insights',
              'business_management',
            ],
          },
          {
            id: 'google-oauth',
            category: 'google_flow',
            name: 'Google Flow OAuth 2.0 Client (PKCE)',
            required: true,
            configured: state.googleOAuthStatus.connected,
            source: 'oauth',
            keyName: 'media.google.oauth.client',
            whereToGet: 'Google Cloud Console → APIs & Dienste → Anmeldedaten → OAuth-Client-ID.',
            howBackendUsesIt:
              'Authentifiziert ein einzelnes Google-Konto für Nano Banana & Veo 3.1.',
            optimalDefault: 'gemini-nano-banana-3 + veo-3.1-generate-preview',
            callbackUrl: state.googleOAuthStatus.redirectUri,
            scopes: [
              'openid',
              'email',
              'profile',
              'https://www.googleapis.com/auth/cloud-platform',
              'https://www.googleapis.com/auth/generative-language.retriever',
            ],
          },
          {
            id: 's3-credentials',
            category: 's3_storage',
            name: 'S3 Object Storage (60-Tage-Aufbewahrung)',
            required: false,
            configured: hasS3,
            source: 'vault',
            keyName: 'media.storage',
            whereToGet: 'AWS S3, Hetzner Object Storage, Cloudflare R2 oder MinIO.',
            howBackendUsesIt:
              'Archiviert Medien verschlüsselt im Hybrid-/S3-Modus mit automatischer 60-Tage-Bereinigung.',
            optimalDefault: 'hybrid, eu-central-1, retentionDays: 60',
          },
          {
            id: 'providers-openai',
            category: 'providers_mcp',
            name: 'Optionale Anbieter & MCP-Server',
            required: false,
            configured: state.mediaProviders.some((p) => p.configured),
            source: 'vault',
            keyName: 'media.provider.*',
            whereToGet: 'OpenAI-, ElevenLabs- oder eigene MCP-Server-Zugangsdaten.',
            howBackendUsesIt:
              'Ergänzt Fallback-Bild-/Audio-Generierung und spezialisierte MCP-Tools.',
            optimalDefault: 'Optional als Fallback hinter Google Flow',
          },
          {
            id: 'autopilot-config',
            category: 'autopilot',
            name: 'Täglicher Autopilot & 60-Tage-Insights',
            required: false,
            configured: autopilotReady,
            source: 'ui',
            keyName: 'media.autopilot',
            whereToGet: 'Direkt hier im Tab „Optimal-Konfiguration“ einstellbar.',
            howBackendUsesIt:
              'Erzeugt täglich eine Idee samt Entwurf auf Basis der besten 60-Tage-Posts.',
            optimalDefault: '09:00 Uhr, lookbackDays: 60, Review-First',
          },
        ],
      });
    }
    if (key === 'GET /media/style') {
      return json(route, {
        profile: state.brandStyle.profile,
        brandVisualStyle: state.brandStyle.brandVisualStyle,
        accounts: state.brandStyle.accounts,
        visionReady: state.brandStyle.visionReady,
        visionProvider: state.brandStyle.visionProvider,
      });
    }
    if (key === 'POST /media/style/import') {
      if (state.user.role === 'REVIEWER') {
        return error(
          route,
          403,
          'forbidden',
          'Nur Redaktion und Admins dürfen den Markenstil analysieren.',
        );
      }
      const accountId = typeof b['accountId'] === 'string' ? b['accountId'] : undefined;
      const styleNotes = typeof b['styleNotes'] === 'string' ? b['styleNotes'].trim() : '';
      const manualCaptions = Array.isArray(b['manualCaptions'])
        ? b['manualCaptions'].map((c) => String(c).trim()).filter(Boolean)
        : [];
      const useVision = b['useVision'] !== false;
      const account = accountId
        ? state.brandStyle.accounts.find((a) => a.id === accountId)
        : undefined;
      const profile = buildImportedStyleProfile(account, styleNotes, manualCaptions, useVision);
      return json(route, { profile });
    }
    if (key === 'GET /media/style/presets') {
      return json(route, {
        presets: [],
        configVersion: state.mediaConfigVersion,
      });
    }
    if (key === 'POST /media/style/presets') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen Presets speichern.');
      }
      const name = String(b['name'] ?? '').trim();
      const profile = b['profile'] as MockBrandStyleProfile | undefined;
      if (!name || !profile) {
        return error(route, 422, 'invalid', 'Name und Profil sind erforderlich.');
      }
      const nowIso = new Date().toISOString();
      const preset = {
        id: String(b['id'] ?? 'preset-mock'),
        name,
        description: String(b['description'] ?? ''),
        profile,
        createdAt: nowIso,
        updatedAt: nowIso,
      };
      state.mediaConfigVersion += 1;
      return json(route, { preset, presets: [preset], configVersion: state.mediaConfigVersion });
    }
    if (method === 'DELETE' && path.startsWith('/media/style/presets/')) {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen Presets löschen.');
      }
      state.mediaConfigVersion += 1;
      return json(route, { presets: [], configVersion: state.mediaConfigVersion });
    }
    if (key === 'POST /media/style/import-images' || key === 'POST /media/style/import-url') {
      if (state.user.role === 'REVIEWER') {
        return error(route, 403, 'forbidden', 'Keine Berechtigung.');
      }
      const profile = buildImportedStyleProfile(undefined, '', [], false);
      return json(route, { profile, warnings: [] });
    }
    if (key === 'PUT /media/style') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen den Markenstil speichern.');
      }
      const profile = b['profile'] as MockBrandStyleProfile | undefined;
      if (!profile || !Array.isArray(profile.colorPalette)) {
        return error(route, 422, 'invalid', 'Stil-Profil ist unvollständig.');
      }
      state.brandStyle.profile = profile;
      state.mediaConfig.brandStyle = profile;
      const applyToDefaults = b['applyToDefaults'] !== false;
      if (applyToDefaults) {
        state.brandStyle.brandVisualStyle = profile.visualStyle;
        state.mediaConfig.defaults.brandVisualStyle = profile.visualStyle;
        if (profile.preferredAspectRatio) {
          state.mediaConfig.defaults.aspectRatios['meta'] = profile.preferredAspectRatio;
          state.mediaConfig.defaults.aspectRatios['instagram'] = profile.preferredAspectRatio;
        }
      }
      if (b['applyToAutopilot'] === true) {
        state.mediaConfig.autopilot.useImportedStyle = true;
        if (
          profile.preferredMediaKind === 'image' ||
          profile.preferredMediaKind === 'video' ||
          profile.preferredMediaKind === 'audio'
        ) {
          state.mediaConfig.autopilot.preferredMediaKind = profile.preferredMediaKind;
          state.autopilotStatus.preferredMediaKind = profile.preferredMediaKind;
        }
      }
      state.mediaConfigVersion += 1;
      return json(route, { profile, configVersion: state.mediaConfigVersion });
    }
    if (key === 'GET /media/settings') {
      return json(route, {
        version: state.mediaConfigVersion,
        config: state.mediaConfig,
        optimalDefaults: optimalMediaConfig(),
      });
    }
    if (key === 'PUT /media/settings') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen Medien-Einstellungen speichern.');
      }
      if (b['version'] !== state.mediaConfigVersion) {
        return error(
          route,
          409,
          'version_conflict',
          'Die Medien-Konfiguration wurde inzwischen geändert. Lade sie neu.',
        );
      }
      let next: MockMediaConfigDoc;
      if (b['resetToOptimal'] === true) {
        next = optimalMediaConfig();
        if (state.mediaConfig.brandStyle) {
          next.brandStyle = state.mediaConfig.brandStyle;
        }
      } else {
        if (!b['config'] || typeof b['config'] !== 'object') {
          return error(route, 422, 'invalid', 'Konfiguration fehlt.');
        }
        next = structuredClone(b['config'] as MockMediaConfigDoc);
      }
      state.mediaConfig = next;
      state.mediaConfigVersion += 1;
      state.storageStatus = {
        ...state.storageStatus,
        backend: next.storage.backend,
        bucket: next.storage.s3.bucket || undefined,
        endpoint: next.storage.s3.endpoint || undefined,
        region: next.storage.s3.region || undefined,
        prefix: next.storage.s3.prefix || undefined,
        retentionDays: next.storage.retentionDays,
        localMirror: next.storage.s3.localMirror,
      };
      state.autopilotStatus = {
        ...state.autopilotStatus,
        enabled: next.autopilot.enabled,
        dailyTime: next.autopilot.dailyTime,
        lookbackDays: next.autopilot.lookbackDays,
        maxPostsPerDay: next.autopilot.maxPostsPerDay,
        targetPlatforms: next.autopilot.targetPlatforms,
        preferredMediaKind: next.autopilot.preferredMediaKind,
        includeAudio: next.autopilot.includeAudio,
        autoApprove: next.autopilot.autoApprove,
        autoSchedule: next.autopilot.autoSchedule,
      };
      return json(route, { version: state.mediaConfigVersion, config: state.mediaConfig });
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

    // Headless Chrome live capture
    if (key === 'GET /media/browser/status') {
      return json(route, {
        enabled: false,
        cdpConfigured: false,
        authMode: 'synthetic_session',
        siteBaseUrl: 'https://zenit-hosting.de',
        apiBaseUrl: 'https://api.zenit-hosting.de/api/v1',
        allowPrivate: false,
        allowedHosts: ['zenit-hosting.de', 'api.zenit-hosting.de'],
        maskPii: true,
        hasSyntheticToken: false,
        hasLoginPassword: false,
        hasCookieHeader: false,
      });
    }
    if (key === 'PUT /media/browser/credentials') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen Zugangsdaten speichern.');
      }
      return noContent(route);
    }
    if (key === 'POST /media/browser/test') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen Browser-Tests starten.');
      }
      return json(route, {
        ok: true,
        url: String(b['url'] ?? '/flex'),
        displayPath: 'zenit-hosting.de/flex',
        title: 'Zenit Flex',
        authenticated: String(b['authMode'] ?? '') === 'authenticated',
        width: 900,
        height: 1800,
        durationMs: 420,
      });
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
    // Piper local German TTS endpoints & per-video voiceover re-dub (kept before /media/:id catch-all).
    if (key === 'GET /media/tts/piper/status') {
      return json(route, state.piperStatus);
    }
    if (key === 'POST /media/tts/piper/install') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen Piper-Stimmen installieren.');
      }
      const voiceId = String(b['voiceId'] ?? state.piperStatus.defaultVoiceId).trim();
      state.piperStatus.installed = true;
      state.piperStatus.installing = false;
      state.piperStatus.error = undefined;
      const targetVoice =
        state.piperStatus.voices.find((v) => v.id === voiceId) ?? state.piperStatus.voices[0];
      if (targetVoice) {
        targetVoice.installed = true;
      }
      return json(route, state.piperStatus);
    }
    if (key === 'POST /media/tts/piper/preview') {
      if (state.user.role === 'REVIEWER') {
        return error(route, 403, 'forbidden', 'Keine Berechtigung für die Sprach-Hörprobe.');
      }
      return route.fulfill({
        status: 200,
        contentType: 'audio/wav',
        body: tinySilentWavBytes(),
      });
    }
    if ((m = path.match(/^\/media\/([^/]+)\/voiceover$/)) && method === 'POST') {
      if (state.user.role === 'REVIEWER') {
        return error(route, 403, 'forbidden', 'Keine Berechtigung zum Vertonen von Videos.');
      }
      const sourceId = m[1];
      const sourceAsset = state.media.find((a) => a.id === sourceId);
      if (!sourceAsset) {
        return error(route, 404, 'not_found', 'Video-Asset nicht gefunden.');
      }
      if (!state.ffmpegAvailable) {
        return error(
          route,
          422,
          'ffmpeg_unavailable',
          'ffmpeg ist auf dem Server nicht verfügbar.',
        );
      }
      const script =
        String(b['script'] ?? '').trim() ||
        'Schnellere Deployments ohne Stress – mit Zenit Hosting startest du in Sekunden.';
      const voiceId = String(b['voiceId'] ?? state.piperStatus.defaultVoiceId).trim();
      const provider = String(b['provider'] ?? 'piper').trim() || 'piper';
      const rawAudioMode =
        typeof b['audioMode'] === 'string' ? b['audioMode'].trim().toLowerCase() : '';
      if (rawAudioMode !== '' && rawAudioMode !== 'voiceover' && rawAudioMode !== 'voiceover_bed') {
        return error(
          route,
          422,
          'invalid',
          'Ungültiger Audiomodus (erlaubt: voiceover, voiceover_bed).',
        );
      }
      const requestedAudioMode: 'voiceover' | 'voiceover_bed' =
        rawAudioMode === 'voiceover_bed' ? 'voiceover_bed' : 'voiceover';
      state.voiceoverAudioModes.push({
        assetId: sourceAsset.id,
        audioMode: requestedAudioMode,
        provider,
        voiceId,
      });
      const id = nextId('media', 'media');
      sourceAsset.selected = false;
      const voicedAsset = {
        id,
        draftId: sourceAsset.draftId,
        kind: 'video' as const,
        status: 'ready' as const,
        source: 'mux' as const,
        provider,
        model: voiceId,
        altText: sourceAsset.altText || 'Reel mit deutschem Voiceover',
        transcript: script,
        aspectRatio: sourceAsset.aspectRatio ?? '9:16',
        voiceId,
        audioMode: 'tts' as const,
        sourceAssetId: sourceAsset.id,
        mimeType: 'video/mp4',
        sizeBytes: 12288,
        width: sourceAsset.width ?? 1080,
        height: sourceAsset.height ?? 1920,
        durationMs: sourceAsset.durationMs ?? 12000,
        selected: true,
        sortOrder: state.media.length,
        createdAt: NOW,
        updatedAt: NOW,
      };
      state.media.push(voicedAsset);
      return json(route, voicedAsset, 201);
    }

    // Catch-all single-segment /media/:id route kept after all specific /media/* routes.
    if ((m = path.match(/^\/media\/([^/]+)$/))) {
      const id = m[1];
      const asset = state.media.find((a) => a.id === id);
      if (!asset) {
        return error(route, 404, 'not_found', 'Medium nicht gefunden.');
      }
      if (method === 'GET') {
        if (asset.status !== 'ready' || asset.sizeBytes <= 0) {
          return error(route, 404, 'not_found', 'Die Mediendatei ist nicht mehr verfügbar.');
        }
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
          model: 'gpt-image-2.6-sunburst',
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
          model: 'veo-3.1-generate-preview',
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
      const avgScore = totalPosts ? topPosts.reduce((s, p) => s + p.score, 0) / totalPosts : 0;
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
        topHashtags: [{ tag: 'zenitcast', posts: totalPosts, avgScore, totalEngagements }],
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
    if (key === 'GET /insights/overview') {
      const days = Number(url.searchParams.get('days') ?? 30);
      const platformFilter = url.searchParams.get('platform') || undefined;
      const isDiscord = platformFilter === 'discord';
      const isMastodon = platformFilter === 'mastodon';
      const posts = isDiscord ? 1 : isMastodon ? 6 : 12;
      const postsWithMetrics = isDiscord ? 1 : isMastodon ? 5 : 10;
      const reach = isDiscord ? 0 : isMastodon ? 14200 : 28400;
      const impressions = isDiscord ? 0 : isMastodon ? 18500 : 36900;
      const engagements = isDiscord ? 24 : isMastodon ? 980 : 2140;
      const saves = isDiscord ? 0 : isMastodon ? 72 : 164;
      const engagementRate = reach > 0 ? engagements / reach : 0;
      return json(route, {
        windowDays: days,
        platform: platformFilter,
        timezone: 'Europe/Berlin',
        granularity: days > 90 ? 'week' : 'day',
        generatedAt: NOW,
        sampleSize: posts,
        lowSampleWarning: posts < 5,
        postsWithMetrics,
        lastMetricFetchedAt: insightsLastSyncedAt,
        current: {
          posts,
          postsWithMetrics,
          reach,
          impressions,
          likes: isDiscord ? 16 : isMastodon ? 520 : 1120,
          comments: isDiscord ? 8 : isMastodon ? 110 : 240,
          shares: isDiscord ? 0 : isMastodon ? 140 : 310,
          saves,
          clicks: isDiscord ? 0 : isMastodon ? 138 : 306,
          engagements,
          engagementRate,
          avgScore: isDiscord ? 72.4 : isMastodon ? 86.2 : 84.5,
        },
        previous: {
          posts: Math.max(1, posts - 2),
          postsWithMetrics: Math.max(1, posts - 3),
          reach: Math.round(reach * 0.88),
          impressions: Math.round(impressions * 0.9),
          likes: isDiscord ? 12 : 950,
          comments: isDiscord ? 5 : 210,
          shares: isDiscord ? 0 : 260,
          saves: isDiscord ? 0 : 130,
          clicks: isDiscord ? 0 : 270,
          engagements: Math.round(engagements * 0.85),
          engagementRate: reach > 0 ? (engagements * 0.85) / (reach * 0.88) : 0,
          avgScore: 79.1,
        },
        deltas: {
          postsPct: 20.0,
          reachPct: isDiscord ? undefined : 13.6,
          impressionsPct: isDiscord ? undefined : 11.1,
          engagementsPct: 17.6,
          engagementRatePp: isDiscord ? undefined : 0.8,
          savesPct: isDiscord ? undefined : 26.2,
        },
        topFormat: {
          format: 'feed_post',
          label: '4:5 Feed-Post',
          model: 'gpt-image-2.6-sunburst',
          posts: isDiscord ? 1 : isMastodon ? 4 : 7,
          reach: isDiscord ? 0 : 16800,
          impressions: isDiscord ? 0 : 21400,
          engagements: isDiscord ? 24 : 1340,
          avgScore: 88.4,
          medianScore: 89.0,
          avgEngagementRate: 0.079,
          medianEngagementRate: 0.081,
          avgReach: isDiscord ? 0 : 2400,
          medianReach: isDiscord ? 0 : 2350,
        },
        series: [
          {
            date: '2026-12-03',
            posts: 3,
            reach: isDiscord ? 0 : 6200,
            impressions: isDiscord ? 0 : 8100,
            engagements: 460,
            engagementRate: 0.074,
            avgScore: 83.0,
          },
          {
            date: '2026-12-05',
            posts: 4,
            reach: isDiscord ? 0 : 9400,
            impressions: isDiscord ? 0 : 12000,
            engagements: 720,
            engagementRate: 0.077,
            avgScore: 85.6,
          },
          {
            date: '2026-12-07',
            posts: 5,
            reach: isDiscord ? 0 : 12800,
            impressions: isDiscord ? 0 : 16800,
            engagements: 960,
            engagementRate: 0.075,
            avgScore: 84.9,
          },
        ],
      });
    }
    if (key === 'GET /insights/breakdown') {
      const days = Number(url.searchParams.get('days') ?? 30);
      const platformFilter = url.searchParams.get('platform') || undefined;
      const allPlatforms = [
        {
          platform: 'mastodon',
          posts: 6,
          postsWithMetrics: 5,
          reach: 14200,
          impressions: 18500,
          engagements: 980,
          avgScore: 86.2,
          medianScore: 88.0,
          avgEngagementRate: 0.069,
          medianEngagementRate: 0.074,
          avgReach: 2367,
          medianReach: 2400,
        },
        {
          platform: 'bluesky',
          posts: 4,
          postsWithMetrics: 4,
          reach: 9800,
          impressions: 12600,
          engagements: 820,
          avgScore: 84.8,
          medianScore: 85.5,
          avgEngagementRate: 0.084,
          medianEngagementRate: 0.086,
          avgReach: 2450,
          medianReach: 2500,
        },
        {
          platform: 'x',
          posts: 2,
          postsWithMetrics: 1,
          reach: 4400,
          impressions: 5800,
          engagements: 340,
          avgScore: 78.4,
          medianScore: 79.0,
          avgEngagementRate: 0.077,
          medianEngagementRate: 0.077,
          avgReach: 2200,
          medianReach: 2200,
        },
      ];
      return json(route, {
        windowDays: days,
        platform: platformFilter,
        timezone: 'Europe/Berlin',
        generatedAt: NOW,
        byFormat: [
          {
            format: 'feed_post',
            label: '4:5 Feed-Post',
            model: 'gpt-image-2.6-sunburst',
            posts: 7,
            reach: 16800,
            impressions: 21400,
            engagements: 1340,
            avgScore: 88.4,
            medianScore: 89.0,
            avgEngagementRate: 0.079,
            medianEngagementRate: 0.081,
            avgReach: 2400,
            medianReach: 2350,
          },
          {
            format: 'browser_reel',
            label: 'Live-Chrome-Reel',
            model: 'zenit-browser-reel-v1',
            posts: 3,
            reach: 7800,
            impressions: 10200,
            engagements: 560,
            avgScore: 84.2,
            medianScore: 85.0,
            avgEngagementRate: 0.072,
            medianEngagementRate: 0.074,
            avgReach: 2600,
            medianReach: 2550,
          },
          {
            format: 'text_only',
            label: 'Text-Post',
            posts: 2,
            reach: 3800,
            impressions: 5300,
            engagements: 240,
            avgScore: 73.5,
            medianScore: 73.5,
            avgEngagementRate: 0.063,
            medianEngagementRate: 0.063,
            avgReach: 1900,
            medianReach: 1900,
          },
        ],
        byPillar: [
          {
            pillarId: 'produkt-spotlight',
            pillarName: 'Produkt-Spotlight',
            posts: 6,
            sharePct: 50.0,
            reach: 15400,
            impressions: 19800,
            engagements: 1210,
            avgScore: 87.2,
            medianScore: 88.0,
            avgEngagementRate: 0.079,
            medianEngagementRate: 0.082,
          },
          {
            pillarId: 'praxistipps',
            pillarName: 'Praxistipps & Architektur',
            posts: 4,
            sharePct: 33.3,
            reach: 9200,
            impressions: 12100,
            engagements: 690,
            avgScore: 83.4,
            medianScore: 84.0,
            avgEngagementRate: 0.075,
            medianEngagementRate: 0.076,
          },
          {
            pillarId: 'community',
            pillarName: 'Community & Aktionen',
            posts: 2,
            sharePct: 16.7,
            reach: 3800,
            impressions: 5000,
            engagements: 240,
            avgScore: 76.5,
            medianScore: 76.5,
            avgEngagementRate: 0.063,
            medianEngagementRate: 0.063,
          },
        ],
        byPlatform: platformFilter
          ? allPlatforms.filter((p) => p.platform === platformFilter)
          : allPlatforms,
        byHashtag: [
          {
            tag: 'zenitcast',
            posts: 8,
            reach: 19600,
            impressions: 25200,
            totalEngagements: 1540,
            avgScore: 87.4,
            medianScore: 88.5,
            avgEngagementRate: 0.079,
            medianEngagementRate: 0.082,
          },
          {
            tag: 'release',
            posts: 4,
            reach: 11400,
            impressions: 14800,
            totalEngagements: 960,
            avgScore: 85.1,
            medianScore: 86.0,
            avgEngagementRate: 0.084,
            medianEngagementRate: 0.085,
          },
          {
            tag: 'social',
            posts: 3,
            reach: 6200,
            impressions: 8100,
            totalEngagements: 420,
            avgScore: 76.2,
            medianScore: 77.0,
            avgEngagementRate: 0.068,
            medianEngagementRate: 0.069,
          },
        ],
        heatmap: [
          {
            weekday: 2,
            hour: 9,
            posts: 5,
            avgScore: 89.4,
            medianScore: 90.0,
            avgEngagementRate: 0.084,
            avgReach: 3100,
          },
          {
            weekday: 4,
            hour: 17,
            posts: 4,
            avgScore: 84.0,
            medianScore: 84.5,
            avgEngagementRate: 0.071,
            avgReach: 2600,
          },
          {
            weekday: 1,
            hour: 13,
            posts: 3,
            avgScore: 79.2,
            medianScore: 80.0,
            avgEngagementRate: 0.062,
            avgReach: 2100,
          },
        ],
        pipelineHealth: {
          totalPublications: 14,
          publishedCount: 12,
          failedCount: 1,
          pendingCount: 1,
          successRate: 12 / 14,
          errorRate: 1 / 14,
          avgMediaDurationMs: 4250,
          mediaReadyCount: 11,
          mediaFailedCount: 1,
          mediaCostHints: [
            { provider: 'openai', costHint: 'medium', count: 7 },
            { provider: 'gemini', costHint: 'low', count: 4 },
          ],
          llmTotalCalls: 42,
          llmSuccessRate: 0.952,
          llmAvgDurationMs: 1840,
          llmTotalCharsIn: 128400,
          llmTotalCharsOut: 41200,
        },
      });
    }
    if (key === 'GET /insights/recommendations') {
      const days = Number(url.searchParams.get('days') ?? 30);
      const platformFilter = url.searchParams.get('platform') || undefined;
      const allPosts = [
        {
          publicationId: 'pub-1',
          draftId: 'draft-1',
          platform: 'mastodon',
          externalUrl: 'https://mastodon.example/@zenitcast/1',
          publishedAt: '2026-12-06T08:00:00Z',
          textSnippet: 'Mit Zeitslots plant ZenitCast Posts automatisch zur besten Zeit.',
          mediaKind: 'image',
          format: 'feed_post',
          formatLabel: '4:5 Feed-Post',
          pillarId: 'produkt-spotlight',
          pillarName: 'Produkt-Spotlight',
          provider: 'openai',
          model: 'gpt-image-2.6-sunburst',
          hashtags: ['zenitcast', 'social'],
          impressions: 5200,
          reach: 4100,
          likes: 210,
          shares: 48,
          comments: 29,
          saves: 64,
          clicks: 95,
          score: 94.5,
          engagementRate: 0.084,
        },
        {
          publicationId: 'pub-2',
          draftId: 'draft-1',
          platform: 'bluesky',
          externalUrl: 'https://bsky.app/profile/zenitcast/post/2',
          publishedAt: '2026-12-04T16:00:00Z',
          textSnippet: 'Kurzvideo: So beschleunigst du die Redaktionsplanung.',
          mediaKind: 'video',
          format: 'browser_reel',
          formatLabel: 'Live-Chrome-Reel',
          pillarId: 'praxistipps',
          pillarName: 'Praxistipps & Architektur',
          provider: 'gemini',
          model: 'veo-3.1-generate-preview',
          hashtags: ['release', 'zenitcast'],
          impressions: 3800,
          reach: 3200,
          likes: 150,
          shares: 30,
          comments: 18,
          saves: 41,
          clicks: 62,
          score: 88.2,
          engagementRate: 0.072,
        },
      ].filter((p) => !platformFilter || p.platform === platformFilter);
      const flopPosts = [
        {
          publicationId: 'pub-flop-1',
          draftId: 'draft-1',
          platform: platformFilter || 'mastodon',
          externalUrl: '',
          publishedAt: '2026-12-02T21:00:00Z',
          textSnippet: 'Kurzer Text-Hinweis zur nächtlichen Wartung.',
          mediaKind: 'none',
          format: 'text_only',
          formatLabel: 'Text-Post',
          pillarId: 'community',
          pillarName: 'Community & Aktionen',
          hashtags: [],
          impressions: 900,
          reach: 700,
          likes: 12,
          shares: 1,
          comments: 2,
          saves: 3,
          clicks: 4,
          score: 48.0,
          engagementRate: 0.029,
        },
      ];
      return json(route, {
        windowDays: days,
        platform: platformFilter,
        generatedAt: NOW,
        sampleSize: allPosts.length,
        minRecommendedSample: 5,
        lowSampleWarning: allPosts.length < 5,
        items: allPosts.length
          ? [
              {
                id: 'rec-format',
                category: 'format',
                severity: 'success',
                title: '4:5 Feed-Post führt bei der Engagement-Rate',
                detail:
                  '4:5 Feed-Posts erzielen im Median 8,1 % Engagement-Rate und übertreffen Text-Posts deutlich.',
                metric: '8,1 % Median',
                sampleSize: 7,
              },
              {
                id: 'rec-time',
                category: 'timing',
                severity: 'info',
                title: 'Bestes Zeitfenster: Dienstag 08–12 Uhr',
                detail:
                  'Veröffentlichungen am Dienstagvormittag (Europe/Berlin) erreichen den höchsten Score.',
                metric: 'Score 89,4',
                sampleSize: 5,
              },
            ]
          : [],
        topPosts: allPosts,
        flopPosts,
        anomalies: allPosts.length
          ? [
              {
                publicationId: 'pub-1',
                draftId: 'draft-1',
                platform: allPosts[0].platform,
                format: 'feed_post',
                textSnippet: allPosts[0].textSnippet,
                direction: 'high',
                score: 94.5,
                medianScore: 81.0,
                ratio: 1.17,
                publishedAt: allPosts[0].publishedAt,
              },
            ]
          : [],
      });
    }
    if (key === 'GET /insights/export') {
      const format = url.searchParams.get('format') === 'json' ? 'json' : 'csv';
      const days = Number(url.searchParams.get('days') ?? 30);
      const platformFilter = url.searchParams.get('platform') || undefined;
      if (format === 'json') {
        return route.fulfill({
          status: 200,
          contentType: 'application/json; charset=utf-8',
          headers: {
            'Content-Disposition': `attachment; filename="insights-${days}d.json"`,
          },
          body: JSON.stringify({
            windowDays: days,
            platform: platformFilter,
            generatedAt: NOW,
            sampleSize: 12,
          }),
        });
      }
      const csv =
        `\uFEFFSektion;Bezeichnung;Plattform;Reichweite;Engagement-Rate\r\n` +
        `Übersicht;Letzte ${days} Tage;${platformFilter ?? 'Alle Plattformen'};28400;0.075\r\n` +
        `Top-Post;pub-1;Mastodon;4100;0.084\r\n`;
      return route.fulfill({
        status: 200,
        contentType: 'text/csv; charset=utf-8',
        headers: {
          'Content-Disposition': `attachment; filename="insights-${days}d.csv"`,
        },
        body: csv,
      });
    }
    if (key === 'POST /insights/sync') {
      if (state.user.role === 'REVIEWER') {
        return error(
          route,
          403,
          'forbidden',
          'Nur Redaktion und Admins dürfen Kennzahlen synchronisieren.',
        );
      }
      insightsLastSyncedAt = '2026-12-07T09:05:00Z';
      return json(route, {
        checked: 12,
        stored: 10,
        skipped: 2,
        errors: 0,
        durationMs: 420,
        syncedAt: insightsLastSyncedAt,
      });
    }
    if (key === 'GET /events/upcoming') {
      const rawDays = url.searchParams.get('days');
      const parsedDays = rawDays === null || rawDays === '' ? 60 : Number(rawDays);
      if (!Number.isInteger(parsedDays) || parsedDays < 1 || parsedDays > 365) {
        return error(route, 422, 'invalid', 'Gib eine ganze Zahl zwischen 1 und 365 an.');
      }
      const events = state.upcomingEvents.filter((ev) => ev.daysUntil <= parsedDays);
      const activeCount = events.filter(
        (ev) => ev.status === 'active' || ev.status === 'today',
      ).length;
      return json(route, {
        generatedAt: NOW,
        timezone: 'Europe/Berlin',
        activeCount,
        events,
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
      const eventId = typeof b['eventId'] === 'string' ? b['eventId'].trim() : '';
      const matchedEvent = eventId
        ? state.upcomingEvents.find((ev) => ev.id === eventId)
        : undefined;
      const run = {
        id: nextId('run', 'run'),
        runDate: '2026-12-07',
        trigger: 'manual' as const,
        status: 'completed' as const,
        ideaId: IDEA.id,
        postId: POST.id,
        draftIds: ['draft-1'],
        selectedMediaKind: mediaKind === 'auto' ? 'image' : mediaKind,
        ...(eventId ? { eventId } : {}),
        summary: matchedEvent
          ? `Event-Lauf für „${matchedEvent.title}“ erfolgreich abgeschlossen.`
          : topicHint
            ? `Manueller Lauf zu „${topicHint}“ erfolgreich abgeschlossen.`
            : 'Manueller Lauf erfolgreich abgeschlossen.',
        triggeredBy: state.user.username,
        startedAt: NOW,
        finishedAt: NOW,
      };
      state.autopilotRuns.unshift(run);
      return json(route, { run }, 202);
    }

    // Discord Bot configuration, discovery, multi-channel connect & slash commands
    if (key === 'GET /discord/bot/status') {
      return json(route, discordBotStatusView(state));
    }
    if (key === 'PUT /discord/bot/config') {
      if (state.user.role !== 'ADMIN') {
        return error(
          route,
          403,
          'forbidden',
          'Nur Admins dürfen die Discord-Bot-Konfiguration ändern.',
        );
      }
      const applicationId = String(b['applicationId'] ?? '').trim();
      if (!/^\d+$/.test(applicationId)) {
        return error(route, 422, 'invalid', 'Gib eine gültige numerische Application ID ein.');
      }
      const incomingToken = typeof b['botToken'] === 'string' ? b['botToken'].trim() : '';
      const incomingPublicKey = typeof b['publicKey'] === 'string' ? b['publicKey'].trim() : '';
      const nextToken = incomingToken || state.discordBotSecrets.botToken;
      if (!nextToken) {
        return error(route, 422, 'invalid', 'Gib ein Bot-Token ein.');
      }
      const nextPublicKey = incomingPublicKey || state.discordBotSecrets.publicKey;
      state.discordBotSecrets = {
        botToken: nextToken,
        publicKey: nextPublicKey,
      };
      const toIds = (val: unknown, prev: string[]) =>
        Array.isArray(val) ? val.map((x) => String(x).trim()).filter(Boolean) : prev;
      state.discordBot = {
        configured: true,
        applicationId,
        botUser: DISCORD_BOT_USER,
        interactionsConfigured: Boolean(nextPublicKey),
        inviteUrl: buildDiscordInviteUrl(applicationId),
        reviewGuildId:
          typeof b['reviewGuildId'] === 'string'
            ? b['reviewGuildId'].trim()
            : state.discordBot.reviewGuildId,
        reviewChannelId:
          typeof b['reviewChannelId'] === 'string'
            ? b['reviewChannelId'].trim()
            : state.discordBot.reviewChannelId,
        allowedDiscordRoleIds: toIds(
          b['allowedDiscordRoleIds'],
          state.discordBot.allowedDiscordRoleIds,
        ),
        allowedDiscordUserIds: toIds(
          b['allowedDiscordUserIds'],
          state.discordBot.allowedDiscordUserIds,
        ),
        defaultEmbedColor:
          typeof b['defaultEmbedColor'] === 'string'
            ? b['defaultEmbedColor'].trim()
            : state.discordBot.defaultEmbedColor,
        allowEveryoneMentions:
          typeof b['allowEveryoneMentions'] === 'boolean'
            ? b['allowEveryoneMentions']
            : state.discordBot.allowEveryoneMentions,
        guildCount: state.discordGuilds.length,
        commandsSyncedAt: state.discordBot.commandsSyncedAt,
      };
      // Never echo botToken or publicKey back in any response.
      return json(route, discordBotStatusView(state));
    }
    if (key === 'DELETE /discord/bot/config') {
      if (state.user.role !== 'ADMIN') {
        return error(
          route,
          403,
          'forbidden',
          'Nur Admins dürfen die Discord-Bot-Konfiguration entfernen.',
        );
      }
      const reset = initialDiscordMock(false);
      state.discordBot = reset.discordBot;
      state.discordBotSecrets = reset.discordBotSecrets;
      return noContent(route);
    }
    if (key === 'POST /discord/bot/test') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen den Discord-Bot testen.');
      }
      if (!state.discordBot.configured) {
        return error(route, 422, 'not_configured', 'Es ist kein Discord-Bot konfiguriert.');
      }
      return json(route, {
        ok: true,
        latencyMs: 68,
        botUser: state.discordBot.botUser,
        guildCount: state.discordGuilds.length,
        message: `Bot „${state.discordBot.botUser?.username ?? 'ZenitCast Bot'}“ erreichbar (${state.discordGuilds.length} Server).`,
      });
    }
    if (key === 'GET /discord/bot/guilds') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen Discord-Server abrufen.');
      }
      return json(route, { guilds: state.discordBot.configured ? state.discordGuilds : [] });
    }
    if ((m = path.match(/^\/discord\/bot\/guilds\/([^/]+)\/channels$/)) && method === 'GET') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen Discord-Kanäle abrufen.');
      }
      const guildId = decodeURIComponent(m[1]);
      return json(route, { channels: state.discordChannelsByGuild[guildId] ?? [] });
    }
    if (key === 'POST /discord/bot/connect-channels') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen Discord-Kanäle verbinden.');
      }
      const guildId = String(b['guildId'] ?? '').trim();
      const guildName = String(b['guildName'] ?? '').trim();
      const requested = Array.isArray(b['channels'])
        ? (b['channels'] as Record<string, unknown>[])
        : [];
      const knownChannels = state.discordChannelsByGuild[guildId] ?? [];
      const created: MockState['accounts'] = [];
      const skipped: { channelId: string; reason: string }[] = [];
      for (const ch of requested) {
        const channelId = String(ch['channelId'] ?? '').trim();
        const channelName = String(ch['channelName'] ?? '').trim();
        const channelType = String(ch['channelType'] ?? 'text');
        const already = state.accounts.some(
          (a) => a.platform === 'discord' && a.settings['channelId'] === channelId,
        );
        if (already) {
          skipped.push({ channelId, reason: 'Kanal ist bereits verbunden.' });
          continue;
        }
        const meta = knownChannels.find((k) => k.id === channelId);
        if (meta && !meta.canSend) {
          skipped.push({
            channelId,
            reason: 'Bot hat keine Schreibberechtigung (Send Messages).',
          });
          continue;
        }
        const account = {
          id: nextId('account', 'acc'),
          platform: 'discord',
          displayName: `${guildName || 'Discord'} · #${channelName || channelId}`,
          settings: {
            guildId,
            guildName,
            channelId,
            channelName,
            channelType,
            useEmbed: ch['useEmbed'] !== false,
            autoCrosspost: ch['autoCrosspost'] === true,
            autoThread: ch['autoThread'] === true,
            ...(ch['threadNameTemplate']
              ? { threadNameTemplate: String(ch['threadNameTemplate']) }
              : {}),
            ...(Array.isArray(ch['forumTagIds']) ? { forumTagIds: ch['forumTagIds'] } : {}),
            ...(ch['ctaLabel'] ? { ctaLabel: String(ch['ctaLabel']) } : {}),
          },
          status: 'connected',
          createdAt: NOW,
        };
        state.accounts.push(account);
        created.push(account);
      }
      return json(route, { accounts: created, skipped }, 201);
    }
    if (key === 'POST /discord/bot/commands/sync') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen Slash-Commands synchronisieren.');
      }
      const guildId = typeof b['guildId'] === 'string' ? b['guildId'].trim() : '';
      const scope = guildId ? 'guild' : 'global';
      state.discordBot.commandsSyncedAt = NOW;
      return json(route, {
        ok: true,
        scope,
        commandCount: 1,
        syncedAt: NOW,
        message: guildId
          ? 'Slash-Command /zenitcast für den gewählten Server synchronisiert.'
          : 'Slash-Command /zenitcast global synchronisiert.',
      });
    }
    if (
      (m = path.match(/^\/discord\/bot\/channels\/([^/]+)\/test-message$/)) &&
      method === 'POST'
    ) {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen Test-Nachrichten senden.');
      }
      const channelId = decodeURIComponent(m[1]);
      const messageId = '1320000000000000001';
      const guildId = state.discordGuilds[0]?.id ?? '900100200300400501';
      return json(route, {
        ok: true,
        messageId,
        url: `https://discord.com/channels/${guildId}/${channelId}/${messageId}`,
        latencyMs: 92,
        message: 'Test-Nachricht erfolgreich gesendet.',
      });
    }
    if (
      (m = path.match(/^\/discord\/bot\/channels\/([^/]+)\/messages\/([^/]+)$/)) &&
      method === 'DELETE'
    ) {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen Test-Nachrichten löschen.');
      }
      return noContent(route);
    }
    if (key === 'POST /discord/bot/review/test') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen Review-Karten testen.');
      }
      if (!state.discordBot.reviewChannelId) {
        return error(route, 422, 'validation_error', 'Hinterlege zuerst eine Review-Kanal-ID.');
      }
      return json(route, {
        ok: true,
        messageId: 'msg-review-1',
        url: 'https://discord.com/channels/guild-1/ch-text/msg-review-1',
        latencyMs: 38,
        message: 'Test-Review-Karte gesendet',
      });
    }
    if ((m = path.match(/^\/discord\/bot\/accounts\/([^/]+)$/)) && method === 'PATCH') {
      if (state.user.role !== 'ADMIN') {
        return error(
          route,
          403,
          'forbidden',
          'Nur Admins dürfen Discord-Konto-Einstellungen ändern.',
        );
      }
      const id = decodeURIComponent(m[1]);
      const account = state.accounts.find((a) => a.id === id);
      if (!account) {
        return error(route, 404, 'not_found', 'Discord-Konto nicht gefunden.');
      }
      if (typeof b['displayName'] === 'string' && b['displayName'].trim()) {
        account.displayName = b['displayName'].trim();
      }
      const settingKeys = [
        'useEmbed',
        'embedColor',
        'autoCrosspost',
        'autoThread',
        'threadNameTemplate',
        'forumTagIds',
        'ctaLabel',
        'allowEveryoneMentions',
      ] as const;
      for (const field of settingKeys) {
        if (field in b && b[field] !== undefined) {
          account.settings[field] = b[field];
        }
      }
      return json(route, account);
    }

    // Meta / Instagram 1-Click discovery, multi-account connect & inline account settings
    if (key === 'GET /meta/instagram/status') {
      return json(route, metaInstagramStatusView(state));
    }
    if (key === 'POST /meta/instagram/discover/start') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen die Meta-Verbindung starten.');
      }
      const metaClient = state.oauthClients['meta'];
      if (!metaClient?.clientId || !metaClient?.clientSecret) {
        return error(
          route,
          422,
          'not_configured',
          'Hinterlege zuerst Client-ID und Client-Secret der Meta-App.',
        );
      }
      const redirectUri = 'https://cast.example.com/api/oauth/meta/callback';
      const authorizeUrl =
        `https://www.facebook.com/v21.0/dialog/oauth?client_id=${encodeURIComponent(metaClient.clientId)}` +
        `&redirect_uri=${encodeURIComponent(redirectUri)}` +
        '&response_type=code&state=mock-ig-state&auth_type=rerequest';
      return json(route, { authorizeUrl });
    }
    if ((m = path.match(/^\/meta\/instagram\/discover\/([^/]+)$/)) && method === 'GET') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen erkannte Meta-Konten abrufen.');
      }
      const token = decodeURIComponent(m[1]).toLowerCase();
      if (token === 'expired' || token === 'invalid') {
        return error(
          route,
          404,
          'not_found',
          'Die Discovery-Sitzung ist abgelaufen oder ungültig. Starte den Vorgang erneut.',
        );
      }
      const pages = state.metaDiscoverPages.map((p) => {
        const alreadyConnectedInstagram =
          Boolean(p.initiallyConnectedInstagram) ||
          state.accounts.some(
            (a) =>
              a.platform === 'meta' &&
              a.settings['pageId'] === p.pageId &&
              a.settings['target'] === 'instagram',
          );
        const alreadyConnectedPage = state.accounts.some(
          (a) =>
            a.platform === 'meta' &&
            a.settings['pageId'] === p.pageId &&
            (a.settings['target'] ?? 'page') === 'page',
        );
        return {
          pageId: p.pageId,
          pageName: p.pageName,
          hasInstagram: p.hasInstagram,
          ...(p.instagramUserId ? { instagramUserId: p.instagramUserId } : {}),
          ...(p.instagramUsername ? { instagramUsername: p.instagramUsername } : {}),
          ...(p.instagramName ? { instagramName: p.instagramName } : {}),
          ...(p.profilePictureUrl ? { profilePictureUrl: p.profilePictureUrl } : {}),
          ...(p.followersCount !== undefined ? { followersCount: p.followersCount } : {}),
          ...(p.mediaCount !== undefined ? { mediaCount: p.mediaCount } : {}),
          alreadyConnectedInstagram,
          alreadyConnectedPage,
        };
      });
      return json(route, {
        expiresAt: '2026-12-07T09:15:00Z',
        pages,
      });
    }
    if (key === 'POST /meta/instagram/connect') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen Meta-Konten verbinden.');
      }
      const discoveryToken = String(b['discoveryToken'] ?? '')
        .trim()
        .toLowerCase();
      if (!discoveryToken || discoveryToken === 'expired' || discoveryToken === 'invalid') {
        return error(
          route,
          404,
          'not_found',
          'Die Discovery-Sitzung ist abgelaufen oder ungültig.',
        );
      }
      const items = Array.isArray(b['items']) ? (b['items'] as Record<string, unknown>[]) : [];
      if (items.length < 1 || items.length > 50) {
        return error(route, 422, 'invalid', 'Wähle zwischen 1 und 50 Konten aus.');
      }
      for (const item of items) {
        const imageUrl = typeof item['imageUrl'] === 'string' ? item['imageUrl'].trim() : '';
        if (imageUrl && !imageUrl.startsWith('https://')) {
          return error(route, 422, 'invalid', 'Die Bild-URL muss mit https:// beginnen.');
        }
      }
      const created: MockState['accounts'] = [];
      const skipped: { pageId: string; target: string; reason: string }[] = [];
      for (const item of items) {
        const pageId = String(item['pageId'] ?? '').trim();
        const target = String(item['target'] ?? '').trim();
        const customDisplayName =
          typeof item['displayName'] === 'string' ? item['displayName'].trim() : '';
        const imageUrl = typeof item['imageUrl'] === 'string' ? item['imageUrl'].trim() : '';
        if (target !== 'instagram' && target !== 'page') {
          skipped.push({ pageId, target, reason: 'Ungültiges Ziel.' });
          continue;
        }
        const page = state.metaDiscoverPages.find((p) => p.pageId === pageId);
        if (!page) {
          skipped.push({ pageId, target, reason: 'Seite nicht gefunden.' });
          continue;
        }
        if (target === 'instagram' && !page.hasInstagram) {
          skipped.push({
            pageId,
            target,
            reason: 'Mit dieser Seite ist kein Instagram-Business-Konto verknüpft.',
          });
          continue;
        }
        const duplicate =
          state.accounts.some(
            (a) =>
              a.platform === 'meta' &&
              a.settings['pageId'] === pageId &&
              (a.settings['target'] ?? 'page') === target,
          ) ||
          (target === 'instagram' && Boolean(page.initiallyConnectedInstagram));
        if (duplicate) {
          skipped.push({ pageId, target, reason: 'Dieses Konto ist bereits verbunden.' });
          continue;
        }
        const displayName =
          customDisplayName ||
          (target === 'instagram'
            ? `${page.instagramName || page.pageName} (@${page.instagramUsername})`
            : page.pageName);
        const account = {
          id: nextId('account', 'acc-meta'),
          platform: 'meta',
          displayName,
          settings: {
            target,
            pageId: page.pageId,
            pageName: page.pageName,
            ...(target === 'instagram'
              ? {
                  instagramUserId: page.instagramUserId,
                  instagramUsername: page.instagramUsername,
                }
              : {}),
            ...(imageUrl ? { imageUrl } : {}),
          },
          status: 'connected',
          createdAt: NOW,
        };
        state.accounts.push(account);
        created.push(account);
      }
      return json(route, { accounts: created, skipped }, 201);
    }
    if ((m = path.match(/^\/meta\/accounts\/([^/]+)$/)) && method === 'PATCH') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen Meta-Konten bearbeiten.');
      }
      const id = decodeURIComponent(m[1]);
      const account = state.accounts.find((a) => a.id === id && a.platform === 'meta');
      if (!account) {
        return error(route, 404, 'not_found', 'Meta-Konto nicht gefunden.');
      }
      if ('imageUrl' in b && b['imageUrl'] !== undefined) {
        const imageUrl = String(b['imageUrl'] ?? '').trim();
        if (imageUrl && !imageUrl.startsWith('https://')) {
          return error(route, 422, 'invalid', 'Die Bild-URL muss mit https:// beginnen.');
        }
        if (imageUrl) {
          account.settings['imageUrl'] = imageUrl;
        } else {
          delete account.settings['imageUrl'];
        }
      }
      if (typeof b['displayName'] === 'string' && b['displayName'].trim()) {
        account.displayName = b['displayName'].trim();
      }
      return json(route, account);
    }

    // Community & interaction hub (15 endpoints; list endpoints return JSON arrays matching web/src/app/core/api.ts).
    if (key === 'GET /community/overview') {
      const dmEntries = state.communityVoucherClaims.filter((c) => c.dmSent || c.dmFallback);
      const dmSentCount = dmEntries.filter((c) => c.dmSent).length;
      const dmSuccessRate = dmEntries.length > 0 ? dmSentCount / dmEntries.length : 1;
      return json(route, {
        vouchersTotal: state.communityVouchers.length,
        vouchersActive: state.communityVouchers.filter((v) => v.active).length,
        totalClaims: state.communityVouchers.reduce((sum, v) => sum + v.claimedCount, 0),
        claims24h: state.communityVoucherClaims.length,
        faqsActive: state.communityFaqs.filter((f) => f.active).length,
        interactions24h: state.communityActivity.length,
        dmSuccessRate,
        recentActivity: state.communityActivity.slice(0, 10),
      });
    }
    if (key === 'GET /community/vouchers') {
      const activeOnly = url.searchParams.get('activeOnly') === 'true';
      const items = activeOnly
        ? state.communityVouchers.filter((v) => v.active)
        : state.communityVouchers;
      return json(route, { items });
    }
    if (key === 'POST /community/vouchers') {
      if (state.user.role !== 'ADMIN' && state.user.role !== 'EDITOR') {
        return error(
          route,
          403,
          'forbidden',
          'Nur Redaktion und Admins dürfen Gutscheine anlegen.',
        );
      }
      const slug = String(b['slug'] ?? '').trim();
      const title = String(b['title'] ?? '').trim();
      const discountLabel = String(b['discountLabel'] ?? '').trim();
      const codeMode = b['codeMode'] === 'unique_pool' ? 'unique_pool' : 'shared';
      if (!slug || !title || !discountLabel) {
        return error(route, 400, 'invalid', 'Titel, Slug und Rabatt-Label sind Pflichtfelder.');
      }
      const sharedCode = typeof b['sharedCode'] === 'string' ? b['sharedCode'].trim() : '';
      const codePool = Array.isArray(b['codePool'])
        ? (b['codePool'] as unknown[]).map((c) => String(c ?? '').trim()).filter(Boolean)
        : [];
      if (codeMode === 'shared' && !sharedCode) {
        return error(route, 400, 'invalid', 'Gib einen Shared-Code an.');
      }
      if (codeMode === 'unique_pool' && codePool.length === 0) {
        return error(route, 400, 'invalid', 'Gib mindestens einen Code für den Pool an.');
      }
      if (state.communityVouchers.some((v) => v.slug === slug)) {
        return error(route, 409, 'conflict', 'Ein Gutschein mit diesem Slug existiert bereits.');
      }
      const created: MockCommunityVoucher = {
        id: nextId('voucher', 'voucher'),
        slug,
        title,
        ...(typeof b['description'] === 'string' && b['description'].trim()
          ? { description: b['description'].trim() }
          : {}),
        codeMode,
        ...(codeMode === 'shared' ? { sharedCode } : { codePool }),
        discountLabel,
        ...(typeof b['redeemUrl'] === 'string' && b['redeemUrl'].trim()
          ? { redeemUrl: b['redeemUrl'].trim() }
          : {}),
        maxClaims: typeof b['maxClaims'] === 'number' ? b['maxClaims'] : 0,
        claimedCount: 0,
        perUserLimit: typeof b['perUserLimit'] === 'number' ? b['perUserLimit'] : 1,
        cooldownSeconds: typeof b['cooldownSeconds'] === 'number' ? b['cooldownSeconds'] : 0,
        ...(typeof b['startsAt'] === 'string' && b['startsAt'] ? { startsAt: b['startsAt'] } : {}),
        ...(typeof b['endsAt'] === 'string' && b['endsAt'] ? { endsAt: b['endsAt'] } : {}),
        active: typeof b['active'] === 'boolean' ? b['active'] : true,
        createdAt: NOW,
        updatedAt: NOW,
      };
      state.communityVouchers.unshift(created);
      return json(route, created, 201);
    }
    if ((m = path.match(/^\/community\/vouchers\/([^/]+)\/claims$/)) && method === 'GET') {
      if (state.user.role !== 'ADMIN' && state.user.role !== 'EDITOR') {
        return error(route, 403, 'forbidden', 'Nur Redaktion und Admins dürfen Claims einsehen.');
      }
      const id = decodeURIComponent(m[1]);
      if (!state.communityVouchers.some((v) => v.id === id)) {
        return error(route, 404, 'not_found', 'Gutschein nicht gefunden.');
      }
      const limit = Number(url.searchParams.get('limit') ?? 50);
      const claims = state.communityVoucherClaims
        .filter((c) => c.voucherId === id)
        .slice(0, Number.isFinite(limit) && limit > 0 ? limit : 50);
      return json(route, { items: claims });
    }
    if ((m = path.match(/^\/community\/vouchers\/([^/]+)$/)) && method === 'PUT') {
      if (state.user.role !== 'ADMIN' && state.user.role !== 'EDITOR') {
        return error(
          route,
          403,
          'forbidden',
          'Nur Redaktion und Admins dürfen Gutscheine bearbeiten.',
        );
      }
      const id = decodeURIComponent(m[1]);
      const voucher = state.communityVouchers.find((v) => v.id === id);
      if (!voucher) {
        return error(route, 404, 'not_found', 'Gutschein nicht gefunden.');
      }
      if (typeof b['slug'] === 'string' && b['slug'].trim()) voucher.slug = b['slug'].trim();
      if (typeof b['title'] === 'string' && b['title'].trim()) voucher.title = b['title'].trim();
      if (typeof b['description'] === 'string') voucher.description = b['description'].trim();
      if (typeof b['discountLabel'] === 'string') voucher.discountLabel = b['discountLabel'].trim();
      if (typeof b['redeemUrl'] === 'string') voucher.redeemUrl = b['redeemUrl'].trim();
      if (b['codeMode'] === 'shared' || b['codeMode'] === 'unique_pool') {
        voucher.codeMode = b['codeMode'];
      }
      if (typeof b['sharedCode'] === 'string') voucher.sharedCode = b['sharedCode'].trim();
      if (Array.isArray(b['codePool'])) {
        voucher.codePool = (b['codePool'] as unknown[])
          .map((c) => String(c ?? '').trim())
          .filter(Boolean);
      }
      if (typeof b['maxClaims'] === 'number') voucher.maxClaims = b['maxClaims'];
      if (typeof b['perUserLimit'] === 'number') voucher.perUserLimit = b['perUserLimit'];
      if (typeof b['cooldownSeconds'] === 'number') voucher.cooldownSeconds = b['cooldownSeconds'];
      if (typeof b['active'] === 'boolean') voucher.active = b['active'];
      voucher.updatedAt = NOW;
      return json(route, voucher);
    }
    if ((m = path.match(/^\/community\/vouchers\/([^/]+)$/)) && method === 'DELETE') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen Gutscheine löschen.');
      }
      const id = decodeURIComponent(m[1]);
      const idx = state.communityVouchers.findIndex((v) => v.id === id);
      if (idx === -1) {
        return error(route, 404, 'not_found', 'Gutschein nicht gefunden.');
      }
      state.communityVouchers.splice(idx, 1);
      state.communityVoucherClaims = state.communityVoucherClaims.filter((c) => c.voucherId !== id);
      return noContent(route);
    }
    if (key === 'GET /community/faqs') {
      const activeOnly = url.searchParams.get('activeOnly') === 'true';
      const items = activeOnly ? state.communityFaqs.filter((f) => f.active) : state.communityFaqs;
      return json(route, { items });
    }
    if (key === 'POST /community/faqs') {
      if (state.user.role !== 'ADMIN' && state.user.role !== 'EDITOR') {
        return error(route, 403, 'forbidden', 'Nur Redaktion und Admins dürfen FAQs anlegen.');
      }
      const slug = String(b['slug'] ?? '').trim();
      const question = String(b['question'] ?? '').trim();
      const answer = String(b['answer'] ?? '').trim();
      if (!slug || !question || !answer) {
        return error(route, 400, 'invalid', 'Frage, Antwort und Slug sind Pflichtfelder.');
      }
      if (state.communityFaqs.some((f) => f.slug === slug)) {
        return error(route, 409, 'conflict', 'Eine FAQ mit diesem Slug existiert bereits.');
      }
      const created: MockCommunityFAQ = {
        id: nextId('faq', 'faq'),
        slug,
        topic: typeof b['topic'] === 'string' ? b['topic'].trim() : '',
        question,
        answer,
        keywords: Array.isArray(b['keywords'])
          ? (b['keywords'] as unknown[]).map((k) => String(k ?? '').trim()).filter(Boolean)
          : [],
        actionLabel: typeof b['actionLabel'] === 'string' ? b['actionLabel'].trim() : '',
        actionUrl: typeof b['actionUrl'] === 'string' ? b['actionUrl'].trim() : '',
        priority: typeof b['priority'] === 'number' ? b['priority'] : 0,
        active: typeof b['active'] === 'boolean' ? b['active'] : true,
        hitCount: 0,
        createdAt: NOW,
        updatedAt: NOW,
      };
      state.communityFaqs.unshift(created);
      return json(route, created, 201);
    }
    if ((m = path.match(/^\/community\/faqs\/([^/]+)$/)) && method === 'PUT') {
      if (state.user.role !== 'ADMIN' && state.user.role !== 'EDITOR') {
        return error(route, 403, 'forbidden', 'Nur Redaktion und Admins dürfen FAQs bearbeiten.');
      }
      const id = decodeURIComponent(m[1]);
      const faq = state.communityFaqs.find((f) => f.id === id);
      if (!faq) {
        return error(route, 404, 'not_found', 'FAQ nicht gefunden.');
      }
      if (typeof b['slug'] === 'string' && b['slug'].trim()) faq.slug = b['slug'].trim();
      if (typeof b['topic'] === 'string') faq.topic = b['topic'].trim();
      if (typeof b['question'] === 'string' && b['question'].trim()) {
        faq.question = b['question'].trim();
      }
      if (typeof b['answer'] === 'string' && b['answer'].trim()) faq.answer = b['answer'].trim();
      if (Array.isArray(b['keywords'])) {
        faq.keywords = (b['keywords'] as unknown[])
          .map((k) => String(k ?? '').trim())
          .filter(Boolean);
      }
      if (typeof b['actionLabel'] === 'string') faq.actionLabel = b['actionLabel'].trim();
      if (typeof b['actionUrl'] === 'string') faq.actionUrl = b['actionUrl'].trim();
      if (typeof b['priority'] === 'number') faq.priority = b['priority'];
      if (typeof b['active'] === 'boolean') faq.active = b['active'];
      faq.updatedAt = NOW;
      return json(route, faq);
    }
    if ((m = path.match(/^\/community\/faqs\/([^/]+)$/)) && method === 'DELETE') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen FAQs löschen.');
      }
      const id = decodeURIComponent(m[1]);
      const idx = state.communityFaqs.findIndex((f) => f.id === id);
      if (idx === -1) {
        return error(route, 404, 'not_found', 'FAQ nicht gefunden.');
      }
      state.communityFaqs.splice(idx, 1);
      return noContent(route);
    }
    if (key === 'GET /community/activity') {
      const platform = (url.searchParams.get('platform') ?? '').trim().toLowerCase();
      const kind = (url.searchParams.get('kind') ?? '').trim();
      const limit = Number(url.searchParams.get('limit') ?? 50);
      const filtered = state.communityActivity
        .filter((e) => !platform || e.platform.toLowerCase() === platform)
        .filter((e) => !kind || e.kind === kind)
        .slice(0, Number.isFinite(limit) && limit > 0 ? limit : 50);
      return json(route, { items: filtered });
    }
    if (key === 'GET /community/settings') {
      return json(route, {
        data: state.communityConfig,
        version: state.communityConfigVersion,
      });
    }
    if (key === 'GET /community/backend/status') {
      return json(route, {
        enabled: state.communityConfig.backend.enabled,
        configured: Boolean(state.communityConfig.backend.baseUrl),
        hasApiKey: false,
        baseUrl: state.communityConfig.backend.baseUrl,
        allowLocalVouchers: state.communityConfig.backend.allowLocalVouchers,
        syncUtmCampaigns: state.communityConfig.backend.syncUtmCampaigns,
        syncIntervalMinutes: state.communityConfig.backend.syncIntervalMinutes,
        allowPrivate: state.communityConfig.backend.allowPrivate,
        campaignsSynced: 0,
        utmCampaignsSynced: 0,
      });
    }
    if (key === 'PUT /community/backend/key') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen den Backend API-Key setzen.');
      }
      const apiKey = typeof b['apiKey'] === 'string' ? b['apiKey'].trim() : '';
      return json(route, { ok: true, hasApiKey: Boolean(apiKey) });
    }
    if (key === 'POST /community/backend/test') {
      if (state.user.role !== 'ADMIN') {
        return error(route, 403, 'forbidden', 'Nur Admins dürfen die Backend-Verbindung testen.');
      }
      return json(route, {
        ok: true,
        campaignsFound: 1,
        latencyMs: 42,
        message: 'Verbindung erfolgreich',
      });
    }
    if (key === 'POST /community/backend/sync') {
      if (state.user.role !== 'ADMIN' && state.user.role !== 'EDITOR') {
        return error(route, 403, 'forbidden', 'Keine Berechtigung für die Synchronisierung.');
      }
      return json(route, {
        ok: true,
        campaignsSynced: 1,
        utmCampaignsSynced: 1,
        syncedAt: NOW,
        message: '1 Kampagne synchronisiert',
      });
    }
    if (key === 'PUT /community/settings') {
      if (state.user.role !== 'ADMIN') {
        return error(
          route,
          403,
          'forbidden',
          'Nur Admins dürfen Community-Einstellungen speichern.',
        );
      }
      const version = typeof b['version'] === 'number' ? b['version'] : 0;
      if (version !== 0 && version !== state.communityConfigVersion) {
        return error(
          route,
          409,
          'version_conflict',
          'Der Datensatz wurde inzwischen geändert. Lade ihn neu.',
        );
      }
      if (!b['data'] || typeof b['data'] !== 'object') {
        return error(route, 400, 'invalid', 'Gib die Community-Einstellungen an.');
      }
      state.communityConfig = structuredClone(b['data'] as MockCommunityConfig);
      state.communityConfigVersion += 1;
      return json(route, {
        data: state.communityConfig,
        version: state.communityConfigVersion,
      });
    }
    if (key === 'POST /community/discord/dm-test') {
      if (state.user.role !== 'ADMIN' && state.user.role !== 'EDITOR') {
        return error(route, 403, 'forbidden', 'Nur Redaktion und Admins dürfen Test-DMs senden.');
      }
      const userId = String(b['userId'] ?? '').trim();
      const message = String(b['message'] ?? '').trim();
      if (!/^\d{1,32}$/.test(userId)) {
        return error(route, 400, 'invalid', 'Gib eine gültige Discord-Benutzer-ID (Snowflake) an.');
      }
      if (!message) {
        return error(route, 400, 'invalid', 'Gib eine Testnachricht an.');
      }
      state.communityActivity.unshift({
        id: nextId('activity', 'act'),
        platform: 'discord',
        kind: 'dm_test',
        action: 'dm_test',
        externalUserId: userId,
        username: '',
        channelId: '',
        refId: '',
        outcome: 'dm_sent',
        detail: 'Test-DM erfolgreich zugestellt',
        latencyMs: 120,
        createdAt: NOW,
      });
      return json(route, { ok: true });
    }
    if (key === 'POST /community/discord/react-test') {
      if (state.user.role !== 'ADMIN' && state.user.role !== 'EDITOR') {
        return error(
          route,
          403,
          'forbidden',
          'Nur Redaktion und Admins dürfen Test-Reaktionen auslösen.',
        );
      }
      const channelId = String(b['channelId'] ?? '').trim();
      const messageId = String(b['messageId'] ?? '').trim();
      const emojis = Array.isArray(b['emojis'])
        ? (b['emojis'] as unknown[]).map((e) => String(e ?? '').trim()).filter(Boolean)
        : [];
      if (!/^\d{1,32}$/.test(channelId)) {
        return error(route, 400, 'invalid', 'Gib eine gültige Discord-Kanal-ID (Snowflake) an.');
      }
      if (!/^\d{1,32}$/.test(messageId)) {
        return error(
          route,
          400,
          'invalid',
          'Gib eine gültige Discord-Nachrichten-ID (Snowflake) an.',
        );
      }
      if (emojis.length === 0 || emojis.length > 10) {
        return error(route, 400, 'invalid', 'Gib zwischen 1 und 10 Emojis an.');
      }
      state.communityActivity.unshift({
        id: nextId('activity', 'act'),
        platform: 'discord',
        kind: 'react_test',
        action: 'react_test',
        externalUserId: '',
        username: '',
        channelId,
        refId: messageId,
        outcome: 'ok',
        detail: `Test-Reaktionen gesetzt (${emojis.length})`,
        latencyMs: 95,
        createdAt: NOW,
      });
      return json(route, { ok: true, applied: emojis });
    }

    state.unhandled.push(key);
    return error(route, 404, 'not_found', `Nicht im Mock: ${key}`);
  });

  return state;
}
