import { Injectable, inject } from '@angular/core';
import { ApiClient, ApiError, FETCH } from './api-client';
import {
  AcceptIdeaResult,
  AccountTestResult,
  AppPasswordAccountRequest,
  Adapter,
  AdapterState,
  AdapterStats,
  AuditEntry,
  AutopilotRun,
  AutopilotRunRequest,
  UpcomingEventsResponse,
  AutopilotStatus,
  BrandStyleImportResponse,
  BrandStylePresetSaveResponse,
  BrandStylePresetsResponse,
  BrandStyleProfile,
  BrandStyleState,
  BrowserCaptureCredentialsRequest,
  BrowserCaptureStatus,
  BrowserCaptureTestRequest,
  BrowserCaptureTestResult,
  BulkApproveResult,
  BulkDiscardResult,
  Campaign,
  CampaignInput,
  CampaignReport,
  CommunityActivityFilter,
  CommunityBackendStatus,
  CommunityBackendSyncResult,
  CommunityBackendTestResult,
  CommunityConfig,
  CommunityDiscordDMTestResult,
  CommunityDiscordReactTestResult,
  CommunityFAQ,
  CommunityFAQInput,
  CommunityInteractionLog,
  CommunityOverview,
  CommunitySettingsResponse,
  CommunityVoucher,
  CommunityVoucherClaim,
  CommunityVoucherInput,
  ConfigDocument,
  ConfigExport,
  DraftAICommentRequest,
  DraftAICommentResponse,
  ConfigHistoryEntry,
  CreateUserRequest,
  Dashboard,
  DiscordAccountSettingsPatch,
  DiscordBotConfigInput,
  DiscordBotStatus,
  DiscordBotTestResult,
  DiscordChannel,
  DiscordChannelConnectRequest,
  DiscordChannelConnectResult,
  DiscordChannelTestResult,
  DiscordCommandSyncResult,
  DiscordGuild,
  DraftDetail,
  DraftListItem,
  DraftPatch,
  DraftStatus,
  DraftSummaryPage,
  GoogleFlowRequest,
  GoogleFlowResult,
  GoogleOAuthClientRequest,
  GoogleOAuthClientResponse,
  GoogleOAuthStatus,
  Idea,
  IdeaStatus,
  InsightsBreakdown,
  InsightsExportFormat,
  InsightsFilter,
  InsightsOverview,
  InsightsRecommendations,
  InsightsSyncResult,
  InstagramConnectItem,
  InstagramConnectResult,
  InstagramDiscoverySession,
  InstagramOneClickStatus,
  LLMCall,
  LLMJob,
  MCPServerSecretRequest,
  MCPServerStatus,
  ManualIdeaRequest,
  MediaAsset,
  MediaActivityEntry,
  MediaCapabilities,
  MediaConfigDoc,
  MediaGenerateRequest,
  MediaGenerateResult,
  MediaKind,
  MediaLogsFilter,
  MediaPatch,
  MediaPromptRequest,
  MediaPromptSuggestion,
  MediaProviderAccountInfo,
  MediaProviderTestResult,
  MediaSettingsResponse,
  MediaVoice,
  MediaVoiceoverRequest,
  MetaAccountPatch,
  OAuthClientInfo,
  OAuthClientInput,
  OAuthStartRequest,
  PiperInstallRequest,
  PiperPreviewRequest,
  PiperStatus,
  PlatformAccount,
  PlatformDraft,
  PlatformInfo,
  PollAllSourcesResult,
  PostInsightsReport,
  SaveMediaSettingsRequest,
  SaveStyleRequest,
  ScheduleEntry,
  ScheduleListItem,
  ScheduleRequest,
  SessionInfo,
  SessionStarted,
  SetupGuideResponse,
  SetupRequest,
  SetupStatus,
  Source,
  SourceContext,
  SourceInput,
  SourceItem,
  SourceSyncWebhookStatus,
  SourceType,
  StorageCredentialsRequest,
  StorageProbeResult,
  StorageStatus,
  StyleImportRequest,
  TimeSlot,
  UpdateUserRequest,
  User,
  WebhookAccountRequest,
} from './models';

const enc = encodeURIComponent;

/** Typed endpoints of docs/API.md. Every method returns a promise of the answer body. */
@Injectable({ providedIn: 'root' })
export class Api {
  private readonly http = inject(ApiClient);
  private readonly fetchFn = inject(FETCH);

  // Setup and auth
  setupStatus(signal?: AbortSignal): Promise<SetupStatus> {
    return this.http.get('/setup/status', { signal });
  }
  setup(body: SetupRequest): Promise<void> {
    return this.http.post('/setup', body);
  }
  login(username: string, password: string): Promise<SessionInfo> {
    return this.http.post('/auth/login', { username, password });
  }
  logout(): Promise<void> {
    return this.http.post('/auth/logout');
  }
  me(signal?: AbortSignal): Promise<SessionInfo> {
    return this.http.get('/auth/me', { signal });
  }
  /** Changes the own password; every other session of the user ends. */
  changePassword(currentPassword: string, newPassword: string): Promise<void> {
    return this.http.post('/auth/password', { currentPassword, newPassword });
  }
  users(signal?: AbortSignal): Promise<User[]> {
    return this.http.get('/users', { signal });
  }
  createUser(body: CreateUserRequest): Promise<User> {
    return this.http.post('/users', body);
  }
  updateUser(id: string, body: UpdateUserRequest): Promise<User> {
    return this.http.patch(`/users/${enc(id)}`, body);
  }
  deleteUser(id: string): Promise<void> {
    return this.http.delete(`/users/${enc(id)}`);
  }

