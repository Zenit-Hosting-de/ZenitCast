import { Component, computed, inject, input, output, signal } from '@angular/core';
import { ZAlert, ZBadge, ZButton, ZField, ZInput, ZPanel, ZSelect } from 'zenit-ui';
import { Api } from '../core/api';
import { formatDateTime } from '../core/format';
import {
  DraftAICommentResponse,
  DraftAICommentTarget,
  DraftStatus,
  ReviewEvent,
} from '../core/models';
import { actionErrorMessage } from './action-error';

interface QuickPreset {
  label: string;
  text: string;
}

const QUICK_PRESETS: QuickPreset[] = [
  {
    label: 'Anderes Bild (Szene)',
    text: 'Anderes Bild: atmosphärische Gaming-Server-Szene bei Nacht statt Textkarte, ruhig und modern.',
  },
  {
    label: 'Social-Card klarer',
    text: 'Social-Card neu gestalten: größere Hauptaussage, weniger Text und klarer Kontrast.',
  },
  {
    label: 'Reel-Stil (mit Stimme)',
    text: 'Dynamischeres Reel mit klarer deutscher Stimme und schnellem Einstieg.',
  },
  {
    label: 'Text kürzer + neues Bild',
    text: 'Text deutlich kürzer und direkter formulieren, passend dazu ein neues Bild erstellen.',
  },
];

/**
 * Per-post AI comment panel allowing editors/admins to instruct the AI to
 * generate an alternative image, a new voiced Reel, a revised text, or both.
 */
