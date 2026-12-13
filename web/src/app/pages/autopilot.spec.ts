import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { ZToast } from 'zenit-ui';
import { ApiClient, FETCH } from '../core/api-client';
import { AutopilotStatus, PlatformInfo, Role } from '../core/models';
import { Session } from '../core/session';
import { Responder, fakeFetch, jsonResponse } from '../core/testing';
import { AutopilotPage } from './autopilot';

const relIso = (offsetMs: number) => new Date(Date.now() + offsetMs).toISOString();

const PLATFORMS: PlatformInfo[] = [
  { id: 'tiktok', displayName: 'TikTok', capabilities: {}, auth: 'oauth' },
  { id: 'meta', displayName: 'Meta', capabilities: {}, auth: 'oauth' },
  { id: 'linkedin', displayName: 'LinkedIn', capabilities: {}, auth: 'oauth' },
  { id: 'x', displayName: 'X', capabilities: {}, auth: 'oauth' },
  { id: 'bluesky', displayName: 'Bluesky', capabilities: {}, auth: 'app-password' },
];

function sampleStatus(overrides: Partial<AutopilotStatus> = {}): AutopilotStatus {
  return {
    enabled: true,
    workerAlive: true,
    schedulerRunning: true,
    updatedAt: relIso(-30_000),
    summary: {
      healthyAccounts: 1,
      expiringAccounts: 1,
      expiredOrErrorAccounts: 1,
      scheduledCount: 4,
      retryQueueCount: 1,
      failedCount: 2,
      activeRateLimits: 1,
    },
    tokenRefresh: {
      enabled: true,
      leadTimeSeconds: 3600,
      lastRunAt: relIso(-300_000),
      refreshedCount: 3,
      failedCount: 0,
      expiringSoonCount: 1,
    },
    platformHealth: [
      {
        accountId: 'acc-tt',
        platform: 'tiktok',
        displayName: '@zenitcast_tt',
        status: 'expiring',
        tokenExpiresAt: relIso(1800_000),
        expiresInSeconds: 1800,
        refreshSupported: true,
        lastRefreshedAt: relIso(-86_400_000),
      },
      {
        accountId: 'acc-li',
        platform: 'linkedin',
        displayName: 'ZenitCast GmbH',
        status: 'connected',
        tokenExpiresAt: relIso(864_000_000),
        expiresInSeconds: 864_000,
        refreshSupported: true,
      },
      {
        accountId: 'acc-bsky',
        platform: 'bluesky',
        displayName: 'zenit.bsky.social',
        status: 'error',
        refreshSupported: false,
        rateLimitedUntil: relIso(600_000),
        lastError: 'Authentifizierung fehlgeschlagen',
      },
    ],
    rateLimits: [
      {
        platform: 'bluesky',
        accountId: 'acc-bsky',
        until: relIso(600_000),
      },
    ],
    retryQueue: [
      {
        entryId: 'sched-retry-1',
        draftId: 'draft-retry-1',
        platform: 'x',
        accountId: 'acc-x',
        excerpt: 'Kurzer Hinweis auf das neue Release',
        attempt: 2,
        maxAttempts: 5,
        nextRetryAt: relIso(420_000),
        rateLimited: true,
        errorCode: 'rate_limit',
        lastError: 'HTTP 429 Too Many Requests',
      },
    ],
    failedPublications: [
      {
        entryId: 'sched-fail-1',
        draftId: 'draft-fail-1',
        publicationId: 'pub-1',
        platform: 'tiktok',
        accountId: 'acc-tt',
        excerpt: '9:16 Clip zum Autopilot-Start',
        plannedAt: relIso(-1_800_000),
        attempts: 3,
        lastError: 'Upload-Timeout beim Video-Polling',
        canRetry: true,
      },
      {
        entryId: 'sched-fail-2',
        draftId: 'draft-fail-2',
        platform: 'meta',
        excerpt: 'Reel zu unseren Zeitslots',
        plannedAt: relIso(-3_600_000),
        attempts: 5,
        lastError: 'Permanenter Token-Fehler',
        canRetry: false,
      },
    ],
    ...overrides,
  };
}

