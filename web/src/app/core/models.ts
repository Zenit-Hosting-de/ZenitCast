import { JsonSchema } from './schema-form';

/**
 * Types of the ZenitCast REST API (docs/API.md). Field names mirror the Go
 * package internal/domain. IDs are UUID strings, times RFC 3339 strings in UTC.
 */

export type Role = 'ADMIN' | 'EDITOR' | 'REVIEWER';

export interface User {
  id: string;
  username: string;
  displayName: string;
  role: Role;
  active: boolean;
  createdAt: string;
  lastLoginAt?: string;
}

export interface SessionInfo {
  user: User;
  csrfToken: string;
}

export interface SetupStatus {
  setupRequired: boolean;
}

export interface SetupRequest {
  setupKey: string;
  username: string;
  displayName: string;
  password: string;
}

export interface CreateUserRequest {
  username: string;
  displayName: string;
  password: string;
  role: Role;
}

export interface UpdateUserRequest {
  displayName?: string;
  role?: Role;
  active?: boolean;
  password?: string;
}

export interface ConfigDocument {
  key: string;
  version: number;
  data: unknown;
  updatedBy: string;
  updatedAt: string;
}

export interface ConfigHistoryEntry {
  version: number;
  changedBy: string;
  changedAt: string;
  comment?: string;
}

export interface ConfigExport {
  documents: Record<string, unknown>;
}

export interface AuditEntry {
  id: string;
  actor: string;
  action: string;
  targetType: string;
  targetId: string;
  details?: unknown;
  createdAt: string;
}

export type AdapterHealth =
  'NOT_INSTALLED' | 'NOT_LOGGED_IN' | 'UP' | 'PAUSED' | 'UNREACHABLE' | 'DISABLED';

export interface AdapterState {
  adapter: string;
  installedVersion?: string;
  installConfirmedBy?: string;
  installConfirmedAt?: string;
  health: AdapterHealth;
  pausedUntil?: string;
  pauseReason?: string;
  lastProbeAt?: string;
  /** Redacted reason of the last probe that did not find the adapter UP. */
  lastProbeMessage?: string;
  updatedAt: string;
}

export interface Adapter {
  id: string;
  displayName: string;
  preset: string;
  enabled: boolean;
  state: AdapterState;
  vendor: { name: string; termsUrl: string };
}

export interface SessionStarted {
  sessionId: string;
}

export interface AdapterStats {
  adapter: string;
  calls: number;
  success: number;
  errors: number;
  limit: number;
  timeouts: number;
  avgDurationMs: number;
}

export type LLMCallStatus = 'SUCCESS' | 'INVALID_JSON' | 'TIMEOUT' | 'LIMIT' | 'AUTH' | 'ERROR';

export interface LLMCall {
  id: string;
  jobId: string;
  task: string;
  adapter: string;
  model?: string;
  attempt: number;
  isCorrection: boolean;
  prompt: string;
  responseRaw: string;
  responseJson?: unknown;
  stderrExcerpt?: string;
  status: LLMCallStatus;
  error?: string;
  durationMs: number;
  createdAt: string;
}

export type LLMJobStatus = 'QUEUED' | 'RUNNING' | 'DONE' | 'FAILED';

export interface LLMJob {
  id: string;
  task: string;
  status: LLMJobStatus;
  strategy: string;
  request: unknown;
  result?: unknown;
  correlation?: unknown;
  createdAt: string;
  finishedAt?: string;
}

/** Message on the WebSocket of a CLI session. */
export type SessionMessage = { type: 'output'; text: string } | { type: 'exit'; code: number };

export interface Source {
  id: string;
  type: string;
  name: string;
  config: unknown;
  enabled: boolean;
  /** Go time.Duration: nanoseconds. */
  pollInterval: number;
  autoGenerateIdeas: boolean;
  autoApprove: boolean;
  defaultCampaignId?: string;
  targetPlatforms: string[];
  lastPolledAt?: string;
  lastError?: string;
  /** Whether an access key is stored. The key itself is never returned. */
  accessKeySet?: boolean;
  /** Context feeds only: number of background knowledge entries not expired by validUntil. */
  contextCount?: number;
  /** Context feeds only: time of the last stored snapshot; absent before the first successful poll. */
  contextUpdatedAt?: string;
}

export type SourceInput = Omit<
  Source,
  'id' | 'lastPolledAt' | 'lastError' | 'accessKeySet' | 'contextCount' | 'contextUpdatedAt'
> & {
  /** Write-only, context feeds only: a string sets or replaces the key, null removes it, absent keeps it. */
  accessKey?: string | null;
};

/** One background knowledge entry of a context feed (GET /api/sources/{id}/context). */
export interface SourceContextEntry {
  id: string;
  title: string;
  text: string;
  url?: string;
  validUntil?: string;
  /** False once validUntil has passed; inactive entries are not used in prompts. */
  active: boolean;
}

/** Answer of GET /api/sources/{id}/context; updatedAt is null before the first successful poll. */
export interface SourceContext {
  entries: SourceContextEntry[];
  updatedAt: string | null;
}

/** Entry of GET /api/sources/types; schema is the JSON schema of the config, if the type has one. */
export interface SourceType {
  type: string;
  schema?: JsonSchema;
}

export interface SourceItem {
  id: string;
  sourceId: string;
  externalId: string;
  title: string;
  url: string;
  summary: string;
  content: string;
  publishedAt?: string;
  createdAt: string;
}

export type IdeaStatus = 'NEW' | 'ACCEPTED' | 'DISCARDED';

export interface Idea {
  id: string;
  sourceItemId?: string;
  campaignId?: string;
  title: string;
  angle: string;
  notes: string;
  status: IdeaStatus;
  origin: 'LLM' | 'MANUAL';
  llmJobId?: string;
  createdBy: string;
  createdAt: string;
}

export interface ManualIdeaRequest {
  title: string;
  angle: string;
  notes: string;
  campaignId?: string;
  targetUrl?: string;
  platforms: string[];
}

export interface AcceptIdeaResult {
  postId: string;
  jobIds: string[];
  /** Disabled target platforms of the source that got no draft. */
  skippedPlatforms?: string[];
}

export interface Post {
  id: string;
  ideaId: string;
  campaignId?: string;
  targetUrl: string;
  createdAt: string;
}

export type DraftStatus =
  | 'DRAFT'
  | 'IN_REVIEW'
  | 'APPROVED'
  | 'REJECTED'
  | 'SCHEDULED'
  | 'PUBLISHING'
  | 'PUBLISHED'
  | 'FAILED';

