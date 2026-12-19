import { TestBed } from '@angular/core/testing';
import { FETCH } from '../core/api-client';
import { DiscordForumTag, MediaAsset } from '../core/models';
import { fakeFetch } from '../core/testing';
import { DiscordPreview } from './discord-preview';

const NOW = '2026-12-19T10:00:00Z';

function imageAsset(over: Partial<MediaAsset> = {}): MediaAsset {
  return {
    id: 'img-1',
    draftId: 'd1',
    kind: 'image',
    status: 'ready',
    source: 'upload',
    altText: 'Team-Banner von ZenitCast',
    sizeBytes: 4096,
    selected: true,
    sortOrder: 0,
    createdAt: NOW,
    updatedAt: NOW,
    ...over,
  };
}

const FORUM_TAGS: DiscordForumTag[] = [
  { id: 'tag-release', name: 'Release', emoji: '🚀' },
  { id: 'tag-guide', name: 'Guide', emoji: '📘' },
];

async function createPreview(inputs: Record<string, unknown> = {}) {
  const fake = fakeFetch({});
  TestBed.configureTestingModule({
    providers: [{ provide: FETCH, useValue: fake.fetch }],
  });
  const fixture = TestBed.createComponent(DiscordPreview);
  for (const [key, value] of Object.entries(inputs)) {
    fixture.componentRef.setInput(key, value);
  }
  fixture.detectChanges();
  await fixture.whenStable();
  fixture.detectChanges();
  return {
    fixture,
    component: fixture.componentInstance,
    el: fixture.nativeElement as HTMLElement,
  };
}

