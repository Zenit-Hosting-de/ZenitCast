import { Component, computed, inject, input, linkedSignal, signal } from '@angular/core';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZField,
  ZInput,
  ZPanel,
  ZSelect,
  ZToast,
  ZToggle,
} from 'zenit-ui';
import { Api } from '../core/api';
import { errorMessage } from '../core/api-client';
import { GenerateSubtitlesRequest, SubtitleResult } from '../core/models';

type SubtitleFormat = 'srt' | 'vtt';
type SubtitlePreset = 'shorts' | 'reels' | 'tiktok';

/** Compact review-editor panel to generate, preview, copy, and download SRT/VTT subtitles. */
@Component({
  selector: 'app-draft-subtitles-panel',
  imports: [ZAlert, ZBadge, ZButton, ZField, ZInput, ZPanel, ZSelect, ZToggle],
  template: `
    <z-panel title="Auto-Untertitel (SRT / VTT)" headingLevel="2">
      <div class="app-content">
        <div class="app-row app-row--top">
          <z-field label="Format" for="sub-format">
            <z-select size="sm">
              <select
                id="sub-format"
                [value]="format()"
                (change)="format.set($any($event.target).value)"
              >
                <option value="srt">SRT (SubRip)</option>
                <option value="vtt">VTT (WebVTT)</option>
              </select>
            </z-select>
          </z-field>
          <z-field label="Preset" for="sub-preset">
            <z-select size="sm">
              <select
                id="sub-preset"
                [value]="preset()"
                (change)="preset.set($any($event.target).value)"
              >
                <option value="shorts">YouTube Shorts</option>
                <option value="reels">Instagram Reels</option>
                <option value="tiktok">TikTok</option>
              </select>
            </z-select>
          </z-field>
          <z-field
            label="Ziel-Dauer (Sekunden, optional)"
            for="sub-duration"
            hint="Ohne Angabe aus Textlänge geschätzt."
          >
            <input
              zInput
              mono
              id="sub-duration"
              type="number"
              min="1"
              step="1"
              [value]="durationSeconds()"
              (input)="durationSeconds.set($any($event.target).value)"
            />
          </z-field>
        </div>

        <div class="app-row app-row--center">
          <z-toggle
            [(checked)]="burnIn"
            ariaLabel="ffmpeg-Burn-in in Video einbrennen"
          />
          <span>ffmpeg-Burn-in (Untertitel direkt ins Video einbrennen)</span>
        </div>

        @if (burnIn()) {
          <z-field
            label="Video-Pfad (optional)"
            for="sub-video-path"
            hint="Leer lassen, um das verknüpfte Entwurfs-Video zu verwenden."
          >
            <input
              zInput
              mono
              id="sub-video-path"
              [value]="videoPath()"
              (input)="videoPath.set($any($event.target).value)"
            />
          </z-field>
        }

        @if (error()) {
          <z-alert role="alert" status="danger" title="Untertitel nicht erzeugt" icon="error">
            {{ error() }}
          </z-alert>
        }

        <div class="z-cluster">
          <button zBtn="secondary" type="button" [loading]="busy()" (click)="generate()">
            Untertitel erzeugen
          </button>
        </div>

        @if (result(); as res) {
          <div class="app-content" data-testid="subtitle-result">
            <div class="app-row app-row--center">
              <z-badge status="info">
                {{ res.cueCount ?? 0 }} {{ (res.cueCount ?? 0) === 1 ? 'Cue' : 'Cues' }}
              </z-badge>
              @if (res.burnedIn) {
                <z-badge status="success" dot>Eingebrannt</z-badge>
              } @else {
                <z-badge status="neutral" dot>
                  {{ attachmentFormat(res).toUpperCase() }}-Datei
                </z-badge>
              }
              @if (res.outputVideoPath) {
                <span class="z-mono z-muted app-break">{{ res.outputVideoPath }}</span>
              }
            </div>

            @if (res.fallbackReason === 'ffmpeg_not_found') {
              <z-alert
                status="warning"
                title="ffmpeg nicht verfügbar – SRT-Datei als Fallback erzeugt"
                icon="warning"
              >
                Das Burn-in wurde übersprungen, da ffmpeg auf dem Server fehlt. Die
                Untertitel-Datei steht zum Kopieren und Herunterladen bereit.
              </z-alert>
            } @else if (res.fallbackReason) {
              <z-alert status="warning" title="Burn-in nicht ausgeführt" icon="warning">
                Grund: <span class="z-mono">{{ res.fallbackReason }}</span>. Die Untertitel-Datei
                steht stattdessen bereit.
              </z-alert>
            }

            @if (previewText(); as text) {
              <pre class="app-pre app-subtitle-preview" data-testid="subtitle-preview">{{
                text
              }}</pre>
              <div class="z-cluster">
                <button zBtn="ghost" size="sm" type="button" (click)="copy(text)">Kopieren</button>
                <button
                  zBtn="secondary"
                  size="sm"
                  type="button"
                  [attr.aria-label]="
                    'Untertitel als ' + attachmentFormat(res).toUpperCase() + '-Datei herunterladen'
                  "
                  (click)="download(res, text)"
                >
                  Herunterladen
                </button>
              </div>
            }
          </div>
        }
      </div>
    </z-panel>
  `,
})
export class DraftSubtitlesPanel {
  private readonly api = inject(Api);
  private readonly toast = inject(ZToast);

