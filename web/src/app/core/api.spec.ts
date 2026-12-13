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
