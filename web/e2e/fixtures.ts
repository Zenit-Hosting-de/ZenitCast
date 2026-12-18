import AxeBuilder from '@axe-core/playwright';
import { test as base, expect, type Page } from '@playwright/test';
import { mockApi, type MockOptions, type MockState } from './mock-api';

export { expect };

/** `api(options)` installs the mock API; the test fails on requests the mock does not know. */
export const test = base.extend<{ api: (options?: MockOptions) => Promise<MockState> }>({
  api: async ({ page }, use) => {
    const states: MockState[] = [];
    await use(async (options) => {
      const state = await mockApi(page, options);
      states.push(state);
      return state;
    });
    for (const state of states) {
      expect(state.unhandled, 'requests not handled by the mock API').toEqual([]);
    }
  },
});

/** Waits for two animation frames and any running finite CSS/WAAPI animations to finish. */
export async function waitForAnimations(page: Page): Promise<void> {
  await page.evaluate(async () => {
    await new Promise<void>((resolve) =>
      requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
    );
    const running = document.getAnimations({ subtree: true }).filter((a) => {
      if (a.playState !== 'running') {
        return false;
      }
      const timing = a.effect?.getComputedTiming();
      return timing !== undefined && Number.isFinite(timing.endTime);
    });
    await Promise.allSettled(running.map((a) => a.finished));
  });
}

/** Runs axe (WCAG 2.2 A/AA and best practices) and fails on serious or critical violations. */
export async function expectAccessible(page: Page, label: string): Promise<void> {
  // Let animations (dialogs, toasts) settle so colours are measured at their final values.
  await waitForAnimations(page);
  const results = await new AxeBuilder({ page })
    .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'])
    .analyze();
  // E2E_AXE_ALL=1 also prints minor and moderate findings.
  if (process.env['E2E_AXE_ALL']) {
    for (const v of results.violations) {
      console.log(
        `[axe ${label}] ${v.impact} ${v.id} ${v.nodes.map((n) => n.target.join(' ')).join(', ')}`,
      );
    }
  }
  const blocking = results.violations.filter(
    (v) => v.impact === 'serious' || v.impact === 'critical',
  );
  const report = blocking
    .map(
      (v) =>
        `[${v.impact}] ${v.id}: ${v.help}\n` +
        v.nodes
          .slice(0, 5)
          .map(
            (n) =>
              `    ${n.target.join(' ')}\n      ${n.failureSummary?.replace(/\n/g, '\n      ')}`,
          )
          .join('\n'),
    )
    .join('\n');
  expect(blocking, `axe violations on ${label}:\n${report}`).toEqual([]);
}

/** The page must not scroll sideways (checked at every viewport, critical at 375px). */
export async function expectNoHorizontalScroll(page: Page): Promise<void> {
  const size = await page.evaluate(() => ({
    scroll: document.documentElement.scrollWidth,
    client: document.documentElement.clientWidth,
    // Elements that stick out of the viewport and are not clipped by a scrolling ancestor.
    offenders: [...document.querySelectorAll('body *')]
      .filter((el) => el.getBoundingClientRect().right > document.documentElement.clientWidth + 1)
      .filter((el) => {
        for (let p = el.parentElement; p && p !== document.body; p = p.parentElement) {
          if (getComputedStyle(p).overflowX !== 'visible') {
            return false;
          }
        }
        return true;
      })
      .slice(0, 8)
      .map(
        (el) =>
          `${el.tagName.toLowerCase()}.${[...el.classList].join('.')} (${Math.round(el.getBoundingClientRect().width)}px)`,
      ),
  }));
  expect(
    size.scroll,
    `horizontal scrolling, wide elements: ${size.offenders.join(', ')}`,
  ).toBeLessThanOrEqual(size.client);
}

/** Accessibility and layout checks for the current page state. */
export async function checkPage(page: Page, label: string): Promise<void> {
  await expectNoHorizontalScroll(page);
  await expectAccessible(page, label);
}
