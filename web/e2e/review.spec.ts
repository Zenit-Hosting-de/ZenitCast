import { checkPage, expect, test } from './fixtures';

test('Freigabe: edit a draft, approve with comment, schedule into the next slot', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true });
  await page.goto('/review');
  await expect(page.getByRole('heading', { level: 1, name: 'Freigabe' })).toBeVisible();
  await checkPage(page, 'Freigabe-Liste');

  await page.getByRole('link', { name: 'Neue Funktion: Zeitslots' }).click();
  await expect(page).toHaveURL(/\/review\/draft-1$/);
  await expect(
    page.getByRole('heading', { level: 1, name: 'Neue Funktion: Zeitslots' }),
  ).toBeVisible();
  await checkPage(page, 'Entwurf');

  const text = page.getByLabel('Post-Text');
  const original = 'Mit Zeitslots plant ZenitCast Posts automatisch zur besten Zeit.';
  await expect(text).toHaveValue(original);
  await expect(page.getByText(`${original.length} / 500 Zeichen`)).toBeVisible();

  // The counter follows the text, emojis count as one character.
  const edited = 'Zeitslots sind da 🎉 Plane deine Posts einmal, ZenitCast erledigt den Rest.';
  await text.fill(edited);
  await expect(
    page.getByText(
      `${[...new Intl.Segmenter('de', { granularity: 'grapheme' }).segment(edited)].length} / 500 Zeichen`,
    ),
  ).toBeVisible();
  await expect(page.locator('.app-preview')).toHaveText(edited);

  // Over the limit the field shows an error and how much to cut.
  await text.fill('a'.repeat(510));
  await expect(page.getByText('510 / 500 Zeichen: kürze den Text um 10 Zeichen.')).toBeVisible();
  await expect(text).toHaveAttribute('aria-invalid', 'true');
  await checkPage(page, 'Entwurf mit zu langem Text');

  await text.fill(edited);
  await expect(page.getByText('Ungespeicherte Änderungen')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Freigeben' })).toBeDisabled();
  await page.getByRole('button', { name: 'Speichern' }).click();
  await expect(page.getByText('Entwurf gespeichert')).toBeVisible();
  await expect(page.getByText('Version 2', { exact: false })).toBeVisible();
  expect(state.requests.find((r) => r.method === 'PATCH')?.body).toMatchObject({ text: edited });

  // Approve with a comment.
  await page.getByRole('button', { name: 'Freigeben' }).click();
  const approve = page.getByRole('dialog', { name: 'Entwurf freigeben?' });
  await expect(approve).toBeVisible();
  await checkPage(page, 'Dialog Freigeben');
  await approve.getByLabel('Kommentar (optional)').fill('Passt so, danke!');
  await approve.getByRole('button', { name: 'Freigeben' }).click();
  await expect(approve).toBeHidden();
  await expect(page.getByText('Entwurf freigegeben')).toBeVisible();
  expect(state.requests.find((r) => r.path === '/drafts/draft-1/approve')?.body).toEqual({
    comment: 'Passt so, danke!',
  });
  await expect(page.getByRole('cell', { name: 'Passt so, danke!' })).toBeVisible();

  // Schedule into the next free slot.
  await page.getByRole('button', { name: 'Einplanen' }).click();
  const schedule = page.getByRole('dialog', { name: 'Post einplanen' });
  await expect(schedule).toBeVisible();
  await expect(schedule.getByText('Nächster freier Zeitslot:')).toBeVisible();
  await expect(schedule.getByText('08.12.2026, 09:30')).toBeVisible();
  await checkPage(page, 'Dialog Einplanen');
  await schedule.getByRole('button', { name: 'Einplanen' }).click();
  await expect(schedule).toBeHidden();
  await expect(page.getByText('Eingeplant für 08.12.2026, 09:30')).toBeVisible();
  expect(state.requests.find((r) => r.path === '/drafts/draft-1/schedule')?.body).toEqual({
    useNextSlot: true,
  });
  await expect(page.getByRole('button', { name: 'Planung aufheben' })).toBeVisible();
  await checkPage(page, 'Entwurf eingeplant');

  // Every write carried the CSRF token from /auth/me.
  expect(state.requests.every((r) => r.csrf === 'csrf-test-token')).toBe(true);
});
