import { checkPage, expect, test } from './fixtures';
import { X_TEXT } from './mock-api';

const graphemes = (s: string) =>
  [...new Intl.Segmenter('de', { granularity: 'grapheme' }).segment(s)].length;
/** Link (23 on Mastodon) and "#zenitcast #social", each in its own paragraph. */
const SUFFIX = 2 + 23 + 2 + '#zenitcast #social'.length;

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
  // The counter counts the finished post: text, link (23 on Mastodon) and hashtags.
  const counter = page.getByTestId('draft-counter');
  await expect(counter).toHaveText(`${original.length + SUFFIX} / 500`);
  await expect(page.getByText('Links zählen pauschal 23 Zeichen.')).toBeVisible();

  // The counter follows the text, emojis count as one character.
  const edited = 'Zeitslots sind da 🎉 Plane deine Posts einmal, ZenitCast erledigt den Rest.';
  await text.fill(edited);
  await expect(counter).toHaveText(`${graphemes(edited) + SUFFIX} / 500`);
  const preview = page.getByTestId('platform-preview');
  await expect(preview.getByTestId('platform-text')).toHaveText(edited);
  await expect(preview.getByRole('link')).toContainText(
    'https://example.org/blog/zeitslots?utm_source=mastodon',
  );
  await expect(preview.getByTestId('platform-hashtags')).toContainText('#zenitcast');
  await expect(preview.getByTestId('platform-hashtags')).toContainText('#social');

  // From 90 % the counter warns.
  await text.fill('a'.repeat(450 - SUFFIX));
  await expect(counter).toHaveText('450 / 500');
  await expect(page.getByText('Fast am Limit', { exact: true })).toBeVisible();
  await expect(
    page.getByText('Fast am Limit: noch 50 Zeichen frei.', { exact: false }),
  ).toBeVisible();

  // Over the limit the field shows an error and how much to cut.
  await text.fill('a'.repeat(510));
  await expect(counter).toHaveText(`${510 + SUFFIX} / 500`);
  await expect(
    page.getByText(
      `Dein Post ist ${10 + SUFFIX} Zeichen zu lang. Kürze ihn, bevor du ihn freigibst.`,
    ),
  ).toBeVisible();
  await expect(page.getByText('Zu lang', { exact: true })).toBeVisible();
  await expect(text).toHaveAttribute('aria-invalid', 'true');
  await expect(
    page.getByRole('status').filter({ hasText: 'Der Post ist zu lang.' }),
  ).toBeAttached();
  await checkPage(page, 'Entwurf mit zu langem Text');

  await text.fill(edited);
  await expect(page.getByText('Ungespeicherte Änderungen')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Freigeben' })).toBeDisabled();
  await page.getByRole('button', { name: 'Speichern' }).click();
  await expect(page.locator('z-toast-outlet').getByText('Entwurf gespeichert')).toBeVisible();
  await expect(page.getByText('Version 2', { exact: false })).toBeVisible();
  expect(state.requests.find((r) => r.method === 'PATCH')?.body).toMatchObject({
    text: edited,
    version: 1,
  });

  // Approve with a comment.
  await page.getByRole('button', { name: 'Freigeben' }).click();
  const approve = page.getByRole('dialog', { name: 'Entwurf freigeben?' });
  await expect(approve).toBeVisible();
  await checkPage(page, 'Dialog Freigeben');
  await approve.getByLabel('Kommentar (optional)').fill('Passt so, danke!');
  await approve.getByRole('button', { name: 'Freigeben' }).click();
  await expect(approve).toBeHidden();
  await expect(page.locator('z-toast-outlet').getByText('Entwurf freigegeben')).toBeVisible();
  // The approval names the version the reviewer saw.
  expect(state.requests.find((r) => r.path === '/drafts/draft-1/approve')?.body).toEqual({
    comment: 'Passt so, danke!',
    version: 2,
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
  await expect(
    page.locator('z-toast-outlet').getByText('Eingeplant für 08.12.2026, 09:30'),
  ).toBeVisible();
  expect(state.requests.find((r) => r.path === '/drafts/draft-1/schedule')?.body).toEqual({
    useNextSlot: true,
  });
  await expect(page.getByRole('button', { name: 'Planung aufheben' })).toBeVisible();
  await checkPage(page, 'Entwurf eingeplant');

  // The overview counts the planned post.
  await page.goto('/');
  await expect(
    page.locator('z-metric', { hasText: 'Geplante Posts' }).locator('.z-metric__value'),
  ).toHaveText('1');

  // Every write carried the CSRF token from /auth/me.
  expect(state.requests.every((r) => r.csrf === 'csrf-test-token')).toBe(true);
});

test('Freigabe: edits and approvals of an outdated version are refused with 409', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true });
  await page.goto('/review/draft-1');
  const text = page.getByLabel('Post-Text');
  await expect(text).toHaveValue(/Mit Zeitslots/);

  // Someone else saves the draft meanwhile.
  state.drafts.find((d) => d.id === 'draft-1')!.version = 2;

  await text.fill('Meine Fassung');
  await page.getByRole('button', { name: 'Speichern' }).click();
  // The editor loads the current state, keeps the text and asks.
  const conflict = page.getByRole('dialog', { name: 'Entwurf wurde geändert' });
  await expect(conflict).toBeVisible();
  // Closing without saving keeps the text unsaved in the editor.
  await conflict.getByRole('button', { name: 'Nicht speichern' }).click();
  await expect(
    page
      .locator('z-toast-outlet')
      .getByText('Nicht gespeichert – dein Text ist noch im Editor.', { exact: false }),
  ).toBeVisible();
  await expect(text).toHaveValue('Meine Fassung');
  expect(state.drafts.find((d) => d.id === 'draft-1')!.text).not.toBe('Meine Fassung');

  // Someone saves again; the approval of the version on screen (2) is refused as well.
  state.drafts.find((d) => d.id === 'draft-1')!.version = 3;
  await page.getByRole('button', { name: 'Verwerfen' }).click();
  await page.getByRole('button', { name: 'Freigeben' }).click();
  const approve = page.getByRole('dialog', { name: 'Entwurf freigeben?' });
  await approve.getByRole('button', { name: 'Freigeben' }).click();
  // The page explains the conflict and shows the current version again.
  await expect(
    page
      .locator('z-toast-outlet')
      .getByText(
        'Der Entwurf wurde inzwischen geändert. Die Seite zeigt jetzt den aktuellen Stand.',
        {
          exact: false,
        },
      ),
  ).toBeVisible();
  await expect(page.getByText('Version 3', { exact: false })).toBeVisible();
  expect(state.drafts.find((d) => d.id === 'draft-1')!.status).toBe('IN_REVIEW');
});

