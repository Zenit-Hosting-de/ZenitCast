import { Component, computed, inject, resource, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import {
  ZAlert,
  ZAlertAction,
  ZBadge,
  ZButton,
  ZEmptyAction,
  ZEmptyState,
  ZIcon,
  ZPanel,
  ZPanelActions,
  ZToast,
} from 'zenit-ui';
import { Api } from '../core/api';
import { BadgeStatus } from '../core/format';
import {
  AutopilotRunRequest,
  UpcomingEvent,
  UpcomingEventSource,
  UpcomingEventsResponse,
} from '../core/models';
import { Session } from '../core/session';
import { actionErrorMessage, sanitizeErrorText } from './action-error';
import { LoadError } from './load-error';
import { Loading } from './loading';
import { resourceValue } from './resource';

export type EventRadarFilter = 'all' | 'zenit' | 'seasonal' | 'promo';
export type EventActionMode = 'video' | 'image';

interface FilterChip {
  readonly id: EventRadarFilter;
  readonly label: string;
}

interface RadarFeedback {
  readonly status: 'success' | 'warning' | 'danger';
  readonly title: string;
  readonly message: string;
  readonly showReviewLink: boolean;
}

const LOOKAHEAD_DAYS = 90;

const FILTER_CHIPS: readonly FilterChip[] = [
  { id: 'all', label: 'Alle' },
  { id: 'zenit', label: 'Zenit-Hosting' },
  { id: 'seasonal', label: 'Saison & Feiertage' },
  { id: 'promo', label: 'Mit Aktion' },
];

export function countdownBadge(ev: UpcomingEvent): { label: string; status: BadgeStatus } {
  if (ev.status === 'active') {
    return { label: 'Läuft gerade', status: 'success' };
  }
  if (ev.status === 'today') {
    return { label: 'Heute', status: 'warning' };
  }
  const days = Number.isFinite(ev.daysUntil) ? Math.trunc(ev.daysUntil) : 0;
  if (days <= 0) {
    return { label: 'Heute', status: 'warning' };
  }
  if (days === 1) {
    return { label: 'Morgen', status: 'info' };
  }
  return { label: `In ${days} Tagen`, status: 'neutral' };
}

export function sourceBadge(source: UpcomingEventSource): { label: string; status: BadgeStatus } {
  switch (source) {
    case 'zenit-hosting':
      return { label: 'Zenit-Hosting', status: 'info' };
    case 'merged':
      return { label: 'Zenit-Hosting + Saison', status: 'info' };
    default:
      return { label: 'Saison', status: 'neutral' };
  }
}

export function matchesEventFilter(ev: UpcomingEvent, filter: EventRadarFilter): boolean {
  switch (filter) {
    case 'zenit':
      return ev.source === 'zenit-hosting' || ev.source === 'merged';
    case 'seasonal':
      return ev.source === 'seasonal' || ev.source === 'merged';
    case 'promo':
      return ev.hasPromo === true;
    default:
      return true;
  }
}

/**
 * Upcoming seasonal & Zenit-Hosting event radar with 1-click Autopilot triggers
 * for voiced Reels and image posts.
 */
@Component({
  // eslint-disable-next-line @angular-eslint/component-selector
  selector: 'zc-event-radar',
  imports: [
    LoadError,
    Loading,
    RouterLink,
    ZAlert,
    ZAlertAction,
    ZBadge,
    ZButton,
    ZEmptyAction,
    ZEmptyState,
    ZIcon,
    ZPanel,
    ZPanelActions,
  ],
  styles: [
    `
      :host {
        display: block;
        min-width: 0;
        max-width: 100%;
        overflow-x: hidden;
      }

      .er-body {
        display: grid;
        gap: var(--space-4);
        min-width: 0;
        padding: var(--space-4);
      }

      .er-toolbar {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        justify-content: space-between;
        gap: var(--space-2);
        min-width: 0;
      }

      .er-filters {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        min-width: 0;
      }

      .er-chip-count {
        margin-inline-start: var(--space-1);
        font-variant-numeric: tabular-nums;
      }

      .er-count {
        color: var(--text-muted);
        font-size: 0.875rem;
      }

      .er-grid {
        display: grid;
        grid-template-columns: repeat(auto-fill, minmax(min(100%, 19rem), 1fr));
        gap: var(--space-3);
        min-width: 0;
      }

      .er-card {
        display: grid;
        grid-template-rows: auto auto 1fr auto;
        gap: var(--space-2);
        min-width: 0;
        padding: var(--space-4);
        border: 0.0625rem solid var(--border);
        border-radius: var(--radius-md);
        background-color: var(--surface-raised);
      }

      .er-card--active {
        border-color: var(--border-control);
      }

      .er-badges {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: var(--space-2);
        min-width: 0;
      }

      .er-head {
        display: grid;
        gap: var(--space-1);
        min-width: 0;
      }

      .er-title {
        margin: 0;
        font-family: var(--font-display);
        font-size: 1rem;
        line-height: 1.35;
        font-weight: 600;
        color: var(--text);
        overflow-wrap: anywhere;
      }

      .er-date {
        display: inline-flex;
        align-items: center;
        gap: var(--space-1);
        color: var(--text-muted);
        font-size: 0.8125rem;
        line-height: 1.3;
        overflow-wrap: anywhere;
      }

      .er-copy {
        display: grid;
        gap: var(--space-2);
        align-content: start;
        min-width: 0;
      }

      .er-summary,
      .er-angle {
        margin: 0;
        font-size: 0.875rem;
        line-height: 1.45;
        overflow-wrap: anywhere;
      }

      .er-summary {
        color: var(--text);
      }

      .er-angle {
        color: var(--text-muted);
      }

      .er-promo {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: var(--space-2);
        min-width: 0;
        padding: var(--space-2) var(--space-3);
        border: 0.0625rem solid var(--border);
        border-radius: var(--radius-sm);
        background-color: var(--surface);
      }

      .er-promo-code {
        padding: 0.125rem var(--space-2);
        border: 0.0625rem solid var(--border-control);
        border-radius: var(--radius-sm);
        background-color: var(--surface-raised);
        color: var(--text);
        font-family: var(--font-mono);
        font-size: 0.75rem;
        line-height: 1.3;
        overflow-wrap: anywhere;
      }

      .er-actions {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        min-width: 0;
        padding-block-start: var(--space-2);
        border-block-start: 0.0625rem solid var(--border);
      }

      @media (width < 32rem) {
        .er-body {
          padding: var(--space-3);
        }

        .er-card {
          padding: var(--space-3);
        }

        .er-grid {
          grid-template-columns: minmax(0, 1fr);
        }

        .er-actions {
          flex-direction: column;
          align-items: stretch;
        }
      }
    `,
  ],
  template: `
    <z-panel title="Event-Radar" headingLevel="2" flush>
      <div zPanelActions class="app-actions">
        <button
          zBtn="ghost"
          size="sm"
          type="button"
          [loading]="eventsRes.isLoading()"
          [disabled]="eventsRes.isLoading()"
          aria-label="Event-Radar aktualisieren"
          (click)="refresh()"
        >
          Aktualisieren
        </button>
      </div>

      @if (eventsRes.error()) {
        <div class="er-body">
          <app-load-error
            [error]="eventsRes.error()"
            title="Event-Radar konnte nicht geladen werden"
            (retry)="refresh()"
          />
        </div>
      } @else if (eventsRes.isLoading() && !eventsRes.hasValue()) {
        <div class="er-body">
          <app-loading label="Anstehende Events werden geladen" [rows]="2" />
        </div>
      } @else if (events().length === 0) {
        <z-empty-state title="Keine anstehenden Events">
          Für die nächsten 90 Tage sind aktuell keine saisonalen Anlässe oder Zenit-Hosting-Aktionen
          hinterlegt.
        </z-empty-state>
      } @else {
        <div class="er-body">
          <div class="er-toolbar">
            <div class="er-filters" role="group" aria-label="Events filtern">
              @for (chip of chips; track chip.id) {
                <button
                  [zBtn]="activeFilter() === chip.id ? 'primary' : 'secondary'"
                  size="sm"
                  type="button"
                  [attr.aria-pressed]="activeFilter() === chip.id"
                  (click)="activeFilter.set(chip.id)"
                >
                  {{ chip.label }}
                  <span class="er-chip-count" aria-hidden="true"
                    >({{ filterCounts()[chip.id] }})</span
                  >
                </button>
              }
            </div>
            <span class="er-count" role="status" aria-live="polite" aria-atomic="true">
              {{ countLabel() }}
            </span>
          </div>

          @if (feedback(); as fb) {
            <z-alert
              [attr.role]="fb.status === 'danger' ? 'alert' : 'status'"
              [status]="fb.status"
              [icon]="
                fb.status === 'danger' ? 'error' : fb.status === 'warning' ? 'warning' : 'check'
              "
              [title]="fb.title"
            >
              {{ fb.message }}
              @if (fb.showReviewLink) {
                <a zAlertAction zBtn="secondary" size="sm" routerLink="/review">Zur Freigabe</a>
              }
            </z-alert>
          }

          @if (filteredEvents().length === 0) {
            <z-empty-state title="Keine passenden Events">
              Für den gewählten Filter sind in den nächsten 90 Tagen keine Events vorhanden.
              <button
                zEmptyAction
                zBtn="secondary"
                size="sm"
                type="button"
                (click)="activeFilter.set('all')"
              >
                Alle Events anzeigen
              </button>
            </z-empty-state>
          } @else {
            <div class="er-grid">
              @for (ev of filteredEvents(); track ev.id) {
                @let cd = countdown(ev);
                @let src = source(ev.source);
                <article
                  class="er-card"
                  [class.er-card--active]="ev.status === 'today' || ev.status === 'active'"
                  [attr.aria-label]="ev.title"
                >
                  <div class="er-badges">
                    <z-badge [status]="cd.status" dot>{{ cd.label }}</z-badge>
                    <z-badge [status]="src.status">{{ src.label }}</z-badge>
                  </div>

                  <div class="er-head">
                    <h3 class="er-title">{{ ev.title }}</h3>
                    @if (ev.dateLabel) {
                      <span class="er-date">
                        <z-icon name="event" size="sm" aria-hidden="true" />
                        <span>{{ ev.dateLabel }}</span>
                      </span>
                    }
                  </div>

                  <div class="er-copy">
                    @if (ev.hasPromo) {
                      <div class="er-promo" aria-label="Verifizierte Aktion">
                        <z-badge status="success" dot>
                          {{ ev.discountLabel || 'Verifizierte Aktion' }}
                        </z-badge>
                        @if (ev.promoCode) {
                          <code class="er-promo-code">{{ ev.promoCode }}</code>
                        }
                      </div>
                    }
                    @if (ev.summary) {
                      <p class="er-summary">{{ ev.summary }}</p>
                    }
                    @if (ev.contentAngle && ev.contentAngle !== ev.summary) {
                      <p class="er-angle">{{ ev.contentAngle }}</p>
                    }
                  </div>

                  @if (canEdit()) {
                    <div class="er-actions">
                      <button
                        zBtn="primary"
                        size="sm"
                        type="button"
                        [loading]="isBusy(ev.id, 'video')"
                        [disabled]="busyKey() !== null"
                        [attr.aria-label]="'Event-Reel mit Stimme für ' + ev.title + ' erstellen'"
                        (click)="triggerEvent(ev, 'video')"
                      >
                        Event-Reel mit Stimme
                      </button>
                      <button
                        zBtn="secondary"
                        size="sm"
                        type="button"
                        [loading]="isBusy(ev.id, 'image')"
                        [disabled]="busyKey() !== null"
                        [attr.aria-label]="'Event-Beitrag für ' + ev.title + ' erstellen'"
                        (click)="triggerEvent(ev, 'image')"
                      >
                        Event-Beitrag
                      </button>
                    </div>
                  }
                </article>
              }
            </div>
          }
        </div>
      }
    </z-panel>
  `,
})
export class EventRadar {
  private readonly api = inject(Api);
  private readonly session = inject(Session);
  private readonly toast = inject(ZToast);

  protected readonly chips = FILTER_CHIPS;
  protected readonly activeFilter = signal<EventRadarFilter>('all');
  protected readonly busyKey = signal<string | null>(null);
  protected readonly feedback = signal<RadarFeedback | null>(null);

  protected readonly canEdit = computed(() => this.session.hasRole('EDITOR'));

  protected readonly eventsRes = resource({
    loader: ({ abortSignal }): Promise<UpcomingEventsResponse> =>
      this.api.upcomingEvents(LOOKAHEAD_DAYS, abortSignal),
  });

  protected readonly events = computed<UpcomingEvent[]>(
    () => resourceValue(this.eventsRes)?.events ?? [],
  );

  protected readonly filterCounts = computed<Record<EventRadarFilter, number>>(() => {
    const list = this.events();
    let zenit = 0;
    let seasonal = 0;
    let promo = 0;
    for (const ev of list) {
      if (matchesEventFilter(ev, 'zenit')) {
        zenit++;
      }
      if (matchesEventFilter(ev, 'seasonal')) {
        seasonal++;
      }
      if (matchesEventFilter(ev, 'promo')) {
        promo++;
      }
    }
    return {
      all: list.length,
      zenit,
      seasonal,
      promo,
    };
  });

  protected readonly filteredEvents = computed(() => {
    const filter = this.activeFilter();
    return this.events().filter((ev) => matchesEventFilter(ev, filter));
  });

  protected readonly countLabel = computed(() => {
    const count = this.filteredEvents().length;
    return count === 1 ? '1 Event angezeigt' : `${count} Events angezeigt`;
  });

  protected readonly countdown = countdownBadge;
  protected readonly source = sourceBadge;

  /** Reloads the upcoming events list (also callable from parent OverviewPage). */
  refresh(): void {
    if (this.eventsRes.isLoading()) {
      return;
    }
    this.eventsRes.reload();
  }

  protected isBusy(eventId: string, mode: EventActionMode): boolean {
    return this.busyKey() === `${eventId}:${mode}`;
  }

  protected async triggerEvent(ev: UpcomingEvent, mode: EventActionMode): Promise<void> {
    if (!this.canEdit() || this.busyKey() !== null) {
      return;
    }
    const key = `${ev.id}:${mode}`;
    const label = mode === 'video' ? 'Event-Reel mit Stimme' : 'Event-Beitrag';
    const body: AutopilotRunRequest =
      mode === 'video'
        ? {
            force: true,
            mediaKind: 'video',
            includeAudio: true,
            eventId: ev.id,
            topicHint: ev.suggestedTopicHint,
          }
        : {
            force: true,
            mediaKind: 'image',
            eventId: ev.id,
            topicHint: ev.suggestedTopicHint,
          };

    this.busyKey.set(key);
    this.feedback.set(null);
    try {
      const { run } = await this.api.runAutopilot(body);
      if (run.status === 'failed') {
        const msg = sanitizeErrorText(run.error ?? '') || `${label} konnte nicht erstellt werden.`;
        this.feedback.set({
          status: 'danger',
          title: `${label} fehlgeschlagen`,
          message: msg,
          showReviewLink: false,
        });
        this.toast.error(msg);
      } else if (run.status === 'skipped') {
        const msg =
          sanitizeErrorText(run.summary ?? '') ||
          `${label} wurde übersprungen. Prüfe offene Entwürfe in der Freigabe.`;
        this.feedback.set({
          status: 'warning',
          title: `${label} übersprungen`,
          message: msg,
          showReviewLink: true,
        });
        this.toast.show(msg, { status: 'warning' });
      } else {
        const msg =
          sanitizeErrorText(run.summary ?? '') ||
          `${label} für „${ev.title}“ wurde angestoßen. Du findest den Entwurf unter /review.`;
        this.feedback.set({
          status: 'success',
          title: `${label} gestartet`,
          message: msg,
          showReviewLink: true,
        });
        this.toast.success(msg);
      }
    } catch (err) {
      const msg = actionErrorMessage(err);
      this.feedback.set({
        status: 'danger',
        title: `${label} fehlgeschlagen`,
        message: msg,
        showReviewLink: false,
      });
      this.toast.error(msg);
    } finally {
      this.busyKey.set(null);
    }
  }
}
