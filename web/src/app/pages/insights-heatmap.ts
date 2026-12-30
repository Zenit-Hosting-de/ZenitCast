import { Component, ElementRef, computed, inject, input, signal } from '@angular/core';
import { ZBadge } from 'zenit-ui';
import { formatNumber } from '../core/format';
import { HeatmapSlot } from '../core/models';

const HEATMAP_WEEKDAYS: ReadonlyArray<{ weekday: number; short: string; full: string }> = [
  { weekday: 1, short: 'Mo', full: 'Montag' },
  { weekday: 2, short: 'Di', full: 'Dienstag' },
  { weekday: 3, short: 'Mi', full: 'Mittwoch' },
  { weekday: 4, short: 'Do', full: 'Donnerstag' },
  { weekday: 5, short: 'Fr', full: 'Freitag' },
  { weekday: 6, short: 'Sa', full: 'Samstag' },
  { weekday: 0, short: 'So', full: 'Sonntag' },
];

const HEATMAP_BLOCKS: ReadonlyArray<{ label: string; startHour: number; endHour: number }> = [
  { label: '00–04', startHour: 0, endHour: 4 },
  { label: '04–08', startHour: 4, endHour: 8 },
  { label: '08–12', startHour: 8, endHour: 12 },
  { label: '12–16', startHour: 12, endHour: 16 },
  { label: '16–20', startHour: 16, endHour: 20 },
  { label: '20–24', startHour: 20, endHour: 24 },
];

const rateFmt = new Intl.NumberFormat('de-DE', {
  minimumFractionDigits: 1,
  maximumFractionDigits: 1,
});

const scoreFmt = new Intl.NumberFormat('de-DE', {
  maximumFractionDigits: 1,
});

interface HeatmapCell {
  key: string;
  rowIndex: number;
  colIndex: number;
  weekday: number;
  weekdayShort: string;
  weekdayFull: string;
  blockLabel: string;
  posts: number;
  avgScore: number;
  avgEngagementRate: number;
  avgReach: number;
  level: 0 | 1 | 2 | 3 | 4;
  isBest: boolean;
  valueText: string;
  postsText: string;
  ariaLabel: string;
}

interface HeatmapRow {
  rowIndex: number;
  weekday: number;
  short: string;
  full: string;
  cells: HeatmapCell[];
}

interface HeatmapModel {
  rows: HeatmapRow[];
  bestCell: HeatmapCell | null;
  hasData: boolean;
}

function safeNumber(value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) {
    return '–';
  }
  return formatNumber(value);
}

function finitePositive(value: number | null | undefined): number {
  return value !== null && value !== undefined && Number.isFinite(value) && value > 0
    ? value
    : 0;
}

function formatScoreValue(score: number | null | undefined): string {
  return score === null || score === undefined || !Number.isFinite(score)
    ? '–'
    : scoreFmt.format(score);
}

function formatRateValue(rate: number | null | undefined): string {
  if (rate === null || rate === undefined || !Number.isFinite(rate)) {
    return '–';
  }
  return `${rateFmt.format(rate * 100)}\u00a0%`;
}