async function setup(routes: Record<string, Responder>, role: Role = 'ADMIN') {
  const fake = fakeFetch({
    'GET /api/platforms': () => jsonResponse(PLATFORMS),
    'GET /api/campaigns': () => jsonResponse([{ id: 'camp-1', name: 'Launch 2026', slug: 'launch' }]),
    ...routes,
  });
  TestBed.configureTestingModule({
    providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
  });
  TestBed.inject(ApiClient).csrfToken.set('csrf');
  TestBed.inject(Session).user.set({
    id: 'u1',
    username: 'user',
    displayName: 'Test User',
    role,
    active: true,
    createdAt: relIso(-86_400_000),
  });
  const fixture = TestBed.createComponent(AutopilotPage);
  const settle = async () => {
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
  };
  await settle();
  return {
    fixture,
    el: fixture.nativeElement as HTMLElement,
    requests: fake.requests,
    toast: TestBed.inject(ZToast),
    settle,
  };
}

describe('AutopilotPage', () => {
  it('renders autopilot status, platform health, retry queue and failed publications', async () => {
    const { el } = await setup({
      'GET /api/autopilot/status': () => jsonResponse(sampleStatus()),
    });
    const text = el.textContent ?? '';
    expect(text).toContain('Autopilot');
    expect(text).toContain('Bereit');
    expect(text).toContain('@zenitcast_tt');
    expect(text).toContain('TikTok');
    expect(text).toContain('Läuft bald ab');
    expect(text).toContain('Verbunden');
    expect(text).toContain('Fehler');
    expect(text).toContain('Authentifizierung fehlgeschlagen');
    expect(text).toContain('Upload-Timeout beim Video-Polling');
    expect(text).toContain('9:16 Clip zum Autopilot-Start');
    expect(text).toContain('2 / 5');
    expect(text).toContain('rate_limit: HTTP 429 Too Many Requests');
    expect(text).toContain('Nicht wiederholbar');
  });

  it('shows worker/scheduler alerts when inactive and load error when status fails', async () => {
    const down = await setup({
      'GET /api/autopilot/status': () => jsonResponse(sampleStatus({ workerAlive: false })),
    });
    expect(down.el.querySelector('z-alert')?.textContent).toContain('Der Worker läuft nicht.');

    TestBed.resetTestingModule();
    const err = await setup({
      'GET /api/autopilot/status': () =>
        jsonResponse({ error: { code: 'internal', message: 'Backend down' } }, 500),
    });
    expect(err.el.querySelector('[role="alert"]')?.textContent).toContain(
      'Autopilot-Status ist nicht geladen',
    );
  });

  it('triggers single and batch retries for failed publications', async () => {
    const { el, requests, toast, settle } = await setup({
      'GET /api/autopilot/status': () => jsonResponse(sampleStatus()),
      'POST /api/autopilot/retry-failed': (req) => {
        const body = JSON.parse(String(req.body)) as { entryIds?: string[]; all?: boolean };
        if (body.all) {
          return jsonResponse({ retried: ['sched-fail-1'], failed: [] });
        }
        return jsonResponse({ retried: body.entryIds ?? [], failed: [] });
      },
    });

    const singleBtn = el.querySelector(
      'button[aria-label="Veröffentlichung TikTok erneut versuchen"]',
    ) as HTMLButtonElement;
    expect(singleBtn).toBeTruthy();
    singleBtn.click();
    await settle();

    const retryCalls = requests.filter((r) => r.url === '/api/autopilot/retry-failed');
    expect(JSON.parse(String(retryCalls[0].body))).toEqual({ entryIds: ['sched-fail-1'] });
    expect(toast.toasts().at(-1)?.text).toContain('Veröffentlichung wird erneut versucht');

    const allBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Alle erneut versuchen'),
    ) as HTMLButtonElement;
    allBtn.click();
    await settle();

    const secondRetryCalls = requests.filter((r) => r.url === '/api/autopilot/retry-failed');
    expect(JSON.parse(String(secondRetryCalls[1].body))).toEqual({ all: true });
    expect(toast.toasts().at(-1)?.text).toContain('1 Veröffentlichungen erneut eingereiht');
  });

  it('triggers manual account token refresh and global due token refresh', async () => {
    const { el, requests, toast, settle } = await setup({
      'GET /api/autopilot/status': () => jsonResponse(sampleStatus()),
      'POST /api/autopilot/token-refresh': (req) => {
        const body = JSON.parse(String(req.body)) as { accountId?: string; force?: boolean };
        if (body.accountId) {
          return jsonResponse({
            checked: 1,
            refreshed: 1,
            failed: 0,
            results: [
              {
                accountId: body.accountId,
                platform: 'tiktok',
                displayName: '@zenitcast_tt',
                status: 'refreshed',
              },
            ],
          });
        }
        return jsonResponse({ checked: 3, refreshed: 1, failed: 0, results: [] });
      },
    });

    const singleBtn = el.querySelector(
      'button[aria-label="Token für @zenitcast_tt erneuern"]',
    ) as HTMLButtonElement;
    singleBtn.click();
    await settle();

    const calls = requests.filter((r) => r.url === '/api/autopilot/token-refresh');
    expect(JSON.parse(String(calls[0].body))).toEqual({ accountId: 'acc-tt', force: true });
    expect(toast.toasts().at(-1)?.text).toContain('Token für @zenitcast_tt erneuern'.replace('erneuern', 'erneuert'));

    const allBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Fällige Tokens erneuern'),
    ) as HTMLButtonElement;
    allBtn.click();
    await settle();

    const secondCalls = requests.filter((r) => r.url === '/api/autopilot/token-refresh');
    expect(JSON.parse(String(secondCalls[1].body))).toEqual({});
    expect(toast.toasts().at(-1)?.text).toContain('1 Tokens erneuert');
  });

  it('enforces role visibility for REVIEWER and EDITOR', async () => {
    const reviewer = await setup(
      { 'GET /api/autopilot/status': () => jsonResponse(sampleStatus()) },
      'REVIEWER',
    );
    expect(reviewer.el.textContent).toContain('Erneut versuchen');
    expect(reviewer.el.textContent).not.toContain('Token erneuern');
    expect(reviewer.el.textContent).not.toContain('Multi-Plattform-Crossposting');

    TestBed.resetTestingModule();
    const editor = await setup(
      { 'GET /api/autopilot/status': () => jsonResponse(sampleStatus()) },
      'EDITOR',
    );
    expect(editor.el.textContent).toContain('Multi-Plattform-Crossposting');
    expect(editor.el.textContent).not.toContain('Token erneuern');
    expect(editor.el.textContent).not.toContain('Alle erneut versuchen');
    expect(
      editor.el.querySelector('button[aria-label="Veröffentlichung TikTok erneut versuchen"]'),
    ).toBeNull();
  });

  it('validates and submits multi-platform crossposting with format hints', async () => {
    const { el, requests, settle } = await setup(
      {
        'GET /api/autopilot/status': () => jsonResponse(sampleStatus()),
        'POST /api/autopilot/crosspost': () =>
          jsonResponse({
            ideaId: 'idea-42',
            postId: 'post-42',
            jobIds: ['job-1', 'job-2'],
            platforms: [
              { platform: 'tiktok', mediaFormat: 'vertical-9x16', aspectRatio: '9:16' },
              { platform: 'linkedin', mediaFormat: 'feed-post' },
            ],
            autoApprove: true,
            autoSchedule: true,
          }),
      },
      'EDITOR',
    );

    const submitBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Crossposting starten'),
    ) as HTMLButtonElement;

    // Missing title/notes shows inline validation error.
    submitBtn.click();
    await settle();
    expect(el.textContent).toContain('Gib mindestens einen Titel oder Notizen an.');

    const titleInput = el.querySelector('#cp-title') as HTMLInputElement;
    titleInput.value = 'Autopilot Launch';
    titleInput.dispatchEvent(new Event('input'));
    const angleInput = el.querySelector('#cp-angle') as HTMLInputElement;
    angleInput.value = 'Developer Teams';
    angleInput.dispatchEvent(new Event('input'));
    const urlInput = el.querySelector('#cp-url') as HTMLInputElement;
    urlInput.value = 'https://zenitcast.example/autopilot';
    urlInput.dispatchEvent(new Event('input'));

    // Select TikTok and LinkedIn via checkboxes inside PlatformPicker.
    const checkboxes = [...el.querySelectorAll('z-checkbox input[type="checkbox"]')] as HTMLInputElement[];
    // First 5 checkboxes belong to PlatformPicker (tiktok, meta, linkedin, x, bluesky), next 2 are autoApprove/autoSchedule.
    checkboxes[0].click(); // tiktok
    checkboxes[2].click(); // linkedin
    checkboxes[5].click(); // autoApprove
    checkboxes[6].click(); // autoSchedule
    await settle();

    const formatHints = el.querySelector('[aria-label="Gewählte Medienformate"]')?.textContent ?? '';
    expect(formatHints).toContain('TikTok: 9:16 Video/Reel');
    expect(formatHints).toContain('LinkedIn: Feed-Post');

    submitBtn.click();
    await settle();

    const cpReq = requests.find((r) => r.url === '/api/autopilot/crosspost');
    expect(cpReq).toBeTruthy();
    expect(JSON.parse(String(cpReq!.body))).toEqual({
      title: 'Autopilot Launch',
      angle: 'Developer Teams',
      targetUrl: 'https://zenitcast.example/autopilot',
      platforms: ['tiktok', 'linkedin'],
      autoApprove: true,
      autoSchedule: true,
    });
    expect(el.textContent).toContain('Crossposting gestartet');
    expect(el.textContent).toContain('2 Generierungs-Jobs gestartet');
    expect(el.querySelector('a[href="/review"]')).toBeTruthy();
    expect(el.querySelector('a[href="/ideas"]')).toBeTruthy();
    expect(el.querySelector('a[href="/schedule"]')).toBeTruthy();
  });

  it('reports partial retry warnings and crosspost API errors', async () => {
    const { el, toast, settle } = await setup({
      'GET /api/autopilot/status': () => jsonResponse(sampleStatus()),
      'POST /api/autopilot/retry-failed': () =>
        jsonResponse({
          retried: ['sched-fail-1'],
          failed: [{ entryId: 'sched-fail-2', error: 'Konto getrennt' }],
        }),
      'POST /api/autopilot/crosspost': () =>
        jsonResponse({ error: { code: 'invalid', message: 'Keine aktive Plattform.' } }, 422),
    });

    const allBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Alle erneut versuchen'),
    ) as HTMLButtonElement;
    allBtn.click();
    await settle();
    expect(toast.toasts().at(-1)?.text).toContain('1 erneut eingereiht, 1 fehlgeschlagen');

    const titleInput = el.querySelector('#cp-title') as HTMLInputElement;
    titleInput.value = 'Test';
    titleInput.dispatchEvent(new Event('input'));
    const checkboxes = [...el.querySelectorAll('z-checkbox input[type="checkbox"]')] as HTMLInputElement[];
    checkboxes[0].click();
    await settle();

    const submitBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Crossposting starten'),
    ) as HTMLButtonElement;
    submitBtn.click();
    await settle();

    expect(el.textContent).toContain('Crossposting fehlgeschlagen');
    expect(el.textContent).toContain('Keine aktive Plattform.');
  });
});
