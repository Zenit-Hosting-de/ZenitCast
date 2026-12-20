import { Component, computed, inject, input, signal } from '@angular/core';
import { ZAlert, ZBadge, ZIcon } from 'zenit-ui';
import { Api } from '../core/api';
import { countCharacters, platformName } from '../core/format';
import { MediaAsset } from '../core/models';
import { WARNING_RATIO, normalizeHashtag } from '../core/post-text';

const MAX_VISIBLE_IMAGES = 4;

type PlatformAccent = 'neutral' | 'info' | 'warning' | 'accent';

interface PlatformMeta {
  label: string;
  handle: string;
  meta: string;
  initial: string;
  icon: string;
  accent: PlatformAccent;
}

const PLATFORM_META: Record<string, PlatformMeta> = {
  mastodon: {
    label: 'Mastodon',
    handle: '@zenitcast@social.example',
    meta: 'Öffentlich',
    initial: 'M',
    icon: 'public',
    accent: 'info',
  },
  bluesky: {
    label: 'Bluesky',
    handle: '@zenitcast.bsky.social',
    meta: 'AT Protocol',
    initial: 'B',
    icon: 'cloud',
    accent: 'info',
  },
  x: {
    label: 'X',
    handle: '@zenitcast',
    meta: 'Beitrag',
    initial: 'X',
    icon: 'alternate_email',
    accent: 'neutral',
  },
  linkedin: {
    label: 'LinkedIn',
    handle: 'ZenitCast',
    meta: 'Unternehmensseite',
    initial: 'in',
    icon: 'work',
    accent: 'info',
  },
  instagram: {
    label: 'Instagram',
    handle: 'zenitcast',
    meta: 'Feed-Beitrag',
    initial: 'IG',
    icon: 'photo_camera',
    accent: 'accent',
  },
  facebook: {
    label: 'Facebook',
    handle: 'ZenitCast',
    meta: 'Seite · Öffentlich',
    initial: 'f',
    icon: 'thumb_up',
    accent: 'info',
  },
  reddit: {
    label: 'Reddit',
    handle: 'r/zenitcast',
    meta: 'u/zenitcast',
    initial: 'r/',
    icon: 'forum',
    accent: 'warning',
  },
  meta: {
    label: 'Meta',
    handle: 'ZenitCast',
    meta: 'Instagram / Facebook',
    initial: 'M',
    icon: 'hub',
    accent: 'info',
  },
};

function safeHttpUrl(raw: string | undefined): { href: string; host: string; display: string } | null {
  const value = (raw ?? '').trim();
  if (!value) {
    return null;
  }
  try {
    const parsed = new URL(value);
    if (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') {
      return null;
    }
    return {
      href: parsed.toString(),
      host: parsed.hostname,
      display: parsed.toString(),
    };
  } catch {
    return null;
  }
}

function uniqueHashtags(tags: readonly string[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of tags) {
    const tag = normalizeHashtag(raw);
    const key = tag.toLowerCase();
    if (!tag || seen.has(key)) {
      continue;
    }
    seen.add(key);
    out.push(tag);
  }
  return out;
}

function hasAlt(asset: MediaAsset): boolean {
  return (asset.altText ?? '').trim().length > 0;
}

/**
 * Accessible universal live preview card for non-Discord social platforms.
 * Renders platform-appropriate header metadata, body text, hashtags, safe
 * http(s) link preview, Unicode character counter, media gallery with broken
 * image fallbacks and unselected-media warning using semantic zenit-ui tokens.
 */