describe('DiscordPreview', () => {
  it('renders rich embed with derived title, description, hashtags, link and ZenitCast footer', async () => {
    const { el } = await createPreview({
      text: 'Neues Update\nAlle Details zum Release im Blog.',
      hashtags: ['zenitcast', '#discord'],
      linkUrl: 'https://zenitcast.example/release',
      channelName: 'news',
      guildName: 'Zenit Community',
      botName: 'Release Bot',
      isBotAccount: true,
      useEmbed: true,
    });

    const embed = el.querySelector('[data-testid="discord-embed"]');
    expect(embed).not.toBeNull();
    expect(el.querySelector('[data-testid="discord-plain"]')).toBeNull();
    expect(embed?.textContent).toContain('Neues Update');
    expect(embed?.textContent).toContain('Alle Details zum Release im Blog.');
    expect(embed?.textContent).toContain('#zenitcast #discord');
    expect(embed?.textContent).toContain('https://zenitcast.example/release');
    expect(embed?.textContent).toContain('ZenitCast');
    expect(el.textContent).toContain('#');
    expect(el.textContent).toContain('news');
    expect(el.textContent).toContain('Zenit Community');
    expect(el.textContent).toContain('Release Bot');
    expect(el.textContent).toContain('BOT');
    expect(el.querySelector('.dp-avatar')?.textContent?.trim()).toBe('R');
  });

  it('renders plain text mode with inline media thumbnails when useEmbed is false', async () => {
    const { el } = await createPreview({
      text: 'Einfache Nachricht ohne Embed',
      hashtags: ['info'],
      media: [imageAsset({ id: 'img-a', altText: 'Erstes Bild' })],
      useEmbed: false,
      isBotAccount: false,
    });

    expect(el.querySelector('[data-testid="discord-embed"]')).toBeNull();
    const plain = el.querySelector('[data-testid="discord-plain"]');
    expect(plain).not.toBeNull();
    expect(plain?.textContent).toContain('Einfache Nachricht ohne Embed');
    expect(plain?.textContent).toContain('#info');
    const img = plain?.querySelector('img') as HTMLImageElement | null;
    expect(img?.getAttribute('src')).toContain('/media/img-a');
    expect(img?.getAttribute('alt')).toBe('Erstes Bild');
    expect(el.querySelector('[data-testid="discord-quick-options"]')).toBeNull();
  });

  it('shows Alt-Text vorhanden when image altText is present and Alt-Text fehlt when empty', async () => {
    const { fixture, el } = await createPreview({
      text: 'Beitrag mit Bild',
      media: [imageAsset({ altText: 'Dashboard-Screenshot' })],
      useEmbed: true,
    });

    expect(el.querySelector('[data-testid="discord-alt-badge"]')?.textContent?.trim()).toBe(
      'Alt-Text vorhanden',
    );
    expect(el.querySelector('.dp-media-img')?.getAttribute('alt')).toBe('Dashboard-Screenshot');

    fixture.componentRef.setInput('media', [imageAsset({ altText: '   ' })]);
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();

    expect(el.querySelector('[data-testid="discord-alt-badge"]')?.textContent?.trim()).toBe(
      'Alt-Text fehlt',
    );
    expect(el.querySelector('.dp-media-img')?.getAttribute('alt')).toBe(
      'Vorschaubild ohne Alt-Text',
    );
  });

  it('shows the CTA link button only when both ctaLabel and linkUrl are non-empty', async () => {
    const { fixture, el } = await createPreview({
      text: 'Schau dir das Release an',
      ctaLabel: 'Mehr erfahren',
      linkUrl: '',
    });

    expect(el.querySelector('[data-testid="discord-cta-button"]')).toBeNull();

    fixture.componentRef.setInput('ctaLabel', '');
    fixture.componentRef.setInput('linkUrl', 'https://zenitcast.example/docs');
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="discord-cta-button"]')).toBeNull();

    fixture.componentRef.setInput('ctaLabel', 'Mehr erfahren');
    fixture.detectChanges();
    const btn = el.querySelector('[data-testid="discord-cta-button"]') as HTMLAnchorElement | null;
    expect(btn).not.toBeNull();
    expect(btn?.tagName).toBe('A');
    expect(btn?.getAttribute('href')).toBe('https://zenitcast.example/docs');
    expect(btn?.getAttribute('rel')).toBe('noopener noreferrer');
    expect(btn?.textContent).toContain('Mehr erfahren');
  });

  it('disables CTA link rendering for unsafe URL schemes', async () => {
    const { el } = await createPreview({
      text: 'Test',
      ctaLabel: 'Klick',
      linkUrl: 'javascript:alert(1)',
    });

    const btn = el.querySelector('[data-testid="discord-cta-button"]') as HTMLButtonElement | null;
    expect(btn).not.toBeNull();
    expect(btn?.tagName).toBe('BUTTON');
    expect(btn?.disabled).toBe(true);
    expect(el.querySelector('a[href^="javascript:"]')).toBeNull();
  });

  it('shows Announcement crosspost badge and Auto-Thread badge accurately', async () => {
    const { fixture, el } = await createPreview({
      text: 'Wichtige Ankündigung',
      channelName: 'ankündigungen',
      channelType: 'announcement',
      autoCrosspost: true,
      autoThread: true,
    });

    expect(el.textContent).toContain('Announcement');
    expect(el.querySelector('[data-testid="discord-crosspost-badge"]')?.textContent).toContain(
      'Crosspost aktiv',
    );
    expect(el.querySelector('[data-testid="discord-autothread-badge"]')?.textContent).toContain(
      'Auto-Thread',
    );

    fixture.componentRef.setInput('autoCrosspost', false);
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="discord-crosspost-badge"]')).toBeNull();
  });

  it('shows Forum thread warning when threadTitle is empty and clears it once set', async () => {
    const { fixture, el } = await createPreview({
      text: 'Erster Forum-Beitrag',
      channelName: 'updates',
      channelType: 'forum',
      isBotAccount: true,
      threadTitle: '',
      availableTags: FORUM_TAGS,
      selectedTagIds: ['tag-release'],
    });

    expect(el.querySelector('[data-testid="discord-forum-thread-badge"]')?.textContent).toContain(
      'Thread',
    );
    expect(el.querySelector('[data-testid="discord-forum-warning"]')).not.toBeNull();
    expect(el.querySelector('[data-testid="discord-thread-preview"]')?.textContent).toContain(
      'Release',
    );

    fixture.componentRef.setInput('threadTitle', 'ZenitCast v2.0 Changelog');
    fixture.detectChanges();

    expect(el.querySelector('[data-testid="discord-forum-warning"]')).toBeNull();
    expect(el.querySelector('[data-testid="discord-thread-preview"]')?.textContent).toContain(
      'ZenitCast v2.0 Changelog',
    );
  });

  it('emits useEmbedChange, ctaLabelChange, threadTitleChange and selectedTagIdsChange from quick options', async () => {
    const { component, el } = await createPreview({
      text: 'Interaktiver Test',
      channelType: 'forum',
      isBotAccount: true,
      useEmbed: true,
      availableTags: FORUM_TAGS,
      selectedTagIds: ['tag-release'],
    });

    const embedEvents: boolean[] = [];
    const ctaEvents: string[] = [];
    const threadEvents: string[] = [];
    const tagEvents: string[][] = [];
    component.useEmbedChange.subscribe((v) => embedEvents.push(v));
    component.ctaLabelChange.subscribe((v) => ctaEvents.push(v));
    component.threadTitleChange.subscribe((v) => threadEvents.push(v));
    component.selectedTagIdsChange.subscribe((v) => tagEvents.push(v));

    const toggleBtn = el.querySelector('z-toggle button, [role="switch"]') as HTMLElement | null;
    expect(toggleBtn).not.toBeNull();
    toggleBtn?.click();
    expect(embedEvents).toEqual([false]);

    const labelSpan = el.querySelector('#' + toggleBtn?.getAttribute('aria-labelledby'));
    expect(labelSpan?.textContent?.trim()).toBe('Rich Embed');

    const ctaInput = el.querySelector('input[maxlength="80"]') as HTMLInputElement;
    ctaInput.value = 'Jetzt lesen';
    ctaInput.dispatchEvent(new Event('input'));
    expect(ctaEvents).toEqual(['Jetzt lesen']);

    const threadInput = el.querySelector('input[maxlength="100"]') as HTMLInputElement;
    threadInput.value = 'Neuer Thread';
    threadInput.dispatchEvent(new Event('input'));
    expect(threadEvents).toEqual(['Neuer Thread']);

    const tagButtons = [...el.querySelectorAll('.dp-tag-chip')] as HTMLButtonElement[];
    expect(tagButtons.length).toBe(2);
    expect(tagButtons[0].getAttribute('aria-pressed')).toBe('true');
    expect(tagButtons[1].getAttribute('aria-pressed')).toBe('false');

    tagButtons[1].click();
    expect(tagEvents[0]).toEqual(['tag-release', 'tag-guide']);

    tagButtons[0].click();
    expect(tagEvents[1]).toEqual([]);
  });

  it('renders botAvatarUrl image safely when provided', async () => {
    const { el } = await createPreview({
      botAvatarUrl: 'https://cdn.discordapp.com/avatars/123/abc.png',
      botName: 'ZenitBot',
      isBotAccount: true,
    });

    const avatar = el.querySelector('img.dp-avatar') as HTMLImageElement | null;
    expect(avatar).not.toBeNull();
    expect(avatar?.getAttribute('src')).toBe('https://cdn.discordapp.com/avatars/123/abc.png');
    expect(avatar?.getAttribute('alt')).toBe('');
  });

  it('shows warning when ready media exist but none is selected, and hides it once selected', async () => {
    const unselected = imageAsset({ id: 'img-unselected', status: 'ready', selected: false });
    const { fixture, el } = await createPreview({
      text: 'Beitrag mit fertigem Bild',
      media: [unselected],
    });

    const warning = el.querySelector('[data-testid="discord-unselected-media-warning"]');
    expect(warning).not.toBeNull();
    expect(warning?.textContent).toContain('Es sind fertige Medien im Medien-Studio vorhanden');

    fixture.componentRef.setInput('media', [{ ...unselected, selected: true }]);
    fixture.detectChanges();

    expect(el.querySelector('[data-testid="discord-unselected-media-warning"]')).toBeNull();
  });
});