function buildHeatmapModel(slots: ReadonlyArray<HeatmapSlot>): HeatmapModel {
  const buckets = new Map<
    string,
    { posts: number; scoreSum: number; rateSum: number; reachSum: number }
  >();

  for (const slot of slots) {
    if (!Number.isInteger(slot.weekday) || slot.weekday < 0 || slot.weekday > 6) {
      continue;
    }
    if (!Number.isFinite(slot.hour) || slot.hour < 0 || slot.hour > 23) {
      continue;
    }
    const posts = finitePositive(slot.posts);
    if (posts === 0) {
      continue;
    }
    const blockIdx = Math.min(5, Math.max(0, Math.floor(Math.trunc(slot.hour) / 4)));
    const key = `${slot.weekday}-${blockIdx}`;
    const acc = buckets.get(key) ?? { posts: 0, scoreSum: 0, rateSum: 0, reachSum: 0 };
    acc.posts += posts;
    acc.scoreSum += finitePositive(slot.avgScore) * posts;
    acc.rateSum += finitePositive(slot.avgEngagementRate) * posts;
    acc.reachSum += finitePositive(slot.avgReach) * posts;
    buckets.set(key, acc);
  }

  let maxRate = 0;
  let maxScore = 0;
  let maxPosts = 0;
  for (const acc of buckets.values()) {
    if (acc.posts > 0) {
      maxRate = Math.max(maxRate, acc.rateSum / acc.posts);
      maxScore = Math.max(maxScore, acc.scoreSum / acc.posts);
      maxPosts = Math.max(maxPosts, acc.posts);
    }
  }

  const metricOf = (acc: { posts: number; scoreSum: number; rateSum: number }): number => {
    if (acc.posts <= 0) {
      return 0;
    }
    if (maxRate > 0) {
      return acc.rateSum / acc.posts;
    }
    if (maxScore > 0) {
      return acc.scoreSum / acc.posts;
    }
    return acc.posts;
  };
  const maxMetric = maxRate > 0 ? maxRate : maxScore > 0 ? maxScore : maxPosts;

  let bestKey: string | null = null;
  let bestMetric = -1;
  let bestPosts = -1;
  for (const [key, acc] of buckets.entries()) {
    const val = metricOf(acc);
    if (val > bestMetric || (val === bestMetric && acc.posts > bestPosts)) {
      bestMetric = val;
      bestPosts = acc.posts;
      bestKey = key;
    }
  }

  let bestCell: HeatmapCell | null = null;
  const rows: HeatmapRow[] = HEATMAP_WEEKDAYS.map((day, rowIndex) => {
    const cells: HeatmapCell[] = HEATMAP_BLOCKS.map((block, colIndex) => {
      const key = `${day.weekday}-${colIndex}`;
      const acc = buckets.get(key);
      if (!acc || acc.posts === 0) {
        return {
          key,
          rowIndex,
          colIndex,
          weekday: day.weekday,
          weekdayShort: day.short,
          weekdayFull: day.full,
          blockLabel: block.label,
          posts: 0,
          avgScore: 0,
          avgEngagementRate: 0,
          avgReach: 0,
          level: 0,
          isBest: false,
          valueText: '–',
          postsText: '',
          ariaLabel: `${day.full}, ${block.label} Uhr (Europe/Berlin): Keine Beiträge`,
        };
      }
      const avgScore = acc.scoreSum / acc.posts;
      const avgRate = acc.rateSum / acc.posts;
      const avgReach = acc.reachSum / acc.posts;
      const ratio = maxMetric > 0 ? metricOf(acc) / maxMetric : 0;
      const level: 1 | 2 | 3 | 4 =
        ratio > 0.75 ? 4 : ratio > 0.5 ? 3 : ratio > 0.25 ? 2 : 1;
      const isBest = key === bestKey;
      const valueText = maxRate > 0 ? formatRateValue(avgRate) : formatScoreValue(avgScore);
      const cell: HeatmapCell = {
        key,
        rowIndex,
        colIndex,
        weekday: day.weekday,
        weekdayShort: day.short,
        weekdayFull: day.full,
        blockLabel: block.label,
        posts: acc.posts,
        avgScore,
        avgEngagementRate: avgRate,
        avgReach,
        level,
        isBest,
        valueText,
        postsText: `n=${safeNumber(acc.posts)}`,
        ariaLabel: `${day.full}, ${block.label} Uhr (Europe/Berlin): ${safeNumber(acc.posts)} ${acc.posts === 1 ? 'Beitrag' : 'Beiträge'}, Ø Engagement ${formatRateValue(avgRate)}, Ø Score ${formatScoreValue(avgScore)}, Ø Reichweite ${safeNumber(Math.round(avgReach))}${isBest ? ' (Bestes Zeitfenster)' : ''}`,
      };
      if (isBest) {
        bestCell = cell;
      }
      return cell;
    });
    return {
      rowIndex,
      weekday: day.weekday,
      short: day.short,
      full: day.full,
      cells,
    };
  });

  return {
    rows,
    bestCell,
    hasData: buckets.size > 0,
  };
}

/**
 * Keyboard- and touch-accessible Europe/Berlin weekday × 4h-block heatmap with
 * roving tabindex, Arrow/Home/End grid navigation, sticky weekday column on
 * narrow viewports, and a visible aria-live="polite" detail status line.
 */
