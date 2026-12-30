import { checkPage, expect, test } from './fixtures';

const SAMPLE_VOICEOVER_SCRIPT =
  'Dein neuer Server startet bei Zenit Hosting in wenigen Sekunden mit extrem schnellem NVMe-Speicher, automatischem DDoS-Schutz und persönlichem Support rund um die Uhr für dein nächstes Projekt.';

test.describe('Deutsches Voiceover & Piper TTS (Desktop 1440px)', () => {
  test.use({ viewport: { width: 1440, height: 900 } });

  test('Medien-KI & MCP: Piper-Panel zeigt Status, Stimmenauswahl, Hörprobe und Installation', async ({
    page,
    api,
  }) => {
    const state = await api({ loggedIn: true, role: 'ADMIN' });
    await page.goto('/media-ai');

    const piperSection = page.locator('section', {
      has: page.getByRole('heading', { level: 2, name: /Piper TTS|Lokale deutsche KI-Stimme/i }),
    });
    await expect(piperSection).toBeVisible();
    await expect(piperSection.getByText('Installiert', { exact: true }).first()).toBeVisible();

    const voiceSelect = piperSection.locator('select').first();
    await expect(voiceSelect).toBeVisible();
    await voiceSelect.selectOption('de_DE-thorsten-medium');
    await expect(voiceSelect).toHaveValue('de_DE-thorsten-medium');

    await piperSection.getByRole('button', { name: /Stimme installieren/i }).click();
    await expect
      .poll(() =>
        state.requests.some((r) => r.method === 'POST' && r.path === '/media/tts/piper/install'),
      )
      .toBe(true);
    expect(state.piperStatus.voices.find((v) => v.id === 'de_DE-thorsten-medium')?.installed).toBe(
      true,
    );

    await piperSection.getByRole('button', { name: /Hörprobe/i }).click();
    await expect
      .poll(() =>
        state.requests.some((r) => r.method === 'POST' && r.path === '/media/tts/piper/preview'),
      )
      .toBe(true);
    await expect(piperSection.locator('audio')).toBeVisible();

    const piperCard = page.locator('z-panel', {
      has: page.getByRole('heading', { level: 3, name: /Piper \(Lokale KI-Stimme DE\)/i }),
    });
    await expect(piperCard).toBeVisible();
    await expect(piperCard.getByText(/Lokal \(kein API-Key nötig\)/i)).toBeVisible();
    await expect(piperCard.getByText('API-Schlüssel verwalten')).toHaveCount(0);

    await checkPage(page, 'Medien-KI & MCP mit Piper TTS (Desktop)');
  });

  test('Stil & Autonomie: Reel-Audio-Standard konfigurieren und speichern', async ({
    page,
    api,
  }) => {
    const state = await api({ loggedIn: true, role: 'ADMIN' });
    await page.goto('/studio');

    await page.getByRole('tab', { name: 'Optimal-Konfiguration' }).click();
    const settingsPanel = page.getByRole('tabpanel', { name: 'Optimal-Konfiguration' });
    const reelAudioSelect = settingsPanel.locator('#cfg-reel-audio-mode');
    await expect(reelAudioSelect).toBeVisible();
    await expect(reelAudioSelect).toHaveValue('voiceover');

    await reelAudioSelect.selectOption('silence');
    await expect(reelAudioSelect).toHaveValue('silence');

    await settingsPanel.getByRole('button', { name: 'Konfiguration speichern' }).click();
    await expect(page.getByText(/Optimal-Konfiguration gespeichert/)).toBeVisible();
    expect(state.mediaConfig.defaults.reelAudioMode).toBe('silence');

    await checkPage(page, 'Stil & Autonomie mit Reel-Audio-Standard (Desktop)');
  });

  test('Medien-Studio: Voiceover-Skript im Video-Tab und Stimme hinzufügen / Neu vertonen am Video-Asset', async ({
    page,
    api,
  }) => {
    const state = await api({ loggedIn: true, role: 'EDITOR' });
    state.ffmpegAvailable = true;
    state.media.push({
      id: 'vid-reel-1',
      draftId: 'draft-1',
      kind: 'video',
      status: 'ready',
      source: 'ai',
      provider: 'social-card',
      model: 'zenit-reel-v1',
      altText: 'Zenit Hosting Reel',
      aspectRatio: '9:16',
      mimeType: 'video/mp4',
      sizeBytes: 8192,
      width: 1080,
      height: 1920,
      durationMs: 12000,
      selected: true,
      sortOrder: 0,
      createdAt: '2026-12-07T09:00:00Z',
      updatedAt: '2026-12-07T09:00:00Z',
    });

    await page.goto('/review/draft-1');
    await expect(page.getByRole('heading', { level: 2, name: 'Medien-Studio' })).toBeVisible();

    // 1. Video tab: prompt suggestion populates voiceover script and sends it on generate
    await page.getByRole('tab', { name: 'Video', exact: true }).click();
    await page.getByRole('checkbox', { name: 'Voiceover-Skript mitvorschlagen' }).click();
    await page.getByRole('button', { name: 'Prompt & Alt-Text aus Entwurf vorschlagen' }).click();
    const videoVoScript = page.locator('#ms-voiceover-script');
    await expect(videoVoScript).toBeVisible();
    await expect(videoVoScript).toHaveValue(/Zeitslots/);

    // 2. Ready video card: open re-dub panel (works even with 0 audio assets!)
    const gallery = page.locator('section', {
      has: page.getByRole('heading', { level: 3, name: 'Medien-Galerie' }),
    });
    const reelCard = gallery.getByRole('article', { name: 'Video: Zenit Hosting Reel' });
    await expect(reelCard).toBeVisible();

    const voiceoverPanel = reelCard.locator('app-media-voiceover-panel');
    await expect(voiceoverPanel).toBeVisible();
    await voiceoverPanel.locator('summary').click();

    const scriptField = voiceoverPanel.locator('#mvp-script-vid-reel-1');
    await scriptField.fill(SAMPLE_VOICEOVER_SCRIPT);
    await expect(voiceoverPanel.getByText(/Optimal \(12–15 s\)/)).toBeVisible();

    const providerSelect = voiceoverPanel.locator('#mvp-provider-vid-reel-1');
    await expect(providerSelect).toBeVisible();
    await providerSelect.selectOption('piper');

    const voiceSelect = voiceoverPanel.locator('#mvp-voice-vid-reel-1');
    await expect(voiceSelect).toHaveValue('de_DE-thorsten-high');

    await checkPage(page, 'Medien-Studio Voiceover-Panel offen (Desktop)');

    await voiceoverPanel.getByRole('button', { name: /Stimme hinzufügen/i }).click();
    await expect
      .poll(() =>
        state.requests.some((r) => r.method === 'POST' && r.path === '/media/vid-reel-1/voiceover'),
      )
      .toBe(true);

    const voReq = state.requests.find(
      (r) => r.method === 'POST' && r.path === '/media/vid-reel-1/voiceover',
    );
    expect(voReq?.body).toMatchObject({
      script: SAMPLE_VOICEOVER_SCRIPT,
      voiceId: 'de_DE-thorsten-high',
      provider: 'piper',
    });

    await expect(page.getByText('Voiceover wurde zum Video hinzugefügt')).toBeVisible();
    await expect(gallery.locator('.ms-card')).toHaveCount(2);

    await checkPage(page, 'Medien-Studio nach Neu-Vertonung (Desktop)');
  });

  test('Musikbett (voiceover_bed): Option in /media-ai und media-voiceover-panel sendet audioMode voiceover_bed (0 axe-Verstöße)', async ({
    page,
    api,
  }) => {
    const state = await api({ loggedIn: true, role: 'ADMIN' });
    state.ffmpegAvailable = true;
    state.media.push({
      id: 'vid-reel-bed-1',
      draftId: 'draft-1',
      kind: 'video',
      status: 'ready',
      source: 'ai',
      provider: 'social-card',
      model: 'zenit-reel-v1',
      altText: 'Zenit Event Reel mit Musikbett',
      aspectRatio: '9:16',
      mimeType: 'video/mp4',
      sizeBytes: 8192,
      width: 1080,
      height: 1920,
      durationMs: 12000,
      selected: true,
      sortOrder: 0,
      createdAt: '2026-12-07T09:00:00Z',
      updatedAt: '2026-12-07T09:00:00Z',
    });

    // 1. /media-ai offers voiceover_bed ("Musikbett") in the Reel audio mode selector.
    await page.goto('/media-ai');
    const mediaAiAudioModeSelect = page
      .locator('select:has(option[value="voiceover_bed"])')
      .first();
    await expect(mediaAiAudioModeSelect).toBeVisible();
    await expect(mediaAiAudioModeSelect.locator('option[value="voiceover_bed"]')).toContainText(
      /Musikbett/i,
    );
    await mediaAiAudioModeSelect.selectOption('voiceover_bed');
    await expect(mediaAiAudioModeSelect).toHaveValue('voiceover_bed');
    await checkPage(page, 'Medien-KI & MCP mit Musikbett-Modus (Desktop)');

    // 2. /review/draft-1 media-voiceover-panel offers voiceover_bed and submits audioMode: 'voiceover_bed'.
    await page.goto('/review/draft-1');
    const gallery = page.locator('section', {
      has: page.getByRole('heading', { level: 3, name: 'Medien-Galerie' }),
    });
    const reelCard = gallery.getByRole('article', {
      name: 'Video: Zenit Event Reel mit Musikbett',
    });
    await expect(reelCard).toBeVisible();

    const voiceoverPanel = reelCard.locator('app-media-voiceover-panel');
    await expect(voiceoverPanel).toBeVisible();
    await voiceoverPanel.locator('summary').click();

    await voiceoverPanel.locator('#mvp-script-vid-reel-bed-1').fill(SAMPLE_VOICEOVER_SCRIPT);

    const panelAudioModeSelect = voiceoverPanel.locator(
      'select:has(option[value="voiceover_bed"])',
    );
    await expect(panelAudioModeSelect).toBeVisible();
    await expect(panelAudioModeSelect.locator('option[value="voiceover_bed"]')).toContainText(
      /Musikbett/i,
    );
    await panelAudioModeSelect.selectOption('voiceover_bed');
    await expect(panelAudioModeSelect).toHaveValue('voiceover_bed');

    await checkPage(page, 'Medien-Studio Voiceover-Panel mit Musikbett (Desktop)');

    await voiceoverPanel.getByRole('button', { name: /Stimme hinzufügen/i }).click();
    await expect
      .poll(() =>
        state.requests.some(
          (r) => r.method === 'POST' && r.path === '/media/vid-reel-bed-1/voiceover',
        ),
      )
      .toBe(true);

    const voReq = state.requests.find(
      (r) => r.method === 'POST' && r.path === '/media/vid-reel-bed-1/voiceover',
    );
    expect(voReq?.body).toMatchObject({
      script: SAMPLE_VOICEOVER_SCRIPT,
      audioMode: 'voiceover_bed',
    });
    expect(state.voiceoverAudioModes).toContainEqual(
      expect.objectContaining({
        assetId: 'vid-reel-bed-1',
        audioMode: 'voiceover_bed',
      }),
    );

    await checkPage(page, 'Medien-Studio nach Musikbett-Vertonung (Desktop)');
  });
});

