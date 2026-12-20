import { checkPage, expect, test } from './fixtures';

test('Stil & Autonomie: ADMIN checks readiness, imports Instagram style, loads optimal defaults, inspects guide and passes a11y', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true, role: 'ADMIN' });
  await page.goto('/studio');

  // Overview / readiness checklist
  const overviewPanel = page.getByRole('tabpanel', { name: 'Übersicht & Assistent' });
  await expect(page.getByRole('heading', { level: 1, name: 'Stil & Autonomie' })).toBeVisible();
  await expect(overviewPanel.getByText('Instagram / Social-Konto verbinden')).toBeVisible();
  await expect(overviewPanel.getByText('Markenstil importieren')).toBeVisible();
  await expect(overviewPanel.getByText('Google Flow (Bild- & Video-KI) verbinden')).toBeVisible();
  await expect(overviewPanel.getByText('S3 60-Tage-Speicher & Täglicher Autopilot')).toBeVisible();
  await checkPage(page, 'Stil & Autonomie - Übersicht (Admin)');

  // Stil-Import tab: analyze Instagram account, edit and save
  await page.getByRole('tab', { name: 'Stil-Import (Instagram & Konten)' }).click();
  const stylePanel = page.getByRole('tabpanel', { name: 'Stil-Import (Instagram & Konten)' });
  await expect(stylePanel.getByText('Zenit Hosting Instagram')).toBeVisible();
  await expect(stylePanel.getByText('@zenit.hosting', { exact: true })).toBeVisible();
  await expect(stylePanel.getByText('Vision-KI bereit (Gemini)')).toBeVisible();
  await stylePanel.getByRole('button', { name: 'Stil aus Konto analysieren' }).click();
  await expect(
    page.getByText('Markenstil analysiert. Prüfe die Vorschau und speichere sie.'),
  ).toBeVisible();
  await expect(stylePanel.getByText('Vorschau (noch nicht gespeichert)')).toBeVisible();
  await expect(stylePanel.getByText('#0F172A', { exact: true }).first()).toBeVisible();
  await expect(stylePanel.getByText('Farbrollen')).toBeVisible();
  await expect(stylePanel.getByText('Bildaufbau & Layout')).toBeVisible();
  await expect(stylePanel.getByText('Bild-Prompt-Leitfaden (Nano Banana)')).toBeVisible();
  await expect(stylePanel.getByText('Video-Prompt-Leitfaden (Veo 3.1)')).toBeVisible();
  await expect(stylePanel.getByText('Reel', { exact: true })).toBeVisible();
  await expect(stylePanel.getByText('4 Slides', { exact: true })).toBeVisible();

  const updatedVisualStyle =
    'Aufgeräumter Tech-Editorial-Stil mit Tiefblau (#0F172A), klaren Flächen und Cyan-Akzenten.';
  await stylePanel.getByLabel('Bildstil (Visual Style)').fill(updatedVisualStyle);
  await checkPage(page, 'Stil & Autonomie - Stil-Import Vorschau (Admin)');

  await stylePanel.getByRole('button', { name: 'Stil speichern & aktivieren' }).click();
  await expect(page.getByText('Markenstil gespeichert und aktiviert (Version 2).')).toBeVisible();
  await expect(stylePanel.getByText('Aktiv', { exact: true })).toBeVisible();
  expect(state.brandStyle.profile?.visualStyle).toBe(updatedVisualStyle);
  expect(state.mediaConfigVersion).toBe(2);
  await checkPage(page, 'Stil & Autonomie - Stil-Import aktiv (Admin)');

  // Optimal-Konfiguration tab: load optimal defaults and save
  await page.getByRole('tab', { name: 'Optimal-Konfiguration' }).click();
  const settingsPanel = page.getByRole('tabpanel', { name: 'Optimal-Konfiguration' });
  await expect(settingsPanel.getByText('Version 2', { exact: true })).toBeVisible();
  await settingsPanel.getByRole('button', { name: 'Optimal-Standard laden' }).click();
  await expect(
    page.getByText(
      'Optimal-Standardwerte in das Formular geladen. Jetzt speichern zum Übernehmen.',
    ),
  ).toBeVisible();
  await expect(settingsPanel.getByLabel('Speicher-Backend')).toHaveValue('local');
  await expect(settingsPanel.getByLabel('Aufbewahrung (Tage)')).toHaveValue('60');
  await settingsPanel.getByRole('button', { name: 'Konfiguration speichern' }).click();
  await expect(page.getByText('Optimal-Konfiguration gespeichert (Version 3).')).toBeVisible();
  expect(state.mediaConfigVersion).toBe(3);
  expect(state.mediaConfig.storage.retentionDays).toBe(60);
  await checkPage(page, 'Stil & Autonomie - Optimal-Konfiguration (Admin)');

  // Backend-Daten & Anleitung tab: verify Instagram, Google Flow and S3 requirements
  await page.getByRole('tab', { name: 'Backend-Daten & Anleitung' }).click();
  const guidePanel = page.getByRole('tabpanel', { name: 'Backend-Daten & Anleitung' });
  await expect(
    guidePanel.getByRole('heading', { level: 2, name: 'Instagram / Meta' }),
  ).toBeVisible();
  await expect(guidePanel.getByRole('heading', { level: 2, name: 'Google Flow' })).toBeVisible();
  await expect(guidePanel.getByRole('heading', { level: 2, name: 'S3-Speicher' })).toBeVisible();
  await expect(guidePanel.getByText('Meta / Instagram OAuth-App')).toBeVisible();
  await expect(guidePanel.getByText('Google Flow OAuth 2.0 Client (PKCE)')).toBeVisible();
  await expect(guidePanel.getByText('S3 Object Storage (60-Tage-Aufbewahrung)')).toBeVisible();
  await expect(guidePanel.locator('#req-cb-meta-oauth')).toHaveValue(
    /\/api\/oauth\/meta\/callback$/,
  );
  await expect(guidePanel.locator('#req-cb-google-oauth')).toHaveValue(
    /\/api\/media\/google\/oauth\/callback$/,
  );
  await checkPage(page, 'Stil & Autonomie - Backend-Daten & Anleitung (Admin)');
});