@Component({
  selector: 'app-platform-preview',
  imports: [ZAlert, ZBadge, ZIcon],
  styles: [
    `
:host{display:block;min-inline-size:0}
.pp-root,.pp-shell,.pp-body,.pp-media,.pp-alerts,.pp-link-meta,.pp-broken-image,.pp-avatar{display:grid;min-inline-size:0}
.pp-root{gap:var(--space-3)}
.pp-shell{border:0.0625rem solid var(--border);border-radius:var(--radius-md);background:var(--surface-raised);overflow:hidden}
.pp-header{display:flex;flex-wrap:wrap;align-items:center;justify-content:space-between;gap:var(--space-2);padding:var(--space-2) var(--space-3);background:var(--surface);border-block-end:0.0625rem solid var(--border)}
.pp-header[data-accent='info']{border-inline-start:0.25rem solid var(--info)}
.pp-header[data-accent='warning']{border-inline-start:0.25rem solid var(--warning)}
.pp-header[data-accent='accent']{border-inline-start:0.25rem solid var(--accent)}
.pp-header[data-accent='neutral']{border-inline-start:0.25rem solid var(--border-control)}
.pp-platform,.pp-title,.pp-avatar{font-family:var(--font-display)}
.pp-platform,.pp-handle,.pp-link-host,.pp-overflow{font-weight:600}
.pp-char-counter,.pp-overflow{font-variant-numeric:tabular-nums}
.pp-card{display:grid;gap:var(--space-3);padding:var(--space-4)}
.pp-author-row{display:flex;align-items:center;gap:var(--space-3);min-inline-size:0}
.pp-avatar{place-items:center;flex-shrink:0;inline-size:2.5rem;block-size:2.5rem;border:0.0625rem solid var(--border);background:var(--surface);color:var(--text);font-size:0.875rem}
.pp-avatar,.pp-tag{border-radius:var(--radius-full)}
.pp-author-meta{min-inline-size:0}
.pp-handle,.pp-title,.pp-text,.pp-tag,.pp-link-host,.pp-link-url{overflow-wrap:anywhere}
.pp-sub,.pp-broken-image,.pp-link-url{color:var(--text-muted)}
.pp-sub,.pp-tag,.pp-broken-image,.pp-overflow{font-size:0.8125rem}
.pp-body,.pp-media,.pp-gallery,.pp-alerts{gap:var(--space-2)}
.pp-title,.pp-text,.pp-empty,.pp-tags{margin:0}
.pp-title{font-size:1rem;line-height:1.35}
.pp-text{white-space:pre-wrap;line-height:1.45}
.pp-empty{color:var(--text-subtle);font-style:italic}
.pp-tags{display:flex;flex-wrap:wrap;gap:var(--space-1);padding:0;list-style:none}
.pp-tag,.pp-overflow{display:inline-flex;align-items:center;padding:0.0625rem var(--space-2);border:0.0625rem solid var(--border);background:var(--surface)}
.pp-tag,.pp-link-host{color:var(--info)}
.pp-link-card{display:flex;align-items:flex-start;gap:var(--space-2);padding:var(--space-2) var(--space-3);border:0.0625rem solid var(--border);border-radius:var(--radius-sm);background:var(--surface);color:var(--text);text-decoration:none;min-inline-size:0}
.pp-link-card:hover{background:var(--surface-hover)}
.pp-link-card:focus-visible{outline:0.125rem solid var(--focus);outline-offset:0.125rem}
.pp-link-host{font-size:0.875rem}
.pp-link-url{font-size:0.75rem}
.pp-link-invalid{flex-wrap:wrap;align-items:center}
.pp-gallery{display:grid;grid-template-columns:minmax(0,1fr)}
.pp-gallery--multi{grid-template-columns:repeat(2,minmax(0,1fr))}
.pp-frame{border:0.0625rem solid var(--border);border-radius:var(--radius-sm);background:var(--surface);overflow:hidden}
.pp-img{display:block;inline-size:100%;max-block-size:14rem;object-fit:cover}
.pp-broken-image{place-items:center;gap:var(--space-1);min-block-size:7rem;padding:var(--space-3);border:0.0625rem dashed var(--border);text-align:center}
.pp-overflow{border-radius:var(--radius-sm);color:var(--text)}
.pp-alerts{padding:var(--space-3) var(--space-4);background:var(--surface);border-block-start:0.0625rem solid var(--border)}
`,
  ],
  template: `
    <div class="pp-root" data-testid="platform-preview">
      <div class="pp-shell" role="region" [attr.aria-label]="meta().label + '-Vorschau'">
        <div class="pp-header" [attr.data-accent]="meta().accent" data-testid="platform-header">
          <div class="z-cluster">
            <z-icon [name]="meta().icon" size="sm" aria-hidden="true" />
            <span class="pp-platform">{{ meta().label }}</span>
            <span class="pp-sub">{{ meta().meta }}</span>
          </div>
          @if (hasLimit()) {
            <z-badge
              class="pp-char-counter"
              [status]="charCounterStatus()"
              [dot]="charCounterStatus() !== 'neutral'"
              [attr.aria-label]="charCounterAriaLabel()"
              data-testid="platform-char-counter"
            >
              {{ charCounterText() }}
            </z-badge>
          }
        </div>

        <article class="pp-card" [attr.aria-label]="meta().label + '-Beitragsvorschau'">
          <div class="pp-author-row">
            <div class="pp-avatar" aria-hidden="true">{{ meta().initial }}</div>
            <div class="pp-author-meta">
              <div class="pp-handle" data-testid="platform-handle">{{ meta().handle }}</div>
              <div class="pp-sub">{{ meta().label }} · Entwurf</div>
            </div>
          </div>

          <div class="pp-body">
            @if (isReddit() && redditTitle()) {
              <h3 class="pp-title" data-testid="platform-reddit-title">{{ redditTitle() }}</h3>
              @if (redditBody()) {
                <p class="pp-text" data-testid="platform-text">{{ redditBody() }}</p>
              }
            } @else if (trimmedText()) {
              <p class="pp-text" data-testid="platform-text">{{ trimmedText() }}</p>
            } @else {
              <p class="pp-empty">Noch kein Beitragstext vorhanden.</p>
            }

            @if (normalizedHashtags().length > 0) {
              <ul class="pp-tags" aria-label="Hashtags" data-testid="platform-hashtags">
                @for (tag of normalizedHashtags(); track tag) {
                  <li class="pp-tag">{{ tag }}</li>
                }
              </ul>
            }

            @if (trimmedLink()) {
              @if (safeLink(); as link) {
                <a
                  class="pp-link-card"
                  [href]="link.href"
                  target="_blank"
                  rel="noopener noreferrer"
                  data-testid="platform-link-card"
                >
                  <z-icon name="link" size="sm" aria-hidden="true" />
                  <span class="pp-link-meta">
                    <span class="pp-link-host">{{ link.host }}</span>
                    <span class="pp-link-url">{{ link.display }}</span>
                  </span>
                  <span class="z-visually-hidden"> (öffnet in neuem Tab)</span>
                </a>
              } @else {
                <div
                  class="pp-link-card pp-link-invalid"
                  data-testid="platform-link-invalid"
                >
                  <z-icon name="link_off" size="sm" aria-hidden="true" />
                  <span class="pp-link-url">{{ trimmedLink() }}</span>
                  <z-badge status="warning" dot>Ungültiger Link</z-badge>
                </div>
              }
            }
          </div>

          @if (readyMedia().length > 0) {
            <div class="pp-media" data-testid="platform-media-gallery">
              @if (visibleImages().length > 0) {
                <div
                  class="pp-gallery"
                  [class.pp-gallery--multi]="visibleImages().length > 1"
                >
                  @for (img of visibleImages(); track img.id) {
                    <div class="pp-frame">
                      @if (isImageFailed(img.id)) {
                        <div
                          class="pp-broken-image"
                          role="img"
                          aria-label="Bilddatei nicht mehr verfügbar"
                          data-testid="platform-broken-image"
                        >
                          <z-icon name="broken_image" aria-hidden="true" />
                          <span>Bilddatei nicht mehr verfügbar</span>
                        </div>
                      } @else {
                        <img
                          class="pp-img"
                          [src]="mediaUrl(img.id)"
                          [alt]="imageAlt(img)"
                          (error)="markImageFailed(img.id)"
                        />
                      }
                    </div>
                  }
                </div>
              }

              <div class="z-cluster">
                @if (overflowCount() > 0) {
                  <span
                    class="pp-overflow"
                    [attr.aria-label]="'Weitere ' + overflowCount() + ' Bilder'"
                    data-testid="platform-media-overflow"
                  >
                    +{{ overflowCount() }}
                  </span>
                }
                @if (visualMediaCount() > 0) {
                  @if (missingAltCount() === 0) {
                    <z-badge status="success" dot data-testid="platform-alt-badge">
                      Alt-Text vorhanden
                    </z-badge>
                  } @else if (visualMediaCount() === 1) {
                    <z-badge status="warning" dot data-testid="platform-alt-badge">
                      Alt-Text fehlt
                    </z-badge>
                  } @else {
                    <z-badge status="warning" dot data-testid="platform-alt-badge">
                      Alt-Text fehlt ({{ missingAltCount() }})
                    </z-badge>
                  }
                }
                @if (nonImageLabel(); as label) {
                  <z-badge status="neutral" data-testid="platform-non-image-badge">
                    {{ label }}
                  </z-badge>
                }
              </div>
            </div>
          }
        </article>

        @if (showAlerts()) {
          <div class="pp-alerts">
            @if (isOverLimit()) {
              <z-alert
                status="danger"
                title="Zeichenlimit überschritten"
                icon="error"
                data-testid="platform-char-limit-warning"
              >
                Der Beitrag hat {{ charCount() }} Zeichen und überschreitet das Limit von
                {{ maxChars() }} Zeichen für {{ meta().label }}.
              </z-alert>
            }
            @if (hasUnselectedReadyMedia()) {
              <z-alert
                status="warning"
                title="Medien noch nicht ausgewählt"
                icon="warning"
                data-testid="platform-unselected-media-warning"
              >
                Es sind fertige Medien im Medien-Studio vorhanden, aber noch keines ist für die
                Veröffentlichung ausgewählt. Wähle mindestens ein Medium aus, damit es mitgesendet
                wird.
              </z-alert>
            }
          </div>
        }
      </div>
    </div>
  `,
})
export class PlatformPreviewComponent {
  private readonly api = inject(Api);

