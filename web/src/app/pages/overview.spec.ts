import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { FETCH } from '../core/api-client';
import { Responder, fakeFetch, jsonResponse } from '../core/testing';
import { OverviewPage } from './overview';

async function setup(dashboard: Responder) {
  const fake = fakeFetch({ 'GET /api/dashboard': dashboard });
  TestBed.configureTestingModule({
    providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
  });
  const fixture = TestBed.createComponent(OverviewPage);
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
  return fixture.nativeElement as HTMLElement;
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
});