  // Configuration
  configDocuments(signal?: AbortSignal): Promise<ConfigDocument[]> {
    return this.http.get('/config', { signal });
  }
  configDocument(key: string, signal?: AbortSignal): Promise<ConfigDocument> {
    return this.http.get(`/config/${enc(key)}`, { signal });
  }
  saveConfig(
    key: string,
    data: unknown,
    version: number,
    comment?: string,
  ): Promise<ConfigDocument> {
    return this.http.put(`/config/${enc(key)}`, { data, version, comment });
  }
  configHistory(key: string, signal?: AbortSignal): Promise<ConfigHistoryEntry[]> {
    return this.http.get(`/config/${enc(key)}/history`, { signal });
  }
  restoreConfig(key: string, version: number): Promise<ConfigDocument> {
    return this.http.post(`/config/${enc(key)}/restore/${version}`);
  }
  configSchema(key: string, signal?: AbortSignal): Promise<unknown> {
    return this.http.get(`/config/${enc(key)}/schema`, { signal });
  }
  exportConfig(): Promise<ConfigExport> {
    return this.http.get('/config/export');
  }
  /** Imports documents; `changed` lists those that got a new version. */
  importConfig(body: ConfigExport): Promise<{ changed: string[] }> {
    return this.http.post('/config/import', body);
  }
  audit(
    limit = 50,
    before?: { createdAt: string; id: string },
    signal?: AbortSignal,
  ): Promise<AuditEntry[]> {
    return this.http.get('/audit', {
      query: { limit, before: before?.createdAt, beforeId: before?.id },
      signal,
    });
  }