  readonly platform = input.required<string>();
  readonly text = input<string>('');
  readonly hashtags = input<string[]>([]);
  readonly linkUrl = input<string>('');
  readonly maxChars = input<number>(0);
  readonly media = input<MediaAsset[]>([]);
  readonly hasUnselectedReadyMedia = input<boolean>(false);

  private readonly failedImageIds = signal<ReadonlySet<string>>(new Set());

  private readonly normalizedPlatform = computed(() => this.platform().trim().toLowerCase());

  protected readonly meta = computed<PlatformMeta>(() => {
    const key = this.normalizedPlatform();
    const known = PLATFORM_META[key];
    if (known) {
      return known;
    }
    const label = platformName(key) || 'Plattform';
    return {
      label,
      handle: '@zenitcast',
      meta: 'Vorschau',
      initial: Array.from(label)[0]?.toUpperCase() || 'Z',
      icon: 'share',
      accent: 'neutral',
    };
  });

  protected readonly isReddit = computed(() => this.normalizedPlatform() === 'reddit');
  protected readonly trimmedText = computed(() => this.text().trim());

  private readonly redditParts = computed(() => {
    const raw = this.text().replace(/\r\n/g, '\n').trim();
    if (!raw) {
      return { title: '', body: '' };
    }
    const lines = raw.split('\n');
    return {
      title: lines[0].trim(),
      body: lines.slice(1).join('\n').trim(),
    };
  });

