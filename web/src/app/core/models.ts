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

export type SourceSyncHealthStatus = 'healthy' | 'degraded' | 'error' | 'idle';

export interface SourceSyncHealth {
  status: SourceSyncHealthStatus;
  usingFallback: boolean;
  consecutiveFailures: number;
  totalSyncs: number;
  totalErrors: number;
  totalFallbackSyncs: number;
  totalDeduplicated: number;
  lastSuccessAt?: string;
  lastFallbackAt?: string;
  lastDurationMs?: number;
}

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
  /** Feed auto-sync health and metrics. */
  syncHealth?: SourceSyncHealth;
}

export type SourceInput = Omit<
  Source,
  | 'id'
  | 'lastPolledAt'
  | 'lastError'
  | 'accessKeySet'
  | 'contextCount'
  | 'contextUpdatedAt'
  | 'syncHealth'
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
  media?: DraftMedia;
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
}

export interface DraftPatch {
  text?: string;
  hashtags?: string[];
  linkUrl?: string;
  accountId?: string;
  media?: DraftMedia;
  /** Version the edit is based on; the server answers 409 if the draft changed meanwhile. */
  version?: number;
}

export interface ScheduleRequest {
  plannedAt?: string;
  useNextSlot?: boolean;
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
  status?: string;
  accountName?: string;
  tokenExpiresAt?: string;
  canRefresh?: boolean;
  needsRefresh?: boolean;
  checkedAt?: string;
}

export interface AccountRefreshResult {
  ok: boolean;
  refreshed: boolean;
  message: string;
  status?: string;
  tokenExpiresAt?: string;
}

export interface AccountVerifyEntry extends AccountTestResult {
  accountId: string;
  platform: string;
  displayName: string;
}