test('Freigabe: regenerating an approved draft withdraws the approval after confirmation', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true });
  const draft = state.drafts.find((d) => d.id === 'draft-1')!;
  draft.status = 'APPROVED';
  draft.approvedVersion = draft.version;
  await page.goto('/review/draft-1');
  await expect(page.getByLabel('Post-Text')).toHaveValue(/Mit Zeitslots/);

  // Cancelling the dialog keeps the approval and sends nothing.
  await page.getByRole('button', { name: 'Neu erzeugen' }).click();
  const ask = page.getByRole('dialog', { name: 'Freigabe aufheben und neu erzeugen?' });
  await expect(ask).toBeVisible();
  await expect(
    ask.getByText('Die Freigabe wird sofort aufgehoben', { exact: false }),
  ).toBeVisible();
  await checkPage(page, 'Dialog Freigabe aufheben und neu erzeugen');
  await ask.getByRole('button', { name: 'Abbrechen' }).click();
  await expect(ask).toBeHidden();
  expect(state.requests.some((r) => r.path === '/drafts/draft-1/regenerate')).toBe(false);
  expect(draft.status).toBe('APPROVED');

  // Confirming sends the explicit reset with the version on screen.
  await page.getByRole('button', { name: 'Neu erzeugen' }).click();
  await ask.getByLabel('Hinweis an das LLM (optional)').fill('Kürzer, bitte');
  await ask.getByRole('button', { name: 'Freigabe aufheben und neu erzeugen' }).click();
  await expect(ask).toBeHidden();
  await expect(
    page.locator('z-toast-outlet').getByText('Neue Fassung wird erzeugt.', { exact: false }),
  ).toBeVisible();
  expect(state.requests.find((r) => r.path === '/drafts/draft-1/regenerate')?.body).toEqual({
    hint: 'Kürzer, bitte',
    resetApproval: true,
    version: 1,
  });
  expect(draft.status).toBe('DRAFT');
  expect(draft.approvedVersion).toBeUndefined();
  expect(state.regenerated).toEqual([{ draftId: 'draft-1', hint: 'Kürzer, bitte' }]);
  // The page reloads the draft: the approval is gone, so it cannot be scheduled.
  await expect(page.getByRole('button', { name: 'Einplanen' })).toHaveCount(0);
  await expect(
    page.getByRole('cell', { name: 'Neu erzeugen: Freigabe und Planung aufgehoben' }),
  ).toBeVisible();
});

