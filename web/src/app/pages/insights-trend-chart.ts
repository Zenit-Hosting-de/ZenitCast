import { Component, ElementRef, computed, inject, input, signal } from '@angular/core';
import { formatDate, formatNumber } from '../core/format';
import { InsightsOverview } from '../core/models';

const rateFmt = new Intl.NumberFormat('de-DE', {
  minimumFractionDigits: 1,
  maximumFractionDigits: 1,
});

const shortDateFmt = new Intl.DateTimeFormat('de-DE', {
  day: '2-digit',
  month: '2-digit',
});

interface TrendSvgBar {
  key: string;
  index: number;
  shortDate: string;
  x: number;
  y: number;
  width: number;
  height: number;
  cx: number;
  cy: number;
  tooltip: string;
}

interface TrendSvgAxisLabel {
  key: string;
  x: number;
  label: string;
}

interface TrendSvgModel {
  bars: TrendSvgBar[];
  polylinePoints: string;
  wideXLabels: TrendSvgAxisLabel[];
  narrowXLabels: TrendSvgAxisLabel[];
  yGridLines: number[];
  maxReachLabel: string;
  midReachLabel: string;
  maxRateLabel: string;
  midRateLabel: string;
  hasReach: boolean;
  peakIndex: number;
  summaryText: string;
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

function formatRateValue(rate: number | null | undefined): string {
  if (rate === null || rate === undefined || !Number.isFinite(rate)) {
    return '–';
  }
  return `${rateFmt.format(rate * 100)}\u00a0%`;
}

function formatShortAxisDate(value: string): string {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(value);
  if (match) {
    const d = new Date(Number(match[1]), Number(match[2]) - 1, Number(match[3]));
    if (!Number.isNaN(d.getTime())) {
      return shortDateFmt.format(d);
    }
  }
  return formatDate(value);
}

function pickAxisLabels(
  series: ReadonlyArray<{ date: string }>,
  bars: ReadonlyArray<TrendSvgBar>,
  maxLabels: number,
): TrendSvgAxisLabel[] {
  const labelIndices = new Set<number>();
  if (series.length <= maxLabels) {
    for (let i = 0; i < series.length; i++) {
      labelIndices.add(i);
    }
  } else {
    labelIndices.add(0);
    labelIndices.add(series.length - 1);
    const step = (series.length - 1) / (maxLabels - 1);
    for (let k = 1; k < maxLabels - 1; k++) {
      labelIndices.add(Math.round(k * step));
    }
  }
  return [...labelIndices]
    .sort((a, b) => a - b)
    .map((idx) => ({
      key: `${maxLabels}-${idx}-${series[idx].date}`,
      x: bars[idx].cx,
      label: formatShortAxisDate(series[idx].date),
    }));
}

function buildTrendSvgModel(overview: InsightsOverview | undefined): TrendSvgModel | null {
  const series = overview?.series ?? [];
  if (series.length === 0) {
    return null;
  }
  const plotLeft = 56;
  const plotRight = 568;
  const plotTop = 20;
  const plotBottom = 196;
  const plotWidth = plotRight - plotLeft;
  const plotHeight = plotBottom - plotTop;

  const maxReach = Math.max(0, ...series.map((p) => finitePositive(p.reach)));
  const maxRate = Math.max(0, ...series.map((p) => finitePositive(p.engagementRate)));
  const slotWidth = plotWidth / series.length;
  const barWidth = Math.min(36, Math.max(4, Math.round(slotWidth * 0.56 * 10) / 10));

  const bars: TrendSvgBar[] = series.map((pt, i) => {
    const reach = finitePositive(pt.reach);
    const rate = finitePositive(pt.engagementRate);
    const h = maxReach > 0 ? Math.round((reach / maxReach) * plotHeight * 10) / 10 : 0;
    const x = Math.round((plotLeft + i * slotWidth + (slotWidth - barWidth) / 2) * 10) / 10;
    const y = Math.round((plotBottom - h) * 10) / 10;
    const cx = Math.round((plotLeft + i * slotWidth + slotWidth / 2) * 10) / 10;
    const cy =
      maxRate > 0
        ? Math.round((plotBottom - (rate / maxRate) * plotHeight) * 10) / 10
        : plotBottom;
    const postCount = finitePositive(pt.posts);
    const postLabel = postCount === 1 ? 'Beitrag' : 'Beiträge';
    const tooltip = `${formatDate(pt.date)}: Reichweite ${safeNumber(pt.reach)}, Engagement-Rate ${formatRateValue(pt.engagementRate)}, ${safeNumber(pt.posts)} ${postLabel}`;
    return {
      key: `${i}-${pt.date}`,
      index: i,
      shortDate: formatShortAxisDate(pt.date),
      x,
      y,
      width: barWidth,
      height: h,
      cx,
      cy,
      tooltip,
    };
  });

  const polylinePoints = bars.length >= 2 ? bars.map((b) => `${b.cx},${b.cy}`).join(' ') : '';
  const totalReach = series.reduce((sum, pt) => sum + finitePositive(pt.reach), 0);
  let peakIdx = 0;
  for (let i = 1; i < series.length; i++) {
    const currReach = finitePositive(series[i].reach);
    const peakReach = finitePositive(series[peakIdx].reach);
    if (
      currReach > peakReach ||
      (currReach === peakReach &&
        finitePositive(series[i].engagementRate) > finitePositive(series[peakIdx].engagementRate))
    ) {
      peakIdx = i;
    }
  }
  const peakPoint = series[peakIdx];
  const summaryText = `${series.length} Datenpunkte, Gesamtreichweite ${safeNumber(totalReach)}, höchster Wert am ${formatDate(peakPoint.date)} (${safeNumber(peakPoint.reach)} Reichweite, ${formatRateValue(peakPoint.engagementRate)} Engagement-Rate).`;

  return {
    bars,
    polylinePoints,
    wideXLabels: pickAxisLabels(series, bars, 6),
    narrowXLabels: pickAxisLabels(series, bars, 4),
    yGridLines: [plotTop, Math.round((plotTop + plotHeight / 2) * 10) / 10, plotBottom],
    maxReachLabel: safeNumber(maxReach),
    midReachLabel: safeNumber(Math.round(maxReach / 2)),
    maxRateLabel: formatRateValue(maxRate),
    midRateLabel: formatRateValue(maxRate / 2),
    hasReach: maxReach > 0,
    peakIndex: peakIdx,
    summaryText,
  };
}

/**
 * Responsive SVG trend chart (reach bars + engagement-rate line) with
 * zero-reach messaging, narrow-viewport axis compaction, and keyboard/touch
 * point inspection announcing details via aria-live="polite".
 */
@Component({
  selector: 'app-insights-trend-chart',
  styles: [
    `
      .insights-trend-wrap { display: grid; gap: var(--space-3); min-inline-size: 0; }
      .insights-chart-legend { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-2) var(--space-3); }
      .insights-legend-item { display: inline-flex; align-items: center; gap: var(--space-1); }
      .insights-legend-swatch { display: inline-block; inline-size: var(--space-2); block-size: var(--space-2); border-radius: var(--radius-full); background: var(--accent); }
      .insights-legend-swatch--secondary { background: var(--chart-1); }
      .insights-trend-svg { display: block; inline-size: 100%; block-size: auto; overflow: hidden; }
      .insights-svg-grid { stroke: var(--border); stroke-dasharray: 0.25rem 0.25rem; }
      .insights-svg-axis-label { fill: var(--text-muted); font-family: var(--font-mono); font-size: 0.8125rem; }
      .insights-svg-x-narrow { display: none; }
      @media (width < 40rem) {
        .insights-svg-x-wide { display: none; }
        .insights-svg-x-narrow { display: block; }
      }
      .insights-svg-bar { fill: var(--chart-1); cursor: pointer; }
      .insights-svg-bar--active { fill: var(--accent); }
      .insights-svg-line { fill: none; stroke: var(--accent); stroke-width: 0.15625rem; stroke-linecap: round; stroke-linejoin: round; }
      .insights-svg-dot { fill: var(--accent); stroke: var(--surface); stroke-width: 0.09375rem; cursor: pointer; }
      .insights-svg-dot--active { stroke: var(--focus); stroke-width: 0.15625rem; }
      .insights-trend-points { display: flex; gap: var(--space-1); overflow-x: auto; max-inline-size: 100%; padding-block: var(--space-1); }
      .insights-point-btn {
        flex: 0 0 auto;
        min-block-size: var(--control-sm);
        padding: var(--space-1) var(--space-2);
        border: thin solid var(--border);
        border-radius: var(--radius-sm);
        background: var(--surface-raised);
        color: var(--text-muted);
        font-family: var(--font-mono);
        cursor: pointer;
      }
      @media (width < 40rem) {
        .insights-point-btn { min-block-size: var(--control-md); }
      }
      .insights-point-btn[aria-pressed='true'] {
        border-color: var(--accent);
        background: var(--accent-subtle);
        color: var(--text);
        font-weight: 600;
      }
      .insights-point-btn:focus-visible { outline: 0.125rem solid var(--focus); outline-offset: 0.125rem; }
      .insights-trend-note,
      .insights-trend-detail { margin: 0; }
    `,
  ],
  template: `
    @if (chart(); as model) {
      <div class="insights-trend-wrap">
        <div class="insights-chart-legend caption z-muted">
          <span class="insights-legend-item">
            <span class="insights-legend-swatch insights-legend-swatch--secondary"></span>
            Reichweite (Balken)
          </span>
          <span class="insights-legend-item">
            <span class="insights-legend-swatch"></span>
            Engagement-Rate (Linie)
          </span>
          <span>
            {{ overview().granularity === 'week' ? 'Wochenwerte' : 'Tageswerte' }} ·
            {{ overview().timezone || 'Europe/Berlin' }}
          </span>
        </div>

        @if (!model.hasReach) {
          <p class="caption z-muted insights-trend-note" role="status">
            Keine Reichweiten-Daten im Zeitraum gemeldet (z.&nbsp;B. bei Plattformen ohne
            Reichweiten-Kennzahl); Balken stehen daher auf 0.
          </p>
        }

        <svg
          class="insights-trend-svg"
          viewBox="0 0 640 240"
          role="img"
          [attr.aria-label]="trendAriaLabel()"
        >
          <title>{{ trendTitle() }}</title>
          <desc>{{ model.summaryText }}</desc>
          @for (y of model.yGridLines; track y) {
            <line x1="56" [attr.y1]="y" x2="568" [attr.y2]="y" class="insights-svg-grid" />
          }
          <text x="48" y="24" text-anchor="end" class="insights-svg-axis-label">
            {{ model.maxReachLabel }}
          </text>
          <text x="48" y="112" text-anchor="end" class="insights-svg-axis-label">
            {{ model.midReachLabel }}
          </text>
          <text x="48" y="200" text-anchor="end" class="insights-svg-axis-label">0</text>
          <text x="576" y="24" text-anchor="start" class="insights-svg-axis-label">
            {{ model.maxRateLabel }}
          </text>
          <text x="576" y="112" text-anchor="start" class="insights-svg-axis-label">
            {{ model.midRateLabel }}
          </text>
          <text x="576" y="200" text-anchor="start" class="insights-svg-axis-label">0 %</text>
          @for (bar of model.bars; track bar.key) {
            <rect
              class="insights-svg-bar"
              [class.insights-svg-bar--active]="activeIndex() === bar.index"
              [attr.x]="bar.x"
              [attr.y]="bar.y"
              [attr.width]="bar.width"
              [attr.height]="bar.height"
              rx="3"
              (pointerdown)="selectPoint(bar.index)"
            >
              <title>{{ bar.tooltip }}</title>
            </rect>
          }
          @if (model.polylinePoints) {
            <polyline class="insights-svg-line" [attr.points]="model.polylinePoints" />
          }
          @for (pt of model.bars; track pt.key) {
            <circle
              class="insights-svg-dot"
              [class.insights-svg-dot--active]="activeIndex() === pt.index"
              [attr.cx]="pt.cx"
              [attr.cy]="pt.cy"
              [attr.r]="activeIndex() === pt.index ? 5 : 4"
              (pointerdown)="selectPoint(pt.index)"
            >
              <title>{{ pt.tooltip }}</title>
            </circle>
          }
          <g class="insights-svg-x-wide" aria-hidden="true">
            @for (lbl of model.wideXLabels; track lbl.key) {
              <text [attr.x]="lbl.x" y="224" text-anchor="middle" class="insights-svg-axis-label">
                {{ lbl.label }}
              </text>
            }
          </g>
          <g class="insights-svg-x-narrow" aria-hidden="true">
            @for (lbl of model.narrowXLabels; track lbl.key) {
              <text [attr.x]="lbl.x" y="224" text-anchor="middle" class="insights-svg-axis-label">
                {{ lbl.label }}
              </text>
            }
          </g>
        </svg>

        <div
          class="insights-trend-points"
          role="group"
          aria-label="Datenpunkte im Verlauf per Tastatur oder Klick prüfen"
        >
          @for (pt of model.bars; track pt.key) {
            <button
              type="button"
              class="insights-point-btn caption"
              [attr.data-point-idx]="pt.index"
              [attr.tabindex]="activeIndex() === pt.index ? 0 : -1"
              [attr.aria-pressed]="activeIndex() === pt.index"
              [attr.aria-label]="pt.tooltip"
              (focus)="selectPoint(pt.index)"
              (click)="selectPoint(pt.index)"
              (keydown)="onPointKeydown($event, pt.index, model.bars.length)"
            >
              {{ pt.shortDate }}
            </button>
          }
        </div>
        <p class="caption z-muted insights-trend-detail" aria-live="polite" aria-atomic="true">
          {{ activeDetail() }}
        </p>
        <p class="z-visually-hidden">{{ model.summaryText }}</p>
      </div>
    } @else {
      <p class="app-text z-subtle">Noch keine Zeitreihen-Daten im gewählten Zeitraum.</p>
    }
  `,
})
export class InsightsTrendChart {
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);

