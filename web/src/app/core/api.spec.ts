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
});