export interface Warning {
  code: string;
  message: string;
}

export interface PlatformDraft {
  id: string;
  postId: string;
  platform: string;
  accountId?: string;
  variantNo: number;
  adapter: string;
  llmJobId?: string;
  text: string;
  hashtags: string[];
  linkUrl: string;
  media?: unknown;
  options?: DiscordDraftOptionsWrapper | Record<string, unknown>;
  status: DraftStatus;
  version: number;
  approvedVersion?: number;
  selected: boolean;
  warnings: Warning[];
  createdAt: string;
  updatedAt: string;
  updatedBy: string;
}

export interface DraftListItem extends PlatformDraft {
  post: Post;
  idea: Idea;
}

/** A row of GET /api/drafts?view=summary: only what the review list shows. */
export interface DraftSummary {
  id: string;
  postId: string;
  platform: string;
  variantNo: number;
  adapter: string;
  status: DraftStatus;
  version: number;
  selected: boolean;
  /** The first 100 characters of the text, with "…" when cut. */
  excerpt: string;
  warningCount: number;
  /**
   * The saved text is longer than the platform (or the draft's account)
   * allows, by the same validation as GET /api/drafts/{id}.
   */
  overLimit: boolean;
  updatedAt: string;
  ideaId: string;
  ideaTitle: string;
}

export interface DraftSummaryPage {
  items: DraftSummary[];
  /** More drafts match than the limit. */
  hasMore: boolean;
}

export interface ReviewEvent {
  id: string;
  draftId: string;
  actor: string;
  action: string;
  fromStatus: DraftStatus;
  toStatus: DraftStatus;
  comment: string;
  draftVersion: number;
  createdAt: string;
}

export interface DraftDetail {
  draft: PlatformDraft;
  post: Post;
  idea: Idea;
  variants: PlatformDraft[];
  events: ReviewEvent[];
  validation: Warning[];
  publishedUrl?: string;
}

export interface DraftPatch {
  text?: string;
  hashtags?: string[];
  linkUrl?: string;
  accountId?: string;
  options?: Record<string, unknown>;
  /** Version the edit is based on; the server answers 409 if the draft changed meanwhile. */
  version?: number;
}

export interface ScheduleRequest {
  plannedAt?: string;
  useNextSlot?: boolean;
  immediate?: boolean;
  rrule?: string;
  until?: string;
  maxCount?: number;
}

export type ScheduleStatus = 'PLANNED' | 'DUE' | 'DONE' | 'CANCELLED' | 'FAILED';

export interface ScheduleEntry {
  id: string;
  draftId: string;
  recurrenceId?: string;
  plannedAt: string;
  status: ScheduleStatus;
  createdAt: string;
}

export type PublicationStatus = 'PENDING' | 'PUBLISHED' | 'FAILED';

export interface Publication {
  id: string;
  scheduleEntryId: string;
  draftId: string;
  platform: string;
  accountId: string;
  externalPostId?: string;
  externalUrl?: string;
  status: PublicationStatus;
  attempts: number;
  lastError?: string;
  publishedAt?: string;
  /** When the publication was created, right before its first attempt. */
  createdAt: string;
}

export interface ScheduleListItem extends ScheduleEntry {
  draft: PlatformDraft;
  publication?: Publication;
}

export interface TimeSlot {
  id: string;
  platform: string;
  accountId?: string;
  /** 0 = Sunday, as Go time.Weekday. */
  weekday: number;
  localTime: string;
  timezone: string;
  active: boolean;
}

export interface PlatformInfo {
  id: string;
  displayName: string;
  capabilities: Record<string, unknown>;
  auth: PlatformAuth;
}

/** How accounts of a platform are connected. */
export type PlatformAuth = 'webhook' | 'oauth' | 'app-password';

/** OAuth app of a platform (GET/PUT /api/platforms/{platform}/oauth-client); the secret is write-only. */
export interface OAuthClientInfo {
  clientId: string;
  configured: boolean;
  redirectUri: string;
}

export interface OAuthClientInput {
  clientId: string;
  /** Omit to keep the stored secret. */
  clientSecret?: string;
}

export interface PlatformAccount {
  id: string;
  platform: string;
  displayName: string;
  settings: Record<string, unknown>;
  tokenExpiresAt?: string;
  status: string;
  createdAt: string;
}

export interface WebhookAccountRequest {
  platform: string;
  displayName: string;
  settings: Record<string, unknown>;
  credentials: { webhookUrl: string };
}

/** Bluesky: identifier (handle or DID) + app password; settings.service optionally selects the PDS. */
export interface AppPasswordAccountRequest {
  platform: string;
  displayName: string;
  settings: { service?: string };
  credentials: { identifier: string; appPassword: string };
}

export interface OAuthStartRequest {
  displayName: string;
  /** Platform-specific settings, e.g. instanceUrl for Mastodon. */
  settings: Record<string, unknown>;
}

export interface AccountTestResult {
  ok: boolean;
  message: string;
}

export interface Campaign {
  id: string;
  slug: string;
  name: string;
  description: string;
  startsAt?: string;
  endsAt?: string;
  active: boolean;
}

/** Campaign fields to save; null clears the start or end. */
export type CampaignInput = Omit<Campaign, 'id' | 'startsAt' | 'endsAt'> & {
  startsAt?: string | null;
  endsAt?: string | null;
};

export interface PlatformReport {
  platform: string;
  posts: number;
  likes: number;
  shares: number;
  comments: number;
  impressions: number;
  clicks: number;
  /**
   * Kinds of impression numbers summed in `impressions` where the platform
   * names them (Meta: `views` or `impressions`); two entries mean a mixed sum.
   */
  impressionMetrics?: string[];
}

/** Latest metric snapshot of a publication (fields missing when the platform does not report them). */
export interface ReportMetrics {
  fetchedAt: string;
  impressions?: number;
  reach?: number;
  likes?: number;
  shares?: number;
  comments?: number;
  clicks?: number;
}

/** One published post of a campaign report (`CampaignReport.posts`). */
export interface ReportPost {
  publication: Publication;
  draftText: string;
  ideaTitle: string;
  metrics?: ReportMetrics;
}

export interface CampaignReport {
  campaign: Campaign;
  /** Sums over all published posts of the campaign. */
  byPlatform: PlatformReport[];
  /** One page of posts, newest first: `offset`, `limit` of `totalPosts`. */
  posts: ReportPost[];
  totalPosts: number;
  offset: number;
  limit: number;
}