@Component({
  selector: 'app-insights-heatmap',
  imports: [ZBadge],
  styles: [
    `
      .insights-heatmap-best { margin: 0 0 var(--space-3); }
      .insights-heatmap-wrap { position: relative; min-inline-size: 0; max-inline-size: 100%; overflow-x: auto; }
      .insights-heatmap-grid { display: grid; gap: var(--space-1); min-inline-size: 31rem; }
      .insights-heatmap-row { display: grid; grid-template-columns: 3.25rem repeat(6, minmax(4.5rem, 1fr)); gap: var(--space-1); }
      .insights-heatmap-head { text-align: center; padding-block: var(--space-1); font-family: var(--font-mono); }
      .insights-heatmap-corner,
      .insights-heatmap-day {
        position: sticky;
        inset-inline-start: 0;
        z-index: 1;
        background: var(--surface);
      }
      .insights-heatmap-day { display: flex; align-items: center; font-weight: 600; }
      .insights-heatmap-cell {
        position: relative;
        display: grid;
        place-items: center;
        min-block-size: var(--control-md);
        padding: var(--space-1);
        border: thin solid var(--border);
        border-radius: var(--radius-sm);
        text-align: center;
        font-family: var(--font-mono);
        font-variant-numeric: tabular-nums;
        cursor: pointer;
      }
      .insights-heatmap-cell:focus-visible { outline: 0.125rem solid var(--focus); outline-offset: 0.125rem; z-index: 2; }
      .insights-heatmap-detail { margin: var(--space-2) 0 0; }
      .insights-heatmap-legend { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-2) var(--space-3); margin-block-start: var(--space-3); }
      .insights-legend-item { display: inline-flex; align-items: center; gap: var(--space-1); }
      .insights-heatmap-swatch { display: inline-block; inline-size: var(--space-3); block-size: var(--space-3); border: thin solid var(--border); border-radius: var(--radius-sm); }
      [data-level='0'] { background: var(--surface-raised); color: var(--text-subtle); border-color: var(--border); }
      [data-level='1'] { background: var(--surface-hover); color: var(--text-muted); border-color: var(--border); }
      [data-level='2'] { background: var(--info-subtle); color: var(--text); border-color: var(--info); }
      [data-level='3'] { background: var(--success-subtle); color: var(--text); border-color: var(--success); }
      [data-level='4'] { background: var(--accent-subtle); color: var(--text); border-color: var(--accent); }
      [data-best='true'] { outline: 0.125rem solid var(--accent); outline-offset: -0.125rem; font-weight: 600; }
    `,
  ],
  template: `
    @if (heatmap(); as hm) {
      @if (!hm.hasData) {
        <p class="app-text z-subtle">Noch keine Zeitfenster-Daten im gewählten Zeitraum.</p>
      } @else {
        @if (hm.bestCell; as best) {
          <p class="app-text insights-heatmap-best">
            <z-badge status="success" dot>Bestes Zeitfenster</z-badge>
            {{ best.weekdayFull }}, {{ best.blockLabel }}&nbsp;Uhr · {{ best.valueText }} ·
            n&nbsp;=&nbsp;{{ num(best.posts) }}
          </p>
        }
        <div class="insights-heatmap-wrap">
          <div
            class="insights-heatmap-grid"
            role="grid"
            aria-label="Wochentag mal Uhrzeit Heatmap in Europe/Berlin"
          >
            <div role="row" class="insights-heatmap-row">
              <div role="columnheader" class="insights-heatmap-head insights-heatmap-corner z-muted">
                <span class="z-visually-hidden">Wochentag</span>
              </div>
              @for (block of blocks; track block.label) {
                <div role="columnheader" class="insights-heatmap-head caption z-muted">
                  {{ block.label }}
                </div>
              }
            </div>
            @for (row of hm.rows; track row.weekday) {
              <div role="row" class="insights-heatmap-row">
                <div
                  role="rowheader"
                  class="insights-heatmap-day z-muted"
                  [attr.title]="row.full"
                >
                  {{ row.short }}
                </div>
                @for (cell of row.cells; track cell.key) {
                  <div
                    role="gridcell"
                    class="insights-heatmap-cell caption"
                    [attr.data-cell-pos]="cell.rowIndex + '-' + cell.colIndex"
                    [attr.data-level]="cell.level"
                    [attr.data-best]="cell.isBest ? 'true' : null"
                    [attr.tabindex]="isActive(cell.rowIndex, cell.colIndex) ? 0 : -1"
                    [attr.aria-selected]="isActive(cell.rowIndex, cell.colIndex)"
                    [attr.title]="cell.ariaLabel"
                    (focus)="selectCell(cell.rowIndex, cell.colIndex)"
                    (click)="selectCell(cell.rowIndex, cell.colIndex)"
                    (keydown)="onCellKeydown($event, cell.rowIndex, cell.colIndex)"
                  >
                    <span class="z-visually-hidden">{{ cell.ariaLabel }}</span>
                    <span aria-hidden="true">
                      @if (cell.isBest) {
                        ★&nbsp;
                      }
                      {{ cell.valueText }}
                    </span>
                    @if (cell.postsText) {
                      <span class="z-muted" aria-hidden="true">{{ cell.postsText }}</span>
                    }
                  </div>
                }
              </div>
            }
          </div>
        </div>
        <p class="caption z-muted insights-heatmap-detail" aria-live="polite" aria-atomic="true">
          {{ activeCellDetail() }}
        </p>
        <div class="insights-heatmap-legend caption z-muted" aria-label="Intensitätslegende">
          <span>Intensität:</span>
          <span class="insights-legend-item">
            <span class="insights-heatmap-swatch" data-level="0" aria-hidden="true"></span>
            Keine
          </span>
          <span class="insights-legend-item">
            <span class="insights-heatmap-swatch" data-level="1" aria-hidden="true"></span>
            Niedrig
          </span>
          <span class="insights-legend-item">
            <span class="insights-heatmap-swatch" data-level="2" aria-hidden="true"></span>
            Mittel
          </span>
          <span class="insights-legend-item">
            <span class="insights-heatmap-swatch" data-level="3" aria-hidden="true"></span>
            Hoch
          </span>
          <span class="insights-legend-item">
            <span class="insights-heatmap-swatch" data-level="4" aria-hidden="true"></span>
            Top
          </span>
        </div>
      }
    }
  `,
})
export class InsightsHeatmap {
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);

  readonly slots = input.required<ReadonlyArray<HeatmapSlot>>();

  protected readonly blocks = HEATMAP_BLOCKS;
  protected readonly num = safeNumber;

  private readonly selectedPos = signal<{ row: number; col: number } | null>(null);

  protected readonly heatmap = computed<HeatmapModel>(() => buildHeatmapModel(this.slots()));

  protected readonly activePos = computed<{ row: number; col: number }>(() => {
    const pos = this.selectedPos();
    if (pos) {
      return pos;
    }
    const best = this.heatmap().bestCell;
    if (best) {
      return { row: best.rowIndex, col: best.colIndex };
    }
    return { row: 0, col: 0 };
  });

  protected readonly activeCellDetail = computed<string>(() => {
    const hm = this.heatmap();
    if (!hm.hasData) {
      return '';
    }
    const { row, col } = this.activePos();
    const cell = hm.rows[row]?.cells[col];
    return cell ? `Ausgewählt: ${cell.ariaLabel}` : '';
  });

  protected isActive(row: number, col: number): boolean {
    const pos = this.activePos();
    return pos.row === row && pos.col === col;
  }

  protected selectCell(row: number, col: number): void {
    this.selectedPos.set({ row, col });
  }

  protected onCellKeydown(event: KeyboardEvent, row: number, col: number): void {
    const maxRow = HEATMAP_WEEKDAYS.length - 1;
    const maxCol = HEATMAP_BLOCKS.length - 1;
    let nextRow = row;
    let nextCol = col;
    switch (event.key) {
      case 'ArrowRight':
        nextCol = Math.min(maxCol, col + 1);
        break;
      case 'ArrowLeft':
        nextCol = Math.max(0, col - 1);
        break;
      case 'ArrowDown':
        nextRow = Math.min(maxRow, row + 1);
        break;
      case 'ArrowUp':
        nextRow = Math.max(0, row - 1);
        break;
      case 'Home':
        nextCol = 0;
        if (event.ctrlKey) {
          nextRow = 0;
        }
        break;
      case 'End':
        nextCol = maxCol;
        if (event.ctrlKey) {
          nextRow = maxRow;
        }
        break;
      default:
        return;
    }
    event.preventDefault();
    if (nextRow === row && nextCol === col) {
      return;
    }
    this.selectedPos.set({ row: nextRow, col: nextCol });
    const target = this.host.nativeElement.querySelector<HTMLElement>(
      `[data-cell-pos="${nextRow}-${nextCol}"]`,
    );
    target?.focus();
  }
}
