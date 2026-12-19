import { checkPage, expect, test } from './fixtures';

/** German preview under a native date field, e.g. `Fr., 18.09.2026, 15:55 Uhr`. */
const GERMAN = /^[A-Z][a-z]\., \d{2}\.\d{2}\.\d{4}, \d{2}:\d{2} Uhr$/;

// The native datetime-local field follows the browser's UI language, not the page or
// the locale (de-DE here), so it can show 12/06/2026, 03:39 PM. The German preview
// beneath each field states the value in German format.
test('Termine: date fields show a German preview', async ({ page, api }) => {
  await api({ loggedIn: true });
  await page.goto('/schedule');
  await expect(page.getByRole('heading', { level: 1, name: 'Termine' })).toBeVisible();
  await expect(page.locator('html')).toHaveAttribute('lang', 'de');

  const from = page.getByLabel('Von');
  const preview = page.locator('#sched-from-preview');
  await expect(preview).toHaveText(GERMAN);
  await expect(from).toHaveAttribute('aria-describedby', /sched-from-preview/);
  await from.fill('2026-09-18T15:55');
  await expect(preview).toHaveText('Fr., 18.09.2026, 15:55 Uhr');
  await expect(page.locator('#sched-to-preview')).toHaveText(GERMAN);
  await checkPage(page, 'Termine mit Datumsvorschau');

  await page.getByRole('button', { name: 'Zeitslot anlegen' }).first().click();
  const slot = page.getByRole('dialog', { name: 'Zeitslot anlegen' });
  await expect(slot).toBeVisible();
  await expect(slot.locator('#slot-time-preview')).toHaveText('18:00 Uhr');
  await slot.getByLabel('Uhrzeit').fill('15:55');
  await expect(slot.locator('#slot-time-preview')).toHaveText('15:55 Uhr');
  await checkPage(page, 'Dialog Zeitslot anlegen');
});

test('Post einplanen: fixed time and end show a German preview', async ({ page, api }) => {
  const state = await api({ loggedIn: true });
  state.drafts[0].status = 'APPROVED';
  await page.goto('/review/draft-1');
  await page.getByRole('button', { name: 'Einplanen' }).click();
  const dialog = page.getByRole('dialog', { name: 'Post einplanen' });
  await expect(dialog).toBeVisible();
  await dialog.getByRole('button', { name: 'Fester Zeitpunkt' }).click();

  const at = dialog.locator('#sched-at');
  await expect(at).toHaveAttribute('aria-describedby', /sched-at-preview/);
  await at.fill('2026-09-18T15:55');
  await expect(dialog.locator('#sched-at-preview')).toHaveText('Fr., 18.09.2026, 15:55 Uhr');

  await dialog.getByLabel('Wiederholung').selectOption('FREQ=WEEKLY');
  await dialog.getByLabel('Wiederholen bis').fill('2026-12-31T23:59');
  await expect(dialog.locator('#sched-until-preview')).toHaveText('Do., 31.12.2026, 23:59 Uhr');
  await checkPage(page, 'Dialog Einplanen mit festem Zeitpunkt');
});

test('Post einplanen: immediate publish sends strictly { immediate: true }', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true });
  const draft = state.drafts.find((d) => d.id === 'draft-1')!;
  draft.status = 'APPROVED';

  const scheduleRequests: { body: unknown; csrf: string | null }[] = [];
  await page.route('**/api/drafts/draft-1/schedule', async (route) => {
    if (route.request().method() !== 'POST') {
      return route.fallback();
    }
    const body = route.request().postDataJSON();
    const csrf = await route.request().headerValue('x-csrf-token');
    scheduleRequests.push({ body, csrf });
    const entry = {
      id: 'sched-immediate-1',
      draftId: draft.id,
      plannedAt: '2026-12-07T09:00:00Z',
      status: 'DUE',
      createdAt: '2026-12-07T09:00:00Z',
    };
    state.schedule.push(entry);
    draft.status = 'SCHEDULED';
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify([entry]),
    });
  });

  await page.goto('/review/draft-1');
  await expect(
    page.getByRole('heading', { level: 1, name: 'Neue Funktion: Zeitslots' }),
  ).toBeVisible();
  await page.getByRole('button', { name: 'Einplanen' }).click();
  const dialog = page.getByRole('dialog', { name: 'Post einplanen' });
  await expect(dialog).toBeVisible();

  // Fill fixed time and recurrence fields first to prove immediate mode drops them completely.
  await dialog.getByRole('button', { name: 'Fester Zeitpunkt' }).click();
  await dialog.locator('#sched-at').fill('2027-01-15T10:30');
  await dialog.getByLabel('Wiederholung').selectOption('FREQ=WEEKLY');
  await dialog.getByLabel('Wiederholen bis').fill('2027-03-31T18:00');
  await dialog.getByLabel('Höchstens so oft').fill('4');

  await dialog.getByRole('button', { name: 'Sofort' }).click();
  await expect(
    dialog.getByText('Der Beitrag wird sofort zur Veröffentlichung eingereiht', { exact: false }),
  ).toBeVisible();
  await expect(dialog.getByLabel('Wiederholung')).toHaveCount(0);
  const submit = dialog.getByRole('button', { name: 'Jetzt veröffentlichen' });
  await expect(submit).toBeVisible();
  await checkPage(page, 'Dialog Einplanen sofort');

  await submit.click();
  await expect(dialog).toBeHidden();
  await expect(
    page.locator('z-toast-outlet').getByText('Eingeplant für 07.12.2026, 10:00'),
  ).toBeVisible();
  await expect(page.getByRole('button', { name: 'Planung aufheben' })).toBeVisible();

  expect(scheduleRequests).toHaveLength(1);
  expect(scheduleRequests[0].body).toStrictEqual({ immediate: true });
  expect(scheduleRequests[0].csrf).toBe('csrf-test-token');
});