export interface Dashboard {
  pendingReview: number;
  /** All PLANNED and DUE schedule entries. */
  scheduled: number;
  /** The next few of them (preview list). */
  scheduledNext: ScheduleListItem[];
  failed: number;
  adapters: Adapter[];
  recentPublications: Publication[];
  /** Whether a worker sent a heartbeat recently. */
  workerAlive: boolean;
  /** LLM jobs QUEUED or RUNNING. */
  runningJobs: number;
  /** LLM jobs FAILED in the last 7 days. */
  failedJobs: number;
  /** Schedule entries in status FAILED. */
  failedEntries?: number;
  /** Ideas in status NEW. */
  newIdeas: number;
  /** Platform accounts with status "connected". */
  accountsConnected: number;
  /** Number of sources (enabled or not). */
  sources: number;
}

/** One schema violation returned with status 422. */
export interface ValidationDetail {
  path: string;
  message: string;
}

export type MediaKind = 'image' | 'video' | 'audio';
export type MediaStatus = 'queued' | 'generating' | 'ready' | 'failed';
export type MediaSource = 'ai' | 'mcp' | 'upload' | 'mux';
export type MediaAudioMode = 'none' | 'tts' | 'sfx' | 'music';
export type ReelAudioMode = '' | 'voiceover' | 'voiceover_bed' | 'silence' | 'ambient';

export interface PiperVoiceInfo {
  id: string;
  name: string;
  language: string;
  gender: string;
  quality: string;
  description: string;
  installed: boolean;
  sizeBytes: number;
}

export interface PiperStatus {
  installed: boolean;
  binaryPath?: string;
  arch?: string;
  defaultVoiceId: string;
  voices: PiperVoiceInfo[];
  installing: boolean;
  error?: string;
}

export interface PiperInstallRequest {
  voiceId?: string;
}

export interface PiperPreviewRequest {
  text?: string;
  voiceId?: string;
}

export interface MediaVoiceoverRequest {
  script?: string;
  voiceId?: string;
  provider?: string;
  audioMode?: 'voiceover' | 'voiceover_bed';
}

/** Generated, uploaded or muxed media asset attached to a draft. */
export interface MediaAsset {
  id: string;
  draftId: string;
  kind: MediaKind;
  status: MediaStatus;
  source: MediaSource;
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
  audioMode?: MediaAudioMode;
  sourceAssetId?: string;
  attachedAudioAssetId?: string;
  mimeType?: string;
  sizeBytes: number;
  width?: number;
  height?: number;
  durationMs?: number;
  sha256?: string;
  selected: boolean;
  sortOrder: number;
  error?: string;
  costHint?: string;
  jobId?: string;
  createdBy?: string;
  createdAt: string;
  updatedAt: string;
  stage?: string;
  progressPct?: number;
  events?: MediaProgressEvent[];
}

/** One timestamped step recorded while generating or suggesting media. */
export interface MediaProgressEvent {
  timestamp: string;
  stage: string;
  level: string;
  message: string;
  durationMs?: number;
  progressPct?: number;
  attempt?: number;
}

/** Summary entry returned by GET /api/media/logs. */
export interface MediaActivityEntry {
  assetId: string;
  draftId: string;
  kind: MediaKind;
  status: MediaStatus;
  source: MediaSource;
  stage?: string;
  progressPct?: number;
  provider?: string;
  model?: string;
  error?: string;
  durationMs?: number;
  createdBy?: string;
  createdAt: string;
  updatedAt: string;
  events?: MediaProgressEvent[];
}

/** Query filters for GET /api/media/logs. */
export interface MediaLogsFilter {
  draftId?: string;
  status?: string;
  kind?: string;
  limit?: number;
}

/** Result of POST /api/media/providers/{id}/test. */
export interface MediaProviderTestResult {
  provider: string;
  ok: boolean;
  authMode?: string;
  latencyMs: number;
  message: string;
  models?: string[];
}

/** Result of GET /api/media/providers/{id}/account. */
export interface MediaProviderAccountInfo {
  provider: string;
  connected: boolean;
  scopedKey?: boolean;
  tier?: string;
  status?: string;
  characterCount?: number;
  characterLimit?: number;
  remainingChars?: number;
  nextResetAt?: string;
  voiceLimit?: number;
}

export type MediaProviderAuthType = 'api-key' | 'oauth' | 'cli' | 'none';

/** Direct media generation provider metadata from GET /api/media/capabilities. */
export interface MediaProviderInfo {
  id: string;
  displayName: string;
  enabled: boolean;
  configured: boolean;
  authType?: MediaProviderAuthType;
  kinds: MediaKind[];
  models?: string[] | Record<string, string[]>;
  aspectRatios?: string[];
  maxDurationSeconds?: number;
  supportsImageToVideo: boolean;
  supportsVoices: boolean;
  allowPrivate: boolean;
  error?: string;
}

/**
 * Returns model names for a provider, supporting both flat string arrays and
 * per-kind maps (`Record<string, string[]>`).
 */
export function providerModels(
  models: string[] | Record<string, string[]> | undefined | null,
  kind?: string,
): string[] {
  if (!models) {
    return [];
  }
  if (Array.isArray(models)) {
    return models;
  }
  if (kind && Array.isArray(models[kind])) {
    return models[kind];
  }
  const seen = new Set<string>();
  const out: string[] = [];
  for (const list of Object.values(models)) {
    if (!Array.isArray(list)) {
      continue;
    }
    for (const m of list) {
      if (m && !seen.has(m)) {
        seen.add(m);
        out.push(m);
      }
    }
  }
  return out;
}

/** Single discovered tool exposed by an MCP server. */
export interface MCPToolInfo {
  name: string;
  description?: string;
  kind: MediaKind;
  allowed: boolean;
  inputSchema?: unknown;
}

/** Health, probe state and discovered tools of a configured MCP server. */
export interface MCPServerStatus {
  id: string;
  name: string;
  enabled: boolean;
  transport: string;
  configured: boolean;
  healthy: boolean;
  message?: string;
  probedAt?: string;
  tools?: MCPToolInfo[];
  allowedTools?: string[];
  allowPrivate: boolean;
}

/** Voice offered by a TTS-capable media provider. */
export interface MediaVoice {
  id: string;
  name: string;
  language?: string;
  previewUrl?: string;
  labels?: Record<string, string>;
}