  readonly draftId = input.required<string>();
  readonly script = input<string>('');
  readonly platform = input<string>('');

  protected readonly format = signal<SubtitleFormat>('srt');
  protected readonly preset = linkedSignal<SubtitlePreset>(() => {
    switch (this.platform()) {
      case 'meta':
      case 'instagram':
        return 'reels';
      case 'tiktok':
        return 'tiktok';
      default:
        return 'shorts';
    }
  });
  protected readonly durationSeconds = signal('');
  protected readonly burnIn = signal(false);
  protected readonly videoPath = signal('');
  protected readonly busy = linkedSignal<string, boolean>({
    source: () => this.draftId(),
    computation: () => false,
  });

  protected readonly result = linkedSignal<string, SubtitleResult | null>({
    source: () => this.draftId(),
    computation: () => null,
  });
  protected readonly error = linkedSignal<string, string>({
    source: () => this.draftId(),
    computation: () => '',
  });

  protected readonly previewText = computed(() => {
    const res = this.result();
    if (!res) {
      return '';
    }
    const chosen = this.format();
    if (res.subtitleAttachment?.format === chosen && res.subtitleAttachment.content) {
      return res.subtitleAttachment.content;
    }
    return (
      (chosen === 'vtt' ? res.vtt : res.srt) ||
      res.subtitleAttachment?.content ||
      res.srt ||
      res.vtt ||
      ''
    );
  });

  protected attachmentFormat(res: SubtitleResult): string {
    const chosen = this.format();
    if (chosen === 'vtt' && res.vtt) {
      return 'vtt';
    }
    if (chosen === 'srt' && res.srt) {
      return 'srt';
    }
    return res.subtitleAttachment?.format || chosen;
  }

  protected async generate(): Promise<void> {
    if (this.busy()) {
      return;
    }
    const rawDuration = this.durationSeconds().trim();
    let parsedDuration: number | undefined;
    if (rawDuration) {
      parsedDuration = Number(rawDuration);
      if (!Number.isFinite(parsedDuration) || parsedDuration <= 0) {
        this.error.set('Gib für die Ziel-Dauer eine positive Zahl in Sekunden ein.');
        return;
      }
    }

    const body: GenerateSubtitlesRequest = {
      format: this.format(),
      burnIn: this.burnIn(),
      style: { preset: this.preset() },
    };
    const scriptText = this.script().trim();
    if (scriptText) {
      body.script = scriptText;
    }
    if (parsedDuration !== undefined) {
      body.durationSeconds = parsedDuration;
    }
    const video = this.videoPath().trim();
    if (this.burnIn() && video) {
      body.videoPath = video;
    }

    const targetDraftId = this.draftId();
    this.error.set('');
    this.busy.set(true);
    try {
      const res = await this.api.generateDraftSubtitles(targetDraftId, body);
      if (this.draftId() !== targetDraftId) {
        return;
      }
      this.result.set(res);
      this.toast.success(`Untertitel erzeugt (${res.cueCount ?? 0} Cues)`);
    } catch (e) {
      if (this.draftId() !== targetDraftId) {
        return;
      }
      this.error.set(errorMessage(e));
    } finally {
      if (this.draftId() === targetDraftId) {
        this.busy.set(false);
      }
    }
  }

  protected async copy(text: string): Promise<void> {
    if (!globalThis.navigator?.clipboard?.writeText) {
      this.toast.error('Untertitel konnten nicht kopiert werden');
      return;
    }
    try {
      await globalThis.navigator.clipboard.writeText(text);
      this.toast.success('Untertitel kopiert');
    } catch {
      this.toast.error('Untertitel konnten nicht kopiert werden');
    }
  }

  protected download(res: SubtitleResult, text: string): void {
    const ext = this.attachmentFormat(res);
    const filename =
      res.subtitleAttachment?.format === ext && res.subtitleAttachment?.filename
        ? res.subtitleAttachment.filename
        : `subtitles-${this.draftId()}.${ext}`;
    const mime = ext === 'vtt' ? 'text/vtt;charset=utf-8' : 'application/x-subrip;charset=utf-8';
    const blob = new Blob([text], { type: mime });
    const url = URL.createObjectURL(blob);
    const anchor = globalThis.document.createElement('a');
    try {
      anchor.href = url;
      anchor.download = filename;
      anchor.style.display = 'none';
      globalThis.document.body.appendChild(anchor);
      anchor.click();
    } finally {
      anchor.remove();
      URL.revokeObjectURL(url);
    }
  }
}
