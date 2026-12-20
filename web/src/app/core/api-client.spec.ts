import { TestBed } from '@angular/core/testing';
import { ApiClient, ApiError, FETCH, errorMessage } from './api-client';
import { emptyResponse, fakeFetch, jsonResponse } from './testing';

describe('ApiClient', () => {
  function setup(routes: Parameters<typeof fakeFetch>[0]) {
    const fake = fakeFetch(routes);
    TestBed.configureTestingModule({ providers: [{ provide: FETCH, useValue: fake.fetch }] });
    return { client: TestBed.inject(ApiClient), requests: fake.requests };
  }

  it('sends GET without CSRF header and parses JSON', async () => {
    const { client, requests } = setup({ 'GET /api/things': () => jsonResponse([{ id: 1 }]) });
    client.csrfToken.set('tok');
    const result = await client.get<{ id: number }[]>('/things');
    expect(result).toEqual([{ id: 1 }]);
    expect(requests[0].headers['X-CSRF-Token']).toBeUndefined();
    expect(requests[0].headers['Accept']).toBe('application/json');
  });

  it('adds the CSRF header and a JSON body on non-GET requests', async () => {
    const { client, requests } = setup({
      'POST /api/things': () => jsonResponse({ ok: true }, 201),
    });
    client.csrfToken.set('tok-123');
    await client.post('/things', { name: 'a' });
    expect(requests[0].headers['X-CSRF-Token']).toBe('tok-123');
    expect(requests[0].headers['Content-Type']).toBe('application/json');
    expect(requests[0].body).toBe('{"name":"a"}');
  });

  it('omits the CSRF header while no token is known', async () => {
    const { client, requests } = setup({ 'POST /api/auth/login': () => jsonResponse({}) });
    await client.post('/auth/login', { username: 'u', password: 'p' });
    expect(requests[0].headers['X-CSRF-Token']).toBeUndefined();
  });

  it('returns undefined for 204', async () => {
    const { client } = setup({ 'DELETE /api/things/1': () => emptyResponse() });
    await expect(client.delete('/things/1')).resolves.toBeUndefined();
  });

  it('builds query strings and skips empty values', async () => {
    const { client, requests } = setup({ 'GET /api/ideas': () => jsonResponse([]) });
    await client.get('/ideas', {
      query: { status: 'NEW', limit: 10, offset: 0, before: undefined, x: '' },
    });
    expect(requests[0].url).toBe('/api/ideas?status=NEW&limit=10&offset=0');
    expect(client.url('/ideas?status=NEW', { limit: 5 })).toBe('/api/ideas?status=NEW&limit=5');
  });

  it('normalizes HTTP methods and omits CSRF header on safe methods', async () => {
    const { client, requests } = setup({
      'OPTIONS /api/things': () => emptyResponse(),
      'PATCH /api/things/1': () => emptyResponse(),
    });
    client.csrfToken.set('tok-123');
    await client.request('options', '/things');
    expect(requests[0].method).toBe('OPTIONS');
    expect(requests[0].headers['X-CSRF-Token']).toBeUndefined();
    await client.request('patch', '/things/1', { body: { a: 1 } });
    expect(requests[1].method).toBe('PATCH');
    expect(requests[1].headers['X-CSRF-Token']).toBe('tok-123');
  });

  it('rethrows AbortError without wrapping it as a network error', async () => {
    const abortErr = Object.assign(new Error('aborted'), { name: 'AbortError' });
    TestBed.configureTestingModule({
      providers: [{ provide: FETCH, useValue: () => Promise.reject(abortErr) }],
    });
    const client = TestBed.inject(ApiClient);
    await expect(client.get('/drafts')).rejects.toBe(abortErr);
  });

  it('rethrows AbortError raised while reading an error response body', async () => {
    const abortErr = Object.assign(new Error('aborted'), { name: 'AbortError' });
    const fakeResponse = {
      ok: false,
      status: 500,
      json: () => Promise.reject(abortErr),
    } as unknown as Response;
    TestBed.configureTestingModule({
      providers: [{ provide: FETCH, useValue: () => Promise.resolve(fakeResponse) }],
    });
    const client = TestBed.inject(ApiClient);
    await expect(client.get('/drafts')).rejects.toBe(abortErr);
  });

  it('maps API errors including validation details', async () => {
    const { client } = setup({
      'PUT /api/config/brand': () =>
        jsonResponse(
          {
            error: {
              code: 'invalid',
              message: 'Ungültig',
              details: [{ path: '/voice', message: 'fehlt' }],
            },
          },
          422,
        ),
    });
    client.csrfToken.set('t');
    const err = await client.put('/config/brand', {}).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    const apiErr = err as ApiError;
    expect(apiErr.status).toBe(422);
    expect(apiErr.code).toBe('invalid');
    expect(apiErr.message).toBe('Ungültig');
    expect(apiErr.details).toEqual([{ path: '/voice', message: 'fehlt' }]);
    expect(errorMessage(err)).toBe('Ungültig fehlt');
  });

  it('adds field details to the generic validation message', () => {
    const err = new ApiError(422, 'invalid', 'Prüfe deine Eingaben.', [
      { path: 'timezone', message: 'Diese Zeitzone ist unbekannt.' },
    ]);
    expect(errorMessage(err)).toBe('Prüfe deine Eingaben. Diese Zeitzone ist unbekannt.');
    const same = new ApiError(422, 'invalid', 'Gib eine Begründung an.', [
      { path: 'comment', message: 'Gib eine Begründung an.' },
    ]);
    expect(errorMessage(same)).toBe('Gib eine Begründung an.');
  });

  it('falls back to a generic error for non-JSON bodies', async () => {
    const { client } = setup({ 'GET /api/x': () => new Response('boom', { status: 502 }) });
    const err = (await client.get('/x').catch((e: unknown) => e)) as ApiError;
    expect(err.status).toBe(502);
    expect(err.code).toBe('http_502');
  });

  it('throws ApiError with invalid_response for malformed JSON on ok responses', async () => {
    const { client } = setup({
      'GET /api/x': () => new Response('{not json', { status: 200 }),
    });
    const err = (await client.get('/x').catch((e: unknown) => e)) as ApiError;
    expect(err).toBeInstanceOf(ApiError);
    expect(err.status).toBe(200);
    expect(err.code).toBe('invalid_response');
  });

  it('reports network failures as ApiError with status 0', async () => {
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: () => Promise.reject(new TypeError('Failed to fetch')) },
      ],
    });
    const client = TestBed.inject(ApiClient);
    const err = (await client.get('/x').catch((e: unknown) => e)) as ApiError;
    expect(err).toBeInstanceOf(ApiError);
    expect(err.status).toBe(0);
    expect(err.code).toBe('network');
  });

  it('calls the unauthorized handler on 401, but not for auth or setup endpoints', async () => {
    const { client } = setup({
      'GET /api/drafts': () =>
        jsonResponse({ error: { code: 'unauthorized', message: 'nope' } }, 401),
      'GET /api/setup-check': () =>
        jsonResponse({ error: { code: 'unauthorized', message: 'nope' } }, 401),
      'GET /api/setup/status': () =>
        jsonResponse({ error: { code: 'unauthorized', message: 'nope' } }, 401),
      'GET /api/auth/me': () =>
        jsonResponse({ error: { code: 'unauthorized', message: 'nope' } }, 401),
    });
    const handler = vi.fn();
    client.onUnauthorized(handler);
    await client.get('/auth/me').catch(() => undefined);
    await client.get('/setup/status').catch(() => undefined);
    expect(handler).not.toHaveBeenCalled();
    await client.get('/drafts').catch(() => undefined);
    await client.get('/setup-check').catch(() => undefined);
    expect(handler).toHaveBeenCalledTimes(2);
  });

  it('does not trigger the unauthorized handler on 403', async () => {
    const { client } = setup({
      'GET /api/users': () => jsonResponse({ error: { code: 'forbidden', message: 'nope' } }, 403),
    });
    const handler = vi.fn();
    client.onUnauthorized(handler);
    await expect(client.get('/users')).rejects.toMatchObject({ status: 403 });
    expect(handler).not.toHaveBeenCalled();
  });

  it('sends multipart bodies without a JSON content type', async () => {
    const { client, requests } = setup({ 'POST /api/upload': () => emptyResponse() });
    client.csrfToken.set('t');
    const form = new FormData();
    form.append('archive', new Blob(['x']), 'a.zip');
    await client.post('/upload', undefined, { form });
    expect(requests[0].headers['Content-Type']).toBeUndefined();
    expect(requests[0].body).toBe(form);
    expect(requests[0].headers['X-CSRF-Token']).toBe('t');
  });

  it('normalizes non-array error details to an empty array', async () => {
    const { client } = setup({
      'POST /api/items': () =>
        jsonResponse(
          { error: { code: 'bad_request', message: 'invalid', details: 'not-an-array' } },
          400,
        ),
    });
    await expect(client.post('/items', {})).rejects.toMatchObject({
      status: 400,
      code: 'bad_request',
      details: [],
    });
  });
});
