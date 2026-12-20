import { Component } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { Role, User } from '../core/models';
import { Session } from '../core/session';
import { CommandPalette } from './command-palette';

@Component({ template: '<p>Zielseite</p>' })
class DummyPage {}

function makeUser(role: Role): User {
  return {
    id: `u-${role.toLowerCase()}`,
    username: role.toLowerCase(),
    displayName: `Test ${role}`,
    role,
    active: true,
    createdAt: '2026-01-01T00:00:00Z',
  };
}

function dispatchKey(target: EventTarget, key: string, init: KeyboardEventInit = {}): KeyboardEvent {
  const event = new KeyboardEvent('keydown', {
    key,
    bubbles: true,
    cancelable: true,
    ...init,
  });
  target.dispatchEvent(event);
  return event;
}

describe('CommandPalette', () => {
  async function setup(role: Role | null = 'ADMIN') {
    await TestBed.configureTestingModule({
      imports: [CommandPalette],
      providers: [
        provideRouter([
          { path: '', component: DummyPage },
          { path: 'ideas', component: DummyPage },
          { path: 'review', component: DummyPage },
          { path: 'schedule', component: DummyPage },
          { path: 'campaigns', component: DummyPage },
          { path: 'community', component: DummyPage },
          { path: 'sources', component: DummyPage },
          { path: 'insights', component: DummyPage },
          { path: 'studio', component: DummyPage },
          { path: 'media-ai', component: DummyPage },
          { path: 'llm', component: DummyPage },
          { path: 'accounts', component: DummyPage },
          { path: 'settings', component: DummyPage },
        ]),
      ],
    }).compileComponents();

    const session = TestBed.inject(Session);
    session.user.set(role ? makeUser(role) : null);

    const router = TestBed.inject(Router);
    const fixture = TestBed.createComponent(CommandPalette);
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();

    const el = fixture.nativeElement as HTMLElement;
    const dialog = () => el.querySelector<HTMLElement>('[data-testid="command-palette"]');
    const backdrop = () => el.querySelector<HTMLElement>('[data-testid="command-palette-backdrop"]');
    const input = () => el.querySelector<HTMLInputElement>('#cp-input');
    const options = () => Array.from(el.querySelectorAll<HTMLLIElement>('[role="option"]'));
    const liveStatus = () => el.querySelector<HTMLElement>('[role="status"]');
    const optionIds = () => options().map((o) => o.dataset['commandId']);
    const typeQuery = (value: string) => {
      const inp = input()!;
      inp.value = value;
      inp.dispatchEvent(new Event('input', { bubbles: true }));
      fixture.detectChanges();
    };

    return { fixture, el, router, session, dialog, backdrop, input, options, optionIds, liveStatus, typeQuery };
  }

  it('stays closed on Ctrl+K when no user is logged in', async () => {
    const { fixture, dialog } = await setup(null);
    dispatchKey(document, 'k', { ctrlKey: true });
    fixture.detectChanges();
    expect(dialog()).toBeNull();
  });

  it('opens on Ctrl+K and Cmd+K, focuses search input, toggles closed and restores focus', async () => {
    const { fixture, dialog, input } = await setup('ADMIN');
    const trigger = document.createElement('button');
    document.body.appendChild(trigger);
    trigger.focus();

    try {
      const openEvent = dispatchKey(document, 'k', { ctrlKey: true });
      fixture.detectChanges();
      await fixture.whenStable();
      expect(openEvent.defaultPrevented).toBe(true);
      expect(dialog()).not.toBeNull();
      expect(document.activeElement).toBe(input());

      // Repeat Ctrl+K toggles closed and restores focus.
      dispatchKey(document, 'k', { ctrlKey: true });
      fixture.detectChanges();
      expect(dialog()).toBeNull();
      expect(document.activeElement).toBe(trigger);

      // Works with Meta (Cmd+K).
      dispatchKey(document, 'K', { metaKey: true });
      fixture.detectChanges();
      await fixture.whenStable();
      expect(dialog()).not.toBeNull();

      // Repeat Cmd+K closes.
      dispatchKey(document, 'k', { metaKey: true });
      fixture.detectChanges();
      expect(dialog()).toBeNull();
      expect(document.activeElement).toBe(trigger);
    } finally {
      trigger.remove();
    }
  });

  it('ignores Ctrl+K while focus is inside an external modal dialog', async () => {
    const { fixture, dialog } = await setup('ADMIN');
    const externalDialog = document.createElement('div');
    externalDialog.setAttribute('role', 'dialog');
    externalDialog.setAttribute('aria-modal', 'true');
    const innerInput = document.createElement('input');
    externalDialog.appendChild(innerInput);
    document.body.appendChild(externalDialog);
    innerInput.focus();

    try {
      const ev = dispatchKey(innerInput, 'k', { ctrlKey: true });
      fixture.detectChanges();
      expect(ev.defaultPrevented).toBe(false);
      expect(dialog()).toBeNull();
    } finally {
      externalDialog.remove();
    }
  });

  it('closes on Escape and backdrop click without closing on inner panel click', async () => {
    const { fixture, dialog, backdrop } = await setup('EDITOR');
    const trigger = document.createElement('button');
    document.body.appendChild(trigger);
    trigger.focus();

    try {
      dispatchKey(document, 'k', { ctrlKey: true });
      fixture.detectChanges();
      expect(dialog()).not.toBeNull();

      // Inner click must keep it open.
      dialog()!.click();
      fixture.detectChanges();
      expect(dialog()).not.toBeNull();

      // Escape closes and restores focus.
      dispatchKey(document, 'Escape');
      fixture.detectChanges();
      expect(dialog()).toBeNull();
      expect(document.activeElement).toBe(trigger);

      // Re-open and click backdrop.
      dispatchKey(document, 'k', { ctrlKey: true });
      fixture.detectChanges();
      backdrop()!.click();
      fixture.detectChanges();
      expect(dialog()).toBeNull();
      expect(document.activeElement).toBe(trigger);
    } finally {
      trigger.remove();
    }
  });

  it('filters destinations by role (ADMIN vs EDITOR vs REVIEWER)', async () => {
    const admin = await setup('ADMIN');
    dispatchKey(document, 'k', { ctrlKey: true });
    admin.fixture.detectChanges();
    expect(admin.optionIds()).toContain('admin-discord-bot');
    expect(admin.optionIds()).toContain('admin-instagram-one-click');
    expect(admin.optionIds()).toContain('admin-users');
    expect(admin.optionIds()).toContain('admin-audit');
    expect(admin.optionIds()).toContain('admin-transfer');

    admin.typeQuery('audit');
    expect(admin.optionIds()).toContain('admin-audit');
    expect(admin.optionIds()).toContain('settings');

    // Switch role to EDITOR: admin entries disappear and searching audit/users yields 0 results.
    admin.session.user.set(makeUser('EDITOR'));
    admin.fixture.detectChanges();
    expect(admin.optionIds().length).toBe(0);
    expect(admin.liveStatus()?.textContent?.trim()).toBe('Keine Treffer gefunden');

    admin.typeQuery('users');
    expect(admin.optionIds().length).toBe(0);

    admin.typeQuery('sofort');
    expect(admin.optionIds()).toEqual(['schedule']);

    // Switch role to REVIEWER: sofort is hidden from reviewer keywords.
    admin.session.user.set(makeUser('REVIEWER'));
    admin.fixture.detectChanges();
    expect(admin.optionIds().length).toBe(0);

    admin.typeQuery('');
    expect(admin.optionIds()).toEqual([
      'overview',
      'ideas',
      'review',
      'schedule',
      'campaigns',
      'community',
      'sources',
      'insights',
      'studio',
      'media-ai',
      'llm',
      'accounts',
      'settings',
    ]);
  });

  it('supports diacritic-insensitive, keyword, and fuzzy filtering with polite live count', async () => {
    const { fixture, input, optionIds, liveStatus, typeQuery } = await setup('ADMIN');
    dispatchKey(document, 'k', { ctrlKey: true });
    fixture.detectChanges();

    typeQuery('uebersicht');
    expect(optionIds()[0]).toBe('overview');

    typeQuery('ubersicht');
    expect(optionIds()[0]).toBe('overview');

    typeQuery('discord');
    expect(optionIds()).toContain('admin-discord-bot');
    expect(optionIds()).toContain('accounts');
    expect(optionIds()).toContain('review');

    typeQuery('bild');
    expect(optionIds()[0]).toBe('media-ai');

    typeQuery('video');
    expect(optionIds()[0]).toBe('media-ai');

    typeQuery('csv');
    expect(optionIds()).toContain('ideas');
    expect(optionIds()).toContain('admin-transfer');

    typeQuery('mdnki');
    expect(optionIds()[0]).toBe('media-ai');

    typeQuery('zzznomatch999');
    expect(optionIds().length).toBe(0);
    expect(input()?.getAttribute('aria-expanded')).toBe('false');
    expect(input()?.getAttribute('aria-controls')).toBeNull();
    expect(liveStatus()?.textContent?.trim()).toBe('Keine Treffer gefunden');

    typeQuery('kampagnen');
    expect(optionIds()).toEqual(['campaigns']);
    expect(liveStatus()?.textContent?.trim()).toBe('1 Treffer gefunden');
  });

  it('includes admin-only Instagram 1-Click shortcut navigating to /accounts?platform=meta', async () => {
    const { fixture, input, optionIds, router, typeQuery } = await setup('ADMIN');
    const navSpy = vi.spyOn(router, 'navigateByUrl').mockResolvedValue(true);
    dispatchKey(document, 'k', { ctrlKey: true });
    fixture.detectChanges();

    typeQuery('instagram 1-klick');
    expect(optionIds()[0]).toBe('admin-instagram-one-click');
    dispatchKey(input()!, 'Enter');
    fixture.detectChanges();
    expect(navSpy).toHaveBeenCalledWith('/accounts?platform=meta');
  });

  it('navigates with ArrowDown/ArrowUp/Home/End/Enter and sets aria-activedescendant', async () => {
    const { fixture, input, options, router } = await setup('EDITOR');
    const navSpy = vi.spyOn(router, 'navigateByUrl').mockResolvedValue(true);

    dispatchKey(document, 'k', { ctrlKey: true });
    fixture.detectChanges();

    const inp = input()!;
    const count = options().length;
    expect(inp.getAttribute('aria-activedescendant')).toBe(options()[0].id);

    // ArrowUp wraps to last item.
    dispatchKey(inp, 'ArrowUp');
    fixture.detectChanges();
    expect(inp.getAttribute('aria-activedescendant')).toBe(options()[count - 1].id);
    expect(options()[count - 1].getAttribute('aria-selected')).toBe('true');

    // Home jumps to first item.
    dispatchKey(inp, 'Home');
    fixture.detectChanges();
    expect(inp.getAttribute('aria-activedescendant')).toBe(options()[0].id);

    // End jumps to last item.
    dispatchKey(inp, 'End');
    fixture.detectChanges();
    expect(inp.getAttribute('aria-activedescendant')).toBe(options()[count - 1].id);

    // Wrap back to first, then down to 'ideas'.
    dispatchKey(inp, 'ArrowDown');
    fixture.detectChanges();
    dispatchKey(inp, 'ArrowDown');
    fixture.detectChanges();
    expect(options()[1].dataset['commandId']).toBe('ideas');
    expect(inp.getAttribute('aria-activedescendant')).toBe(options()[1].id);

    dispatchKey(inp, 'Enter');
    fixture.detectChanges();
    expect(navSpy).toHaveBeenCalledWith('/ideas');
    expect(input()).toBeNull();
  });

  it('exposes WCAG-compliant dialog/combobox/listbox semantics and traps Tab focus', async () => {
    const { fixture, dialog, input, el } = await setup('ADMIN');
    dispatchKey(document, 'k', { ctrlKey: true });
    fixture.detectChanges();
    await fixture.whenStable();

    const dlg = dialog()!;
    expect(dlg.getAttribute('role')).toBe('dialog');
    expect(dlg.getAttribute('aria-modal')).toBe('true');
    const labelledBy = dlg.getAttribute('aria-labelledby');
    expect(labelledBy).toBeTruthy();
    expect(el.querySelector(`#${labelledBy}`)?.textContent?.trim()).toBe('Schnellnavigation');

    const inp = input()!;
    expect(inp.getAttribute('role')).toBe('combobox');
    expect(inp.getAttribute('aria-controls')).toBe('cp-listbox');
    expect(inp.getAttribute('aria-expanded')).toBe('true');

    const closeBtn = dlg.querySelector<HTMLButtonElement>('button[aria-label="Schnellnavigation schließen"]')!;
    expect(closeBtn).not.toBeNull();

    // Focus trap cycles between input and close button.
    closeBtn.focus();
    const tabFwd = dispatchKey(closeBtn, 'Tab');
    expect(tabFwd.defaultPrevented).toBe(true);
    expect(document.activeElement).toBe(inp);

    const tabBack = dispatchKey(inp, 'Tab', { shiftKey: true });
    expect(tabBack.defaultPrevented).toBe(true);
    expect(document.activeElement).toBe(closeBtn);
  });

  it('closes when user logs out, ignores composing input keys, and respects defaultPrevented on Ctrl+K', async () => {
    const { fixture, dialog, input, session } = await setup('ADMIN');

    // A listener that calls preventDefault blocks opening.
    const blocker = (e: KeyboardEvent) => {
      if (e.ctrlKey && e.key.toLowerCase() === 'k') {
        e.preventDefault();
      }
    };
    document.addEventListener('keydown', blocker, true);
    try {
      dispatchKey(document, 'k', { ctrlKey: true });
      fixture.detectChanges();
      expect(dialog()).toBeNull();
    } finally {
      document.removeEventListener('keydown', blocker, true);
    }

    // Open normally, verify composing Enter does not navigate/close, then logout closes palette.
    dispatchKey(document, 'k', { ctrlKey: true });
    fixture.detectChanges();
    expect(dialog()).not.toBeNull();

    const inp = input()!;
    inp.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', isComposing: true, bubbles: true }));
    fixture.detectChanges();
    expect(dialog()).not.toBeNull();

    session.user.set(null);
    fixture.detectChanges();
    expect(dialog()).toBeNull();
  });

  it('closes on router navigation start and clamps activeIndex when list shrinks', async () => {
    const { fixture, dialog, input, router, session } = await setup('ADMIN');

    dispatchKey(document, 'k', { ctrlKey: true });
    fixture.detectChanges();
    const inp = input()!;
    dispatchKey(inp, 'End');
    fixture.detectChanges();
    expect(inp.getAttribute('aria-activedescendant')).toBeTruthy();

    // Shrinking available commands by downgrading role resets activeIndex to valid entry.
    session.user.set({
      id: 'u-rev',
      username: 'rev',
      displayName: 'Reviewer',
      role: 'REVIEWER',
      active: true,
      createdAt: '2026-01-01T00:00:00Z',
    });
    fixture.detectChanges();
    expect(inp.getAttribute('aria-activedescendant')).toBeTruthy();

    await router.navigateByUrl('/ideas').catch(() => undefined);
    fixture.detectChanges();
    expect(dialog()).toBeNull();
  });
});
