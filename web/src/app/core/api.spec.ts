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
});