/** Answer of GET /api/media/capabilities. */
export interface MediaCapabilities {
  providers: MediaProviderInfo[];
  mcpServers: MCPServerStatus[];
  ffmpegAvailable: boolean;
}

export interface MediaPromptRequest {
  kind: MediaKind;
  includeVoiceover?: boolean;
  style?: string;
}

export interface MediaPromptSuggestion {
  prompt: string;
  negativePrompt?: string;
  altText: string;
  aspectRatio?: string;
  voiceoverScript?: string;
  durationSeconds?: number;
}

export interface MediaGenerateRequest {
  kind: MediaKind;
  provider?: string;
  model?: string;
  mcpServerId?: string;
  mcpTool?: string;
  prompt: string;
  negativePrompt?: string;
  altText?: string;
  aspectRatio?: string;
  durationSeconds?: number;
  sourceAssetId?: string;
  voiceId?: string;
  audioMode?: MediaAudioMode;
  attachAudioAssetId?: string;
  muxWithVideo?: boolean;
  voiceoverScript?: string;
  voiceProvider?: string;
  reelAudioMode?: ReelAudioMode;
  params?: Record<string, unknown>;
}

export interface MediaGenerateResult {
  asset: MediaAsset;
  jobId: string;
}

export interface MediaPatch {
  altText?: string;
  selected?: boolean;
  sortOrder?: number;
}

export interface MCPServerSecretRequest {
  token?: string;
  headers?: Record<string, string>;
  env?: Record<string, string>;
}

export type StorageBackend = 'local' | 's3' | 'hybrid';

export interface BrowserCaptureStatus {
  enabled: boolean;
  cdpConfigured: boolean;
  authMode: string;
  siteBaseUrl: string;
  apiBaseUrl: string;
  loginEmail?: string;
  loginUrl?: string;
  allowPrivate: boolean;
  allowedHosts: string[];
  maskPii: boolean;
  hasSyntheticToken: boolean;
  hasLoginPassword: boolean;
  hasCookieHeader: boolean;
}

export interface BrowserCaptureCredentialsRequest {
  syntheticToken?: string;
  loginPassword?: string;
  cookieHeader?: string;
}

export interface BrowserCaptureTestRequest {
  url?: string;
  authMode?: string;
}

export interface BrowserCaptureTestResult {
  ok: boolean;
  url: string;
  displayPath?: string;
  title?: string;
  authenticated: boolean;
  width?: number;
  height?: number;
  durationMs: number;
  error?: string;
}

/** Current media storage status from GET /api/media/storage/status. */
export interface StorageStatus {
  backend: StorageBackend;
  configured: boolean;
  bucket?: string;
  endpoint?: string;
  region?: string;
  prefix?: string;
  retentionDays: number;
  localMirror?: boolean;
  healthy?: boolean;
  message?: string;
}

/** Result of POST /api/media/storage/test. */
export interface StorageProbeResult {
  ok: boolean;
  backend: string;
  latencyMs: number;
  message: string;
}

/** Write-only credentials body for PUT /api/media/storage/credentials. */
export interface StorageCredentialsRequest {
  accessKeyId: string;
  secretAccessKey: string;
  sessionToken?: string;
}

export type AutopilotMediaKind = 'auto' | 'none' | 'image' | 'video' | 'audio';
export type AutopilotTrigger = 'schedule' | 'manual';
export type AutopilotRunStatus = 'running' | 'completed' | 'skipped' | 'failed';

export interface TopPost {
  publicationId: string;
  draftId: string;
  platform: string;
  externalUrl?: string;
  publishedAt: string;
  textSnippet: string;
  mediaKind: string;
  provider?: string;
  model?: string;
  hashtags: string[];
  impressions: number;
  reach: number;
  likes: number;
  shares: number;
  comments: number;
  saves?: number;
  clicks: number;
  score: number;
  engagementRate: number;
  format?: string;
  formatLabel?: string;
  pillarId?: string;
  pillarName?: string;
  fetchedAt?: string;
}

export interface InsightsFilter {
  days?: number;
  platform?: string;
}

export type InsightsExportFormat = 'csv' | 'json';

export interface InsightsKPIs {
  posts: number;
  postsWithMetrics?: number;
  reach: number;
  impressions: number;
  likes: number;
  comments: number;
  shares: number;
  saves: number;
  clicks: number;
  engagements: number;
  engagementRate: number;
  avgScore: number;
}

export interface InsightsDeltas {
  postsPct?: number;
  reachPct?: number;
  impressionsPct?: number;
  engagementsPct?: number;
  engagementRatePp?: number;
  likesPct?: number;
  commentsPct?: number;
  sharesPct?: number;
  savesPct?: number;
  clicksPct?: number;
}

export interface TrendSeriesPoint {
  date: string;
  posts: number;
  reach: number;
  impressions: number;
  engagements: number;
  engagementRate: number;
  avgScore: number;
}

export interface FormatPerformance {
  format: string;
  label: string;
  model?: string;
  posts: number;
  reach: number;
  impressions: number;
  engagements: number;
  avgScore: number;
  medianScore: number;
  avgEngagementRate: number;
  medianEngagementRate: number;
  avgReach: number;
  medianReach: number;
}

export interface InsightsOverview {
  windowDays: number;
  platform?: string;
  timezone: string;
  granularity: 'day' | 'week';
  generatedAt: string;
  sampleSize: number;
  lowSampleWarning: boolean;
  postsWithMetrics?: number;
  lastMetricFetchedAt?: string;
  current: InsightsKPIs;
  previous: InsightsKPIs;
  deltas: InsightsDeltas;
  topFormat?: FormatPerformance;
  series: TrendSeriesPoint[];
}

export interface PillarPerformance {
  pillarId: string;
  pillarName: string;
  posts: number;
  sharePct: number;
  reach: number;
  impressions: number;
  engagements: number;
  avgScore: number;
  medianScore: number;
  avgEngagementRate: number;
  medianEngagementRate: number;
}

export interface HeatmapSlot {
  /** 0 = Sunday .. 6 = Saturday (Go time.Weekday). */
  weekday: number;
  /** 0..23 in Europe/Berlin. */
  hour: number;
  posts: number;
  avgScore: number;
  medianScore: number;
  avgEngagementRate: number;
  avgReach: number;
}

export interface MediaCostHintCount {
  provider: string;
  costHint: string;
  count: number;
}