  // LLM
  adapters(signal?: AbortSignal): Promise<Adapter[]> {
    return this.http.get('/llm/adapters', { signal });
  }
  installAdapter(id: string): Promise<SessionStarted> {
    return this.http.post(`/llm/adapters/${enc(id)}/install`, { acceptTerms: true });
  }
  uninstallAdapter(id: string): Promise<SessionStarted> {
    return this.http.post(`/llm/adapters/${enc(id)}/uninstall`);
  }
  loginAdapter(id: string): Promise<SessionStarted> {
    return this.http.post(`/llm/adapters/${enc(id)}/login`);
  }
  uploadCredentials(id: string, archive: Blob, filename: string): Promise<void> {
    const form = new FormData();
    form.append('archive', archive, filename);
    return this.http.post(`/llm/adapters/${enc(id)}/credentials`, undefined, { form });
  }
  setAdapterToken(id: string, token: string): Promise<void> {
    return this.http.put(`/llm/adapters/${enc(id)}/token`, { token });
  }
  unpauseAdapter(id: string): Promise<void> {
    return this.http.post(`/llm/adapters/${enc(id)}/unpause`);
  }
  probeAdapter(id: string): Promise<AdapterState> {
    return this.http.post(`/llm/adapters/${enc(id)}/probe`);
  }
  llmStats(days = 7, signal?: AbortSignal): Promise<AdapterStats[]> {
    return this.http.get('/llm/stats', { query: { days }, signal });
  }
  llmCalls(
    filter: {
      adapter?: string;
      status?: string;
      limit?: number;
      /** Cursor: createdAt and id of the last call of the previous page. */
      before?: string;
      beforeId?: string;
    } = {},
    signal?: AbortSignal,
  ): Promise<LLMCall[]> {
    return this.http.get('/llm/calls', { query: filter, signal });
  }
  llmJobs(
    filter: { status?: string; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<LLMJob[]> {
    return this.http.get('/llm/jobs', { query: filter, signal });
  }
  retryJob(id: string): Promise<LLMJob> {
    return this.http.post(`/llm/jobs/${enc(id)}/retry`);
  }

  // Sources and ideas
  sources(signal?: AbortSignal): Promise<Source[]> {
    return this.http.get('/sources', { signal });
  }
  sourceTypes(signal?: AbortSignal): Promise<SourceType[]> {
    return this.http.get('/sources/types', { signal });
  }
  createSource(body: SourceInput): Promise<Source> {
    return this.http.post('/sources', body);
  }
  updateSource(id: string, body: Partial<SourceInput>): Promise<Source> {
    return this.http.patch(`/sources/${enc(id)}`, body);
  }
  deleteSource(id: string): Promise<void> {
    return this.http.delete(`/sources/${enc(id)}`);
  }
  pollSource(id: string): Promise<{ newItems: number }> {
    return this.http.post(`/sources/${enc(id)}/poll`);
  }
  pollAllSources(): Promise<PollAllSourcesResult> {
    return this.http.post('/sources/poll-all', {});
  }
  sourceContext(id: string, signal?: AbortSignal): Promise<SourceContext> {
    return this.http.get(`/sources/${enc(id)}/context`, { signal });
  }
  sourceSyncWebhookStatus(signal?: AbortSignal): Promise<SourceSyncWebhookStatus> {
    return this.http.get('/webhooks/source-sync/status', { signal });
  }
  setSourceSyncWebhookSecret(secret: string): Promise<void> {
    return this.http.put('/webhooks/source-sync/secret', { secret });
  }
  deleteSourceSyncWebhookSecret(): Promise<void> {
    return this.http.delete('/webhooks/source-sync/secret');
  }
  sourceItems(id: string, limit = 20, signal?: AbortSignal): Promise<SourceItem[]> {
    return this.http.get(`/sources/${enc(id)}/items`, { query: { limit }, signal });
  }
  /** Enqueues an ideas job for a stored item (recovery); 404 for an item of another source. */
  generateItemIdeas(sourceId: string, itemId: string): Promise<{ jobId: string }> {
    return this.http.post(`/sources/${enc(sourceId)}/items/${enc(itemId)}/ideas`);
  }
  /** Ideas newest first; `before` continues after that idea (keyset cursor). */
  ideas(
    status?: IdeaStatus,
    limit = 100,
    signal?: AbortSignal,
    before?: { createdAt: string; id: string },
  ): Promise<Idea[]> {
    return this.http.get('/ideas', {
      query: { status, limit, before: before?.createdAt, beforeId: before?.id },
      signal,
    });
  }
  createIdea(body: ManualIdeaRequest): Promise<Idea> {
    return this.http.post('/ideas', body);
  }
  acceptIdea(id: string, platforms: string[], variants: boolean): Promise<AcceptIdeaResult> {
    return this.http.post(`/ideas/${enc(id)}/accept`, { platforms, variants });
  }
  discardIdea(id: string): Promise<Idea> {
    return this.http.post(`/ideas/${enc(id)}/discard`);
  }
  bulkDiscardIdeas(ids: string[]): Promise<BulkDiscardResult> {
    return this.http.post('/ideas/bulk-discard', { ids });
  }

  // Drafts and review
  drafts(
    filter: { status?: DraftStatus; platform?: string; postId?: string; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<DraftListItem[]> {
    return this.http.get('/drafts', { query: filter, signal });
  }
  /** The review list: short rows and whether more drafts match than limit. */
  draftSummaries(
    filter: { status?: DraftStatus; platform?: string; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<DraftSummaryPage> {
    return this.http.get('/drafts', { query: { ...filter, view: 'summary' }, signal });
  }
  draft(id: string, signal?: AbortSignal): Promise<DraftDetail> {
    return this.http.get(`/drafts/${enc(id)}`, { signal });
  }
  updateDraft(
    id: string,
    patch: DraftPatch & { options?: Record<string, unknown> },
  ): Promise<PlatformDraft> {
    return this.http.patch(`/drafts/${enc(id)}`, patch);
  }
  submitDraft(id: string): Promise<PlatformDraft> {
    return this.http.post(`/drafts/${enc(id)}/submit`);
  }
  /** Approves a draft; with version, only if it is still at that version (else 409). */
  approveDraft(id: string, comment?: string, version?: number): Promise<PlatformDraft> {
    return this.http.post(`/drafts/${enc(id)}/approve`, { comment, version });
  }
  bulkApproveDrafts(ids: string[], versions?: Record<string, number>): Promise<BulkApproveResult> {
    const body = versions && Object.keys(versions).length > 0 ? { ids, versions } : { ids };
    return this.http.post('/drafts/bulk-approve', body);
  }
  /** Rejects a draft; with version, only if it is still at that version (else 409). */
  rejectDraft(id: string, comment: string, version?: number): Promise<PlatformDraft> {
    return this.http.post(`/drafts/${enc(id)}/reject`, { comment, version });
  }
  selectDraft(id: string): Promise<PlatformDraft> {
    return this.http.post(`/drafts/${enc(id)}/select`);
  }
  /**
   * Regenerates the text. An approved, scheduled or failed draft needs
   * reset.resetApproval: its approval and plan are withdrawn first (409 otherwise).
   */
  regenerateDraft(
    id: string,
    hint?: string,
    reset?: { resetApproval: true; version?: number },
  ): Promise<{ jobId: string }> {
    return this.http.post(`/drafts/${enc(id)}/regenerate`, { hint, ...reset });
  }
  applyDraftAIComment(id: string, body: DraftAICommentRequest): Promise<DraftAICommentResponse> {
    return this.http.post(`/drafts/${enc(id)}/ai-comment`, body);
  }
  scheduleDraft(id: string, body: ScheduleRequest): Promise<ScheduleEntry[]> {
    return this.http.post(`/drafts/${enc(id)}/schedule`, body);
  }
  /** Withdraws approval and plan; with version, only if it is still at that version (else 409). */
  unscheduleDraft(id: string, version?: number): Promise<PlatformDraft> {
    return this.http.post(`/drafts/${enc(id)}/unschedule`, { version });
  }

  // Schedule
  schedule(
    filter: { from?: string; to?: string; platform?: string; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<ScheduleListItem[]> {
    return this.http.get('/schedule', { query: filter, signal });
  }
  moveScheduleEntry(id: string, plannedAt: string): Promise<ScheduleEntry> {
    return this.http.patch(`/schedule/${enc(id)}`, { plannedAt });
  }
  cancelScheduleEntry(id: string): Promise<void> {
    return this.http.delete(`/schedule/${enc(id)}`);
  }
  retryScheduleEntry(id: string): Promise<ScheduleEntry> {
    return this.http.post(`/schedule/${enc(id)}/retry`);
  }
  slots(signal?: AbortSignal): Promise<TimeSlot[]> {
    return this.http.get('/slots', { signal });
  }
  createSlot(body: Omit<TimeSlot, 'id'>): Promise<TimeSlot> {
    return this.http.post('/slots', body);
  }
  updateSlot(id: string, body: Partial<Omit<TimeSlot, 'id'>>): Promise<TimeSlot> {
    return this.http.patch(`/slots/${enc(id)}`, body);
  }
  deleteSlot(id: string): Promise<void> {
    return this.http.delete(`/slots/${enc(id)}`);
  }
  nextSlot(platform: string, accountId?: string): Promise<{ plannedAt: string }> {
    return this.http.get('/slots/next', { query: { platform, accountId } });
  }

  // Accounts, campaigns, metrics
  /** Platforms; with accountId, that account's platform carries its account-specific limits. */
  platforms(signal?: AbortSignal, accountId?: string): Promise<PlatformInfo[]> {
    return this.http.get('/platforms', { query: { accountId }, signal });
  }
  accounts(signal?: AbortSignal): Promise<PlatformAccount[]> {
    return this.http.get('/accounts', { signal });
  }
  createWebhookAccount(body: WebhookAccountRequest): Promise<PlatformAccount> {
    return this.http.post('/accounts', body);
  }
  createAppPasswordAccount(body: AppPasswordAccountRequest): Promise<PlatformAccount> {
    return this.http.post('/accounts', body);
  }
  oauthClient(platform: string, signal?: AbortSignal): Promise<OAuthClientInfo> {
    return this.http.get(`/platforms/${enc(platform)}/oauth-client`, { signal });
  }
  saveOAuthClient(platform: string, body: OAuthClientInput): Promise<OAuthClientInfo> {
    return this.http.put(`/platforms/${enc(platform)}/oauth-client`, body);
  }
  startOAuth(platform: string, body: OAuthStartRequest): Promise<{ authorizeUrl: string }> {
    return this.http.post(`/accounts/oauth/${enc(platform)}/start`, body);
  }
  deleteAccount(id: string): Promise<void> {
    return this.http.delete(`/accounts/${enc(id)}`);
  }
  testAccount(id: string): Promise<AccountTestResult> {
    return this.http.post(`/accounts/${enc(id)}/test`);
  }
  campaigns(signal?: AbortSignal): Promise<Campaign[]> {
    return this.http.get('/campaigns', { signal });
  }
  createCampaign(body: CampaignInput): Promise<Campaign> {
    return this.http.post('/campaigns', body);
  }
  updateCampaign(id: string, body: Partial<CampaignInput>): Promise<Campaign> {
    return this.http.patch(`/campaigns/${enc(id)}`, body);
  }
  deleteCampaign(id: string): Promise<void> {
    return this.http.delete(`/campaigns/${enc(id)}`);
  }
  /** Report with one page of posts (`offset`, `limit`; the server caps limit at 200). */
  campaignReport(
    id: string,
    page: { offset?: number; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<CampaignReport> {
    return this.http.get(`/campaigns/${enc(id)}/report`, { query: page, signal });
  }
  dashboard(signal?: AbortSignal): Promise<Dashboard> {
    return this.http.get('/dashboard', { signal });
  }

  // Discord Bot & rich publishing
  discordBotStatus(signal?: AbortSignal): Promise<DiscordBotStatus> {
    return this.http.get('/discord/bot/status', { signal });
  }
  saveDiscordBotConfig(body: DiscordBotConfigInput): Promise<DiscordBotStatus> {
    return this.http.put('/discord/bot/config', body);
  }
  deleteDiscordBotConfig(): Promise<void> {
    return this.http.delete('/discord/bot/config');
  }
  testDiscordBot(): Promise<DiscordBotTestResult> {
    return this.http.post('/discord/bot/test');
  }
  discordBotGuilds(signal?: AbortSignal): Promise<{ guilds: DiscordGuild[] }> {
    return this.http.get('/discord/bot/guilds', { signal });
  }
  discordBotChannels(
    guildId: string,
    signal?: AbortSignal,
  ): Promise<{ channels: DiscordChannel[] }> {
    return this.http.get(`/discord/bot/guilds/${enc(guildId)}/channels`, { signal });
  }
  connectDiscordChannels(body: DiscordChannelConnectRequest): Promise<DiscordChannelConnectResult> {
    return this.http.post('/discord/bot/connect-channels', body);
  }
  syncDiscordCommands(guildId?: string): Promise<DiscordCommandSyncResult> {
    return this.http.post('/discord/bot/commands/sync', guildId ? { guildId } : {});
  }
  testDiscordChannelMessage(channelId: string): Promise<DiscordChannelTestResult> {
    return this.http.post(`/discord/bot/channels/${enc(channelId)}/test-message`);
  }
  deleteDiscordChannelMessage(channelId: string, messageId: string): Promise<void> {
    return this.http.delete(`/discord/bot/channels/${enc(channelId)}/messages/${enc(messageId)}`);
  }
  testDiscordReviewCard(): Promise<DiscordChannelTestResult> {
    return this.http.post('/discord/bot/review/test');
  }
  updateDiscordAccountSettings(
    accountId: string,
    body: DiscordAccountSettingsPatch,
  ): Promise<PlatformAccount> {
    return this.http.patch(`/discord/bot/accounts/${enc(accountId)}`, body);
  }

  // Meta / Instagram one-click connect
  instagramStatus(signal?: AbortSignal): Promise<InstagramOneClickStatus> {
    return this.http.get('/meta/instagram/status', { signal });
  }
  startInstagramDiscover(autoConnectSingle = true): Promise<{ authorizeUrl: string }> {
    return this.http.post('/meta/instagram/discover/start', { autoConnectSingle });
  }
  getInstagramDiscovery(token: string, signal?: AbortSignal): Promise<InstagramDiscoverySession> {
    return this.http.get(`/meta/instagram/discover/${enc(token)}`, { signal });
  }
  connectInstagramAccounts(body: {
    discoveryToken: string;
    items: InstagramConnectItem[];
  }): Promise<InstagramConnectResult> {
    return this.http.post('/meta/instagram/connect', body);
  }
  patchMetaAccount(id: string, body: MetaAccountPatch): Promise<PlatformAccount> {
    return this.http.patch(`/meta/accounts/${enc(id)}`, body);
  }

  // Media Studio, AI providers & MCP
  mediaCapabilities(signal?: AbortSignal): Promise<MediaCapabilities> {
    return this.http.get('/media/capabilities', { signal });
  }
  mediaLogs(
    limitOrFilter: number | MediaLogsFilter = 30,
    signal?: AbortSignal,
  ): Promise<{ items: MediaActivityEntry[] }> {
    const query =
      typeof limitOrFilter === 'number'
        ? { limit: limitOrFilter }
        : {
            draftId: limitOrFilter.draftId,
            status: limitOrFilter.status,
            kind: limitOrFilter.kind,
            limit: limitOrFilter.limit,
          };
    return this.http.get('/media/logs', { query, signal });
  }
  /** Server-Sent Events URL for live media activity logs (uses same-origin cookies). */
  mediaLogsStreamUrl(): string {
    return this.http.url('/media/logs/stream');
  }
  suggestMediaPrompt(draftId: string, body: MediaPromptRequest): Promise<MediaPromptSuggestion> {
    return this.http.post(`/drafts/${enc(draftId)}/media/prompt`, body);
  }
  generateMedia(draftId: string, body: MediaGenerateRequest): Promise<MediaGenerateResult> {
    return this.http.post(`/drafts/${enc(draftId)}/media/generate`, body);
  }
  uploadMedia(
    draftId: string,
    file: File | Blob,
    options: { filename?: string; altText?: string; kind?: MediaKind } = {},
  ): Promise<MediaAsset> {
    const form = new FormData();
    const filename = options.filename ?? (file instanceof File ? file.name : 'upload');
    form.append('file', file, filename);
    if (options.altText) {
      form.append('altText', options.altText);
    }
    if (options.kind) {
      form.append('kind', options.kind);
    }
    return this.http.post(`/drafts/${enc(draftId)}/media/upload`, undefined, { form });
  }
  draftMedia(draftId: string, signal?: AbortSignal): Promise<{ items: MediaAsset[] }> {
    return this.http.get(`/drafts/${enc(draftId)}/media`, { signal });
  }
  /** Direct URL for rendering a stored media asset in img, video or audio tags. */
  mediaUrl(id: string): string {
    return this.http.url(`/media/${enc(id)}`);
  }
  updateMedia(id: string, body: MediaPatch): Promise<MediaAsset> {
    return this.http.patch(`/media/${enc(id)}`, body);
  }
  deleteMedia(id: string): Promise<void> {
    return this.http.delete(`/media/${enc(id)}`);
  }
  addMediaVoiceover(assetId: string, body: MediaVoiceoverRequest = {}): Promise<MediaAsset> {
    return this.http.post(`/media/${enc(assetId)}/voiceover`, body);
  }
  mediaPiperStatus(signal?: AbortSignal): Promise<PiperStatus> {
    return this.http.get('/media/tts/piper/status', { signal });
  }
  installMediaPiper(body: PiperInstallRequest = {}): Promise<PiperStatus> {
    return this.http.post('/media/tts/piper/install', body);
  }
  async previewMediaPiper(body: PiperPreviewRequest = {}, signal?: AbortSignal): Promise<Blob> {
    const url = this.http.url('/media/tts/piper/preview');
    const headers: Record<string, string> = {
      Accept: 'audio/wav, audio/mpeg, application/octet-stream, application/json',
      'Content-Type': 'application/json',
    };
    const token = this.http.csrfToken();
    if (token) {
      headers['X-CSRF-Token'] = token;
    }
    let response: Response;
    try {
      response = await this.fetchFn(url, {
        method: 'POST',
        headers,
        body: JSON.stringify(body),
        credentials: 'same-origin',
        signal,
      });
    } catch (err) {
      if (
        err !== null &&
        typeof err === 'object' &&
        'name' in err &&
        (err as { name?: unknown }).name === 'AbortError'
      ) {
        throw err;
      }
      throw new ApiError(0, 'network', 'Der Server ist nicht erreichbar. Prüfe deine Verbindung.');
    }
    if (!response.ok) {
      let code = 'http_' + response.status;
      let message = `Hörprobe fehlgeschlagen (HTTP ${response.status}).`;
      try {
        const payload = (await response.json()) as {
          error?: { code?: string; message?: string };
        };
        if (payload?.error) {
          code = payload.error.code ?? code;
          message = payload.error.message ?? message;
        }
      } catch {
        // Response body is not JSON; keep the fallback error message.
      }
      throw new ApiError(response.status, code, message);
    }
    return response.blob();
  }
  setMediaProviderKey(id: string, apiKey: string): Promise<void> {
    return this.http.put(`/media/providers/${enc(id)}/key`, { apiKey });
  }
  deleteMediaProviderKey(id: string): Promise<void> {
    return this.http.delete(`/media/providers/${enc(id)}/key`);
  }
  testMediaProvider(providerId: string): Promise<MediaProviderTestResult> {
    return this.http.post(`/media/providers/${enc(providerId)}/test`);
  }
  mediaProviderVoices(id: string, signal?: AbortSignal): Promise<{ voices: MediaVoice[] }> {
    return this.http.get(`/media/providers/${enc(id)}/voices`, { signal });
  }
  mediaProviderAccount(id: string, signal?: AbortSignal): Promise<MediaProviderAccountInfo> {
    return this.http.get(`/media/providers/${enc(id)}/account`, { signal });
  }
  mcpServers(signal?: AbortSignal): Promise<{ servers: MCPServerStatus[] }> {
    return this.http.get('/mcp/servers', { signal });
  }
  probeMcpServer(id: string): Promise<MCPServerStatus> {
    return this.http.post(`/mcp/servers/${enc(id)}/probe`);
  }
  setMcpServerSecret(id: string, body: MCPServerSecretRequest): Promise<void> {
    return this.http.put(`/mcp/servers/${enc(id)}/secret`, body);
  }
  deleteMcpServerSecret(id: string): Promise<void> {
    return this.http.delete(`/mcp/servers/${enc(id)}/secret`);
  }

  // Media storage (S3 / local / hybrid)
  mediaStorageStatus(signal?: AbortSignal): Promise<StorageStatus> {
    return this.http.get('/media/storage/status', { signal });
  }
  testMediaStorage(): Promise<StorageProbeResult> {
    return this.http.post('/media/storage/test');
  }
  setMediaStorageCredentials(body: StorageCredentialsRequest): Promise<void> {
    return this.http.put('/media/storage/credentials', body);
  }
  deleteMediaStorageCredentials(): Promise<void> {
    return this.http.delete('/media/storage/credentials');
  }

  // Headless Chrome live capture for zenit-browser-reel-v1
  mediaBrowserStatus(signal?: AbortSignal): Promise<BrowserCaptureStatus> {
    return this.http.get('/media/browser/status', { signal });
  }
  setMediaBrowserCredentials(body: BrowserCaptureCredentialsRequest): Promise<void> {
    return this.http.put('/media/browser/credentials', body);
  }
  testMediaBrowser(body: BrowserCaptureTestRequest): Promise<BrowserCaptureTestResult> {
    return this.http.post('/media/browser/test', body);
  }

  // Google Flow (single-account OAuth / API-Key for Nano Banana & Veo)
  googleOAuthStatus(signal?: AbortSignal): Promise<GoogleOAuthStatus> {
    return this.http.get('/media/google/oauth/status', { signal });
  }
  setGoogleOAuthClient(body: GoogleOAuthClientRequest): Promise<GoogleOAuthClientResponse> {
    return this.http.put('/media/google/oauth/client', body);
  }
  startGoogleOAuth(): Promise<{ authorizeUrl: string }> {
    return this.http.post('/media/google/oauth/start');
  }
  disconnectGoogleOAuth(): Promise<void> {
    return this.http.delete('/media/google/oauth');
  }
  startGoogleFlow(draftId: string, body: GoogleFlowRequest): Promise<GoogleFlowResult> {
    return this.http.post(`/drafts/${enc(draftId)}/media/google-flow`, body);
  }

  // Media Studio, Style Import, Optimal Settings & Setup Guide
  mediaSetupGuide(signal?: AbortSignal): Promise<SetupGuideResponse> {
    return this.http.get('/media/setup-guide', { signal });
  }
  mediaStyle(signal?: AbortSignal): Promise<BrandStyleState> {
    return this.http.get('/media/style', { signal });
  }
  importMediaStyle(body: StyleImportRequest): Promise<BrandStyleImportResponse> {
    return this.http.post('/media/style/import', body);
  }
  importBrandStyleImages(
    files: File[],
    opts?: { styleNotes?: string; useVision?: boolean },
  ): Promise<BrandStyleImportResponse> {
    const form = new FormData();
    for (const file of files) {
      form.append('images', file, file.name);
    }
    if (opts?.styleNotes) {
      form.append('styleNotes', opts.styleNotes);
    }
    if (opts?.useVision !== undefined) {
      form.append('useVision', String(opts.useVision));
    }
    return this.http.post('/media/style/import-images', undefined, { form });
  }
  importBrandStyleURL(
    url: string,
    opts?: { styleNotes?: string; useVision?: boolean },
  ): Promise<BrandStyleImportResponse> {
    return this.http.post('/media/style/import-url', {
      url,
      styleNotes: opts?.styleNotes,
      useVision: opts?.useVision,
    });
  }
  listBrandStylePresets(signal?: AbortSignal): Promise<BrandStylePresetsResponse> {
    return this.http.get('/media/style/presets', { signal });
  }
  saveBrandStylePreset(body: {
    id?: string;
    name: string;
    description?: string;
    profile: BrandStyleProfile;
  }): Promise<BrandStylePresetSaveResponse> {
    return this.http.post('/media/style/presets', body);
  }
  deleteBrandStylePreset(id: string): Promise<BrandStylePresetsResponse> {
    return this.http.delete(`/media/style/presets/${enc(id)}`);
  }
  saveMediaStyle(
    body: SaveStyleRequest,
  ): Promise<{ profile: BrandStyleProfile; configVersion: number }> {
    return this.http.put('/media/style', body);
  }
  mediaSettings(signal?: AbortSignal): Promise<MediaSettingsResponse> {
    return this.http.get('/media/settings', { signal });
  }
  saveMediaSettings(
    body: SaveMediaSettingsRequest,
  ): Promise<{ version: number; config: MediaConfigDoc }> {
    return this.http.put('/media/settings', body);
  }

  // Insights & Autopilot
  postInsights(
    filter: { days?: number; platform?: string; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<PostInsightsReport> {
    return this.http.get('/insights/posts', {
      query: {
        days: filter.days,
        platform: filter.platform || undefined,
        limit: filter.limit,
      },
      signal,
    });
  }
  insightsOverview(filter: InsightsFilter = {}, signal?: AbortSignal): Promise<InsightsOverview> {
    return this.http.get('/insights/overview', {
      query: {
        days: filter.days,
        platform: filter.platform || undefined,
      },
      signal,
    });
  }
  insightsBreakdown(filter: InsightsFilter = {}, signal?: AbortSignal): Promise<InsightsBreakdown> {
    return this.http.get('/insights/breakdown', {
      query: {
        days: filter.days,
        platform: filter.platform || undefined,
      },
      signal,
    });
  }
  insightsRecommendations(
    filter: InsightsFilter = {},
    signal?: AbortSignal,
  ): Promise<InsightsRecommendations> {
    return this.http.get('/insights/recommendations', {
      query: {
        days: filter.days,
        platform: filter.platform || undefined,
      },
      signal,
    });
  }
  insightsExportUrl(format: InsightsExportFormat, filter: InsightsFilter = {}): string {
    return this.http.url('/insights/export', {
      format,
      days: filter.days,
      platform: filter.platform || undefined,
    });
  }
  async exportInsights(
    format: InsightsExportFormat,
    filter: InsightsFilter = {},
    signal?: AbortSignal,
  ): Promise<Blob> {
    const url = this.insightsExportUrl(format, filter);
    let response: Response;
    try {
      response = await this.fetchFn(url, {
        method: 'GET',
        headers: {
          Accept: format === 'csv' ? 'text/csv, application/json' : 'application/json',
        },
        credentials: 'include',
        signal,
      });
    } catch (err) {
      if (
        err !== null &&
        typeof err === 'object' &&
        'name' in err &&
        (err as { name?: unknown }).name === 'AbortError'
      ) {
        throw err;
      }
      throw new ApiError(0, 'network', 'Der Server ist nicht erreichbar. Prüfe deine Verbindung.');
    }
    if (!response.ok) {
      let code = 'http_' + response.status;
      let message = `Export fehlgeschlagen (HTTP ${response.status}).`;
      try {
        const payload = (await response.json()) as {
          error?: { code?: string; message?: string };
        };
        if (payload?.error) {
          code = payload.error.code ?? code;
          message = payload.error.message ?? message;
        }
      } catch {
        // Response body is not JSON; keep the fallback error message.
      }
      throw new ApiError(response.status, code, message);
    }
    return response.blob();
  }
  syncInsights(): Promise<InsightsSyncResult> {
    return this.http.post('/insights/sync');
  }
  autopilotStatus(signal?: AbortSignal): Promise<AutopilotStatus> {
    return this.http.get('/autopilot/status', { signal });
  }
  runAutopilot(body: AutopilotRunRequest = {}): Promise<{ run: AutopilotRun }> {
    return this.http.post('/autopilot/run', body);
  }
  autopilotRuns(limit = 20, signal?: AbortSignal): Promise<{ items: AutopilotRun[] }> {
    return this.http.get('/autopilot/runs', { query: { limit }, signal });
  }
  upcomingEvents(days = 60, signal?: AbortSignal): Promise<UpcomingEventsResponse> {
    return this.http.get('/events/upcoming', { query: { days }, signal });
  }

  // Community & interaction hub
  communityOverview(signal?: AbortSignal): Promise<CommunityOverview> {
    return this.http.get('/community/overview', { signal });
  }
  communityVouchers(activeOnly?: boolean, signal?: AbortSignal): Promise<CommunityVoucher[]> {
    return this.http
      .get<CommunityVoucher[] | { items: CommunityVoucher[] }>('/community/vouchers', {
        query: activeOnly === undefined ? undefined : { activeOnly },
        signal,
      })
      .then((r) => (Array.isArray(r) ? r : (r.items ?? [])));
  }
  createCommunityVoucher(payload: CommunityVoucherInput): Promise<CommunityVoucher> {
    return this.http.post('/community/vouchers', payload);
  }
  updateCommunityVoucher(
    id: string,
    payload: Partial<CommunityVoucherInput>,
  ): Promise<CommunityVoucher> {
    return this.http.put(`/community/vouchers/${enc(id)}`, payload);
  }
  deleteCommunityVoucher(id: string): Promise<void> {
    return this.http.delete(`/community/vouchers/${enc(id)}`);
  }
  communityVoucherClaims(
    id: string,
    limit?: number,
    signal?: AbortSignal,
  ): Promise<CommunityVoucherClaim[]> {
    return this.http
      .get<CommunityVoucherClaim[] | { items: CommunityVoucherClaim[] }>(
        `/community/vouchers/${enc(id)}/claims`,
        {
          query: limit === undefined ? undefined : { limit },
          signal,
        },
      )
      .then((r) => (Array.isArray(r) ? r : (r.items ?? [])));
  }
  communityFaqs(activeOnly?: boolean, signal?: AbortSignal): Promise<CommunityFAQ[]> {
    return this.http
      .get<CommunityFAQ[] | { items: CommunityFAQ[] }>('/community/faqs', {
        query: activeOnly === undefined ? undefined : { activeOnly },
        signal,
      })
      .then((r) => (Array.isArray(r) ? r : (r.items ?? [])));
  }
  createCommunityFaq(payload: CommunityFAQInput): Promise<CommunityFAQ> {
    return this.http.post('/community/faqs', payload);
  }
  updateCommunityFaq(id: string, payload: Partial<CommunityFAQInput>): Promise<CommunityFAQ> {
    return this.http.put(`/community/faqs/${enc(id)}`, payload);
  }
  deleteCommunityFaq(id: string): Promise<void> {
    return this.http.delete(`/community/faqs/${enc(id)}`);
  }
  communityActivity(
    params: CommunityActivityFilter = {},
    signal?: AbortSignal,
  ): Promise<CommunityInteractionLog[]> {
    return this.http
      .get<CommunityInteractionLog[] | { items: CommunityInteractionLog[] }>(
        '/community/activity',
        {
          query: {
            platform: params.platform || undefined,
            kind: params.kind || undefined,
            limit: params.limit,
          },
          signal,
        },
      )
      .then((r) => (Array.isArray(r) ? r : (r.items ?? [])));
  }
  communitySettings(signal?: AbortSignal): Promise<CommunitySettingsResponse> {
    return this.http.get('/community/settings', { signal });
  }
  saveCommunitySettings(
    data: CommunityConfig,
    version: number,
  ): Promise<CommunitySettingsResponse> {
    return this.http.put('/community/settings', { data, version });
  }
  communityDiscordDMTest(userId: string, message: string): Promise<CommunityDiscordDMTestResult> {
    return this.http.post('/community/discord/dm-test', { userId, message });
  }
  communityBackendStatus(signal?: AbortSignal): Promise<CommunityBackendStatus> {
    return this.http.get('/community/backend/status', { signal });
  }
  saveCommunityBackendKey(apiKey: string): Promise<{ ok: boolean; hasApiKey: boolean }> {
    return this.http.put('/community/backend/key', { apiKey });
  }
  testCommunityBackend(): Promise<CommunityBackendTestResult> {
    return this.http.post('/community/backend/test', {});
  }
  syncCommunityBackend(): Promise<CommunityBackendSyncResult> {
    return this.http.post('/community/backend/sync', {});
  }
  communityDiscordReactTest(
    channelId: string,
    messageId: string,
    emojis: string[],
  ): Promise<CommunityDiscordReactTestResult> {
    return this.http.post('/community/discord/react-test', { channelId, messageId, emojis });
  }

  /** WebSocket URL of a CLI session (install, login, uninstall). */
  sessionSocketUrl(sessionId: string, location: Location = globalThis.location): string {
    const scheme = location.protocol === 'https:' ? 'wss:' : 'ws:';
    return `${scheme}//${location.host}${this.http.url(`/ws/sessions/${enc(sessionId)}`)}`;
  }
}
