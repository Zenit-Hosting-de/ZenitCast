import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { ZToast } from 'zenit-ui';
import { ApiClient, FETCH } from '../core/api-client';
import { Role } from '../core/models';
import { Session } from '../core/session';
import { Responder, fakeFetch, jsonResponse } from '../core/testing';
import { OverviewPage } from './overview';

async function setup(
  dashboard: Responder,
  role?: Role,
  extraRoutes: Record<string, Responder> = {},
) {
  const fake = fakeFetch({ 'GET /api/dashboard': dashboard, ...extraRoutes });
  TestBed.configureTestingModule({
    providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
  });
  TestBed.inject(ApiClient).csrfToken.set('csrf');
  if (role) {
    TestBed.inject(Session).user.set({
      id: 'u1',
      username: 'admin',
      displayName: 'Admin',
      role,
      active: true,
      createdAt: '2026-01-01T00:00:00Z',
    });
  }
  const fixture = TestBed.createComponent(OverviewPage);
  const settle = async () => {
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
  };
  await settle();
  return Object.assign(fixture.nativeElement as HTMLElement, {
    requests: fake.requests,
    settle,
  });
}

const inHours = (h: number) => new Date(Date.now() + h * 3_600_000).toISOString();

describe('OverviewPage', () => {
  it('shows figures, relative times and status words', async () => {
    const el = await setup(() =>
      jsonResponse({
        pendingReview: 1,
        scheduled: 12,
        failed: 2,
        scheduledNext: [
          {
            id: 's1',
            draftId: 'd1',
            plannedAt: inHours(3),
            status: 'PLANNED',
            draft: { id: 'd1', platform: 'mastodon', text: 'Hallo Welt', status: 'SCHEDULED' },
          },
        ],
        adapters: [
          { id: 'claude', displayName: 'Claude', state: { health: 'UP' } },
          { id: 'codex', displayName: 'Codex', state: { health: 'NOT_LOGGED_IN' } },
        ],
        recentPublications: [
          {
            id: 'p1',
            platform: 'x',
            status: 'FAILED',
            lastError: 'Token abgelaufen',
            createdAt: inHours(-2),
          },
        ],
      }),
    );
    const text = el.textContent ?? '';
    expect(text).toContain('1 Entwurf wartet auf deine Freigabe.');
    expect(text).toContain('nächster in 3 Stunden');
    const planned = [...el.querySelectorAll('z-metric')].find((m) =>
      m.textContent?.includes('Geplante Posts'),
    );
    expect(planned?.textContent).toContain('12');
    expect(text).toContain('1 nicht bereit');
    expect(text).toContain('Geplant');
    expect(text).toContain('Nicht angemeldet');
    expect(text).toContain('vor 2 Stunden');
    expect(text).toContain('Token abgelaufen');
    const time = el.querySelector('time');
    expect(time?.getAttribute('datetime')).toBeTruthy();
    expect(time?.getAttribute('title')).toMatch(/^\d\d\.\d\d\.\d{4}, \d\d:\d\d$/);
  });

  it('shows empty states with a next step', async () => {
    const el = await setup(() =>
      jsonResponse({
        pendingReview: 0,
        scheduled: 0,
        failed: 0,
        scheduledNext: [],
        adapters: [],
        recentPublications: [],
      }),
    );
    const text = el.textContent ?? '';
    expect(text).toContain('Keine Entwürfe warten auf Freigabe.');
    expect(text).toContain('Kein Post geplant');
    expect(text).toContain('Kein Adapter eingerichtet');
    expect(text).toContain('Noch nichts veröffentlicht');
  });

  const fresh = {
    pendingReview: 0,
    scheduled: 0,
    failed: 0,
    scheduledNext: [],
    adapters: [
      { id: 'claude', displayName: 'Claude', state: { health: 'NOT_INSTALLED' } },
      { id: 'codex', displayName: 'Codex', state: { health: 'NOT_INSTALLED' } },
      { id: 'gemini', displayName: 'Gemini', state: { health: 'NOT_LOGGED_IN' } },
    ],
    recentPublications: [],
    workerAlive: true,
    runningJobs: 0,
    failedJobs: 0,
    newIdeas: 3,
    accountsConnected: 0,
    sources: 0,
  };

  it('guides an admin through the first steps on a fresh installation', async () => {
    const el = await setup(() => jsonResponse(fresh), 'ADMIN');
    const panel = [...el.querySelectorAll('z-panel')].find((p) =>
      p.textContent?.includes('Erste Schritte'),
    );
    expect(panel).toBeTruthy();
    const links = [...(panel?.querySelectorAll('a') ?? [])].map((a) => a.getAttribute('href'));
    expect(links).toEqual(['/llm', '/accounts', '/sources', '/ideas', '/review']);
    const text = panel?.textContent ?? '';
    expect(text).toContain('LLM-CLI installieren und anmelden');
    expect(text).toContain('Plattform-Konto verbinden');
    expect(text).toContain('Quelle anlegen');
    expect(text).toContain('Idee annehmen, Entwurf freigeben und planen');
    expect(text).toContain('Offen');
    expect(text).toContain('Optional');
    expect(text).not.toContain('Erledigt');
    const all = el.textContent ?? '';
    expect(all).toContain('1 nicht bereit · 2 nicht installiert');
    expect(all).toContain('Kein Adapter ist bereit');
    const ideas = [...el.querySelectorAll('z-metric')].find((m) =>
      m.textContent?.includes('Neue Ideen'),
    );
    expect(ideas?.textContent).toContain('3');
    expect(el.querySelector('a[href="/ideas"]')).toBeTruthy();
    expect(el.querySelector('z-alert')).toBeNull();
  });

  it('hides the first steps from editors', async () => {
    const el = await setup(() => jsonResponse(fresh), 'EDITOR');
    expect(el.textContent).not.toContain('Erste Schritte');
  });

  it('hides the first steps once everything is done', async () => {
    const el = await setup(
      () =>
        jsonResponse({
          ...fresh,
          scheduled: 1,
          adapters: [{ id: 'claude', displayName: 'Claude', state: { health: 'UP' } }],
          accountsConnected: 1,
          sources: 0,
        }),
      'ADMIN',
    );
    const text = el.textContent ?? '';
    expect(text).not.toContain('Erste Schritte');
    expect(text).not.toContain('Kein Adapter ist bereit');
    expect(text).toContain('Alle bereit');
  });

  it('marks finished steps as done', async () => {
    const el = await setup(
      () =>
        jsonResponse({
          ...fresh,
          adapters: [{ id: 'claude', displayName: 'Claude', state: { health: 'UP' } }],
          accountsConnected: 2,
        }),
      'ADMIN',
    );
    const badges = [...el.querySelectorAll('z-panel z-rows z-badge')].map((b) =>
      b.textContent?.trim(),
    );
    expect(badges).toEqual(['Erledigt', 'Erledigt', 'Optional', 'Offen']);
  });

  it('warns when the worker is not running', async () => {
    const el = await setup(() => jsonResponse({ ...fresh, workerAlive: false }), 'ADMIN');
    const alert = el.querySelector('z-alert');
    expect(alert?.getAttribute('class')).toContain('z-alert--danger');
    expect(alert?.textContent).toContain('Der Worker läuft nicht.');
    expect(alert?.textContent).toContain('Prüfe den Worker-Container (Logs).');
  });

  it('offers a retry when loading fails', async () => {
    const el = await setup(() =>
      jsonResponse({ error: { code: 'internal', message: 'Datenbank nicht erreichbar' } }, 500),
    );
    expect(el.querySelector('[role="alert"]')?.textContent).toContain(
      'Die Übersicht ist nicht geladen',
    );
    expect(
      [...el.querySelectorAll('button')].some((b) => b.textContent?.includes('Erneut versuchen')),
    ).toBe(true);
  });

  it('shows platform health & autopilot summary and retries failed publications', async () => {
    const el = await setup(() => jsonResponse(fresh), 'REVIEWER', {
      'GET /api/autopilot/status': () =>
        jsonResponse({
          enabled: true,
          workerAlive: true,
          schedulerRunning: true,
          updatedAt: inHours(0),
          summary: {
            healthyAccounts: 2,
            expiringAccounts: 1,
            expiredOrErrorAccounts: 0,
            scheduledCount: 3,
            retryQueueCount: 1,
            failedCount: 1,
            activeRateLimits: 0,
          },
          tokenRefresh: {
            enabled: true,
            leadTimeSeconds: 3600,
            refreshedCount: 1,
            failedCount: 0,
            expiringSoonCount: 1,
          },
          platformHealth: [],
          rateLimits: [],
          retryQueue: [],
          failedPublications: [
            {
              entryId: 'entry-fail-1',
              draftId: 'draft-fail-1',
              platform: 'tiktok',
              excerpt: 'Video-Teaser',
              plannedAt: inHours(-1),
              attempts: 3,
              lastError: 'Upload fehlgeschlagen',
              canRetry: true,
            },
          ],
        }),
      'POST /api/autopilot/retry-failed': () =>
        jsonResponse({ retried: ['entry-fail-1'], failed: [] }),
    });

    const text = el.textContent ?? '';
    expect(text).toContain('Plattform-Health & Autopilot');
    expect(text).toContain('2 verbunden');
    expect(text).toContain('1 Tokens laufen bald ab');
    expect(text).toContain('1 aktive Retries');
    expect(text).toContain('Video-Teaser');
    expect(text).toContain('Upload fehlgeschlagen');
    expect(el.querySelector('a[href="/autopilot"]')).toBeTruthy();

    const retryBtn = el.querySelector(
      'button[aria-label="Veröffentlichung TikTok erneut versuchen"]',
    ) as HTMLButtonElement;
    expect(retryBtn).toBeTruthy();
    retryBtn.click();
    await el.settle();

    const retryCall = el.requests.find((r) => r.url === '/api/autopilot/retry-failed');
    expect(retryCall).toBeTruthy();
    expect(JSON.parse(String(retryCall!.body))).toEqual({ entryIds: ['entry-fail-1'] });
    expect(TestBed.inject(ZToast).toasts().at(-1)?.text).toContain(
      'Veröffentlichung wird erneut versucht',
    );
  });

  it('stays stable when autopilot status fails and hides retry from editors', async () => {
    const el = await setup(() => jsonResponse(fresh), 'EDITOR', {
      'GET /api/autopilot/status': () =>
        jsonResponse({ error: { code: 'internal', message: 'Autopilot aus' } }, 500),
    });
    expect(el.textContent).toContain('Übersicht');
    expect(el.textContent).not.toContain('Plattform-Health & Autopilot');
  });

  it('links to the performance analytics page', async () => {
    const el = await setup(() => jsonResponse(fresh), 'ADMIN');
    const links = [...el.querySelectorAll('a[href="/analytics"]')];
    expect(links.length).toBeGreaterThanOrEqual(1);
    expect(el.textContent).toContain('Performance & Learnings');
  });
});