export interface PipelineHealthStats {
  totalPublications: number;
  publishedCount: number;
  failedCount: number;
  pendingCount: number;
  successRate: number;
  errorRate: number;
  avgMediaDurationMs: number;
  mediaReadyCount: number;
  mediaFailedCount: number;
  mediaCostHints: MediaCostHintCount[];
  llmTotalCalls: number;
  llmSuccessRate: number;
  llmAvgDurationMs: number;
  llmTotalCharsIn: number;
  llmTotalCharsOut: number;
}

export interface InsightsBreakdown {
  windowDays: number;
  platform?: string;
  timezone: string;
  generatedAt: string;
  byFormat: FormatPerformance[];
  byPillar: PillarPerformance[];
  byPlatform?: PlatformBreakdown[];
  byHashtag?: HashtagBreakdown[];
  heatmap: HeatmapSlot[];
  pipelineHealth: PipelineHealthStats;
}

export interface InsightsSyncResult {
  checked: number;
  stored: number;
  skipped: number;
  errors: number;
  cooldownSeconds?: number;
  durationMs: number;
  syncedAt: string;
}

export type RecommendationSeverity = 'info' | 'success' | 'warning';

export interface RecommendationItem {
  id: string;
  category: string;
  severity: RecommendationSeverity;
  title: string;
  detail: string;
  metric?: string;
  sampleSize: number;
}

export type PostAnomalyDirection = 'high' | 'low';

export interface PostAnomaly {
  publicationId: string;
  draftId: string;
  platform: string;
  format: string;
  textSnippet: string;
  direction: PostAnomalyDirection;
  score: number;
  medianScore: number;
  ratio: number;
  publishedAt: string;
}

export interface InsightsRecommendations {
  windowDays: number;
  platform?: string;
  generatedAt: string;
  sampleSize: number;
  minRecommendedSample: number;
  lowSampleWarning: boolean;
  items: RecommendationItem[];
  topPosts: TopPost[];
  flopPosts: TopPost[];
  anomalies: PostAnomaly[];
}

export interface PlatformPerformance {
  platform: string;
  posts: number;
  postsWithMetrics?: number;
  reach?: number;
  impressions?: number;
  engagements?: number;
  avgScore: number;
  medianScore?: number;
  avgEngagementRate?: number;
  medianEngagementRate?: number;
  avgReach?: number;
  medianReach?: number;
}

export type PlatformBreakdown = PlatformPerformance;

export interface MediaKindPerformance {
  mediaKind: string;
  posts: number;
  impressions: number;
  engagements: number;
  avgScore: number;
  avgEngagementRate: number;
}

export interface ProviderPerformance {
  provider: string;
  posts: number;
  impressions: number;
  engagements: number;
  avgScore: number;
}

export interface HashtagPerformance {
  tag: string;
  posts: number;
  postsWithMetrics?: number;
  reach?: number;
  impressions?: number;
  engagements?: number;
  totalEngagements?: number;
  avgScore: number;
  medianScore?: number;
  avgEngagementRate?: number;
  medianEngagementRate?: number;
  avgReach?: number;
  medianReach?: number;
}

export type HashtagBreakdown = HashtagPerformance;

export interface BestTimeSlot {
  weekday: number;
  hour: number;
  posts: number;
  avgScore: number;
}

export interface DailyTrendPoint {
  date: string;
  posts: number;
  impressions: number;
  engagements: number;
  avgScore: number;
}

export interface PostInsightsReport {
  windowDays: number;
  platform?: string;
  generatedAt: string;
  totalPosts: number;
  totalImpressions: number;
  totalEngagements: number;
  avgScore: number;
  topPosts: TopPost[];
  byPlatform: PlatformPerformance[];
  byMediaKind: MediaKindPerformance[];
  byProvider: ProviderPerformance[];
  topHashtags: HashtagPerformance[];
  bestTimes: BestTimeSlot[];
  dailyTrend: DailyTrendPoint[];
  recommendations: string[];
}

export interface AutopilotRun {
  id: string;
  runDate: string;
  trigger: AutopilotTrigger;
  status: AutopilotRunStatus;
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
}

export interface AutopilotStatus {
  enabled: boolean;
  dailyTime: string;
  timezone: string;
  lookbackDays: number;
  maxPostsPerDay: number;
  targetPlatforms: string[];
  preferredMediaKind: AutopilotMediaKind;
  includeAudio: boolean;
  autoApprove: boolean;
  autoSchedule: boolean;
  lastRun?: AutopilotRun;
  nextRunAt?: string;
  recentRuns: AutopilotRun[];
}

export interface AutopilotRunRequest {
  force?: boolean;
  platforms?: string[];
  mediaKind?: AutopilotMediaKind;
  includeAudio?: boolean;
  topicHint?: string;
  pillarId?: string;
  eventId?: string;
}

export type UpcomingEventSource = 'seasonal' | 'zenit-hosting' | 'merged';
export type UpcomingEventKind =
  'holiday' | 'promotion' | 'campaign' | 'broadcast' | 'game_release' | 'status';
export type UpcomingEventStatus = 'today' | 'active' | 'upcoming';