export interface AccountsVerifyAllResult {
  results: AccountVerifyEntry[];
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

export interface CampaignTemplate {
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
}

export interface CreateCampaignFromTemplateRequest {
  templateId: string;
  name?: string;
  slug?: string;
  description?: string;
  startsAt?: string | null;
  endsAt?: string | null;
  active?: boolean;
  suggestionId?: string;
}

export type CampaignSuggestionStatus = 'PENDING' | 'ACCEPTED' | 'DISMISSED';

export interface CampaignSuggestion {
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
  status: CampaignSuggestionStatus;
  campaignId?: string;
  createdAt: string;
  resolvedAt?: string;
}

export interface AcceptCampaignSuggestionRequest {
  name?: string;
  slug?: string;
  description?: string;
  startsAt?: string | null;
  endsAt?: string | null;
  active?: boolean;
}

export interface AcceptCampaignSuggestionResult {
  campaign: Campaign;
  suggestion: CampaignSuggestion;
}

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

export type MCPTransport = 'http' | 'sse' | 'stdio';

export type MediaCapability = 'image' | 'video' | 'audio';

export type MCPToolMapping = Partial<Record<MediaCapability, string>>;

export interface MCPProviderPreset {
  id: string;
  name: string;
  description: string;
  capabilities: MediaCapability[];
  defaultTransport: MCPTransport;
  defaultEndpoint: string;
  defaultCommand: string;
  defaultArgs: string[];
  defaultSecretHeader: string;
  defaultSecretPrefix: string;
  defaultSecretEnvVar: string;
  requiresApiKey: boolean;
  docsUrl: string;
}

export interface MCPServerView {
  id: string;
  name: string;
  preset: string;
  enabled: boolean;
  transport: MCPTransport;
  endpoint: string;
  command: string;
  args: string[];
  headers: Record<string, string>;
  env: Record<string, string>;
  capabilities: MediaCapability[];
  timeoutSeconds: number;
  secretHeader: string;
  secretPrefix: string;
  secretEnvVar: string;
  hasApiKey: boolean;
  toolMapping: MCPToolMapping;
}

export interface MCPServerInput extends Omit<MCPServerView, 'id' | 'hasApiKey'> {
  id?: string;
  apiKey?: string;
}

export interface MCPServerPatch extends Partial<MCPServerInput> {
  clearApiKey?: boolean;
}

export interface MCPTool {
  name: string;
  description?: string;
  inputSchema?: unknown;
}

export interface MCPServerInfo {
  name: string;
  version?: string;
}

export interface MCPTestResult {
  ok: boolean;
  latencyMs: number;
  protocolVersion?: string;
  serverInfo?: MCPServerInfo;
  tools: MCPTool[];
  error?: string;
}

export type AspectRatio = '9:16' | '4:5' | '1:1' | '16:9';

export interface MediaPrompts {
  imagePrompt?: string;
  videoPrompt?: string;
  voiceoverScript?: string;
  aspectRatio?: string;
}

export interface MediaAttachment {
  id: string;
  kind: MediaCapability;
  mimeType: string;
  sizeBytes?: number;
  url: string;
  altText?: string;
  aspectRatio?: string;
  prompt?: string;
  providerId?: string;
  toolName?: string;
  status?: 'ready' | 'failed';
  error?: string;
  createdAt?: string;
}

export interface MediaError {
  kind: MediaCapability;
  providerId?: string;
  message: string;
  at?: string;
}

export interface DraftMedia {
  aspectRatio?: string;
  prompts?: MediaPrompts;
  assets?: MediaAttachment[];
  errors?: MediaError[];
}

export interface RegenerateMediaRequest {
  kind: MediaCapability;
  prompt?: string;
  aspectRatio?: string;
  providerId?: string;
  replaceAssetId?: string;
  version?: number;
}

export type PlatformHealthStatus = 'connected' | 'expiring' | 'expired' | 'error';

export interface PlatformHealthItem {
  accountId: string;
  platform: string;
  displayName: string;
  status: PlatformHealthStatus;
  tokenExpiresAt?: string;
  expiresInSeconds?: number;
  refreshSupported: boolean;
  lastRefreshedAt?: string;
  rateLimitedUntil?: string;
  lastError?: string;
}

export interface RetryQueueItem {
  entryId: string;
  draftId: string;
  platform: string;
  accountId?: string;
  excerpt: string;
  attempt: number;
  maxAttempts: number;
  nextRetryAt: string;
  rateLimited: boolean;
  errorCode?: string;
  lastError: string;
}

export interface FailedPublicationItem {
  entryId: string;
  draftId: string;
  publicationId?: string;
  platform: string;
  accountId?: string;
  excerpt: string;
  plannedAt: string;
  attempts: number;
  lastError: string;
  canRetry: boolean;
}

export interface RateLimitGateItem {
  platform: string;
  accountId: string;
  until: string;
}

export interface TokenRefreshSummary {
  enabled: boolean;
  leadTimeSeconds: number;
  lastRunAt?: string;
  refreshedCount: number;
  failedCount: number;
  expiringSoonCount: number;
}

export interface AutopilotSummary {
  healthyAccounts: number;
  expiringAccounts: number;
  expiredOrErrorAccounts: number;
  scheduledCount: number;
  retryQueueCount: number;
  failedCount: number;
  activeRateLimits: number;
}

export interface AutopilotStatus {
  enabled: boolean;
  workerAlive: boolean;
  schedulerRunning: boolean;
  updatedAt: string;
  summary: AutopilotSummary;
  tokenRefresh: TokenRefreshSummary;
  platformHealth: PlatformHealthItem[];
  rateLimits: RateLimitGateItem[];
  retryQueue: RetryQueueItem[];
  failedPublications: FailedPublicationItem[];
}

export interface TokenRefreshItemResult {
  accountId: string;
  platform: string;
  displayName: string;
  status: 'refreshed' | 'skipped' | 'unsupported' | 'failed';
  tokenExpiresAt?: string;
  message?: string;
}

export interface TokenRefreshRunResult {
  checked: number;
  refreshed: number;
  failed: number;
  results: TokenRefreshItemResult[];
}

export interface CrosspostRequest {
  title?: string;
  angle?: string;
  notes?: string;
  targetUrl?: string;
  campaignId?: string;
  sourceItemId?: string;
  platforms: string[];
  autoApprove?: boolean;
  autoSchedule?: boolean;
  qualityMinScore?: number;
}

export interface CrosspostPlatformResult {
  platform: string;
  mediaFormat: 'vertical-9x16' | 'feed-post';
  aspectRatio?: string;
}

export interface CrosspostResult {
  ideaId: string;
  postId: string;
  jobIds: string[];
  platforms: CrosspostPlatformResult[];
  skippedPlatforms?: string[];
  autoApprove: boolean;
  autoSchedule: boolean;
}

export interface RetryFailedResult {
  retried: string[];
  failed: Array<{ entryId: string; error: string }>;
}

/** Timed cue of a generated subtitle track. */
export interface SubtitleSegment {
  startMs: number;
  endMs: number;
  text: string;
}

/** Styling presets and overrides for ffmpeg subtitle burn-in. */
export interface SubtitleStyleOptions {
  preset?: 'shorts' | 'reels' | 'tiktok';
  fontSize?: number;
  marginV?: number;
}

/** Request payload for POST /api/drafts/{id}/subtitles. */
export interface GenerateSubtitlesRequest {
  script?: string;
  durationSeconds?: number;
  segments?: SubtitleSegment[];
  format?: 'srt' | 'vtt';
  burnIn?: boolean;
  videoPath?: string;
  style?: SubtitleStyleOptions;
}

/** Downloadable subtitle attachment returned by the backend. */
export interface SubtitleAttachment {
  format: 'srt' | 'vtt';
  filename: string;
  content: string;
}

/** Result of POST /api/drafts/{id}/subtitles. */
export interface SubtitleResult {
  srt: string;
  vtt: string;
  cueCount: number;
  burnedIn: boolean;
  fallbackReason?: string;
  outputVideoPath?: string;
  ffmpegAvailable: boolean;
  subtitleAttachment: SubtitleAttachment;
}

/** Aggregate KPIs of GET /api/analytics/performance. */
export interface PerformanceSummary {
  totalPosts: number;
  totalImpressions: number;
  totalLikes: number;
  totalComments: number;
  totalShares: number;
  totalClicks: number;
  avgEngagementRate: number;
}

/** Per-platform performance breakdown. */
export interface PlatformPerformance {
  platform: string;
  posts: number;
  impressions: number;
  likes: number;
  comments: number;
  shares: number;
  clicks: number;
  avgScore: number;
  avgEngagementRate: number;
}

/** Performance grouped by detected hook pattern. */
export interface HookPatternPerformance {
  pattern: string;
  label: string;
  posts: number;
  avgScore: number;
  avgEngagementRate: number;
  exampleHook: string;
}

/** Performance grouped by weekday (0 = Sunday) and hour (0-23). */
export interface PostingTimePerformance {
  weekday: number;
  hour: number;
  posts: number;
  avgScore: number;
  avgEngagementRate: number;
}

/** Performance grouped by media format. */
export interface MediaFormatPerformance {
  format: string;
  label: string;
  posts: number;
  avgScore: number;
  avgEngagementRate: number;
}

/** Top-performing published post with metrics and classification. */
export interface TopPerformancePost {
  publicationId: string;
  draftId: string;
  platform: string;
  ideaTitle: string;
  hookExcerpt: string;
  hookPattern: string;
  mediaFormat: string;
  publishedAt: string;
  externalUrl?: string;
  impressions: number;
  likes: number;
  comments: number;
  shares: number;
  clicks: number;
  score: number;
  engagementRate: number;
}

/** Full performance-feedback report from GET /api/analytics/performance. */
export interface PerformanceReport {
  windowDays: number;
  platform: string;
  generatedAt: string;
  summary: PerformanceSummary;
  byPlatform: PlatformPerformance[];
  byHookPattern: HookPatternPerformance[];
  byPostingTime: PostingTimePerformance[];
  byMediaFormat: MediaFormatPerformance[];
  topPosts: TopPerformancePost[];
  learnings: string[];
  promptPreview: string;
}
