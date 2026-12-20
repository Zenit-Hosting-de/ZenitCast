import { TestBed } from '@angular/core/testing';
import { FETCH } from '../core/api-client';
import { CommunityVoucher, DiscordForumTag, MediaAsset } from '../core/models';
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

const VOUCHERS: CommunityVoucher[] = [
  {
    id: 'v-1',
    slug: 'welcome-20',
    title: 'Willkommen',
    codeMode: 'shared',
    discountLabel: '20% Rabatt',
    maxClaims: 100,
    claimedCount: 12,
    perUserLimit: 1,
    cooldownSeconds: 0,
    active: true,
    createdAt: NOW,
    updatedAt: NOW,
  },
  {
    id: 'v-2',
    slug: 'creator-pro',
    title: 'Creator Pro',
    codeMode: 'unique_pool',
    discountLabel: '1 Monat gratis',
    maxClaims: 50,
    claimedCount: 5,
    perUserLimit: 1,
    cooldownSeconds: 3600,
    active: true,
    createdAt: NOW,
    updatedAt: NOW,
  },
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
    expect(el.querySelector('[data-testid="discord-auto-title-hint"]')?.textContent?.trim()).toBe(
      'Auto-Titel aus Beitragstext',
    );
    expect(el.querySelector('[data-testid="discord-thread-preview"]')?.textContent).toContain(
      'Release',
    );

    fixture.componentRef.setInput('threadTitle', 'ZenitCast v2.0 Changelog');
    fixture.detectChanges();

    expect(el.querySelector('[data-testid="discord-forum-warning"]')).toBeNull();
    expect(el.querySelector('[data-testid="discord-auto-title-hint"]')).toBeNull();
    expect(el.querySelector('[data-testid="discord-thread-preview"]')?.textContent).toContain(
      'ZenitCast v2.0 Changelog',
    );
  });

  it('shows Auto-Titel hint for whitespace-only forum title and hides it on non-forum channels', async () => {
    const { fixture, el } = await createPreview({
      text: 'Text-Kanal Beitrag',
      channelName: 'allgemein',
      channelType: 'text',
      threadTitle: '',
    });

    expect(el.querySelector('[data-testid="discord-auto-title-hint"]')).toBeNull();

    fixture.componentRef.setInput('channelType', 'announcement');
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="discord-auto-title-hint"]')).toBeNull();

    fixture.componentRef.setInput('channelType', 'forum');
    fixture.componentRef.setInput('threadTitle', '   ');
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="discord-auto-title-hint"]')?.textContent?.trim()).toBe(
      'Auto-Titel aus Beitragstext',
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

  it('shows live character counter for 2000-char plain limit with warning and danger states', async () => {
    const { fixture, el } = await createPreview({
      text: 'A'.repeat(120),
      useEmbed: false,
    });

    const counter = () => el.querySelector('[data-testid="discord-char-counter"]') as HTMLElement;
    expect(counter().textContent?.trim()).toBe('120 / 2000');
    expect(counter().classList.contains('z-badge--warning')).toBe(false);
    expect(counter().classList.contains('z-badge--danger')).toBe(false);
    expect(el.querySelector('[data-testid="discord-char-limit-warning"]')).toBeNull();

    fixture.componentRef.setInput('text', 'A'.repeat(1850));
    fixture.detectChanges();
    expect(counter().textContent?.trim()).toBe('1850 / 2000');
    expect(counter().classList.contains('z-badge--warning')).toBe(true);
    expect(counter().getAttribute('aria-label')).toContain('nahe am Limit');
    expect(el.querySelector('[data-testid="discord-char-limit-warning"]')).toBeNull();

    fixture.componentRef.setInput('text', 'A'.repeat(2025));
    fixture.detectChanges();
    expect(counter().textContent?.trim()).toContain('2025 / 2000');
    expect(counter().textContent?.trim()).toContain('Limit überschritten');
    expect(counter().classList.contains('z-badge--danger')).toBe(true);
    expect(counter().getAttribute('aria-label')).toContain('25 Zeichen überschritten');
    expect(el.querySelector('[data-testid="discord-char-limit-warning"]')?.textContent).toContain(
      '2000 Zeichen',
    );
  });

  it('shows live character counter for 4096-char embed description limit and flags over-limit', async () => {
    const { fixture, el } = await createPreview({
      text: `Titel\n${'B'.repeat(500)}`,
      useEmbed: true,
    });

    const counter = () => el.querySelector('[data-testid="discord-char-counter"]') as HTMLElement;
    expect(counter().textContent?.trim()).toBe('500 / 4096');
    expect(counter().classList.contains('z-badge--warning')).toBe(false);
    expect(counter().classList.contains('z-badge--danger')).toBe(false);

    fixture.componentRef.setInput('text', `Titel\n${'B'.repeat(3700)}`);
    fixture.detectChanges();
    expect(counter().textContent?.trim()).toBe('3700 / 4096');
    expect(counter().classList.contains('z-badge--warning')).toBe(true);

    fixture.componentRef.setInput('text', `Titel\n${'B'.repeat(4120)}`);
    fixture.detectChanges();
    expect(counter().textContent?.trim()).toContain('4120 / 4096');
    expect(counter().textContent?.trim()).toContain('Limit überschritten');
    expect(counter().classList.contains('z-badge--danger')).toBe(true);
    expect(counter().getAttribute('aria-label')).toContain('Embed-Beschreibung');
    expect(el.querySelector('[data-testid="discord-char-limit-warning"]')?.textContent).toContain(
      '4096 Zeichen',
    );
  });

  it('renders multi-media thumbnail strip, overflow tile, plural count and combined alt status in embed mode', async () => {
    const imgs = [
      imageAsset({ id: 'img-1', altText: 'Bild 1' }),
      imageAsset({ id: 'img-2', altText: '' }),
      imageAsset({ id: 'img-3', altText: 'Bild 3' }),
      imageAsset({ id: 'img-4', altText: 'Bild 4' }),
      imageAsset({ id: 'img-5', altText: '' }),
    ];
    const video: MediaAsset = {
      ...imageAsset({ id: 'vid-1', altText: 'Video-Clip' }),
      kind: 'video',
    };

    const { fixture, el } = await createPreview({
      text: 'Galerie\nMehrere Medien',
      media: [imgs[0], imgs[1], video],
      useEmbed: true,
    });

    expect(el.querySelectorAll('[data-testid="discord-media-thumbs"] img').length).toBe(1);
    expect(el.querySelector('[data-testid="discord-media-overflow"]')).toBeNull();
    expect(el.querySelector('[data-testid="discord-media-count"]')?.textContent?.trim()).toBe(
      '+2 weitere Medien',
    );
    expect(el.querySelector('[data-testid="discord-non-image-badge"]')?.textContent?.trim()).toBe(
      '1 Video',
    );
    expect(el.querySelector('[data-testid="discord-alt-badge"]')?.textContent?.trim()).toBe(
      'Alt-Text fehlt (1)',
    );

    fixture.componentRef.setInput('media', imgs);
    fixture.detectChanges();

    expect(el.querySelectorAll('[data-testid="discord-media-thumbs"] img').length).toBe(2);
    expect(el.querySelector('[data-testid="discord-media-overflow"]')?.textContent?.trim()).toBe(
      '+2',
    );
    expect(el.querySelector('[data-testid="discord-media-count"]')?.textContent?.trim()).toBe(
      '+4 weitere Medien',
    );
    expect(el.querySelector('[data-testid="discord-alt-badge"]')?.textContent?.trim()).toBe(
      'Alt-Text fehlt (2)',
    );
  });

  it('fixes German plural for non-image media in embed mode and shows summary in plain mode', async () => {
    const videos: MediaAsset[] = [
      { ...imageAsset({ id: 'vid-1', altText: 'Clip 1' }), kind: 'video' },
      { ...imageAsset({ id: 'vid-2', altText: '' }), kind: 'video' },
    ];
    const { fixture, el } = await createPreview({
      text: 'Nur Videos',
      media: videos,
      useEmbed: true,
    });

    expect(el.querySelector('[data-testid="discord-media-count"]')?.textContent?.trim()).toBe(
      '2 Medien angehängt',
    );
    expect(el.querySelector('[data-testid="discord-alt-badge"]')?.textContent?.trim()).toBe(
      'Alt-Text fehlt (1)',
    );

    fixture.componentRef.setInput('useEmbed', false);
    fixture.detectChanges();

    expect(el.querySelector('[data-testid="discord-media-count"]')?.textContent?.trim()).toBe(
      '2 Medien',
    );
    expect(el.querySelector('[data-testid="discord-non-image-badge"]')?.textContent?.trim()).toBe(
      '2 Videos angehängt',
    );
    expect(el.querySelector('[data-testid="discord-alt-badge"]')?.textContent?.trim()).toBe(
      'Alt-Text fehlt (1)',
    );
  });

  it('shows broken-image fallback when embed hero or thumbnail images fail to load', async () => {
    const { el, fixture } = await createPreview({
      text: 'Test\nMit Bildern',
      media: [
        imageAsset({ id: 'img-hero', altText: 'Hero' }),
        imageAsset({ id: 'img-thumb', altText: 'Thumb' }),
      ],
      useEmbed: true,
    });

    const heroImg = el.querySelector('.dp-media-img') as HTMLImageElement;
    heroImg.dispatchEvent(new Event('error'));
    fixture.detectChanges();

    const heroFallback = el.querySelector('[data-testid="discord-broken-image"]');
    expect(heroFallback).not.toBeNull();
    expect(heroFallback?.getAttribute('role')).toBe('img');
    expect(heroFallback?.textContent).toContain('Bilddatei nicht mehr verfügbar');

    const thumbImg = el.querySelector('.dp-media-thumb-img') as HTMLImageElement;
    thumbImg.dispatchEvent(new Event('error'));
    fixture.detectChanges();

    const thumbFallback = el.querySelector('[data-testid="discord-broken-thumb"]');
    expect(thumbFallback).not.toBeNull();
    expect(thumbFallback?.getAttribute('role')).toBe('img');
  });

  it('shows broken-image fallback in plain mode and falls back bot avatar to initial on error', async () => {
    const { el, fixture } = await createPreview({
      text: 'Plain Post',
      botName: 'ZenitBot',
      botAvatarUrl: 'https://cdn.discordapp.com/avatars/123/broken.png',
      media: [imageAsset({ id: 'img-plain', altText: 'Plain Bild' })],
      useEmbed: false,
    });

    const avatarImg = el.querySelector('img.dp-avatar') as HTMLImageElement;
    avatarImg.dispatchEvent(new Event('error'));
    fixture.detectChanges();

    expect(el.querySelector('img.dp-avatar')).toBeNull();
    expect(el.querySelector('.dp-avatar')?.textContent?.trim()).toBe('Z');

    // Recover cleanly when a new avatar URL is provided
    fixture.componentRef.setInput('botAvatarUrl', 'https://cdn.discordapp.com/avatars/123/ok.png');
    fixture.detectChanges();
    expect(el.querySelector('img.dp-avatar')?.getAttribute('src')).toBe(
      'https://cdn.discordapp.com/avatars/123/ok.png',
    );

    const plainImg = el.querySelector('.dp-media-img') as HTMLImageElement;
    plainImg.dispatchEvent(new Event('error'));
    fixture.detectChanges();

    const fallback = el.querySelector('[data-testid="discord-broken-image"]');
    expect(fallback).not.toBeNull();
    expect(fallback?.textContent).toContain('Bilddatei nicht mehr verfügbar');
  });

  it('rejects backslash/control-char avatar URLs, hides alt badge for audio-only media, adds new-tab sr text, and slices without ellipsis on input', async () => {
    const { component, el, fixture } = await createPreview({
      text: 'Titel\nText',
      linkUrl: 'https://zenitcast.example/post',
      ctaLabel: 'Lesen',
      botAvatarUrl: '/\\evil.example/a.png',
      isBotAccount: true,
      useEmbed: true,
      media: [imageAsset({ id: 'aud-1', kind: 'audio', altText: '' })],
    });

    expect(el.querySelector('img.dp-avatar')).toBeNull();
    expect(el.querySelector('[data-testid="discord-alt-badge"]')).toBeNull();

    const blankLinks = [...el.querySelectorAll('a[target="_blank"]')];
    expect(blankLinks.length).toBeGreaterThanOrEqual(3);
    for (const a of blankLinks) {
      expect(a.textContent).toContain('(öffnet in neuem Tab)');
    }

    const ctaEvents: string[] = [];
    component.ctaLabelChange.subscribe((v) => ctaEvents.push(v));
    const ctaInput = el.querySelector('input[maxlength="80"]') as HTMLInputElement;
    ctaInput.value = 'x'.repeat(90);
    ctaInput.dispatchEvent(new Event('input'));
    expect(ctaEvents[0]).toBe('x'.repeat(80));
    expect(ctaEvents[0]).not.toContain('…');

    fixture.componentRef.setInput('botAvatarUrl', '/assets/bot.png\nfoo');
    fixture.detectChanges();
    expect(el.querySelector('img.dp-avatar')).toBeNull();
  });

  it('shows missing-alt warning for videos without alt even when ready images are present', async () => {
    const { el } = await createPreview({
      text: 'Bild und Video',
      useEmbed: true,
      media: [
        imageAsset({ id: 'img-ok', kind: 'image', altText: 'Gutes Bild' }),
        imageAsset({ id: 'vid-no-alt', kind: 'video', altText: '   ' }),
      ],
    });

    const badges = [...el.querySelectorAll('[data-testid="discord-alt-badge"]')].map((b) =>
      b.textContent?.trim(),
    );
    expect(badges).toContain('Alt-Text fehlt (1)');
  });

  it('renders interactive action row buttons for CTA, voucherSlug, showHelpButton and showFeedbackButton', async () => {
    const { fixture, el } = await createPreview({
      text: 'Community Release',
      linkUrl: 'https://zenitcast.example/release',
      ctaLabel: 'Details',
      voucherSlug: '',
      showHelpButton: false,
      showFeedbackButton: false,
    });

    expect(el.querySelector('[data-testid="discord-action-row"]')).not.toBeNull();
    expect(el.querySelector('[data-testid="discord-cta-button"]')).not.toBeNull();
    expect(el.querySelector('[data-testid="discord-voucher-button"]')).toBeNull();
    expect(el.querySelector('[data-testid="discord-help-button"]')).toBeNull();
    expect(el.querySelector('[data-testid="discord-feedback-button"]')).toBeNull();

    fixture.componentRef.setInput('voucherSlug', 'welcome-20');
    fixture.componentRef.setInput('showHelpButton', true);
    fixture.componentRef.setInput('showFeedbackButton', true);
    fixture.detectChanges();

    const voucherBtn = el.querySelector(
      '[data-testid="discord-voucher-button"]',
    ) as HTMLButtonElement | null;
    expect(voucherBtn?.textContent).toContain('Gutschein holen');
    expect(voucherBtn?.getAttribute('aria-label')).toContain('welcome-20');
    expect(voucherBtn?.disabled).toBe(true);
    expect(el.querySelector('[data-testid="discord-help-button"]')?.textContent).toContain('Hilfe');
    expect(el.querySelector('[data-testid="discord-feedback-button"]')?.textContent).toContain(
      'Feedback',
    );

    // Hides action row completely when no button is enabled
    fixture.componentRef.setInput('ctaLabel', '');
    fixture.componentRef.setInput('voucherSlug', '   ');
    fixture.componentRef.setInput('showHelpButton', false);
    fixture.componentRef.setInput('showFeedbackButton', false);
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="discord-action-row"]')).toBeNull();
  });

  it('renders deduplicated auto-reaction pills and hides list when empty', async () => {
    const { fixture, el } = await createPreview({
      text: 'Reaktions-Test',
      autoReactions: [' 🔥 ', '🚀', '🔥', '   ', '👍'],
    });

    const pills = [...el.querySelectorAll('[data-testid="discord-reaction-pill"]')];
    expect(pills).toHaveLength(3);
    expect(pills.map((p) => p.textContent?.replace(/\s+/g, ' ').trim())).toEqual([
      '🔥1Reaktion 🔥',
      '🚀1Reaktion 🚀',
      '👍1Reaktion 👍',
    ]);

    fixture.componentRef.setInput('autoReactions', []);
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="discord-reactions"]')).toBeNull();
  });

  it('updates autoReactions, showHelpButton and showFeedbackButton models from community controls', async () => {
    const { component, el } = await createPreview({
      text: 'Community Options',
      isBotAccount: true,
    });

    const reactionsInput = el.querySelector(
      '[data-testid="discord-auto-reactions-input"]',
    ) as HTMLInputElement;
    reactionsInput.value = '🔥, 🚀, ';
    reactionsInput.dispatchEvent(new Event('input'));
    expect(component.autoReactions()).toEqual(['🔥', '🚀']);
    expect(reactionsInput.value).toBe('🔥, 🚀, ');

    const voucherInput = el.querySelector(
      '[data-testid="discord-voucher-input"]',
    ) as HTMLInputElement;
    voucherInput.value = 'summer-10';
    voucherInput.dispatchEvent(new Event('input'));
    expect(component.voucherSlug()).toBe('summer-10');

    const helpSwitch = el.querySelector(
      '[data-testid="discord-help-toggle"] button, [data-testid="discord-help-toggle"] [role="switch"]',
    ) as HTMLElement | null;
    const feedbackSwitch = el.querySelector(
      '[data-testid="discord-feedback-toggle"] button, [data-testid="discord-feedback-toggle"] [role="switch"]',
    ) as HTMLElement | null;
    helpSwitch?.click();
    feedbackSwitch?.click();
    expect(component.showHelpButton()).toBe(true);
    expect(component.showFeedbackButton()).toBe(true);
  });

  it('shows voucher dropdown when availableVouchers are provided and preserves unknown slugs', async () => {
    const { component, fixture, el } = await createPreview({
      text: 'Gutschein Dropdown',
      isBotAccount: true,
      availableVouchers: VOUCHERS,
      voucherSlug: 'legacy-slug',
    });

    expect(el.querySelector('[data-testid="discord-voucher-input"]')).toBeNull();
    const select = el.querySelector('[data-testid="discord-voucher-select"]') as HTMLSelectElement;
    expect(select).not.toBeNull();
    const optionValues = [...select.options].map((o) => o.value);
    expect(optionValues).toEqual(['', 'legacy-slug', 'welcome-20', 'creator-pro']);
    expect(select.options[2].textContent).toContain('Willkommen (20% Rabatt)');

    select.value = 'creator-pro';
    select.dispatchEvent(new Event('change'));
    fixture.detectChanges();
    expect(component.voucherSlug()).toBe('creator-pro');
  });
});
