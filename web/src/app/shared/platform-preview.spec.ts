import { TestBed } from '@angular/core/testing';
import { FETCH } from '../core/api-client';
import { MediaAsset } from '../core/models';
import { fakeFetch } from '../core/testing';
import { PlatformPreviewComponent } from './platform-preview';

const NOW = '2026-12-19T10:00:00Z';

function mediaAsset(over: Partial<MediaAsset> = {}): MediaAsset {
  return {
    id: 'img-1',
    draftId: 'd1',
    kind: 'image',
    status: 'ready',
    source: 'upload',
    altText: 'Produktbanner',
    sizeBytes: 4096,
    selected: true,
    sortOrder: 0,
    createdAt: NOW,
    updatedAt: NOW,
    ...over,
  };
}

async function createPreview(inputs: Record<string, unknown>) {
  const fake = fakeFetch({});
  TestBed.configureTestingModule({
    providers: [{ provide: FETCH, useValue: fake.fetch }],
  });
  const fixture = TestBed.createComponent(PlatformPreviewComponent);
  for (const [key, value] of Object.entries(inputs)) {
    fixture.componentRef.setInput(key, value);
  }
  fixture.detectChanges();
  await fixture.whenStable();
  fixture.detectChanges();
  return {
    fixture,
    el: fixture.nativeElement as HTMLElement,
  };
}