  protected readonly redditTitle = computed(() => this.redditParts().title);
  protected readonly redditBody = computed(() => this.redditParts().body);

  protected readonly normalizedHashtags = computed(() => uniqueHashtags(this.hashtags()));
  protected readonly trimmedLink = computed(() => this.linkUrl().trim());
  protected readonly safeLink = computed(() => safeHttpUrl(this.trimmedLink()));

  protected readonly hasLimit = computed(() => this.maxChars() > 0);

  private readonly countableText = computed(() => {
    const body = this.trimmedText();
    const bodyLower = body.toLowerCase();
    const missingTags = this.normalizedHashtags().filter(
      (tag) => !bodyLower.includes(tag.toLowerCase()),
    );
    return [body, missingTags.join(' ')].filter(Boolean).join('\n\n');
  });

  protected readonly charCount = computed(() => countCharacters(this.countableText()));

  protected readonly isOverLimit = computed(
    () => this.hasLimit() && this.charCount() > this.maxChars(),
  );

  protected readonly charCounterStatus = computed<'neutral' | 'warning' | 'danger'>(() => {
    const limit = this.maxChars();
    if (limit <= 0) {
      return 'neutral';
    }
    const count = this.charCount();
    if (count > limit) {
      return 'danger';
    }
    if (count >= limit * WARNING_RATIO) {
      return 'warning';
    }
    return 'neutral';
  });