@Component({
  selector: 'app-draft-ai-comment',
  imports: [ZAlert, ZBadge, ZButton, ZField, ZInput, ZPanel, ZSelect],
  template: `
    <z-panel title="KI-Kommentar für diesen Beitrag" headingLevel="2">
      <div class="dac-root">
        @if (!canEdit()) {
          <z-alert status="info">
            Mit deiner Rolle kannst du KI-Kommentare nur lesen. Zum Ändern von Bild oder Text sind
            Bearbeitungsrechte erforderlich.
          </z-alert>
        } @else {
          <p class="dac-lead">
            Schreib kurz, was die KI ändern soll – zum Beispiel ein anderes Motiv, ein neues Reel
            mit Stimme oder eine kürzere Fassung.
          </p>

          <div class="dac-chips" role="group" aria-label="Schnellvorschläge für KI-Kommentare">
            @for (preset of presets; track preset.label) {
              <button
                zBtn="ghost"
                size="sm"
                type="button"
                class="dac-chip"
                [disabled]="busy()"
                (click)="applyPreset(preset.text)"
              >
                {{ preset.label }}
              </button>
            }
          </div>

          <z-field
            label="Kommentar / Änderungswunsch für die KI"
            for="draft-ai-comment-input"
            [hint]="commentCountHint()"
          >
            <textarea
              zInput
              id="draft-ai-comment-input"
              rows="3"
              maxlength="2000"
              placeholder="z. B. Anderes Bild: dunkle Minecraft-Landschaft bei Nacht statt Textkarte, oder Fokus auf Backups legen …"
              [value]="comment()"
              [disabled]="busy()"
              (input)="onCommentInput($event)"
            ></textarea>
          </z-field>

          <div class="dac-options">
            <z-field label="Bild-/Video-Anbieter" for="draft-ai-comment-provider">
              <z-select>
                <select
                  id="draft-ai-comment-provider"
                  [value]="provider()"
                  [disabled]="busy()"
                  (change)="onProviderChange($event)"
                >
                  <option value="auto">Automatisch</option>
                  <option value="social-card">Social-Card (Design-Vorlage)</option>
                  <option value="gemini">Gemini</option>
                  <option value="openai">OpenAI</option>
                  <option value="openart">OpenArt</option>
                </select>
              </z-select>
            </z-field>

            <z-field label="Reel-Audio-Modus" for="draft-ai-comment-audio-mode">
              <z-select>
                <select
                  id="draft-ai-comment-audio-mode"
                  [value]="audioMode()"
                  [disabled]="busy()"
                  (change)="onAudioModeChange($event)"
                >
                  <option value="voiceover_bed">Voiceover + Musikbett (Ducking)</option>
                  <option value="voiceover">Nur Studio-Voiceover (-14 LUFS)</option>
                </select>
              </z-select>
            </z-field>
          </div>

          @if (needsResetApproval()) {
            <p class="dac-note">
              Hinweis: Bei „Text überarbeiten“ oder „Text & Bild neu“ wird eine bestehende Freigabe
              oder Planung zurückgesetzt.
            </p>
          }

          <div class="dac-actions" role="group" aria-label="KI-Aktion ausführen">
            <button
              zBtn="primary"
              type="button"
              [disabled]="!canSubmit()"
              [loading]="busyTarget() === 'image'"
              (click)="submit('image')"
            >
              Neues Bild erstellen
            </button>
            <button
              zBtn="secondary"
              type="button"
              [disabled]="!canSubmit()"
              [loading]="busyTarget() === 'video'"
              (click)="submit('video')"
            >
              Neues Reel mit Stimme
            </button>
            <button
              zBtn="secondary"
              type="button"
              [disabled]="!canSubmit()"
              [loading]="busyTarget() === 'text'"
              (click)="submit('text')"
            >
              Text überarbeiten
            </button>
            <button
              zBtn="secondary"
              type="button"
              [disabled]="!canSubmit()"
              [loading]="busyTarget() === 'both'"
              (click)="submit('both')"
            >
              Text &amp; Bild neu
            </button>
          </div>
        }

        @if (feedback(); as fb) {
          <z-alert [status]="fb.kind" role="status">
            <div class="dac-feedback">
              <span>{{ fb.message }}</span>
              @if (fb.promptPreview) {
                <span class="dac-prompt-preview">Prompt: {{ fb.promptPreview }}</span>
              }
            </div>
          </z-alert>
        }

        @if (aiHistory().length > 0) {
          <div class="dac-history" aria-labelledby="dac-history-heading">
            <h3 id="dac-history-heading" class="dac-history-title">Letzte KI-Kommentare</h3>
            <ul class="dac-history-list">
              @for (item of aiHistory(); track item.id) {
                <li class="dac-history-item">
                  <div class="dac-history-meta">
                    <z-badge status="info">{{ item.actor }}</z-badge>
                    <span class="dac-history-time z-mono">{{ formatDate(item.createdAt) }}</span>
                  </div>
                  <p class="dac-history-text">{{ item.comment }}</p>
                  @if (canEdit()) {
                    <button
                      zBtn="ghost"
                      size="sm"
                      type="button"
                      [attr.aria-label]="'Kommentar wiederverwenden: ' + item.comment"
                      (click)="reuseComment(item.comment)"
                    >
                      Wiederverwenden
                    </button>
                  }
                </li>
              }
            </ul>
          </div>
        }
      </div>
    </z-panel>
  `,
  styles: `
    .dac-root {
      display: grid;
      gap: var(--z-space-3, 0.75rem);
      min-width: 0;
    }

    .dac-lead {
      margin: 0;
      color: var(--z-text-muted);
      font-size: var(--z-text-sm, 0.875rem);
    }

    .dac-chips {
      display: flex;
      flex-wrap: wrap;
      gap: var(--z-space-2, 0.5rem);
    }

    .dac-chip {
      border: 1px solid var(--z-border);
      border-radius: var(--z-radius-full, 999px);
    }

    .dac-options {
      display: grid;
      grid-template-columns: repeat(auto-fit, minmax(min(100%, 14rem), 1fr));
      gap: var(--z-space-3, 0.75rem);
    }

    .dac-note {
      margin: 0;
      color: var(--z-warning, var(--z-text-muted));
      font-size: var(--z-text-xs, 0.8125rem);
    }

    .dac-actions {
      display: flex;
      flex-wrap: wrap;
      gap: var(--z-space-2, 0.5rem);
    }

    .dac-feedback {
      display: grid;
      gap: var(--z-space-1, 0.25rem);
    }

    .dac-prompt-preview {
      color: var(--z-text-muted);
      font-size: var(--z-text-xs, 0.8125rem);
      overflow-wrap: anywhere;
    }

    .dac-history {
      display: grid;
      gap: var(--z-space-2, 0.5rem);
      padding-top: var(--z-space-2, 0.5rem);
      border-top: 1px solid var(--z-border);
    }

    .dac-history-title {
      margin: 0;
      font-size: var(--z-text-sm, 0.875rem);
      font-weight: 600;
      color: var(--z-text);
    }

    .dac-history-list {
      display: grid;
      gap: var(--z-space-2, 0.5rem);
      margin: 0;
      padding: 0;
      list-style: none;
    }

    .dac-history-item {
      display: grid;
      gap: var(--z-space-1, 0.25rem);
      justify-items: start;
      padding: var(--z-space-2, 0.5rem) var(--z-space-3, 0.75rem);
      border: 1px solid var(--z-border);
      border-radius: var(--z-radius-md, 0.5rem);
      background: var(--z-surface-sunken, var(--z-surface));
      min-width: 0;
    }

    .dac-history-meta {
      display: flex;
      flex-wrap: wrap;
      align-items: center;
      gap: var(--z-space-2, 0.5rem);
    }

    .dac-history-time {
      color: var(--z-text-muted);
      font-size: var(--z-text-xs, 0.75rem);
    }

    .dac-history-text {
      margin: 0;
      color: var(--z-text);
      font-size: var(--z-text-sm, 0.875rem);
      overflow-wrap: anywhere;
    }

    @media (width <= 42rem) {
      .dac-actions button {
        width: 100%;
      }
    }
  `,
})
export class DraftAIComment {
  private readonly api = inject(Api);