test('Stil & Autonomie: EDITOR sees read-only save controls on style and settings tabs', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'EDITOR' });
  await page.goto('/studio');

  await expect(page.getByRole('heading', { level: 1, name: 'Stil & Autonomie' })).toBeVisible();
  await checkPage(page, 'Stil & Autonomie - Übersicht (Editor)');

  // Style tab: can preview import, cannot save
  await page.getByRole('tab', { name: 'Stil-Import (Instagram & Konten)' }).click();
  const stylePanel = page.getByRole('tabpanel', { name: 'Stil-Import (Instagram & Konten)' });
  await expect(stylePanel.getByText('Vorschau-Modus (Redaktion)')).toBeVisible();
  await stylePanel.getByRole('button', { name: 'Stil aus Konto analysieren' }).click();
  await expect(stylePanel.getByText('Vorschau (noch nicht gespeichert)')).toBeVisible();
  await expect(stylePanel.getByRole('button', { name: 'Stil speichern & aktivieren' })).toHaveCount(
    0,
  );
  await expect(
    stylePanel.getByText('Nur Admins können das Stil-Profil speichern und aktivieren.'),
  ).toBeVisible();
  await checkPage(page, 'Stil & Autonomie - Stil-Import Vorschau (Editor)');

  // Settings tab: read-only, no load/save buttons
  await page.getByRole('tab', { name: 'Optimal-Konfiguration' }).click();
  const settingsPanel = page.getByRole('tabpanel', { name: 'Optimal-Konfiguration' });
  await expect(settingsPanel.getByText('Schreibgeschützte Ansicht')).toBeVisible();
  await expect(settingsPanel.getByRole('button', { name: 'Optimal-Standard laden' })).toHaveCount(
    0,
  );
  await expect(settingsPanel.getByRole('button', { name: 'Konfiguration speichern' })).toHaveCount(
    0,
  );
  await expect(settingsPanel.getByLabel('Speicher-Backend')).toBeDisabled();
  await expect(settingsPanel.getByLabel('Bucket')).toHaveAttribute('readonly', '');
  await checkPage(page, 'Stil & Autonomie - Optimal-Konfiguration (Editor)');

  // Backend guide tab: readable for EDITOR with clean a11y
  await page.getByRole('tab', { name: 'Backend-Daten & Anleitung' }).click();
  const guidePanel = page.getByRole('tabpanel', { name: 'Backend-Daten & Anleitung' });
  await expect(
    guidePanel.getByRole('heading', { level: 2, name: 'Instagram / Meta' }),
  ).toBeVisible();
  await checkPage(page, 'Stil & Autonomie - Backend-Daten & Anleitung (Editor)');
});