describe('PlatformPreviewComponent', () => {
  it.each([
    ['mastodon', 'Mastodon', '@zenitcast@social.example'],
    ['bluesky', 'Bluesky', '@zenitcast.bsky.social'],
    ['x', 'X', '@zenitcast'],
    ['linkedin', 'LinkedIn', 'Unternehmensseite'],
    ['instagram', 'Instagram', 'Feed-Beitrag'],
    ['facebook', 'Facebook', 'Seite · Öffentlich'],
    ['reddit', 'Reddit', 'r/zenitcast'],
    ['meta', 'Meta', 'Instagram / Facebook'],
  ])('renders platform-specific header and metadata for %s', async (id, label, expectedMeta) => {
    const { el } = await createPreview({
      platform: id,
      text: 'Beispielbeitrag für die Vorschau',
    });

    const region = el.querySelector('[role="region"]');
    expect(region?.getAttribute('aria-label')).toBe(`${label}-Vorschau`);
    expect(el.textContent).toContain(label);
    expect(el.textContent).toContain(expectedMeta);
    expect(
      el.querySelector('[data-testid="platform-reddit-title"], [data-testid="platform-text"]')
        ?.textContent,
    ).toContain('Beispielbeitrag für die Vorschau');
  });

  it('falls back cleanly for unknown platform names and empty text', async () => {
    const { el } = await createPreview({
      platform: 'threads',
      text: '   ',
    });

    expect(el.querySelector('[role="region"]')?.getAttribute('aria-label')).toBe(
      'threads-Vorschau',
    );
    expect(el.textContent).toContain('Noch kein Beitragstext vorhanden.');
    expect(el.querySelector('[data-testid="platform-char-counter"]')).toBeNull();
  });

  it('renders first line as title heading for Reddit posts', async () => {
    const { el } = await createPreview({
      platform: 'reddit',
      text: 'Release-Titel\nAusführliche Beschreibung im zweiten Absatz.',
    });

    expect(el.querySelector('[data-testid="platform-reddit-title"]')?.textContent?.trim()).toBe(
      'Release-Titel',
    );
    expect(el.querySelector('[data-testid="platform-text"]')?.textContent?.trim()).toBe(
      'Ausführliche Beschreibung im zweiten Absatz.',
    );
  });

  it('normalizes and deduplicates hashtags', async () => {
    const { el } = await createPreview({
      platform: 'mastodon',
      text: 'Hallo Welt',
      hashtags: ['zenitcast', '#Mastodon', '  ZENITCAST  ', '   ', '#open source'],
    });

    const tags = [...el.querySelectorAll('[data-testid="platform-hashtags"] li')].map((li) =>
      li.textContent?.trim(),
    );
    expect(tags).toEqual(['#zenitcast', '#Mastodon', '#opensource']);
  });

  it('renders safe http/https links and blocks unsafe URL schemes', async () => {
    const { fixture, el } = await createPreview({
      platform: 'bluesky',
      text: 'Mehr Infos',
      linkUrl: 'https://zenitcast.example/blog/post-1',
    });

    const link = el.querySelector('[data-testid="platform-link-card"]') as HTMLAnchorElement | null;
    expect(link).not.toBeNull();
    expect(link?.getAttribute('href')).toBe('https://zenitcast.example/blog/post-1');
    expect(link?.getAttribute('target')).toBe('_blank');
    expect(link?.getAttribute('rel')).toBe('noopener noreferrer');
    expect(link?.textContent).toContain('zenitcast.example');
    expect(el.querySelector('[data-testid="platform-link-invalid"]')).toBeNull();

    fixture.componentRef.setInput('linkUrl', 'javascript:alert(1)');
    fixture.detectChanges();

    expect(el.querySelector('[data-testid="platform-link-card"]')).toBeNull();
    expect(el.querySelector('a[href^="javascript:"]')).toBeNull();
    const invalid = el.querySelector('[data-testid="platform-link-invalid"]');
    expect(invalid?.textContent).toContain('Ungültiger Link');
  });

  it('shows Unicode grapheme counter with neutral, warning (>=90%) and danger (>limit) states', async () => {
    const { fixture, el } = await createPreview({
      platform: 'x',
      text: '🚀'.repeat(5),
      maxChars: 10,
    });

    const counter = () => el.querySelector('[data-testid="platform-char-counter"]') as HTMLElement;
    expect(counter().textContent?.trim()).toBe('5 / 10');
    expect(counter().classList.contains('z-badge--warning')).toBe(false);
    expect(counter().classList.contains('z-badge--danger')).toBe(false);
    expect(el.querySelector('[data-testid="platform-char-limit-warning"]')).toBeNull();

    fixture.componentRef.setInput('text', 'A'.repeat(9));
    fixture.detectChanges();
    expect(counter().textContent?.trim()).toBe('9 / 10 (Fast am Limit)');
    expect(counter().classList.contains('z-badge--warning')).toBe(true);
    expect(counter().getAttribute('aria-label')).toContain('fast am Limit');
    expect(el.querySelector('[data-testid="platform-char-limit-warning"]')).toBeNull();

    fixture.componentRef.setInput('text', 'A'.repeat(12));
    fixture.detectChanges();
    expect(counter().textContent?.trim()).toBe('12 / 10 (Limit überschritten)');
    expect(counter().classList.contains('z-badge--danger')).toBe(true);
    expect(counter().getAttribute('aria-label')).toContain('2 Zeichen überschritten');
    expect(el.querySelector('[data-testid="platform-char-limit-warning"]')?.textContent).toContain(
      '10 Zeichen',
    );
  });

  it('includes non-duplicate hashtags in the character counter', async () => {
    const { el } = await createPreview({
      platform: 'bluesky',
      text: 'Hallo #news',
      hashtags: ['news', 'release'],
      maxChars: 300,
    });

    // "Hallo #news\n\n#release" = 21 graphemes
    expect(el.querySelector('[data-testid="platform-char-counter"]')?.textContent?.trim()).toBe(
      '21 / 300',
    );
  });

  it('caps gallery at 4 visible images with +N overflow, alt-text and non-image badges', async () => {
    const media: MediaAsset[] = [
      mediaAsset({ id: 'img-1', altText: 'Eins' }),
      mediaAsset({ id: 'img-2', altText: '' }),
      mediaAsset({ id: 'img-3', altText: 'Drei' }),
      mediaAsset({ id: 'img-4', altText: 'Vier' }),
      mediaAsset({ id: 'img-5', altText: 'Fünf' }),
      mediaAsset({ id: 'img-6', altText: '' }),
      mediaAsset({ id: 'vid-1', kind: 'video', altText: 'Clip' }),
      mediaAsset({ id: 'aud-1', kind: 'audio', altText: '' }),
      mediaAsset({ id: 'img-unselected', selected: false, altText: 'Ignored' }),
      mediaAsset({ id: 'img-failed', status: 'failed', altText: 'Ignored' }),
    ];

    const { el } = await createPreview({
      platform: 'instagram',
      text: 'Galerie',
      media,
    });

    expect(el.querySelectorAll('.pp-gallery img').length).toBe(4);
    expect(el.querySelector('[data-testid="platform-media-overflow"]')?.textContent?.trim()).toBe(
      '+2',
    );
    expect(el.querySelector('[data-testid="platform-alt-badge"]')?.textContent?.trim()).toBe(
      'Alt-Text fehlt (2)',
    );
    expect(el.querySelector('[data-testid="platform-non-image-badge"]')?.textContent?.trim()).toBe(
      '1 Video · 1 Audio',
    );
  });

  it('shows broken-image fallback on image error event', async () => {
    const { fixture, el } = await createPreview({
      platform: 'linkedin',
      text: 'Post mit Bild',
      media: [mediaAsset({ id: 'img-broken', altText: 'Diagramm' })],
    });

    const img = el.querySelector('.pp-img') as HTMLImageElement;
    expect(img.getAttribute('src')).toContain('/media/img-broken');
    expect(img.getAttribute('alt')).toBe('Diagramm');
    expect(el.querySelector('[data-testid="platform-alt-badge"]')?.textContent?.trim()).toBe(
      'Alt-Text vorhanden',
    );

    img.dispatchEvent(new Event('error'));
    fixture.detectChanges();

    expect(el.querySelector('.pp-img')).toBeNull();
    const fallback = el.querySelector('[data-testid="platform-broken-image"]');
    expect(fallback).not.toBeNull();
    expect(fallback?.getAttribute('role')).toBe('img');
    expect(fallback?.getAttribute('aria-label')).toBe('Bilddatei nicht mehr verfügbar');
    expect(fallback?.textContent).toContain('Bilddatei nicht mehr verfügbar');
  });

  it('shows single missing alt-text badge when one asset lacks altText', async () => {
    const { el } = await createPreview({
      platform: 'facebook',
      text: 'Ein Bild',
      media: [mediaAsset({ id: 'img-no-alt', altText: '   ' })],
    });

    expect(el.querySelector('[data-testid="platform-alt-badge"]')?.textContent?.trim()).toBe(
      'Alt-Text fehlt',
    );
    expect(el.querySelector('.pp-img')?.getAttribute('alt')).toBe('Vorschaubild ohne Alt-Text');
  });

  it('shows unselected ready media warning when hasUnselectedReadyMedia is true', async () => {
    const { fixture, el } = await createPreview({
      platform: 'mastodon',
      text: 'Beitrag',
      hasUnselectedReadyMedia: false,
    });

    expect(el.querySelector('[data-testid="platform-unselected-media-warning"]')).toBeNull();

    fixture.componentRef.setInput('hasUnselectedReadyMedia', true);
    fixture.detectChanges();

    const warning = el.querySelector('[data-testid="platform-unselected-media-warning"]');
    expect(warning).not.toBeNull();
    expect(warning?.textContent).toContain('Medien noch nicht ausgewählt');
  });

  it('hides the alt-text badge when only audio media is attached', async () => {
    const { el } = await createPreview({
      platform: 'mastodon',
      text: 'Audio-Beitrag',
      media: [mediaAsset({ id: 'aud-1', kind: 'audio', altText: '' })],
    });
    expect(el.querySelector('[data-testid="platform-alt-badge"]')).toBeNull();
    expect(el.querySelector('[data-testid="platform-non-image-badge"]')?.textContent?.trim()).toBe(
      '1 Audio',
    );
  });
});
