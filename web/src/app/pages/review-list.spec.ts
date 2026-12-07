import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { FETCH } from '../core/api-client';
import { fakeFetch, jsonResponse } from '../core/testing';
import { ReviewListPage } from './review-list';

describe('ReviewListPage', () => {
  it('shows the drafts when the platforms fail to load', async () => {
    const fake = fakeFetch({ 'GET /api/drafts': () => jsonResponse([]) });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    const fixture = TestBed.createComponent(ReviewListPage);
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelector('#review-platform')).not.toBeNull();
    expect(el.textContent).not.toContain('werden geladen');
  });
});
