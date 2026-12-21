import { checkPage, expect, expectAccessible, test } from './fixtures';

test('Community & Interaktion: ADMIN navigates all 5 tabs, manages vouchers/claims and FAQs, runs Discord tests and passes a11y', async ({
  page,
  api,
}, testInfo) => {
  test.skip(testInfo.project.name !== 'desktop', 'Full desktop workflow runs at 1280px+ viewport.');
  const state = await api({ loggedIn: true, role: 'ADMIN' });
  await page.goto('/community');

  // Heading & KPIs on overview tab
  await expect(
    page.getByRole('heading', { level: 1, name: 'Community & Interaktion' }),
  ).toBeVisible();
  const overviewPanel = page.getByRole('tabpanel', { name: 'Übersicht & Einstellungen' });
  const metrics = overviewPanel.getByRole('region', { name: 'Community-Kennzahlen' });
  await expect(metrics.getByText('Aktive Gutscheine')).toBeVisible();
  await expect(metrics.getByText('Einlösungen (24h)')).toBeVisible();
  await expect(metrics.getByText('Aktive FAQs')).toBeVisible();
  await expect(metrics.getByText('Interaktionen (24h)')).toBeVisible();
  await expect(metrics.getByText('DM-Zustellrate')).toBeVisible();

  // Trigger Discord test DM and test reactions
  await overviewPanel.getByLabel('Discord-Benutzer-ID').fill('123456789012345678');
  await overviewPanel.getByRole('button', { name: 'Test-DM senden' }).click();
  await expect(overviewPanel.getByText('Test-DM gesendet')).toBeVisible();
  await expect(overviewPanel.getByText('Die Test-DM wurde erfolgreich zugestellt.')).toBeVisible();

  await overviewPanel.getByLabel('Kanal-ID', { exact: true }).fill('800100200300400002');
  await overviewPanel.getByLabel('Nachrichten-ID').fill('900100200300400111');
  await overviewPanel.getByRole('button', { name: 'Test-Reaktionen testen' }).click();
  await expect(overviewPanel.getByText('Test-Reaktionen gesetzt')).toBeVisible();
  await expect(overviewPanel.getByText('Angewendete Reaktionen: 🔥 ✅')).toBeVisible();

  await checkPage(page, 'Community & Interaktion - Übersicht & Einstellungen');

  // Tab 2: Kampagnen & Gutscheine — create voucher and inspect claims
  await page.getByRole('tab', { name: 'Kampagnen & Gutscheine' }).click();
  const vouchersPanel = page.getByRole('tabpanel', { name: 'Kampagnen & Gutscheine' });
  await expect(vouchersPanel.getByText('Winter-Aktion 2026')).toBeVisible();
  await vouchersPanel.getByRole('button', { name: 'Neuer Gutschein' }).click();
  await vouchersPanel.getByLabel('Titel').fill('Frühling Spezial 2026');
  await vouchersPanel.getByLabel('Slug').fill('fruehling-2026');
  await vouchersPanel.getByLabel('Rabatt-Label').fill('20 % Rabatt');
  await vouchersPanel.getByLabel('Shared-Code').fill('FRUEHLING20');
  await vouchersPanel.getByRole('button', { name: 'Gutschein erstellen' }).click();

  const voucherTable = vouchersPanel.getByRole('table', { name: 'Gutscheine' });
  await expect(voucherTable.getByText('Frühling Spezial 2026')).toBeVisible();
  await expect(voucherTable.getByText('fruehling-2026')).toBeVisible();
  expect(state.communityVouchers.some((v) => v.slug === 'fruehling-2026')).toBe(true);

  const winterRow = voucherTable.getByRole('row', { name: /Winter-Aktion 2026/ });
  await winterRow.getByRole('button', { name: 'Claims ansehen' }).click();
  const claimsTable = vouchersPanel.getByRole('table', { name: 'Gutschein-Einlösungen' });
  await expect(claimsTable).toBeVisible();
  await expect(claimsTable.getByText('lena.dev')).toBeVisible();
  await checkPage(page, 'Community & Interaktion - Gutscheine & Claims');

  // Tab 3: Hilfe & FAQ — create FAQ entry
  await page.getByRole('tab', { name: 'Hilfe & FAQ' }).click();
  const faqsPanel = page.getByRole('tabpanel', { name: 'Hilfe & FAQ' });
  await faqsPanel.getByRole('button', { name: 'Neue FAQ' }).click();
  await faqsPanel.getByLabel('Frage').fill('Wie aktiviere ich DDoS-Schutz?');
  await faqsPanel
    .getByLabel('Antwort', { exact: true })
    .fill('Der DDoS-Schutz ist bei allen Zenit-Hosting Tarifen automatisch aktiv.');
  await faqsPanel.getByLabel('Thema').fill('Sicherheit');
  await faqsPanel.getByLabel('Slug').fill('ddos-schutz-aktiv');
  await faqsPanel.getByLabel('Keywords (kommagetrennt)').fill('ddos, schutz, sicherheit');
  await faqsPanel.getByRole('button', { name: 'FAQ erstellen' }).click();

  const faqTable = faqsPanel.getByRole('table', { name: 'Hilfe und FAQ' });
  await expect(faqTable.getByText('Wie aktiviere ich DDoS-Schutz?')).toBeVisible();
  await expect(faqTable.getByText('ddos-schutz-aktiv')).toBeVisible();
  expect(state.communityFaqs.some((f) => f.slug === 'ddos-schutz-aktiv')).toBe(true);
  await checkPage(page, 'Community & Interaktion - Hilfe & FAQ');

  // Tab 4: Instagram & DM-Vorlagen
  await page.getByRole('tab', { name: 'Instagram & DM-Vorlagen' }).click();
  const igPanel = page.getByRole('tabpanel', { name: 'Instagram & DM-Vorlagen' });
  await expect(igPanel.getByText('Bestehende Meta-OAuth-Scopes bleiben unverändert')).toBeVisible();
  await expect(igPanel.getByLabel('Gutschein-DM (voucher)')).toBeVisible();
  await checkPage(page, 'Community & Interaktion - Instagram & DM-Vorlagen');

  // Tab 5: Live-Aktivitätslog
  await page.getByRole('tab', { name: 'Live-Aktivitätslog' }).click();
  const activityPanel = page.getByRole('tabpanel', { name: 'Live-Aktivitätslog' });
  const activityTable = activityPanel.getByRole('table', { name: 'Live-Aktivitätslog' });
  await expect(activityTable.getByText('dm_test', { exact: true }).first()).toBeVisible();
  await expect(activityTable.getByText('react_test', { exact: true }).first()).toBeVisible();
  await checkPage(page, 'Community & Interaktion - Live-Aktivitätslog');
});

test('Community & Interaktion: mobile viewport (390px) has no horizontal overflow and passes a11y', async ({
  page,
  api,
}, testInfo) => {
  test.skip(testInfo.project.name !== 'mobile', 'Mobile overflow check runs on mobile project.');
  await page.setViewportSize({ width: 390, height: 844 });
  await api({ loggedIn: true, role: 'ADMIN' });
  await page.goto('/community');

  await expect(
    page.getByRole('heading', { level: 1, name: 'Community & Interaktion' }),
  ).toBeVisible();

  const overflow = await page.evaluate(() => ({
    scrollWidth: document.documentElement.scrollWidth,
    clientWidth: document.documentElement.clientWidth,
  }));
  expect(overflow.scrollWidth).toBeLessThanOrEqual(overflow.clientWidth + 1);
  await expectAccessible(page, 'Community & Interaktion - Mobile (390px)');
});
