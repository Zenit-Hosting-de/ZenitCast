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

  it('passes mediaLogs filters through ApiClient query serialization', async () => {
    const { api, requests } = setup({ 'GET /api/media/logs': () => jsonResponse({ items: [] }) });
    await api.mediaLogs(15);
    expect(requests[0].url).toBe('/api/media/logs?limit=15');
    await api.mediaLogs({ draftId: 'd1', status: '', kind: 'image', limit: 5 });
    expect(requests[1].url).toBe('/api/media/logs?draftId=d1&kind=image&limit=5');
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

  it('sends bulk approve drafts request', async () => {
    const response = {
      approved: ['d1', 'd2'],
      failed: [{ id: 'd3', code: 'conflict', message: 'version mismatch' }],
    };
    const { api, requests } = setup({
      'POST /api/drafts/bulk-approve': () => jsonResponse(response),
    });
    await expect(api.bulkApproveDrafts(['d1', 'd2', 'd3'])).resolves.toEqual(response);
    expect(requests[0].url).toBe('/api/drafts/bulk-approve');
    expect(JSON.parse(String(requests[0].body))).toEqual({ ids: ['d1', 'd2', 'd3'] });
  });

  it('sends bulk discard ideas request', async () => {
    const response = {
      discarded: ['i1'],
      failed: [{ id: 'i2', code: 'not_found', message: 'missing idea' }],
    };
    const { api, requests } = setup({
      'POST /api/ideas/bulk-discard': () => jsonResponse(response),
    });
    await expect(api.bulkDiscardIdeas(['i1', 'i2'])).resolves.toEqual(response);
    expect(requests[0].url).toBe('/api/ideas/bulk-discard');
    expect(JSON.parse(String(requests[0].body))).toEqual({ ids: ['i1', 'i2'] });
  });

  it('sends poll all sources request with empty JSON body', async () => {
    const response = {
      polled: 2,
      failed: 1,
      newItems: 5,
      results: [
        { sourceId: 's1', name: 'Feed A', newItems: 5 },
        { sourceId: 's2', name: 'Feed B', newItems: 0, error: 'timeout' },
      ],
    };
    const { api, requests } = setup({
      'POST /api/sources/poll-all': () => jsonResponse(response),
    });
    await expect(api.pollAllSources()).resolves.toEqual(response);
    expect(requests[0].url).toBe('/api/sources/poll-all');
    expect(JSON.parse(String(requests[0].body))).toEqual({});
  });
});