  readonly overview = input.required<InsightsOverview>();

  private readonly selectedIndex = signal<number | null>(null);

  protected readonly chart = computed<TrendSvgModel | null>(() =>
    buildTrendSvgModel(this.overview()),
  );

  protected readonly activeIndex = computed<number>(() => {
    const model = this.chart();
    if (!model || model.bars.length === 0) {
      return 0;
    }
    const chosen = this.selectedIndex();
    if (chosen !== null && chosen >= 0 && chosen < model.bars.length) {
      return chosen;
    }
    return model.peakIndex;
  });

  protected readonly activeDetail = computed<string>(() => {
    const model = this.chart();
    if (!model || model.bars.length === 0) {
      return '';
    }
    const pt = model.bars[this.activeIndex()] ?? model.bars[0];
    return `Ausgewählter Punkt: ${pt.tooltip}`;
  });

  protected readonly trendTitle = computed<string>(() => {
    const days = this.overview().windowDays;
    const win = days === 365 ? 'letztes Jahr (365 Tage)' : `letzte ${safeNumber(days)} Tage`;
    return `Reichweite und Engagement-Rate (${win})`;
  });

  protected readonly trendAriaLabel = computed<string>(() => {
    const ov = this.overview();
    const gran = ov.granularity === 'week' ? 'Wochenverlauf' : 'Tagesverlauf';
    const win =
      ov.windowDays === 365
        ? 'letztes Jahr (365 Tage)'
        : `letzte ${safeNumber(ov.windowDays)} Tage`;
    return `${gran} für Reichweite und Engagement-Rate (${win})`;
  });

  protected selectPoint(index: number): void {
    this.selectedIndex.set(index);
  }

  protected onPointKeydown(event: KeyboardEvent, index: number, total: number): void {
    if (total <= 1) {
      return;
    }
    let next: number | null = null;
    if (event.key === 'ArrowRight') {
      next = Math.min(total - 1, index + 1);
    } else if (event.key === 'ArrowLeft') {
      next = Math.max(0, index - 1);
    } else if (event.key === 'Home') {
      next = 0;
    } else if (event.key === 'End') {
      next = total - 1;
    }
    if (next === null || next === index) {
      return;
    }
    event.preventDefault();
    this.selectedIndex.set(next);
    const btn = this.host.nativeElement.querySelector<HTMLButtonElement>(
      `button[data-point-idx="${next}"]`,
    );
    btn?.focus();
  }
}