test('Freigabe: compare variants side by side, select one, keep X posts within 280', async ({
  page,
  api,
}, testInfo) => {
  const state = await api({ loggedIn: true, variants: true });
  await page.goto('/review/draft-1');
  await expect(
    page.getByRole('heading', { level: 2, name: 'Varianten vergleichen' }),
  ).toBeVisible();

  const first = page.locator('.app-compare z-panel').nth(0);
  const second = page.locator('.app-compare z-panel').nth(1);
  await expect(first.getByRole('heading', { level: 3, name: 'Variante 1' })).toBeVisible();
  await expect(second.getByRole('heading', { level: 3, name: 'Variante 2' })).toBeVisible();
  await expect(first.getByText('Gewählt', { exact: true })).toBeVisible();
  await expect(first.getByText('Im Editor', { exact: true })).toBeVisible();
  await expect(
    second.getByText('Posts zur besten Zeit, ohne Wecker', { exact: false }),
  ).toBeVisible();

  // Two columns on wide screens, stacked on mobile.
  const a = (await first.boundingBox())!;
  const b = (await second.boundingBox())!;
  if (testInfo.project.name === 'mobile') {
    expect(b.y).toBeGreaterThanOrEqual(a.y + a.height);
  } else {
    expect(Math.abs(b.y - a.y)).toBeLessThan(2);
    expect(b.x).toBeGreaterThan(a.x + a.width);
  }
  await checkPage(page, 'Variantenvergleich');

  // Select variant 2 with the keyboard.
  const select = second.getByRole('button', { name: 'Diese Variante wählen' });
  await select.focus();
  await page.keyboard.press('Enter');
  await expect(page.locator('z-toast-outlet').getByText('Variante 2 gewählt')).toBeVisible();
  expect(
    state.requests.some((r) => r.method === 'POST' && r.path === '/drafts/draft-2/select'),
  ).toBe(true);
  await expect(second.getByText('Gewählt', { exact: true })).toBeVisible();
  await expect(first.getByRole('button', { name: 'Diese Variante wählen' })).toBeVisible();

  // The other variant opens in the editor.
  await second.getByRole('link', { name: 'Variante 2 bearbeiten' }).click();
  await expect(page).toHaveURL(/\/review\/draft-2$/);
  await expect(page.getByLabel('Post-Text')).toHaveValue(/ohne Wecker/);

  // X: links count 23, the saved text is one character too long.
  await page.getByRole('link', { name: 'X', exact: true }).click();
  await expect(page).toHaveURL(/\/review\/draft-3$/);
  const counter = page.getByTestId('draft-counter');
  await expect(counter).toHaveText('281 / 280');
  await expect(page.getByText('Prüfung für X')).toBeVisible();
  await expect(page.getByText('Der Beitrag ist 281 Zeichen lang', { exact: false })).toBeVisible();
  await expect(page.getByText('Freigabe gesperrt')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Freigeben' })).toBeDisabled();
  await checkPage(page, 'X-Entwurf zu lang');

  // Shortened by "Mehr: ", it fits (with a warning) and can be approved after saving.
  await page.getByLabel('Post-Text').fill(X_TEXT.replace('Mehr: ', ''));
  await expect(counter).toHaveText('275 / 280');
  await expect(
    page.getByText('Fast am Limit: noch 5 Zeichen frei.', { exact: false }),
  ).toBeVisible();
  await page.getByRole('button', { name: 'Speichern' }).click();
  await expect(page.locator('z-toast-outlet').getByText('Entwurf gespeichert')).toBeVisible();
  await expect(page.getByText('Prüfung für X')).toBeHidden();
  await expect(page.getByRole('button', { name: 'Freigeben' })).toBeEnabled();
});

test('Freigabe: leaving the editor with unsaved text asks first', async ({ page, api }) => {
  await api({ loggedIn: true });
  await page.goto('/review/draft-1');
  const text = page.getByLabel('Post-Text');
  await expect(text).toHaveValue(/Mit Zeitslots/);

  // Without changes there is no question.
  await page.getByRole('link', { name: 'Zur Liste' }).click();
  await expect(page).toHaveURL(/\/review$/);
  await page.goBack();
  await expect(text).toHaveValue(/Mit Zeitslots/);

  await text.fill('Meine ungespeicherte Fassung');
  await page.getByRole('link', { name: 'Zur Liste' }).click();
  const ask = page.getByRole('dialog', { name: 'Ungespeicherte Änderungen verwerfen?' });
  await expect(ask).toBeVisible();
  await checkPage(page, 'Dialog ungespeicherte Änderungen');

  // Keep editing: the page and the text stay.
  await ask.getByRole('button', { name: 'Weiter bearbeiten' }).click();
  await expect(ask).toBeHidden();
  await expect(page).toHaveURL(/\/review\/draft-1$/);
  await expect(text).toHaveValue('Meine ungespeicherte Fassung');

  // Discard and leave.
  await page.getByRole('link', { name: 'Zur Liste' }).click();
  await ask.getByRole('button', { name: 'Verwerfen und verlassen' }).click();
  await expect(page).toHaveURL(/\/review$/);
});

test('Freigabe: Ctrl+S shortcut saves unsaved draft text', async ({ page, api }) => {
  const state = await api({ loggedIn: true });
  await page.goto('/review/draft-1');
  const text = page.getByLabel('Post-Text');
  const saveButton = page.getByRole('button', { name: 'Speichern' });
  await expect(text).toHaveValue(/Mit Zeitslots/);
  await expect(saveButton).toHaveAttribute('aria-keyshortcuts', /Control\+S/);
  await expect(saveButton).toBeDisabled();

  const updated = 'Mit Zeitslots – gespeichert per Tastenkürzel.';
  await text.fill(updated);
  await expect(page.getByText('Ungespeicherte Änderungen')).toBeVisible();
  await expect(saveButton).toBeEnabled();

  await text.press('Control+s');
  await expect(page.locator('z-toast-outlet').getByText('Entwurf gespeichert')).toBeVisible();
  await expect(page.getByText('Version 2', { exact: false })).toBeVisible();
  await expect(page.getByText('Ungespeicherte Änderungen')).toBeHidden();
  await expect(saveButton).toBeDisabled();

  const patch = state.requests.find((r) => r.method === 'PATCH' && r.path === '/drafts/draft-1');
  expect(patch?.body).toMatchObject({ text: updated, version: 1 });
  expect(patch?.csrf).toBe('csrf-test-token');
  await checkPage(page, 'Entwurf nach Strg+S');
});

test('Freigabe: published draft shows external link banner only for safe URLs', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true });
  const draft = state.drafts.find((d) => d.id === 'draft-1')!;
  draft.status = 'PUBLISHED';
  draft.approvedVersion = draft.version;
  let publishedUrl = 'https://mastodon.example/@zenitcast/1234567890';

  await page.route('**/api/drafts/draft-1', async (route) => {
    if (route.request().method() !== 'GET') {
      return route.fallback();
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        draft,
        post: {
          id: draft.postId,
          ideaId: 'idea-1',
          targetUrl: 'https://example.org/blog/zeitslots',
          createdAt: draft.createdAt,
        },
        idea: {
          id: 'idea-1',
          title: 'Neue Funktion: Zeitslots',
          angle: 'Was Zeitslots für Redaktionen bringen',
          notes: '',
          status: 'ACCEPTED',
          origin: 'LLM',
          createdBy: 'system',
          createdAt: draft.createdAt,
        },
        variants: [],
        events: state.events.filter((e) => e.draftId === draft.id),
        validation: [],
        publishedUrl,
      }),
    });
  });

  await page.goto('/review/draft-1');
  await expect(
    page.getByRole('heading', { level: 1, name: 'Neue Funktion: Zeitslots' }),
  ).toBeVisible();

  const banner = page.getByTestId('published-alert');
  await expect(banner).toBeVisible();
  await expect(banner).toContainText('Auf Plattform veröffentlicht');
  await expect(page.locator('z-page-header')).toContainText('Veröffentlicht');
  const openLink = banner.getByRole('link', { name: /Auf Plattform öffnen/ });
  await expect(openLink).toHaveAttribute('href', publishedUrl);
  await expect(openLink).toHaveAttribute('target', '_blank');
  await expect(openLink).toHaveAttribute('rel', 'noopener noreferrer');
  await checkPage(page, 'Veröffentlichter Entwurf');

  // Unsafe URLs must not render the external link banner.
  publishedUrl = 'javascript:alert(1)';
  await page.reload();
  await expect(
    page.getByRole('heading', { level: 1, name: 'Neue Funktion: Zeitslots' }),
  ).toBeVisible();
  await expect(page.getByTestId('published-alert')).toHaveCount(0);
});
