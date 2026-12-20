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

  it('fetches Instagram one-click status', async () => {
    const status = {
      appConfigured: true,
      appId: '12345',
      redirectUri: 'https://cast.example/api/meta/instagram/callback',
      publicMediaReady: true,
      publicUrl: 'https://cast.example',
      connectedInstagramCount: 1,
      connectedFacebookCount: 0,
      accounts: [
        {
          id: 'acc-1',
          displayName: 'Zenit IG',
          target: 'instagram' as const,
          pageId: 'page-1',
          pageName: 'Zenit Page',
          instagramUserId: 'ig-1',
          instagramUsername: 'zenithq',
          imageUrl: 'https://cdn.example/ig.png',
          status: 'connected',
        },
      ],
    };
    const { api, requests } = setup({
      'GET /api/meta/instagram/status': () => jsonResponse(status),
    });
    await expect(api.instagramStatus()).resolves.toEqual(status);
    expect(requests[0].method).toBe('GET');
    expect(requests[0].url).toBe('/api/meta/instagram/status');
  });

  it('starts Instagram discovery with autoConnectSingle flag', async () => {
    const { api, requests } = setup({
      'POST /api/meta/instagram/discover/start': () =>
        jsonResponse({ authorizeUrl: 'https://facebook.com/dialog/oauth?state=s1' }),
    });
    await expect(api.startInstagramDiscover()).resolves.toEqual({
      authorizeUrl: 'https://facebook.com/dialog/oauth?state=s1',
    });
    expect(requests[0].method).toBe('POST');
    expect(requests[0].url).toBe('/api/meta/instagram/discover/start');
    expect(JSON.parse(String(requests[0].body))).toEqual({ autoConnectSingle: true });

    await api.startInstagramDiscover(false);
    expect(JSON.parse(String(requests[1].body))).toEqual({ autoConnectSingle: false });
  });

  it('encodes token when loading an Instagram discovery session', async () => {
    const session = {
      expiresAt: '2026-12-19T10:15:00Z',
      pages: [
        {
          pageId: 'p1',
          pageName: 'Brand Page',
          hasInstagram: true,
          instagramUserId: 'ig1',
          instagramUsername: 'brand',
          instagramName: 'Brand Official',
          profilePictureUrl: 'https://cdn.example/p.png',
          followersCount: 1200,
          mediaCount: 42,
          alreadyConnectedInstagram: false,
          alreadyConnectedPage: true,
        },
      ],
    };
    const { api, requests } = setup({
      'GET /api/meta/instagram/discover/tok%2F1%2B2': () => jsonResponse(session),
    });
    await expect(api.getInstagramDiscovery('tok/1+2')).resolves.toEqual(session);
    expect(requests[0].method).toBe('GET');
    expect(requests[0].url).toBe('/api/meta/instagram/discover/tok%2F1%2B2');
  });

  it('connects selected Instagram and Page accounts', async () => {
    const body = {
      discoveryToken: 'disc-token',
      items: [
        {
          pageId: 'p1',
          target: 'instagram' as const,
          displayName: 'Brand IG',
          imageUrl: 'https://cdn.example/ig.png',
        },
        { pageId: 'p1', target: 'page' as const },
      ],
    };
    const result = {
      accounts: [
        {
          id: 'acc-1',
          platform: 'meta',
          displayName: 'Brand IG',
          settings: { target: 'instagram', pageId: 'p1' },
          status: 'connected',
          createdAt: '2026-12-19T10:00:00Z',
        },
      ],
      skipped: [{ pageId: 'p1', target: 'page', reason: 'already_connected' }],
    };
    const { api, requests } = setup({
      'POST /api/meta/instagram/connect': () => jsonResponse(result),
    });
    await expect(api.connectInstagramAccounts(body)).resolves.toEqual(result);
    expect(requests[0].method).toBe('POST');
    expect(requests[0].url).toBe('/api/meta/instagram/connect');
    expect(JSON.parse(String(requests[0].body))).toEqual(body);
  });

  it('patches a Meta account with encoded id', async () => {
    const patch = { displayName: 'Renamed IG', imageUrl: 'https://cdn.example/new.png' };
    const updated = {
      id: 'acc/1',
      platform: 'meta',
      displayName: 'Renamed IG',
      settings: { imageUrl: 'https://cdn.example/new.png' },
      status: 'connected',
      createdAt: '2026-12-19T10:00:00Z',
    };
    const { api, requests } = setup({
      'PATCH /api/meta/accounts/acc%2F1': () => jsonResponse(updated),
    });
    await expect(api.patchMetaAccount('acc/1', patch)).resolves.toEqual(updated);
    expect(requests[0].method).toBe('PATCH');
    expect(requests[0].url).toBe('/api/meta/accounts/acc%2F1');
    expect(JSON.parse(String(requests[0].body))).toEqual(patch);
  });

  it('sends useVision on style import and passes through vision status fields', async () => {
    const profile = {
      sampleCount: 12,
      analyzedImages: 6,
      visualStyle: 'Minimalist tech editorial',
      colorPalette: ['#0f172a', '#38bdf8'],
      colorRoles: { background: '#0f172a', accent: '#38bdf8' },
      visionAnalyzedImages: 0,
      signatureHashtags: ['#zenit'],
      doRules: [],
      dontRules: [],
      topSamples: [],
      importedAt: '2026-12-20T15:00:00Z',
    };
    const state = {
      profile,
      brandVisualStyle: 'Minimalist tech editorial',
      accounts: [],
      visionReady: true,
      visionProvider: 'openai',
    };
    const { api, requests } = setup({
      'POST /api/media/style/import': () => jsonResponse({ profile }),
      'GET /api/media/style': () => jsonResponse(state),
    });

    await expect(
      api.importMediaStyle({ accountId: 'acc-1', limit: 12, useVision: false }),
    ).resolves.toEqual({ profile });
    expect(requests[0].method).toBe('POST');
    expect(requests[0].url).toBe('/api/media/style/import');
    expect(JSON.parse(String(requests[0].body))).toEqual({
      accountId: 'acc-1',
      limit: 12,
      useVision: false,
    });

    await expect(api.mediaStyle()).resolves.toEqual(state);
    expect(requests[1].method).toBe('GET');
    expect(requests[1].url).toBe('/api/media/style');
  });
});