test.describe('Deutsches Voiceover & Piper TTS (Mobile 375x812)', () => {
  test.use({ viewport: { width: 375, height: 812 } });

  test('Mobile 375px: Piper-Panel, Reel-Audio-Standard und Voiceover-Panel ohne Horizontal-Overflow & A11y-konform', async ({
    page,
    api,
  }) => {
    const state = await api({ loggedIn: true, role: 'ADMIN' });
    state.ffmpegAvailable = true;
    state.media.push({
      id: 'vid-mobile-1',
      draftId: 'draft-1',
      kind: 'video',
      status: 'ready',
      source: 'ai',
      provider: 'social-card',
      model: 'zenit-reel-v1',
      altText: 'Mobiles Produkt-Reel',
      aspectRatio: '9:16',
      mimeType: 'video/mp4',
      sizeBytes: 8192,
      width: 1080,
      height: 1920,
      durationMs: 12000,
      selected: true,
      sortOrder: 0,
      createdAt: '2026-12-07T09:00:00Z',
      updatedAt: '2026-12-07T09:00:00Z',
    });

    // 1. /media-ai Piper section on 375px
    await page.goto('/media-ai');
    const piperSection = page.locator('section', {
      has: page.getByRole('heading', { level: 2, name: /Piper TTS|Lokale deutsche KI-Stimme/i }),
    });
    await expect(piperSection).toBeVisible();
    await checkPage(page, 'Medien-KI & MCP Piper (Mobile 375px)');

    // 2. /studio reelAudioMode on 375px
    await page.goto('/studio');
    await page.getByRole('tab', { name: 'Optimal-Konfiguration' }).click();
    await expect(page.locator('#cfg-reel-audio-mode')).toBeVisible();
    await checkPage(page, 'Stil & Autonomie Reel-Audio-Standard (Mobile 375px)');

    // 3. /review/draft-1 MediaStudio re-dub panel on 375px
    await page.goto('/review/draft-1');
    const gallery = page.locator('section', {
      has: page.getByRole('heading', { level: 3, name: 'Medien-Galerie' }),
    });
    const voiceoverPanel = gallery.locator('app-media-voiceover-panel');
    await expect(voiceoverPanel).toBeVisible();
    await voiceoverPanel.locator('summary').click();
    await voiceoverPanel.locator('#mvp-script-vid-mobile-1').fill(SAMPLE_VOICEOVER_SCRIPT);
    await expect(voiceoverPanel.getByText(/Optimal \(12–15 s\)/)).toBeVisible();

    await checkPage(page, 'Medien-Studio Voiceover-Panel (Mobile 375px)');
  });
});