  protected readonly charCounterText = computed(() => {
    const count = this.charCount();
    const limit = this.maxChars();
    if (count > limit) {
      return `${count} / ${limit} (Limit überschritten)`;
    }
    if (count >= limit * WARNING_RATIO) {
      return `${count} / ${limit} (Fast am Limit)`;
    }
    return `${count} / ${limit}`;
  });

  protected readonly charCounterAriaLabel = computed(() => {
    const count = this.charCount();
    const limit = this.maxChars();
    const label = this.meta().label;
    if (count > limit) {
      return `${label}: ${count} von ${limit} Zeichen, Limit um ${count - limit} Zeichen überschritten`;
    }
    if (count >= limit * WARNING_RATIO) {
      return `${label}: ${count} von ${limit} Zeichen, fast am Limit`;
    }
    return `${label}: ${count} von ${limit} Zeichen`;
  });

  protected readonly readyMedia = computed(() =>
    this.media().filter((m) => m.status === 'ready' && m.selected),
  );

  private readonly readyImages = computed(() =>
    this.readyMedia().filter((m) => m.kind === 'image'),
  );

  protected readonly visibleImages = computed(() =>
    this.readyImages().slice(0, MAX_VISIBLE_IMAGES),
  );

  protected readonly overflowCount = computed(() =>
    Math.max(0, this.readyImages().length - MAX_VISIBLE_IMAGES),
  );

  protected readonly visualMediaCount = computed(
    () => this.readyMedia().filter((m) => m.kind === 'image' || m.kind === 'video').length,
  );

  protected readonly missingAltCount = computed(
    () =>
      this.readyMedia().filter((m) => (m.kind === 'image' || m.kind === 'video') && !hasAlt(m))
        .length,
  );

  protected readonly nonImageLabel = computed<string | null>(() => {
    const videos = this.readyMedia().filter((m) => m.kind === 'video').length;
    const audios = this.readyMedia().filter((m) => m.kind === 'audio').length;
    const parts: string[] = [];
    if (videos > 0) {
      parts.push(videos === 1 ? '1 Video' : `${videos} Videos`);
    }
    if (audios > 0) {
      parts.push(`${audios} Audio`);
    }
    return parts.length > 0 ? parts.join(' · ') : null;
  });

  protected readonly showAlerts = computed(
    () => this.isOverLimit() || this.hasUnselectedReadyMedia(),
  );

  protected mediaUrl(id: string): string {
    return this.api.mediaUrl(id);
  }

  protected isImageFailed(id: string): boolean {
    return this.failedImageIds().has(id);
  }

  protected markImageFailed(id: string): void {
    this.failedImageIds.update((prev) => {
      if (prev.has(id)) {
        return prev;
      }
      const next = new Set(prev);
      next.add(id);
      return next;
    });
  }

  protected imageAlt(asset: MediaAsset): string {
    return (asset.altText ?? '').trim() || 'Vorschaubild ohne Alt-Text';
  }
}