  readonly draftId = input.required<string>();
  readonly draftVersion = input<number>(1);
  readonly draftStatus = input<DraftStatus>('DRAFT');
  readonly canEdit = input<boolean>(false);
  readonly events = input<ReviewEvent[]>([]);

  readonly commentApplied = output<DraftAICommentResponse>();

  protected readonly presets = QUICK_PRESETS;
  protected readonly comment = signal('');
  protected readonly provider = signal('auto');
  protected readonly audioMode = signal<'voiceover' | 'voiceover_bed'>('voiceover_bed');
  protected readonly busyTarget = signal<DraftAICommentTarget | null>(null);
  protected readonly busy = computed(() => this.busyTarget() !== null);
  protected readonly feedback = signal<{
    kind: 'success' | 'danger';
    message: string;
    promptPreview?: string;
  } | null>(null);

  protected readonly trimmedComment = computed(() => this.comment().trim());
  protected readonly canSubmit = computed(
    () =>
      this.canEdit() &&
      !this.busy() &&
      this.trimmedComment().length > 0 &&
      this.trimmedComment().length <= 2000,
  );
  protected readonly commentCountHint = computed(() => `${this.comment().length} / 2000 Zeichen`);
  protected readonly needsResetApproval = computed(() => {
    const st = this.draftStatus();
    return st === 'APPROVED' || st === 'SCHEDULED' || st === 'FAILED';
  });
  protected readonly aiHistory = computed(() =>
    this.events()
      .filter((e) => e.action === 'ai_comment')
      .slice(-5)
      .reverse(),
  );

  protected formatDate(iso: string): string {
    return formatDateTime(iso);
  }

  protected onCommentInput(ev: Event): void {
    const target = ev.target as HTMLTextAreaElement;
    this.comment.set(target.value);
  }

  protected onProviderChange(ev: Event): void {
    const target = ev.target as HTMLSelectElement;
    this.provider.set(target.value);
  }

  protected onAudioModeChange(ev: Event): void {
    const target = ev.target as HTMLSelectElement;
    const val = target.value === 'voiceover' ? 'voiceover' : 'voiceover_bed';
    this.audioMode.set(val);
  }

  protected applyPreset(text: string): void {
    this.comment.set(text);
    this.feedback.set(null);
  }

  protected reuseComment(raw: string): void {
    // Strip optional target prefix like "[Bild] " when loading back into the editor.
    const cleaned = raw.replace(/^\[[^\]]+\]\s*/, '').trim();
    this.comment.set(cleaned);
    this.feedback.set(null);
  }

  protected async submit(target: DraftAICommentTarget): Promise<void> {
    const text = this.trimmedComment();
    if (!text || this.busy() || !this.canEdit()) {
      return;
    }

    this.busyTarget.set(target);
    this.feedback.set(null);
    const wantsText = target === 'text' || target === 'both';
    const wantsVideo = target === 'video';
    const prov = this.provider();

    try {
      const res = await this.api.applyDraftAIComment(this.draftId(), {
        comment: text,
        target,
        provider: prov === 'auto' ? undefined : prov,
        audioMode: wantsVideo ? this.audioMode() : undefined,
        includeVoiceover: wantsVideo ? true : undefined,
        resetApproval: wantsText && this.needsResetApproval() ? true : undefined,
        version: wantsText ? this.draftVersion() : undefined,
      });
      const preview = res.promptUsed
        ? res.promptUsed.length > 180
          ? `${res.promptUsed.slice(0, 179)}…`
          : res.promptUsed
        : undefined;
      this.feedback.set({
        kind: 'success',
        message: this.successMessage(target, res),
        promptPreview: preview,
      });
      this.commentApplied.emit(res);
    } catch (err) {
      this.feedback.set({
        kind: 'danger',
        message: actionErrorMessage(err),
      });
    } finally {
      this.busyTarget.set(null);
    }
  }

  private successMessage(target: DraftAICommentTarget, res: DraftAICommentResponse): string {
    switch (target) {
      case 'image':
        return res.asset
          ? 'Neues Bild wird mit deinem KI-Kommentar erstellt und erscheint gleich im Media Studio.'
          : 'KI-Kommentar für neues Bild wurde gespeichert.';
      case 'video':
        return 'Neues Reel mit Stimme wird mit deinem KI-Kommentar erstellt.';
      case 'text':
        return 'Text-Überarbeitung wurde mit deinem KI-Kommentar gestartet.';
      case 'both':
        return 'Neues Bild und Text-Überarbeitung wurden mit deinem KI-Kommentar gestartet.';
    }
  }
}
