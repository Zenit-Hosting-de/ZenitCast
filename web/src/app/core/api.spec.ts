import { TestBed } from '@angular/core/testing';
import { Api } from './api';
import { ApiClient, FETCH } from './api-client';
import { emptyResponse, fakeFetch, jsonResponse } from './testing';

describe('Api', () => {
  function setup(routes: Parameters<typeof fakeFetch>[0]) {
    const fake = fakeFetch(routes);
    TestBed.configureTestingModule({ providers: [{ provide: FETCH, useValue: fake.fetch }] });
    TestBed.inject(ApiClient).csrfToken.set('csrf');
    return { api: TestBed.inject(Api), requests: fake.requests };
  }

  it('saves a config document with data, version and comment', async () => {
    const { api, requests } = setup({
      'PUT /api/config/brand': () =>
        jsonResponse({ key: 'brand', version: 3, data: {}, updatedBy: 'a', updatedAt: '' }),
    });
    const doc = await api.saveConfig('brand', { voice: 'ruhig' }, 2, 'Ton angepasst');
    expect(doc.version).toBe(3);
    expect(JSON.parse(String(requests[0].body))).toEqual({
      data: { voice: 'ruhig' },
      version: 2,
      comment: 'Ton angepasst',
    });
  });

  it('accepts terms when installing an adapter', async () => {
    const { api, requests } = setup({
      'POST /api/llm/adapters/claude/install': () => jsonResponse({ sessionId: 's1' }),
    });
    await expect(api.installAdapter('claude')).resolves.toEqual({ sessionId: 's1' });
    expect(JSON.parse(String(requests[0].body))).toEqual({ acceptTerms: true });
  });

  it('encodes path segments', async () => {
    const { api, requests } = setup({ 'POST /api/drafts/a%2Fb/reject': () => emptyResponse() });
    await api.rejectDraft('a/b', 'zu lang');
    expect(requests[0].url).toBe('/api/drafts/a%2Fb/reject');
    expect(JSON.parse(String(requests[0].body))).toEqual({ comment: 'zu lang' });
  });

  it('passes draft filters as query parameters', async () => {
    const { api, requests } = setup({ 'GET /api/drafts': () => jsonResponse([]) });
    await api.drafts({ status: 'IN_REVIEW', platform: 'mastodon', limit: 50 });
    expect(requests[0].url).toBe('/api/drafts?status=IN_REVIEW&platform=mastodon&limit=50');
  });

  it('saves an OAuth app and reads source types', async () => {
    const { api, requests } = setup({
      'PUT /api/platforms/linkedin/oauth-client': () =>
        jsonResponse({
          clientId: 'id',
          configured: true,
          redirectUri: 'https://c/api/oauth/linkedin/callback',
        }),
      'GET /api/sources/types': () => jsonResponse([{ type: 'rss' }]),
    });
    await expect(api.saveOAuthClient('linkedin', { clientId: 'id' })).resolves.toMatchObject({
      configured: true,
    });
    expect(JSON.parse(String(requests[0].body))).toEqual({ clientId: 'id' });
    await expect(api.sourceTypes()).resolves.toEqual([{ type: 'rss' }]);
  });

  it('builds the WebSocket URL from the page location', () => {
    const { api } = setup({});
    expect(
      api.sessionSocketUrl('abc', { protocol: 'https:', host: 'cast.example' } as Location),
    ).toBe('wss://cast.example/api/ws/sessions/abc');
    expect(
      api.sessionSocketUrl('abc', { protocol: 'http:', host: 'localhost:8080' } as Location),
    ).toBe('ws://localhost:8080/api/ws/sessions/abc');
  });

  it('calls the MCP server and preset endpoints', async () => {
    const server = {
      id: 'srv/1',
      name: 'OpenArt',
      preset: 'openart',
      enabled: true,
      transport: 'http' as const,
      endpoint: 'https://openart.example/mcp',
      command: '',
      args: [],
      headers: {},
      env: {},
      capabilities: ['image' as const, 'video' as const],
      timeoutSeconds: 30,
      secretHeader: 'Authorization',
      secretPrefix: 'Bearer ',
      secretEnvVar: '',
      hasApiKey: true,
      toolMapping: { image: 'generate_image' },
    };
    const { api, requests } = setup({
      'GET /api/mcp/presets': () => jsonResponse([]),
      'GET /api/mcp/servers': () => jsonResponse([server]),
      'GET /api/mcp/servers/srv%2F1': () => jsonResponse(server),
      'POST /api/mcp/servers': () => jsonResponse(server, 201),
      'PATCH /api/mcp/servers/srv%2F1': () => jsonResponse({ ...server, enabled: false }),
      'DELETE /api/mcp/servers/srv%2F1': () => emptyResponse(),
      'POST /api/mcp/servers/srv%2F1/test': () =>
        jsonResponse({ ok: true, latencyMs: 42, tools: [{ name: 'generate_image' }] }),
      'GET /api/mcp/servers/srv%2F1/tools': () => jsonResponse([{ name: 'generate_image' }]),
    });

    await expect(api.mcpPresets()).resolves.toEqual([]);
    await expect(api.mcpServers()).resolves.toEqual([server]);
    await expect(api.mcpServer('srv/1')).resolves.toEqual(server);

    const { id: _omit, hasApiKey: _has, ...input } = server;
    void _omit;
    void _has;
    await expect(api.createMcpServer({ ...input, apiKey: 'secret' })).resolves.toEqual(server);
    expect(JSON.parse(String(requests[3].body))).toMatchObject({ apiKey: 'secret' });

    await expect(api.updateMcpServer('srv/1', { enabled: false })).resolves.toMatchObject({
      enabled: false,
    });
    await api.deleteMcpServer('srv/1');
    await expect(api.testMcpServer('srv/1')).resolves.toMatchObject({ ok: true, latencyMs: 42 });
    await expect(api.mcpServerTools('srv/1')).resolves.toEqual([{ name: 'generate_image' }]);
  });

  it('calls the draft media endpoints and builds asset URLs', async () => {
    const updated = { id: 'd1', version: 2 };
    const { api, requests } = setup({
      'POST /api/drafts/d%2F1/media/regenerate': () => jsonResponse(updated),
      'POST /api/drafts/d%2F1/media/upload': () => jsonResponse(updated),
      'DELETE /api/drafts/d%2F1/media/a%2F1': () => jsonResponse(updated),
    });

    await expect(
      api.regenerateDraftMedia('d/1', {
        kind: 'image',
        prompt: 'Neon city',
        aspectRatio: '9:16',
        providerId: 'openart',
        replaceAssetId: 'a/0',
        version: 1,
      }),
    ).resolves.toEqual(updated);
    expect(JSON.parse(String(requests[0].body))).toEqual({
      kind: 'image',
      prompt: 'Neon city',
      aspectRatio: '9:16',
      providerId: 'openart',
      replaceAssetId: 'a/0',
      version: 1,
    });

    const file = new File(['hello'], 'clip.mp4', { type: 'video/mp4' });
    await expect(
      api.uploadDraftMedia('d/1', file, {
        kind: 'video',
        altText: 'Teaser',
        aspectRatio: '9:16',
        replaceAssetId: 'a/1',
        version: 2,
      }),
    ).resolves.toEqual(updated);
    const form = requests[1].body as FormData;
    expect(form).toBeInstanceOf(FormData);
    expect((form.get('file') as File).name).toBe('clip.mp4');
    expect(form.get('kind')).toBe('video');
    expect(form.get('altText')).toBe('Teaser');
    expect(form.get('aspectRatio')).toBe('9:16');
    expect(form.get('replaceAssetId')).toBe('a/1');
    expect(form.get('version')).toBe('2');

    await expect(api.deleteDraftMedia('d/1', 'a/1', 2)).resolves.toEqual(updated);
    expect(requests[2].url).toBe('/api/drafts/d%2F1/media/a%2F1?version=2');

    await expect(api.deleteDraftMedia('d/1', 'a/1')).resolves.toEqual(updated);
    expect(requests[3].url).toBe('/api/drafts/d%2F1/media/a%2F1');

    expect(api.mediaAssetUrl('a/1')).toBe('/api/media/assets/a%2F1');
  });

  it('tests, refreshes and verifies all accounts', async () => {
    const { api, requests } = setup({
      'POST /api/accounts/a%2F1/test': () =>
        jsonResponse({
          ok: true,
          message: 'OK',
          status: 'connected',
          canRefresh: true,
          needsRefresh: false,
          checkedAt: '2026-12-12T10:00:00Z',
        }),
      'POST /api/accounts/a%2F1/refresh': () =>
        jsonResponse({
          ok: true,
          refreshed: true,
          message: 'Token erneuert.',
          status: 'connected',
          tokenExpiresAt: '2027-01-01T00:00:00Z',
        }),
      'POST /api/accounts/verify-all': () =>
        jsonResponse({
          results: [
            {
              accountId: 'a/1',
              platform: 'tiktok',
              displayName: 'Studio',
              ok: true,
              message: 'Verbunden',
            },
          ],
        }),
    });

    await expect(api.testAccount('a/1')).resolves.toMatchObject({
      ok: true,
      canRefresh: true,
      needsRefresh: false,
    });
    await expect(api.refreshAccount('a/1')).resolves.toMatchObject({
      ok: true,
      refreshed: true,
      tokenExpiresAt: '2027-01-01T00:00:00Z',
    });
    await expect(api.verifyAllAccounts()).resolves.toMatchObject({
      results: [{ accountId: 'a/1', platform: 'tiktok', ok: true }],
    });
    expect(requests.map((r) => `${r.method} ${r.url}`)).toEqual([
      'POST /api/accounts/a%2F1/test',
      'POST /api/accounts/a%2F1/refresh',
      'POST /api/accounts/verify-all',
    ]);
  });

  it('calls autopilot status, token refresh, crosspost and retry-failed endpoints', async () => {
    const { api, requests } = setup({
      'GET /api/autopilot/status': () => jsonResponse({ enabled: true }),
      'POST /api/autopilot/token-refresh': () => jsonResponse({ checked: 2, refreshed: 1, failed: 0, results: [] }),
      'POST /api/autopilot/crosspost': () =>
        jsonResponse({
          ideaId: 'i1',
          postId: 'p1',
          jobIds: ['j1'],
          platforms: [{ platform: 'tiktok', mediaFormat: 'vertical-9x16' }],
          autoApprove: true,
          autoSchedule: false,
        }),
      'POST /api/autopilot/retry-failed': () => jsonResponse({ retried: ['e1'], failed: [] }),
    });

    await expect(api.autopilotStatus()).resolves.toMatchObject({ enabled: true });
    await expect(api.triggerTokenRefresh({ accountId: 'a1', force: true })).resolves.toMatchObject({
      refreshed: 1,
    });
    expect(JSON.parse(String(requests[1].body))).toEqual({ accountId: 'a1', force: true });

    await expect(
      api.startCrosspost({ title: 'Test', platforms: ['tiktok'], autoApprove: true }),
    ).resolves.toMatchObject({ postId: 'p1' });
    expect(JSON.parse(String(requests[2].body))).toEqual({
      title: 'Test',
      platforms: ['tiktok'],
      autoApprove: true,
    });

    await expect(api.retryFailedPublications({ entryIds: ['e1'] })).resolves.toEqual({
      retried: ['e1'],
      failed: [],
    });
    expect(JSON.parse(String(requests[3].body))).toEqual({ entryIds: ['e1'] });
  });

  it('generates draft subtitles and loads performance report with filters', async () => {
    const subtitleResult = {
      srt: '1\n00:00:00,000 --> 00:00:02,000\nHallo\n',
      vtt: 'WEBVTT\n\n00:00:00.000 --> 00:00:02.000\nHallo\n',
      cueCount: 1,
      burnedIn: false,
      fallbackReason: 'ffmpeg_not_found',
      ffmpegAvailable: false,
      subtitleAttachment: {
        format: 'srt',
        filename: 'd-1.srt',
        content: '1\n00:00:00,000 --> 00:00:02,000\nHallo\n',
      },
    };
    const perfReport = {
      windowDays: 90,
      platform: 'youtube',
      generatedAt: '2026-12-12T10:00:00Z',
      summary: {
        totalPosts: 4,
        totalImpressions: 1200,
        totalLikes: 80,
        totalComments: 12,
        totalShares: 8,
        totalClicks: 30,
        avgEngagementRate: 8.3,
      },
      byPlatform: [],
      byHookPattern: [],
      byPostingTime: [],
      byMediaFormat: [],
      topPosts: [],
      learnings: ['Kurze Fragen als Hook performen am besten.'],
      promptPreview: 'Learnings: ...',
    };
    const { api, requests } = setup({
      'POST /api/drafts/d%2F1/subtitles': () => jsonResponse(subtitleResult),
      'GET /api/analytics/performance': () => jsonResponse(perfReport),
    });

    await expect(
      api.generateDraftSubtitles('d/1', {
        format: 'srt',
        burnIn: true,
        style: { preset: 'shorts' },
      }),
    ).resolves.toEqual(subtitleResult);
    expect(JSON.parse(String(requests[0].body))).toEqual({
      format: 'srt',
      burnIn: true,
      style: { preset: 'shorts' },
    });

    await expect(
      api.performanceReport({ days: 90, platform: 'youtube', limit: 10 }),
    ).resolves.toEqual(perfReport);
    expect(requests[1].url).toBe('/api/analytics/performance?days=90&platform=youtube&limit=10');
  });

  it('fetches campaign templates and creates a campaign from a template', async () => {
    const template = {
      id: 'gameserver-launch',
      name: 'GameServer-Launch',
      slugPrefix: 'gameserver-launch',
      category: 'Launch',
      description: 'Neues GameServer-Produkt',
      defaultDurationDays: 14,
      recommendedPlatforms: ['discord', 'mastodon'],
      hashtags: ['GameServer'],
      promptHints: 'Performance hervorheben',
      matchTags: ['gameserver'],
    };
    const created = {
      id: 'c2',
      slug: 'gameserver-launch-hytale',
      name: 'Hytale Launch',
      description: 'Neues GameServer-Produkt',
      active: true,
    };
    const { api, requests } = setup({
      'GET /api/campaigns/templates': () => jsonResponse([template]),
      'POST /api/campaigns/from-template': () => jsonResponse(created, 201),
    });
    await expect(api.campaignTemplates()).resolves.toEqual([template]);
    await expect(
      api.createCampaignFromTemplate({
        templateId: 'gameserver-launch',
        name: 'Hytale Launch',
        slug: 'gameserver-launch-hytale',
      }),
    ).resolves.toEqual(created);
    expect(JSON.parse(String(requests[1].body))).toEqual({
      templateId: 'gameserver-launch',
      name: 'Hytale Launch',
      slug: 'gameserver-launch-hytale',
    });
  });

  it('lists, accepts and dismisses campaign suggestions', async () => {
    const suggestion = {
      id: 'sug/1',
      sourceId: 's1',
      sourceItemId: 'i1',
      templateId: 'promo-rabatt',
      templateName: 'Promo/Rabatt',
      suggestedName: 'Oster-Rabatt',
      suggestedSlug: 'promo-ostern',
      description: '20 % Rabatt',
      reason: 'Angebot erkannt',
      tags: ['promo'],
      status: 'PENDING' as const,
      createdAt: '2026-12-07T09:00:00Z',
    };
    const campaign = {
      id: 'c3',
      slug: 'promo-ostern',
      name: 'Oster-Rabatt',
      description: '20 % Rabatt',
      active: true,
    };
    const { api, requests } = setup({
      'GET /api/campaigns/suggestions': () => jsonResponse([suggestion]),
      'POST /api/campaigns/suggestions/sug%2F1/accept': () =>
        jsonResponse({ campaign, suggestion: { ...suggestion, status: 'ACCEPTED', campaignId: 'c3' } }),
      'POST /api/campaigns/suggestions/sug%2F1/dismiss': () =>
        jsonResponse({ ...suggestion, status: 'DISMISSED' }),
    });
    await expect(api.campaignSuggestions('PENDING')).resolves.toEqual([suggestion]);
    expect(requests[0].url).toBe('/api/campaigns/suggestions?status=PENDING');

    const accepted = await api.acceptCampaignSuggestion('sug/1', { active: true });
    expect(accepted.campaign.id).toBe('c3');
    expect(requests[1].url).toBe('/api/campaigns/suggestions/sug%2F1/accept');
    expect(JSON.parse(String(requests[1].body))).toEqual({ active: true });

    const dismissed = await api.dismissCampaignSuggestion('sug/1');
    expect(dismissed.status).toBe('DISMISSED');
    expect(requests[2].url).toBe('/api/campaigns/suggestions/sug%2F1/dismiss');
  });
});