export interface UpcomingEvent {
  id: string;
  slug: string;
  title: string;
  source: UpcomingEventSource;
  kind: UpcomingEventKind;
  theme: string;
  status: UpcomingEventStatus;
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

export interface UpcomingEventsResponse {
  generatedAt: string;
  timezone: string;
  activeCount: number;
  events: UpcomingEvent[];
}

export type GoogleAuthMode = 'oauth' | 'api-key' | 'none';

/** Single-account Google Flow OAuth/API-Key connection status (GET /api/media/google/oauth/status). */
export interface GoogleOAuthStatus {
  connected: boolean;
  email?: string;
  displayName?: string;
  authMode: GoogleAuthMode;
  clientConfigured: boolean;
  redirectUri: string;
  gcpProjectId?: string;
  gcpLocation?: string;
  expiresAt?: string;
  models: {
    image: string[];
    video: string[];
  };
}

/** OAuth client & optional Vertex AI settings (PUT /api/media/google/oauth/client). */
export interface GoogleOAuthClientRequest {
  clientId: string;
  /** Write-only: omit to keep the stored secret. */
  clientSecret?: string;
  gcpProjectId?: string;
  gcpLocation?: string;
}

export interface GoogleOAuthClientResponse {
  clientId: string;
  configured: boolean;
  redirectUri: string;
}

export type VisualRealismPreset =
  | ''
  | 'none'
  | 'photorealistic'
  | 'reel-cinematic'
  | 'editorial'
  | 'product-studio'
  | 'social-graphic';

/** 1-click Nano Banana → Veo pipeline request (POST /api/drafts/{id}/media/google-flow). */
export interface GoogleFlowRequest {
  imagePrompt: string;
  videoPrompt: string;
  negativePrompt?: string;
  altText?: string;
  imageModel?: string;
  videoModel?: string;
  keyframeProvider?: string;
  videoProvider?: string;
  visualPreset?: VisualRealismPreset;
  reelMode?: boolean;
  aspectRatio?: string;
  durationSeconds?: number;
  generateAudio?: boolean;
  referenceAssetId?: string;
}

export interface GoogleFlowResult {
  keyframeAsset: MediaAsset;
  videoAsset: MediaAsset;
  jobId: string;
}

/** Semantic color roles extracted from brand visuals. */
export interface BrandColorRoles {
  background?: string;
  surface?: string;
  accent?: string;
  text?: string;
}

/** One analyzed post sample returned by the brand style importer. */
export interface BrandStyleSample {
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

/** Extracted or edited brand visual & editorial style profile. */
export interface BrandStyleProfile {
  sourceAccountId?: string;
  sourcePlatform?: string;
  sourceHandle?: string;
  sampleCount: number;
  analyzedImages: number;
  visualStyle: string;
  colorPalette: string[];
  lightingMood?: string;
  composition?: string;
  layoutPattern?: string;
  graphicStyle?: string;
  typographyStyle?: string;
  textOverlayStyle?: string;
  backgroundStyle?: string;
  videoStyle?: string;
  visualElements?: string[];
  colorRoles?: BrandColorRoles;
  imagePromptGuide?: string;
  videoPromptGuide?: string;
  visionAnalyzedImages?: number;
  visionProvider?: string;
  imageCount?: number;
  videoCount?: number;
  carouselCount?: number;
  preferredAspectRatio?: string;
  preferredMediaKind?: string;
  tone?: string;
  writingStyle?: string;
  emojiUsage?: string;
  ctaStyle?: string;
  signatureHashtags: string[];
  doRules: string[];
  dontRules: string[];
  topSamples: BrandStyleSample[];
  importedAt: string;
}

/** Connected social account eligible for brand style import. */
export interface StyleImportAccount {
  id: string;
  platform: string;
  target?: string;
  displayName: string;
  handle?: string;
  status: string;
  recommended?: boolean;
}

/** Answer of GET /api/media/style. */
export interface BrandStyleState {
  profile?: BrandStyleProfile;
  brandVisualStyle: string;
  accounts: StyleImportAccount[];
  visionReady?: boolean;
  visionProvider?: string;
}

export type SetupGuideStepStatus = 'ready' | 'action_needed' | 'optional';

/** One step card of the interactive /studio setup assistant. */
export interface SetupGuideStep {
  id: string;
  title: string;
  status: SetupGuideStepStatus;
  summary: string;
  route?: string;
  optimalDefault?: string;
}

/** Live backend configuration requirement displayed in the /studio guide tab. */
export interface BackendDataRequirement {
  id: string;
  category: string;
  name: string;
  required: boolean;
  configured: boolean;
  source: string;
  keyName: string;
  whereToGet: string;
  howBackendUsesIt: string;
  optimalDefault?: string;
  callbackUrl?: string;
  scopes?: string[];
}

/** Answer of GET /api/media/setup-guide. */
export interface SetupGuideResponse {
  readinessPercent: number;
  completedSteps: number;
  totalSteps: number;
  autonomousReady: boolean;
  steps: SetupGuideStep[];
  requirements: BackendDataRequirement[];
}

export interface MediaProviderConfigDoc {
  enabled: boolean;
  baseUrl?: string;
  defaultImageModel?: string;
  defaultVideoModel?: string;
  defaultAudioModel?: string;
  defaultVoiceId?: string;
  gcpProjectId?: string;
  gcpLocation?: string;
  timeoutSeconds?: number;
  allowPrivate?: boolean;
}

export interface MediaRoutingConfigDoc {
  image?: string[];
  video?: string[];
  imageToVideo?: string[];
  audioTts?: string[];
  audioSfx?: string[];
  audioMusic?: string[];
}

export interface MediaDefaultsConfigDoc {
  aspectRatios?: Record<string, string>;
  audioEnabledByDefault: boolean;
  autoMuxAudioWithVideo: boolean;
  reelAudioMode?: ReelAudioMode;
  defaultVoiceId?: string;
  maxImageMB?: number;
  maxVideoMB?: number;
  maxAudioMB?: number;
  maxAssetsPerDraft?: number;
  retentionDays?: number;
  brandVisualStyle?: string;
}

export interface MediaS3ConfigDoc {
  endpoint?: string;
  region?: string;
  bucket?: string;
  prefix?: string;
  pathStyle: boolean;
  allowPrivate?: boolean;
  timeoutSeconds?: number;
  localMirror: boolean;
}

export interface MediaStorageConfigDoc {
  backend?: StorageBackend;
  retentionDays?: number;
  s3?: MediaS3ConfigDoc;
}

export interface MediaAutopilotConfigDoc {
  enabled: boolean;
  dailyTime?: string;
  lookbackDays?: number;
  maxPostsPerDay?: number;
  targetPlatforms?: string[];
  preferredMediaKind?: AutopilotMediaKind;
  useImportedStyle?: boolean;
  includeAudio: boolean;
  autoApprove: boolean;
  autoSchedule: boolean;
}

/** Typed mirror of the Go settings.MediaConfig document (zero secrets). */
export interface MediaConfigDoc {
  providers: Record<string, MediaProviderConfigDoc>;
  mcpServers: Record<string, unknown>[];
  routing: MediaRoutingConfigDoc;
  defaults: MediaDefaultsConfigDoc;
  storage?: MediaStorageConfigDoc;
  autopilot?: MediaAutopilotConfigDoc;
  brandStyle?: BrandStyleProfile;
}

/** Answer of GET /api/media/settings. */
export interface MediaSettingsResponse {
  version: number;
  config: MediaConfigDoc;
  optimalDefaults: MediaConfigDoc;
}

export interface StyleImportRequest {
  accountId?: string;
  limit?: number;
  manualCaptions?: string[];
  styleNotes?: string;
  useVision?: boolean;
}

export interface BrandStyleImportResponse {
  profile: BrandStyleProfile;
  warnings?: string[];
  visionError?: string;
}

export interface BrandStylePreset {
  id: string;
  name: string;
  description?: string;
  profile: BrandStyleProfile;
  createdAt: string;
  updatedAt: string;
}

export interface BrandStylePresetsResponse {
  presets: BrandStylePreset[];
  configVersion: number;
}

export interface BrandStylePresetSaveResponse extends BrandStylePresetsResponse {
  preset: BrandStylePreset;
}

export interface SaveStyleRequest {
  profile: BrandStyleProfile;
  applyToDefaults?: boolean;
  applyToAutopilot?: boolean;
}

export interface SaveMediaSettingsRequest {
  version: number;
  config?: MediaConfigDoc;
  resetToOptimal?: boolean;
  comment?: string;
}

export type DiscordChannelType = 'text' | 'announcement' | 'forum';

export interface DiscordBotUser {
  id: string;
  username: string;
  globalName?: string;
  avatarUrl?: string;
}

/** Status of the workspace Discord Bot integration (GET /api/discord/bot/status). */
export interface DiscordBotStatus {
  configured: boolean;
  botUser?: DiscordBotUser;
  applicationId?: string;
  interactionsConfigured: boolean;
  inviteUrl?: string;
  reviewGuildId?: string;
  reviewChannelId?: string;
  allowedDiscordRoleIds?: string[];
  allowedDiscordUserIds?: string[];
  defaultEmbedColor?: string;
  allowEveryoneMentions?: boolean;
  guildCount?: number;
  commandsSyncedAt?: string;
  lastError?: string;
}

/** Write-only credentials and defaults for PUT /api/discord/bot/config. */
export interface DiscordBotConfigInput {
  applicationId: string;
  botToken?: string;
  publicKey?: string;
  reviewGuildId?: string;
  reviewChannelId?: string;
  allowedDiscordRoleIds?: string[];
  allowedDiscordUserIds?: string[];
  defaultEmbedColor?: string;
  allowEveryoneMentions?: boolean;
}

/** Result of POST /api/discord/bot/test. */
export interface DiscordBotTestResult {
  ok: boolean;
  latencyMs: number;
  botUser?: DiscordBotUser;
  guildCount: number;
  message: string;
}

export interface DiscordGuild {
  id: string;
  name: string;
  iconUrl?: string;
  owner?: boolean;
  permissions?: string;
}

export interface DiscordForumTag {
  id: string;
  name: string;
  emoji?: string;
}

export interface DiscordChannel {
  id: string;
  name: string;
  type: DiscordChannelType;
  parentName?: string;
  topic?: string;
  canSend: boolean;
  canEmbed: boolean;
  canAttachFiles: boolean;
  canCreateThreads: boolean;
  canCrosspost: boolean;
  missingPermissions?: string[];
  availableTags?: DiscordForumTag[];
}

export interface DiscordChannelConnectItem {
  channelId: string;
  channelName: string;
  channelType: DiscordChannelType;
  useEmbed?: boolean;
  autoCrosspost?: boolean;
  autoThread?: boolean;
  threadNameTemplate?: string;
  forumTagIds?: string[];
  ctaLabel?: string;
}

export interface DiscordChannelConnectRequest {
  guildId: string;
  guildName: string;
  channels: DiscordChannelConnectItem[];
}

export interface DiscordChannelConnectResult {
  accounts: PlatformAccount[];
  skipped: { channelId: string; reason: string }[];
}

export interface DiscordCommandSyncResult {
  ok: boolean;
  scope: 'global' | 'guild';
  commandCount: number;
  syncedAt: string;
  message: string;
}

export interface DiscordChannelTestResult {
  ok: boolean;
  messageId?: string;
  url?: string;
  latencyMs: number;
  message: string;
}

export interface DiscordAccountSettings {
  username?: string;
  avatarUrl?: string;
  guildId?: string;
  guildName?: string;
  channelId?: string;
  channelName?: string;
  channelType?: DiscordChannelType;
  useEmbed?: boolean;
  embedColor?: string;
  autoCrosspost?: boolean;
  autoThread?: boolean;
  threadNameTemplate?: string;
  forumTagIds?: string[];
  ctaLabel?: string;
  allowEveryoneMentions?: boolean;
}

export interface DiscordAccountSettingsPatch {
  displayName?: string;
  useEmbed?: boolean;
  embedColor?: string;
  autoCrosspost?: boolean;
  autoThread?: boolean;
  threadNameTemplate?: string;
  forumTagIds?: string[];
  ctaLabel?: string;
  allowEveryoneMentions?: boolean;
}

export interface InstagramConnectedSummary {
  id: string;
  displayName: string;
  target: 'instagram' | 'page';
  pageId: string;
  pageName?: string;
  instagramUserId?: string;
  instagramUsername?: string;
  imageUrl?: string;
  status: string;
}

export interface InstagramOneClickStatus {
  appConfigured: boolean;
  appId?: string;
  redirectUri?: string;
  publicMediaReady: boolean;
  publicUrl?: string;
  connectedInstagramCount: number;
  connectedFacebookCount: number;
  accounts: InstagramConnectedSummary[];
}

export interface InstagramDiscoverPage {
  pageId: string;
  pageName: string;
  hasInstagram: boolean;
  instagramUserId?: string;
  instagramUsername?: string;
  instagramName?: string;
  profilePictureUrl?: string;
  followersCount?: number;
  mediaCount?: number;
  alreadyConnectedInstagram: boolean;
  alreadyConnectedPage: boolean;
}

export interface InstagramDiscoverySession {
  expiresAt: string;
  pages: InstagramDiscoverPage[];
}

export interface InstagramConnectItem {
  pageId: string;
  target: 'instagram' | 'page';
  displayName?: string;
  imageUrl?: string;
}

export interface InstagramConnectResult {
  accounts: PlatformAccount[];
  skipped: { pageId: string; target: string; reason: string }[];
}

export interface MetaAccountPatch {
  displayName?: string;
  imageUrl?: string;
}

export interface BulkFailure {
  id: string;
  code: string;
  message: string;
}

export interface BulkApproveResult {
  approved: string[];
  failed: BulkFailure[];
}

export interface BulkDiscardResult {
  discarded: string[];
  failed: BulkFailure[];
}

export interface PollAllSourceItem {
  sourceId: string;
  name: string;
  newItems: number;
  error?: string;
}

export interface PollAllSourcesResult {
  polled: number;
  failed: number;
  newItems: number;
  results: PollAllSourceItem[];
}

export interface DiscordPostOptions {
  useEmbed?: boolean;
  ctaLabel?: string;
  threadTitle?: string;
  autoThread?: boolean;
  forumTagIds?: string[];
  autoReactions?: string[];
  voucherSlug?: string;
  showHelpButton?: boolean;
  showFeedbackButton?: boolean;
}

export interface DiscordDraftOptionsWrapper {
  discord?: DiscordPostOptions;
  [key: string]: unknown;
}

export type VoucherCodeMode = 'shared' | 'unique_pool' | 'external';

/** Redeemable voucher campaign exposed to community channels (internal/domain.CommunityVoucher). */
export interface CommunityVoucher {
  id: string;
  slug: string;
  title: string;
  description?: string;
  codeMode: VoucherCodeMode;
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
  externalSource?: string;
  productFocus?: string;
  keyPoints?: string[];
  utmCampaign?: string;
  createdAt: string;
  updatedAt: string;
}

export interface CommunityVoucherInput {
  slug: string;
  title: string;
  description?: string;
  codeMode: VoucherCodeMode;
  sharedCode?: string;
  codePool?: string[];
  discountLabel: string;
  redeemUrl?: string;
  maxClaims?: number;
  perUserLimit?: number;
  cooldownSeconds?: number;
  startsAt?: string | null;
  endsAt?: string | null;
  active?: boolean;
}

/** Single voucher claim issued to a community user (internal/domain.CommunityVoucherClaim). */
export interface CommunityVoucherClaim {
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

/** Interactive FAQ entry for slash commands, buttons or keywords (internal/domain.CommunityFAQ). */
export interface CommunityFAQ {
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

export interface CommunityFAQInput {
  slug: string;
  topic: string;
  question: string;
  answer: string;
  keywords?: string[];
  actionLabel?: string;
  actionUrl?: string;
  priority?: number;
  active?: boolean;
}

/** Recorded community interaction (internal/domain.CommunityInteractionLog). */
export interface CommunityInteractionLog {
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

/** Filter parameters for community activity logs. */
export interface CommunityActivityFilter {
  platform?: string;
  kind?: string;
  limit?: number;
}

/** Aggregated metrics and recent activity for the community hub (internal/domain.CommunityOverview). */
export interface CommunityOverview {
  vouchersTotal: number;
  vouchersActive: number;
  totalClaims: number;
  claims24h: number;
  faqsActive: number;
  interactions24h: number;
  dmSuccessRate: number;
  recentActivity: CommunityInteractionLog[];
}

/** Discord community interaction settings (internal/settings.CommunityDiscordConfig). */
export interface CommunityDiscordConfig {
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
}

/** Opt-in Instagram comment-keyword triggers and DM notices (internal/settings.CommunityInstagramConfig). */
export interface CommunityInstagramConfig {
  enabled: boolean;
  autoReplyEnabled: boolean;
  commentKeywords: string[];
  dmIntro: string;
  optInNotice: string;
}

/** German DM message templates (internal/settings.CommunityDMTemplateConfig). */
export interface CommunityDMTemplateConfig {
  voucher: string;
  faq: string;
  welcome: string;
  supportConfirm: string;
}

/** Support ticket formatting and escalation defaults (internal/settings.CommunitySupportConfig). */
export interface CommunitySupportConfig {
  enabled?: boolean;
  escalationChannelId: string;
  ticketPrefix: string;
  responseSla: string;
  supportUrl: string;
  includeLiveContext: boolean;
  includeBrandProducts: boolean;
}

/** External Zenit-Hosting backend integration settings (internal/settings.CommunityBackendConfig). */
export interface CommunityBackendConfig {
  enabled: boolean;
  baseUrl: string;
  syncIntervalMinutes: number;
  syncUtmCampaigns: boolean;
  allowLocalVouchers: boolean;
  timeoutSeconds: number;
  allowPrivate: boolean;
}

/** Status of the external Zenit-Hosting backend connection (internal/domain.CommunityBackendStatus). */
export interface CommunityBackendStatus {
  enabled: boolean;
  configured: boolean;
  baseUrl: string;
  hasApiKey: boolean;
  allowLocalVouchers: boolean;
  syncIntervalMinutes: number;
  syncUtmCampaigns: boolean;
  allowPrivate: boolean;
  lastSyncAt?: string;
  lastError?: string;
  campaignsSynced: number;
  utmCampaignsSynced: number;
}

export interface CommunityBackendSyncResult {
  ok: boolean;
  syncedAt: string;
  campaignsSynced: number;
  utmCampaignsSynced: number;
  message?: string;
}

export interface CommunityBackendTestResult {
  ok: boolean;
  campaignsFound: number;
  latencyMs: number;
  message?: string;
}

/** Community configuration document (internal/settings.CommunityConfig). */
export interface CommunityConfig {
  enabled: boolean;
  welcomeDmTemplate: string;
  discord: CommunityDiscordConfig;
  instagram: CommunityInstagramConfig;
  dmTemplates: CommunityDMTemplateConfig;
  support: CommunitySupportConfig;
  backend?: CommunityBackendConfig;
}

/** Answer of GET /api/community/settings and PUT /api/community/settings. */
export interface CommunitySettingsResponse {
  data: CommunityConfig;
  version: number;
}

export interface CommunityDiscordDMTestResult {
  ok: boolean;
}

export interface CommunityDiscordReactTestResult {
  ok: boolean;
  applied: string[];
}

export type PillarMediaProvider = 'social-card' | 'ai' | 'auto';

export interface ContentPillar {
  id: string;
  name: string;
  description?: string;
  cadenceWeight?: number;
  preferredMediaProvider?: PillarMediaProvider;
  preferredCardTemplate?: string;
  requireLiveContextTag?: string;
  targetPlatforms?: string[];
  enabled?: boolean;
}

export interface BrandStyleRules {
  forbidEmojis?: boolean;
  forbidEmDash?: boolean;
  forbidAllCapsLabels?: boolean;
  requireGermanNumberFormat?: boolean;
}

export interface SourceSyncWebhookStatus {
  configured: boolean;
  webhookUrl?: string;
  sourcesCount: number;
}

export type DraftAICommentTarget = 'image' | 'video' | 'text' | 'both';

export interface DraftAICommentRequest {
  comment: string;
  target: DraftAICommentTarget;
  provider?: string;
  aspectRatio?: string;
  includeVoiceover?: boolean;
  audioMode?: 'voiceover' | 'voiceover_bed';
  resetApproval?: boolean;
  version?: number;
}

export interface DraftAICommentResponse {
  target: DraftAICommentTarget;
  comment: string;
  promptUsed?: string;
  asset?: MediaAsset;
  textJobId?: string;
  event?: ReviewEvent;
}
