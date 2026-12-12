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
});
