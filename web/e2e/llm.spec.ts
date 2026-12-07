import { checkPage, expect, test } from './fixtures';

test('LLM: installing requires accepting the vendor terms', async ({ page, api }) => {
  const state = await api({ loggedIn: true });
  await page.goto('/llm');
  await expect(page.getByRole('heading', { level: 1, name: 'LLM' })).toBeVisible();
  const panel = page.locator('z-panel', {
    has: page.getByRole('heading', { name: 'Claude Code' }),
  });
  await expect(panel.getByText('Nicht installiert')).toBeVisible();
  await checkPage(page, 'LLM');

  await panel.getByRole('button', { name: 'Installieren' }).click();
  const dialog = page.getByRole('dialog', { name: 'Claude Code installieren?' });
  await expect(dialog).toBeVisible();
  const confirm = dialog.getByRole('button', { name: 'Installieren' });
  await expect(confirm).toBeDisabled();
  await expect(
    dialog.getByRole('link', { name: 'Nutzungsbedingungen von Anthropic' }),
  ).toHaveAttribute('href', 'https://example.org/terms');
  await checkPage(page, 'Dialog Installieren');

  // Cancel does not install.
  await dialog.getByRole('button', { name: 'Abbrechen' }).click();
  await expect(dialog).toBeHidden();
  expect(state.requests.filter((r) => r.path.endsWith('/install'))).toEqual([]);

  await panel.getByRole('button', { name: 'Installieren' }).click();
  await expect(confirm).toBeDisabled();
  await dialog.getByRole('checkbox', { name: /akzeptiere sie/ }).check();
  await expect(confirm).toBeEnabled();
  await checkPage(page, 'Dialog Installieren, Bedingungen akzeptiert');
  await confirm.click();
  await expect(dialog).toBeHidden();

  expect(state.requests.find((r) => r.path === '/llm/adapters/claude/install')?.body).toEqual({
    acceptTerms: true,
  });
  await expect(page.getByRole('heading', { name: 'Installation: Claude Code' })).toBeVisible();
  await expect(page.getByText('Installiert: Version 1.0.0')).toBeVisible();
  await expect(page.getByText('Beendet', { exact: true })).toBeVisible();
  await checkPage(page, 'LLM mit Installationssitzung');
});
