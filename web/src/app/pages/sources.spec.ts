import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { FETCH } from '../core/api-client';
import { Session } from '../core/session';
import { Source } from '../core/models';
import { fakeFetch, jsonResponse } from '../core/testing';
import { SourceDialog, SourcesPage } from './sources';

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

describe('SourceDialog', () => {
  it('removes the default campaign when none is chosen', async () => {
    const source = {
      id: 's1',
      name: 'Blog',
      type: 'rss',
      config: { url: 'https://example.org/feed' },
      enabled: true,
      pollInterval: 15 * 60 * 1e9,
      autoGenerateIdeas: true,
      autoApprove: false,
      defaultCampaignId: 'c1',
      targetPlatforms: [],
    } as unknown as Source;
    const fake = fakeFetch({ 'PATCH /api/sources/s1': () => jsonResponse(source) });
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        {
          provide: DIALOG_DATA,
          useValue: {
            source,
            campaigns: [{ id: 'c1', slug: 'winter', name: 'Winter', active: true }],
            types: null,
          },
        },
        { provide: DialogRef, useValue: { close: () => undefined } },
      ],
    });
    const fixture = TestBed.createComponent(SourceDialog);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const select = el.querySelector('#src-campaign') as HTMLSelectElement;
    select.value = '';
    select.dispatchEvent(new Event('input'));
    select.dispatchEvent(new Event('change'));
    await settle(fixture);
    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Speichern')!.click();
    await settle(fixture);
    const patch = fake.requests.find((r) => r.method === 'PATCH');
    expect(patch).toBeTruthy();
    expect(JSON.parse(String(patch!.body))).toHaveProperty('defaultCampaignId', '');
  });

  it('sends the auto-approval chosen in the dialog', async () => {
    const source = {
      id: 's1',
      name: 'Blog',
      type: 'rss',
      config: { url: 'https://example.org/feed' },
      enabled: true,
      pollInterval: 15 * 60 * 1e9,
      autoGenerateIdeas: true,
      autoApprove: false,
      targetPlatforms: [],
    } as unknown as Source;
    const fake = fakeFetch({ 'PATCH /api/sources/s1': () => jsonResponse(source) });
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DIALOG_DATA, useValue: { source, campaigns: [], types: null } },
        { provide: DialogRef, useValue: { close: () => undefined } },
      ],
    });
    const fixture = TestBed.createComponent(SourceDialog);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const toggle = el.querySelector('input[aria-label="Auto-Freigabe"]') as HTMLInputElement;
    expect(toggle).toBeTruthy();
    expect(toggle.checked).toBe(false);
    toggle.click();
    await settle(fixture);
    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Speichern')!.click();
    await settle(fixture);
    const patch = fake.requests.find((r) => r.method === 'PATCH');
    expect(patch).toBeTruthy();
    expect(JSON.parse(String(patch!.body))).toHaveProperty('autoApprove', true);
  });
});

describe('SourcesPage', () => {
  it('opens the source dialog when the campaigns fail to load', async () => {
    const fake = fakeFetch({
      'GET /api/sources': () => jsonResponse([]),
      'GET /api/sources/types': () => jsonResponse([]),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    TestBed.inject(Session).user.set({
      id: 'u1',
      username: 'admin',
      displayName: 'Admin',
      role: 'ADMIN',
      active: true,
      createdAt: '2026-12-07T09:00:00Z',
    });
    const fixture = TestBed.createComponent(SourcesPage);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Quelle anlegen')!
      .click();
    await settle(fixture);
    expect(document.querySelector('app-source-dialog')).not.toBeNull();
  });
});
