import { DOCUMENT } from '@angular/common';
import {
  Component,
  DestroyRef,
  ElementRef,
  Injector,
  afterNextRender,
  computed,
  effect,
  inject,
  signal,
  viewChild,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { NavigationStart, Router } from '@angular/router';
import { ZIcon } from 'zenit-ui';
import { Role } from '../core/models';
import { Session } from '../core/session';

export interface CommandItem {
  id: string;
  label: string;
  route: string;
  icon: string;
  group: 'Inhalte' | 'Betrieb' | 'Verwaltung';
  description: string;
  keywords: readonly string[];
  /** When set, only users with one of these roles see the entry. */
  roles?: readonly Role[];
  /** Optional description override for non-admin users. */
  nonAdminDescription?: string;
  /** Optional keywords restricted to non-admin users (replaces `keywords`). */
  nonAdminKeywords?: readonly string[];
  /** Optional keywords restricted to admin users (appended to `keywords`). */
  adminKeywords?: readonly string[];
  /** Optional keywords added for editors and admins (appended to `keywords`). */
  editorKeywords?: readonly string[];
  /** Optional description override for reviewers. */
  reviewerDescription?: string;
}

const COMMANDS: readonly CommandItem[] = [
  {
    id: 'overview',
    label: 'Übersicht',
    route: '/',
    icon: 'dashboard',
    group: 'Inhalte',
    description: 'Startseite, Status & nächste Schritte',
    keywords: ['overview', 'dashboard', 'start', 'home', 'status'],
  },
  {
    id: 'ideas',
    label: 'Ideen',
    route: '/ideas',
    icon: 'lightbulb',
    group: 'Inhalte',
    description: 'Themen sammeln, filtern & Entwürfe anlegen',
    keywords: ['ideas', 'themen', 'vorschlag', 'entwurf', 'csv', 'import', 'ki', 'ai'],
  },
  {
    id: 'review',
    label: 'Freigabe',
    route: '/review',
    icon: 'fact_check',
    group: 'Inhalte',
    description: 'Entwürfe prüfen, Discord-Vorschau & freigeben',
    keywords: ['review', 'entwurf', 'entwürfe', 'freigeben', 'prüfung', 'discord', 'vorschau'],
  },
  {
    id: 'schedule',
    label: 'Planer',
    route: '/schedule',
    icon: 'event',
    group: 'Inhalte',
    description: 'Termine, Warteschlange & Sofort-Veröffentlichung',
    reviewerDescription: 'Termine & geplante Beiträge',
    keywords: ['termine', 'schedule', 'kalender', 'zeitplan', 'warteschlange', 'publish', 'discord'],
    editorKeywords: ['sofort', 'veröffentlichen'],
  },
  {
    id: 'campaigns',
    label: 'Kampagnen',
    route: '/campaigns',
    icon: 'campaign',
    group: 'Inhalte',
    description: 'Serien, Zeiträume & Kampagnenberichte',
    keywords: ['campaigns', 'report', 'bericht', 'serie', 'csv'],
  },
  {
    id: 'community',
    label: 'Community & Interaktion',
    route: '/community',
    icon: 'forum',
    group: 'Inhalte',
    description: 'Gutscheine, FAQs, Auto-Reaktionen, DM-Vorlagen & Aktivität',
    keywords: ['community', 'interaktion', 'gutschein', 'gutscheine', 'voucher', 'faq', 'discord', 'dm', 'reaktionen', 'instagram', 'support'],
  },
  {
    id: 'sources',
    label: 'Quellen',
    route: '/sources',
    icon: 'rss_feed',
    group: 'Inhalte',
    description: 'RSS-Feeds & Nachrichtenquellen verwalten',
    keywords: ['sources', 'rss', 'feed', 'feeds', 'news', 'import'],
  },
  {
    id: 'insights',
    label: 'Insights',
    route: '/insights',
    icon: 'insights',
    group: 'Inhalte',
    description: 'Auswertungen & Autopilot-Status',
    keywords: ['insights', 'autopilot', 'analyse', 'statistik', 'metriken', 'csv'],
  },
  {
    id: 'studio',
    label: 'Studio',
    route: '/studio',
    icon: 'auto_fix_high',
    group: 'Inhalte',
    description: 'Stil, Markenstimme & Autonomie',
    keywords: ['studio', 'stil', 'autonomie', 'brand', 'stimme', 'ton', 'assistent', 'instagram'],
  },
  {
    id: 'media-ai',
    label: 'Medien-KI',
    route: '/media-ai',
    icon: 'auto_awesome',
    group: 'Betrieb',
    description: 'Bild-, Video-KI & MCP-Anbindungen',
    keywords: ['media', 'medien', 'bild', 'bilder', 'video', 'videos', 'mcp', 'ki', 'ai', 'imagen', 'veo'],
  },
  {
    id: 'llm',
    label: 'LLM',
    route: '/llm',
    icon: 'smart_toy',
    group: 'Betrieb',
    description: 'KI-Adapter, Modelle & Budgets verwalten',
    nonAdminDescription: 'KI-Adapter & Status ansehen',
    keywords: ['llm', 'ki', 'ai', 'modell', 'adapter', 'budget', 'token', 'openai', 'anthropic', 'gemini', 'ollama'],
  },
  {
    id: 'accounts',
    label: 'Konten',
    route: '/accounts',
    icon: 'link',
    group: 'Betrieb',
    description: 'Plattformkonten & Discord-Bot verwalten',
    nonAdminDescription: 'Verbundene Konten ansehen',
    keywords: ['accounts', 'konten', 'discord', 'bot', 'oauth', 'kanal', 'server', 'mastodon', 'bluesky', 'linkedin', 'instagram'],
  },
  {
    id: 'settings',
    label: 'Einstellungen',
    route: '/settings',
    icon: 'settings',
    group: 'Betrieb',
    description: 'Konfiguration, Export, Benutzer & Audit-Log',
    nonAdminDescription: 'Mein Konto & Passwort',
    keywords: ['settings', 'config', 'konfiguration', 'konto', 'profil', 'passwort', 'mein konto'],
    nonAdminKeywords: ['settings', 'konto', 'profil', 'passwort', 'mein konto'],
    adminKeywords: ['users', 'benutzer', 'audit', 'export', 'import', 'csv'],
  },
  {
    id: 'admin-discord-bot',
    label: 'Discord-Bot einrichten',
    route: '/accounts',
    icon: 'forum',
    group: 'Verwaltung',
    description: 'Bot verbinden, Server einladen & Kanäle wählen',
    keywords: ['discord', 'bot', 'token', 'assistent', 'wizard', 'server', 'kanal', 'slash'],
    roles: ['ADMIN'],
  },
  {
    id: 'admin-instagram-one-click',
    label: 'Instagram 1-Klick verbinden',
    route: '/accounts?platform=meta',
    icon: 'photo_camera',
    group: 'Verwaltung',
    description: 'Instagram- & Facebook-Seiten per 1-Klick-Assistent verbinden',
    keywords: ['instagram', 'meta', '1-klick', 'oauth', 'verbinden', 'facebook', 'assistent', 'wizard'],
    roles: ['ADMIN'],
  },
  {
    id: 'admin-users',
    label: 'Benutzer & Rollen',
    route: '/settings',
    icon: 'group',
    group: 'Verwaltung',
    description: 'Einstellungen · Team & Zugriffsrechte',
    keywords: ['users', 'benutzer', 'rollen', 'team', 'zugang', 'admin'],
    roles: ['ADMIN'],
  },
  {
    id: 'admin-audit',
    label: 'Audit-Log',
    route: '/settings',
    icon: 'history',
    group: 'Verwaltung',
    description: 'Einstellungen · Sicherheits- & Änderungsprotokoll',
    keywords: ['audit', 'log', 'protokoll', 'verlauf', 'historie', 'sicherheit', 'admin'],
    roles: ['ADMIN'],
  },
  {
    id: 'admin-transfer',
    label: 'Export & Import',
    route: '/settings',
    icon: 'swap_horiz',
    group: 'Verwaltung',
    description: 'Einstellungen · Datentransfer & CSV/JSON',
    keywords: ['export', 'import', 'csv', 'backup', 'json', 'transfer', 'daten'],
    roles: ['ADMIN'],
  },
];

function normalizeText(value: string): string {
  return value
    .toLowerCase()
    .replaceAll('ß', 'ss')
    .replaceAll('ä', 'ae')
    .replaceAll('ö', 'oe')
    .replaceAll('ü', 'ue')
    .normalize('NFD')
    .replace(/[\u0300-\u036f]/g, '')
    .trim();
}

function normalizeSimple(value: string): string {
  return value
    .toLowerCase()
    .replaceAll('ß', 'ss')
    .normalize('NFD')
    .replace(/[\u0300-\u036f]/g, '')
    .trim();
}

function expandVariants(value: string): string[] {
  const expanded = normalizeText(value);
  const simple = normalizeSimple(value);
  return expanded === simple ? [expanded] : [expanded, simple];
}

function subsequenceScore(target: string, query: string): number {
  let qi = 0;
  let consecutive = 0;
  let score = 0;
  let firstMatch = -1;
  for (let ti = 0; ti < target.length && qi < query.length; ti++) {
    if (target[ti] === query[qi]) {
      if (firstMatch === -1) {
        firstMatch = ti;
      }
      consecutive++;
      score += 10 + consecutive * 5;
      qi++;
    } else {
      consecutive = 0;
    }
  }
  if (qi < query.length) {
    return 0;
  }
  const startBonus = firstMatch === 0 ? 40 : Math.max(0, 20 - firstMatch);
  return Math.min(280, score + startBonus);
}

function scoreToken(
  token: string,
  normLabel: string,
  normDesc: string,
  normRoute: string,
  normKeywords: readonly string[],
): number {
  if (normLabel === token) {
    return 1000;
  }
  if (normLabel.startsWith(token)) {
    return 800;
  }
  if (normLabel.split(/[\s\-&/]+/).some((word) => word.startsWith(token))) {
    return 700;
  }
  if (normLabel.includes(token)) {
    return 500;
  }
  if (normKeywords.some((kw) => kw === token)) {
    return 450;
  }
  if (normKeywords.some((kw) => kw.startsWith(token))) {
    return 400;
  }
  if (
    normKeywords.some((kw) => kw.includes(token)) ||
    normDesc.includes(token) ||
    normRoute.includes(token)
  ) {
    return 300;
  }
  let bestFuzzy = subsequenceScore(normLabel, token);
  for (const kw of normKeywords) {
    const kwScore = subsequenceScore(kw, token);
    if (kwScore > bestFuzzy) {
      bestFuzzy = kwScore;
    }
  }
  return bestFuzzy;
}

interface ResolvedCommand {
  id: string;
  label: string;
  route: string;
  icon: string;
  group: CommandItem['group'];
  description: string;
  normLabel: string;
  normDesc: string;
  normRoute: string;
  normKeywords: readonly string[];
}

function isInModalDialog(el: Element | null): boolean {
  return !!el?.closest('dialog, [role="dialog"], [aria-modal="true"]');
}

/**
 * Global zero-dependency Ctrl+K / ⌘K Command Palette for instant,
 * role-aware navigation across ZenitCast.
 */
@Component({
  selector: 'app-command-palette',
  imports: [ZIcon],
  styles: [
    `
.cp-backdrop{position:fixed;inset:0;z-index:var(--z-overlay);display:grid;justify-items:center;align-content:start;padding:min(12vh,var(--space-8)) var(--space-4) var(--space-5);background:var(--scrim)}
.cp-panel{display:grid;grid-template-rows:auto minmax(0,1fr) auto;width:min(36rem,100%);max-height:min(32rem,calc(100vh - 2*var(--space-6)));overflow:hidden;border:.0625rem solid var(--border);border-radius:var(--radius-md);background:var(--surface-raised);box-shadow:var(--shadow-overlay);color:var(--text)}
.cp-search-row{display:flex;align-items:center;gap:var(--space-2);padding:var(--space-3) var(--space-4);border-block-end:.0625rem solid var(--border);color:var(--text-muted)}
.cp-input{flex:1 1 auto;min-width:0;padding:var(--space-1) 0;border:0;background:none;color:var(--text);font-family:var(--font-body);font-size:1rem;line-height:1.5}
.cp-input::placeholder{color:var(--text-muted)}
.cp-input:focus{outline:none}
.cp-input:focus-visible{outline:.125rem solid var(--focus);outline-offset:.125rem;border-radius:var(--radius-sm)}
.cp-list{margin:0;padding:var(--space-2);list-style:none;overflow-y:auto;overscroll-behavior:contain}
.cp-option{display:grid;grid-template-columns:auto minmax(0,1fr) auto;gap:var(--space-3);align-items:center;padding:var(--space-2) var(--space-3);border-inline-start:.1875rem solid var(--surface-raised);border-radius:var(--radius-sm);cursor:pointer;color:var(--text)}
.cp-option--active{background:var(--surface-hover);border-inline-start-color:var(--accent)}
.cp-option-icon{color:var(--text-muted)}
.cp-option--active .cp-option-icon{color:var(--accent-text)}
.cp-option-body{display:grid;min-width:0}
.cp-option-label{font-weight:600;overflow-wrap:anywhere}
.cp-option-desc{color:var(--text-muted);font-size:.8125rem;overflow-wrap:anywhere}
.cp-group{padding:0 var(--space-2);border:.0625rem solid var(--border);border-radius:var(--radius-sm);color:var(--text-muted);font-size:.75rem;white-space:nowrap}
.cp-empty{margin:0;padding:var(--space-6) var(--space-4);text-align:center;color:var(--text-muted)}
.cp-footer{display:flex;flex-wrap:wrap;align-items:center;justify-content:space-between;gap:var(--space-2) var(--space-4);padding:var(--space-2) var(--space-4);border-block-start:.0625rem solid var(--border);background:var(--surface);color:var(--text-muted);font-size:.75rem}
.cp-kbd{padding:0 var(--space-1);border:.0625rem solid var(--border);border-radius:var(--radius-sm);font-family:var(--font-mono);font-size:.75rem}
@media(prefers-reduced-motion:no-preference){.cp-option{transition:background-color .1s ease,border-color .1s ease}}
    `,
  ],
  template: `
    @if (isOpen()) {
      <div
        class="cp-backdrop"
        role="presentation"
        data-testid="command-palette-backdrop"
        (click)="onBackdropClick($event)"
      >
        <div
          #panelEl
          class="cp-panel"
          role="dialog"
          aria-modal="true"
          aria-labelledby="cp-title"
          data-testid="command-palette"
        >
          <h2 id="cp-title" class="z-visually-hidden">Schnellnavigation</h2>

          <div class="cp-search-row">
            <z-icon name="search" size="sm" aria-hidden="true" />
            <label for="cp-input" class="z-visually-hidden">Nach Seite oder Aktion suchen</label>
            <input
              #inputEl
              id="cp-input"
              class="cp-input"
              type="search"
              role="combobox"
              autocomplete="off"
              spellcheck="false"
              placeholder="Seite oder Aktion suchen …"
              aria-autocomplete="list"
              [attr.aria-controls]="filtered().length > 0 ? 'cp-listbox' : null"
              [attr.aria-expanded]="filtered().length > 0"
              [attr.aria-activedescendant]="activeOptionId()"
              [value]="query()"
              (input)="onQueryInput($event)"
              (keydown)="onInputKeydown($event)"
            />
            <button
              type="button"
              class="z-btn z-btn--ghost z-btn--icon z-btn--sm"
              aria-label="Schnellnavigation schließen"
              (click)="close()"
            >
              <z-icon name="close" size="sm" aria-hidden="true" />
            </button>
          </div>

          <div class="z-visually-hidden" role="status" aria-live="polite" aria-atomic="true">
            {{ matchAnnouncement() }}
          </div>

          @if (filtered().length > 0) {
            <ul id="cp-listbox" role="listbox" aria-label="Navigationsziele" class="cp-list">
              @for (item of filtered(); track item.id) {
                <li
                  [id]="optionId(item.id)"
                  role="option"
                  tabindex="-1"
                  class="cp-option"
                  [class.cp-option--active]="activeIndex() === $index"
                  [attr.aria-selected]="activeIndex() === $index"
                  [attr.data-command-id]="item.id"
                  (mouseenter)="activeIndex.set($index)"
                  (click)="select(item)"
                  (keydown.enter)="select(item)"
                >
                  <z-icon class="cp-option-icon" [name]="item.icon" size="sm" aria-hidden="true" />
                  <span class="cp-option-body">
                    <span class="cp-option-label">{{ item.label }}</span>
                    <span class="cp-option-desc">{{ item.description }}</span>
                  </span>
                  <span class="cp-group">{{ item.group }}</span>
                </li>
              }
            </ul>
          } @else {
            <p class="cp-empty" data-testid="command-palette-empty">
              Keine passenden Ziele für „{{ query().trim() }}“ gefunden.
            </p>
          }

          <div class="cp-footer" aria-hidden="true">
            <span>
              <kbd class="cp-kbd">↑</kbd> <kbd class="cp-kbd">↓</kbd> wählen ·
              <kbd class="cp-kbd">↵</kbd> öffnen
            </span>
            <span><kbd class="cp-kbd">Esc</kbd> schließen</span>
          </div>
        </div>
      </div>
    }
  `,
})
export class CommandPalette {
  private readonly doc = inject(DOCUMENT);
  private readonly router = inject(Router);
  private readonly session = inject(Session);
  private readonly injector = inject(Injector);
  private readonly destroyRef = inject(DestroyRef);

  private readonly inputEl = viewChild<ElementRef<HTMLInputElement>>('inputEl');
  private readonly panelEl = viewChild<ElementRef<HTMLElement>>('panelEl');

  private previousFocus: HTMLElement | null = null;

  protected readonly isOpen = signal(false);
  protected readonly query = signal('');
  protected readonly activeIndex = signal(0);

  private readonly availableCommands = computed<readonly ResolvedCommand[]>(() => {
    const role = this.session.role();
    if (!role) {
      return [];
    }
    const isAdmin = role === 'ADMIN';
    const isEditor = role === 'ADMIN' || role === 'EDITOR';
    return COMMANDS.filter((cmd) => !cmd.roles || cmd.roles.includes(role)).map((cmd) => {
      const description =
        role === 'REVIEWER' && cmd.reviewerDescription
          ? cmd.reviewerDescription
          : !isAdmin && cmd.nonAdminDescription
            ? cmd.nonAdminDescription
            : cmd.description;
      const baseKeywords =
        !isAdmin && cmd.nonAdminKeywords ? cmd.nonAdminKeywords : cmd.keywords;
      const rawKeywords = [
        ...baseKeywords,
        ...(isEditor && cmd.editorKeywords ? cmd.editorKeywords : []),
        ...(isAdmin && cmd.adminKeywords ? cmd.adminKeywords : []),
      ];
      return {
        id: cmd.id,
        label: cmd.label,
        route: cmd.route,
        icon: cmd.icon,
        group: cmd.group,
        description,
        normLabel: normalizeText(cmd.label),
        normDesc: normalizeText(description),
        normRoute: normalizeText(cmd.route),
        normKeywords: Array.from(
          new Set([
            ...expandVariants(cmd.label),
            ...rawKeywords.flatMap(expandVariants),
          ]),
        ),
      };
    });
  });

  protected readonly filtered = computed<readonly ResolvedCommand[]>(() => {
    const commands = this.availableCommands();
    const raw = normalizeText(this.query());
    if (!raw) {
      return commands;
    }
    const tokens = raw.split(/\s+/).filter(Boolean);
    const scored: { item: ResolvedCommand; score: number; index: number }[] = [];
    for (let i = 0; i < commands.length; i++) {
      const item = commands[i];
      let total = 0;
      let matchedAll = true;
      for (const token of tokens) {
        const s = scoreToken(token, item.normLabel, item.normDesc, item.normRoute, item.normKeywords);
        if (s === 0) {
          matchedAll = false;
          break;
        }
        total += s;
      }
      if (matchedAll) {
        scored.push({ item, score: total, index: i });
      }
    }
    scored.sort((a, b) => b.score - a.score || a.index - b.index);
    return scored.map((entry) => entry.item);
  });

  protected readonly activeOptionId = computed(() => {
    const list = this.filtered();
    const idx = this.activeIndex();
    if (list.length === 0 || idx < 0 || idx >= list.length) {
      return null;
    }
    return this.optionId(list[idx].id);
  });

  protected readonly matchAnnouncement = computed(() => {
    const count = this.filtered().length;
    if (count === 0) {
      return 'Keine Treffer gefunden';
    }
    return count === 1 ? '1 Treffer gefunden' : `${count} Treffer gefunden`;
  });

  constructor() {
    effect(() => {
      if (this.isOpen() && !this.session.user()) {
        this.close(false);
      }
    });
    effect(() => {
      const len = this.filtered().length;
      if (this.activeIndex() >= len) {
        this.activeIndex.set(0);
      }
    });
    this.router.events.pipe(takeUntilDestroyed(this.destroyRef)).subscribe((event) => {
      if (event instanceof NavigationStart && this.isOpen()) {
        this.close(false);
      }
    });
    const onDocCaptureKeydown = (event: KeyboardEvent) => this.handleDocumentCaptureKeydown(event);
    const onDocBubbleKeydown = (event: KeyboardEvent) => this.handleDocumentBubbleKeydown(event);
    this.doc.addEventListener('keydown', onDocCaptureKeydown, true);
    this.doc.addEventListener('keydown', onDocBubbleKeydown, false);
    this.destroyRef.onDestroy(() => {
      this.doc.removeEventListener('keydown', onDocCaptureKeydown, true);
      this.doc.removeEventListener('keydown', onDocBubbleKeydown, false);
    });
  }

  open(): void {
    if (this.isOpen() || !this.session.user()) {
      return;
    }
    const active = this.doc.activeElement;
    this.previousFocus = active instanceof HTMLElement ? active : null;
    this.query.set('');
    this.activeIndex.set(0);
    this.isOpen.set(true);
    afterNextRender(
      () => {
        this.inputEl()?.nativeElement.focus();
      },
      { injector: this.injector },
    );
  }

  close(restoreFocus = true): void {
    if (!this.isOpen()) {
      return;
    }
    this.isOpen.set(false);
    this.query.set('');
    this.activeIndex.set(0);
    const prev = this.previousFocus;
    this.previousFocus = null;
    if (restoreFocus && prev && prev.isConnected) {
      prev.focus();
    }
  }

  toggle(): void {
    if (this.isOpen()) {
      this.close(true);
    } else {
      this.open();
    }
  }

  protected optionId(id: string): string {
    return `cp-opt-${id}`;
  }

  protected onBackdropClick(event: MouseEvent): void {
    if (event.target === event.currentTarget) {
      this.close(true);
    }
  }

  protected onQueryInput(event: Event): void {
    const value = (event.target as HTMLInputElement).value;
    this.query.set(value);
    this.activeIndex.set(0);
  }

  protected onInputKeydown(event: KeyboardEvent): void {
    if (event.isComposing) {
      return;
    }
    const list = this.filtered();
    if (event.key === 'ArrowDown') {
      event.preventDefault();
      if (list.length > 0) {
        this.setActiveIndex((this.activeIndex() + 1) % list.length);
      }
      return;
    }
    if (event.key === 'ArrowUp') {
      event.preventDefault();
      if (list.length > 0) {
        this.setActiveIndex((this.activeIndex() - 1 + list.length) % list.length);
      }
      return;
    }
    if (event.key === 'Home') {
      if (list.length > 0) {
        event.preventDefault();
        this.setActiveIndex(0);
      }
      return;
    }
    if (event.key === 'End') {
      if (list.length > 0) {
        event.preventDefault();
        this.setActiveIndex(list.length - 1);
      }
      return;
    }
    if (event.key === 'Enter') {
      event.preventDefault();
      const target = list[this.activeIndex()];
      if (target) {
        this.select(target);
      }
    }
  }

  protected select(item: ResolvedCommand): void {
    this.close(false);
    void this.router.navigateByUrl(item.route);
  }

  private setActiveIndex(index: number): void {
    this.activeIndex.set(index);
    const list = this.filtered();
    const active = list[index];
    if (!active) {
      return;
    }
    const el = this.doc.getElementById(this.optionId(active.id));
    if (el && typeof el.scrollIntoView === 'function') {
      el.scrollIntoView({ block: 'nearest' });
    }
  }

  private isPaletteShortcut(event: KeyboardEvent): boolean {
    return (
      (event.ctrlKey || event.metaKey) &&
      !event.altKey &&
      !event.shiftKey &&
      event.key.toLowerCase() === 'k'
    );
  }

  private handleDocumentCaptureKeydown(event: KeyboardEvent): void {
    if (event.isComposing || !this.isOpen()) {
      return;
    }

    if (this.isPaletteShortcut(event)) {
      event.preventDefault();
      event.stopPropagation();
      this.close(true);
      return;
    }

    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      this.close(true);
      return;
    }

    if (event.key === 'Tab') {
      this.trapFocus(event);
    }
  }

  private handleDocumentBubbleKeydown(event: KeyboardEvent): void {
    if (event.isComposing || this.isOpen() || !this.isPaletteShortcut(event)) {
      return;
    }
    if (event.defaultPrevented || !this.session.user()) {
      return;
    }
    const target = event.target instanceof Element ? event.target : null;
    const active = this.doc.activeElement instanceof Element ? this.doc.activeElement : null;
    if (isInModalDialog(target) || isInModalDialog(active)) {
      return;
    }
    event.preventDefault();
    event.stopPropagation();
    this.open();
  }

  private trapFocus(event: KeyboardEvent): void {
    const panel = this.panelEl()?.nativeElement;
    if (!panel) {
      return;
    }
    const focusables = Array.from(
      panel.querySelectorAll<HTMLElement>(
        'input:not([disabled]), button:not([disabled]), [tabindex]:not([tabindex="-1"])',
      ),
    );
    if (focusables.length === 0) {
      return;
    }
    const first = focusables[0];
    const last = focusables[focusables.length - 1];
    const active = this.doc.activeElement;
    if (event.shiftKey) {
      if (active === first || !panel.contains(active)) {
        event.preventDefault();
        last.focus();
      }
    } else if (active === last || !panel.contains(active)) {
      event.preventDefault();
      first.focus();
    }
  }
}
