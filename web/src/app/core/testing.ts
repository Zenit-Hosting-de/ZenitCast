/** Test helpers: a scripted fetch that records requests. */
export interface RecordedRequest {
  url: string;
  method: string;
  headers: Record<string, string>;
  body: unknown;
}

export type Responder = (req: RecordedRequest) => Response | Promise<Response>;

export function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

export function emptyResponse(status = 204): Response {
  return new Response(null, { status });
}

/** Creates a fake fetch; `routes` maps "METHOD /path" (without query) to a responder. */
export function fakeFetch(routes: Record<string, Responder>) {
  const requests: RecordedRequest[] = [];
  const fn = async (input: RequestInfo | URL, init: RequestInit = {}): Promise<Response> => {
    const url = String(input);
    const method = init.method ?? 'GET';
    const req: RecordedRequest = {
      url,
      method,
      headers: (init.headers as Record<string, string>) ?? {},
      body: init.body,
    };
    requests.push(req);
    const path = url.split('?')[0];
    const responder = routes[`${method} ${path}`];
    if (!responder) {
      return jsonResponse(
        { error: { code: 'not_found', message: `no route ${method} ${path}` } },
        404,
      );
    }
    return responder(req);
  };
  return { fetch: fn as typeof fetch, requests };
}
