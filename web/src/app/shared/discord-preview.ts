import { Component, computed, inject, input, linkedSignal, model, output, signal } from '@angular/core';
import { ZAlert, ZBadge, ZButton, ZField, ZIcon, ZInput, ZSelect, ZToggle } from 'zenit-ui';
import { Api } from '../core/api';
import { CommunityVoucher, DiscordChannelType, DiscordForumTag, MediaAsset } from '../core/models';

const MAX_PLAIN_CONTENT = 2000;
const MAX_EMBED_TITLE = 256;
const MAX_EMBED_DESCRIPTION = 4096;
const MAX_CTA_LABEL = 80;
const MAX_THREAD_TITLE = 100;
const MAX_VOUCHER_SLUG = 64;
const MAX_AUTO_REACTIONS = 10;
const MAX_EMBED_EXTRA_SLOTS = 3;
const NEAR_LIMIT_RATIO = 0.9;

let nextPreviewUid = 0;

function safeHttpUrl(raw: string | undefined): string | null {
  const value = (raw ?? '').trim();
  if (!value) {
    return null;
  }
  try {
    const parsed = new URL(value);
    return parsed.protocol === 'https:' || parsed.protocol === 'http:' ? parsed.toString() : null;
  } catch {
    return null;
  }
}

function hasControlChars(value: string): boolean {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    if (code <= 0x1f || code === 0x7f) {
      return true;
    }
  }
  return false;
}

function safeAvatarUrl(raw: string | undefined): string | null {
  const value = (raw ?? '').trim();
  if (!value || value.includes('\\') || hasControlChars(value)) {
    return null;
  }
  if (value.startsWith('/') && !value.startsWith('//')) {
    return value;
  }
  return safeHttpUrl(value);
}

function sliceChars(text: string, max: number): string {
  const chars = Array.from(text);
  return chars.length <= max ? text : chars.slice(0, Math.max(0, max)).join('');
}

function truncate(text: string, max: number): string {
  const chars = Array.from(text);
  if (chars.length <= max) {
    return text;
  }
  return `${chars.slice(0, Math.max(0, max - 1)).join('')}…`;
}

function formatHashtags(tags: readonly string[]): string {
  return tags
    .map((t) => t.trim().replace(/^#/, ''))
    .filter(Boolean)
    .map((t) => `#${t}`)
    .join(' ');
}

function charLength(text: string): number {
  return Array.from(text).length;
}

function formatMediaCount(count: number): string {
  return count === 1 ? '1 Medium' : `${count} Medien`;
}

function formatExtraMediaCount(count: number): string {
  return count === 1 ? '+1 weiteres Medium' : `+${count} weitere Medien`;
}

function normalizeReactions(list: readonly string[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of list) {
    const emoji = raw.trim();
    if (!emoji || seen.has(emoji)) {
      continue;
    }
    seen.add(emoji);
    out.push(emoji);
    if (out.length >= MAX_AUTO_REACTIONS) {
      break;
    }
  }
  return out;
}

function parseReactions(raw: string): string[] {
  return normalizeReactions(raw.split(/[\s,;]+/));
}

function reactionsKey(list: readonly string[]): string {
  return normalizeReactions(list).join('\u0000');
}

/**
 * Realistic, accessible Discord Live Preview & per-post rich options panel.
 * Renders either a Rich Embed card or a plain Discord message using semantic
 * zenit-ui design tokens only.
 */
@Component({
  selector: 'app-discord-preview',
  imports: [ZAlert, ZBadge, ZButton, ZField, ZIcon, ZInput, ZSelect, ZToggle],
  styles: [
    `
      :host {
        display: block;
      }
      :host,
      .dp-root,
      .dp-shell,
      .dp-channel,
      .dp-message,
      .dp-body,
      .dp-thread-preview,
      .dp-embed,
      .dp-media-block,
      .dp-plain,
      .dp-options,
      .dp-tags-fieldset {
        min-width: 0;
      }
      .dp-root,
      .dp-shell,
      .dp-message,
      .dp-body,
      .dp-embed,
      .dp-media-block,
      .dp-media-grid,
      .dp-plain,
      .dp-hints,
      .dp-options,
      .dp-tags-fieldset,
      .dp-broken-image,
      .dp-broken-thumb,
      .dp-avatar,
      .dp-media-overflow {
        display: grid;
      }
      .dp-root {
        gap: var(--space-4);
      }
      .dp-shell,
      .dp-options {
        border: 0.0625rem solid var(--border);
        border-radius: var(--radius-md);
      }
      .dp-shell,
      .dp-media-frame,
      .dp-media-thumb-frame,
      .dp-media-overflow,
      .dp-broken-thumb,
      .dp-tag-chip {
        background: var(--surface-raised);
      }
      .dp-shell,
      .dp-media-frame,
      .dp-media-thumb-frame {
        overflow: hidden;
      }
      .dp-header,
      .dp-hints,
      .dp-thread-preview,
      .dp-embed,
      .dp-options {
        background: var(--surface);
      }
      .dp-header {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        justify-content: space-between;
        padding: var(--space-2) var(--space-3);
        border-block-end: 0.0625rem solid var(--border);
      }
      .dp-header,
      .dp-body,
      .dp-embed,
      .dp-media-block,
      .dp-media-grid,
      .dp-plain,
      .dp-hints,
      .dp-tags-fieldset,
      .dp-broken-image {
        gap: var(--space-2);
      }
      .dp-channel-prefix,
      .dp-channel-name,
      .dp-author,
      .dp-thread-title,
      .dp-embed-title,
      .dp-bot-pill,
      .dp-avatar,
      .dp-media-overflow,
      .dp-options-heading {
        font-weight: 600;
      }
      .dp-channel-prefix,
      .dp-broken-image,
      .dp-broken-thumb,
      .dp-tags-legend {
        color: var(--text-muted);
      }
      .dp-channel-name,
      .dp-author,
      .dp-thread-title,
      .dp-embed-title,
      .dp-text,
      .dp-link-row {
        overflow-wrap: anywhere;
      }
      .dp-char-counter,
      .dp-media-overflow {
        font-variant-numeric: tabular-nums;
      }
      .dp-message {
        grid-template-columns: 2.5rem minmax(0, 1fr);
        gap: var(--space-3);
        align-items: start;
      }
      .dp-message,
      .dp-broken-image,
      .dp-options {
        padding: var(--space-4);
      }
      .dp-avatar,
      .dp-media-overflow,
      .dp-broken-image,
      .dp-broken-thumb {
        place-items: center;
      }
      .dp-avatar {
        inline-size: 2.5rem;
        block-size: 2.5rem;
        font-size: 1rem;
      }
      .dp-avatar,
      .dp-tag-chip {
        border-radius: var(--radius-full);
      }
      .dp-avatar,
      .dp-media-img,
      .dp-media-thumb-img {
        object-fit: cover;
      }
      .dp-avatar,
      .dp-bot-pill {
        background: var(--accent);
        color: var(--on-accent);
      }
      .dp-avatar,
      .dp-media-thumb-frame,
      .dp-media-overflow {
        flex-shrink: 0;
      }
      .dp-avatar,
      .dp-embed-title,
      .dp-options-heading {
        font-family: var(--font-display);
      }
      .dp-timestamp,
      .dp-embed-footer {
        color: var(--text-subtle);
        font-size: 0.75rem;
      }
      .dp-bot-pill {
        display: inline-flex;
        padding: 0.0625rem var(--space-1);
        font-size: 0.6875rem;
        letter-spacing: 0.03em;
      }
      .dp-bot-pill,
      .dp-tag-chip {
        align-items: center;
      }
      .dp-bot-pill,
      .dp-thread-preview,
      .dp-embed,
      .dp-media-frame,
      .dp-media-thumb-frame,
      .dp-media-overflow,
      .dp-broken-image {
        border-radius: var(--radius-sm);
      }
      .dp-thread-preview,
      .dp-embed,
      .dp-media-frame,
      .dp-media-thumb-frame,
      .dp-media-overflow {
        border: 0.0625rem solid var(--border);
      }
      .dp-thread-preview {
        padding: var(--space-2) var(--space-3);
      }
      .dp-thread-tags {
        display: flex;
        flex-wrap: wrap;
      }
      .dp-thread-tags,
      .dp-link-row,
      .dp-tag-chip {
        gap: var(--space-1);
      }
      .dp-embed {
        padding: var(--space-3) var(--space-4);
        border-inline-start: 0.25rem solid var(--accent);
        max-width: 32rem;
      }
      .dp-embed-title,
      .dp-text,
      .dp-options-heading,
      .dp-tags-fieldset,
      .dp-empty {
        margin: 0;
      }
      .dp-embed-title {
        font-size: 1rem;
        line-height: 1.35;
      }
      .dp-embed-link-title,
      .dp-link-row,
      .dp-link-row a {
        color: var(--info);
      }
      .dp-embed-link-title,
      .dp-link-row a {
        text-decoration: underline;
        text-underline-offset: 0.15em;
      }
      .dp-text {
        white-space: pre-wrap;
        line-height: 1.45;
      }
      .dp-link-row {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
      }
      .dp-link-row,
      .dp-media-overflow,
      .dp-broken-image-text,
      .dp-tags-legend,
      .dp-tag-chip {
        font-size: 0.875rem;
      }
      .dp-media-frame {
        position: relative;
        max-width: 24rem;
      }
      .dp-media-img,
      .dp-media-thumb-img {
        display: block;
        inline-size: 100%;
      }
      .dp-media-img {
        max-block-size: 15rem;
      }
      .dp-media-grid {
        grid-template-columns: repeat(auto-fit, minmax(min(100%, 10rem), 1fr));
      }
      .dp-media-thumb-frame,
      .dp-media-overflow {
        inline-size: 4rem;
        block-size: 4rem;
      }
      .dp-media-thumb-img,
      .dp-broken-thumb {
        block-size: 100%;
      }
      .dp-broken-image,
      .dp-broken-thumb {
        inline-size: 100%;
        border: 0.0625rem dashed var(--border);
      }
      .dp-broken-image {
        text-align: center;
        min-block-size: 8rem;
      }
      .dp-embed-footer {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: var(--space-2);
        padding-block-start: var(--space-1);
      }
      .dp-hints {
        padding: var(--space-3) var(--space-4);
        border-block-start: 0.0625rem solid var(--border);
      }
      .dp-options,
      .dp-toggle-row {
        gap: var(--space-3);
      }
      .dp-options-heading {
        font-size: 0.9375rem;
      }
      .dp-toggle-row {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
      }
      .dp-tags-fieldset {
        padding: 0;
        border: 0;
      }
      .dp-tags-legend {
        padding: 0;
      }
      .dp-tag-chip {
        display: inline-flex;
        min-block-size: var(--control-sm);
        padding: 0 var(--space-3);
        border: 0.0625rem solid var(--border-control);
        color: var(--text);
        cursor: pointer;
      }
      .dp-tag-chip:hover {
        background: var(--surface-hover);
      }
      .dp-tag-chip[aria-pressed='true'] {
        border-color: var(--accent);
        background: var(--accent-subtle);
      }
      .dp-tag-chip:focus-visible {
        outline: 0.125rem solid var(--focus);
        outline-offset: 0.125rem;
      }
      .dp-empty {
        color: var(--text-subtle);
        font-style: italic;
      }
      .dp-action-row {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: var(--space-2);
      }
      .dp-reactions {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: var(--space-1);
        list-style: none;
        margin: 0;
        padding: 0;
      }
      .dp-reaction-pill {
        display: inline-flex;
        align-items: center;
        gap: var(--space-1);
        padding: 0.125rem var(--space-2);
        border: 0.0625rem solid var(--border);
        border-radius: var(--radius-full);
        background: var(--surface);
        color: var(--text);
        font-size: 0.8125rem;
        font-variant-numeric: tabular-nums;
      }
      .dp-community-options {
        display: grid;
        gap: var(--space-3);
        border-block-start: 0.0625rem solid var(--border);
        padding-block-start: var(--space-3);
      }
      .dp-community-toggles {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: var(--space-4);
      }
      @media (prefers-reduced-motion: no-preference) {
        .dp-tag-chip {
          transition:
            background-color 0.15s ease,
            border-color 0.15s ease;
        }
      }
    `,
  ],
  template: `
    <div class="dp-root" data-testid="discord-preview">
      <div class="dp-shell" role="region" aria-label="Discord-Vorschau">
        <div class="dp-header">
          <div class="z-cluster dp-channel">
            <span class="dp-channel-prefix" aria-hidden="true">{{ channelPrefix() }}</span>
            <span class="dp-channel-name">{{ displayChannelName() }}</span>
            @if (guildName()) {
              <span class="z-subtle">· {{ guildName() }}</span>
            }
          </div>
          <div class="z-cluster">
            @if (channelType() === 'announcement') {
              <z-badge status="info">Announcement</z-badge>
              @if (autoCrosspost()) {
                <z-badge status="success" dot data-testid="discord-crosspost-badge">
                  Crosspost aktiv
                </z-badge>
              }
            } @else if (channelType() === 'forum') {
              <z-badge status="info">Forum</z-badge>
              <z-badge status="neutral" data-testid="discord-forum-thread-badge">Thread</z-badge>
            }
            @if (autoThread() && channelType() !== 'forum') {
              <z-badge status="info" dot data-testid="discord-autothread-badge">
                Auto-Thread
              </z-badge>
            }
            @if (isBotAccount()) {
              <z-badge status="neutral">BOT</z-badge>
            }
            <z-badge
              class="dp-char-counter"
              [status]="charCounterStatus()"
              [dot]="charCounterStatus() !== 'neutral'"
              [attr.aria-label]="charCounterAriaLabel()"
              data-testid="discord-char-counter"
            >
              {{ charCounterText() }}
            </z-badge>
          </div>
        </div>

        <article class="dp-message" [attr.aria-label]="'Nachricht von ' + displayBotName()">
          @if (safeBotAvatar(); as avatar) {
            @if (!isAvatarFailed(avatar)) {
              <img
                class="dp-avatar"
                [src]="avatar"
                alt=""
                (error)="markAvatarFailed(avatar)"
              />
            } @else {
              <div class="dp-avatar" aria-hidden="true">{{ botInitial() }}</div>
            }
          } @else {
            <div class="dp-avatar" aria-hidden="true">{{ botInitial() }}</div>
          }

          <div class="dp-body">
            <div class="z-cluster">
              <span class="dp-author">{{ displayBotName() }}</span>
              @if (isBotAccount()) {
                <span class="dp-bot-pill" aria-label="Bot-Konto">BOT</span>
              }
              <span class="dp-timestamp">Heute</span>
            </div>

            @if (channelType() === 'forum') {
              <div class="z-cluster dp-thread-preview" data-testid="discord-thread-preview">
                <span aria-hidden="true">💬</span>
                @if (trimmedThreadTitle()) {
                  <span class="dp-thread-title">{{ trimmedThreadTitle() }}</span>
                } @else {
                  <span class="dp-empty">Thread-Titel fehlt</span>
                  <z-badge status="neutral" data-testid="discord-auto-title-hint">
                    Auto-Titel aus Beitragstext
                  </z-badge>
                }
                @if (selectedTags().length > 0) {
                  <div class="dp-thread-tags" aria-label="Gewählte Forum-Tags">
                    @for (tag of selectedTags(); track tag.id) {
                      <z-badge status="neutral">
                        @if (tag.emoji) {
                          {{ tag.emoji }}
                        }
                        {{ tag.name }}
                      </z-badge>
                    }
                  </div>
                }
              </div>
            }

            @if (useEmbed()) {
              <div class="dp-embed" data-testid="discord-embed">
                @if (embedTitle()) {
                  <h3 class="dp-embed-title">
                    @if (safeLink(); as href) {
                      <a
                        class="dp-embed-link-title"
                        [href]="href"
                        target="_blank"
                        rel="noopener noreferrer"
                      >
                        {{ embedTitle() }}
                        <span class="z-visually-hidden"> (öffnet in neuem Tab)</span>
                      </a>
                    } @else {
                      {{ embedTitle() }}
                    }
                  </h3>
                }

                @if (embedDescription()) {
                  <p class="dp-text">{{ embedDescription() }}</p>
                } @else if (!embedTitle()) {
                  <p class="dp-empty">Noch kein Nachrichtentext vorhanden.</p>
                }

                @if (trimmedLink()) {
                  <div class="dp-link-row">
                    <span aria-hidden="true">🔗</span>
                    @if (safeLink(); as href) {
                      <a [href]="href" target="_blank" rel="noopener noreferrer">
                        {{ trimmedLink() }}
                        <span class="z-visually-hidden"> (öffnet in neuem Tab)</span>
                      </a>
                    } @else {
                      <span>{{ trimmedLink() }}</span>
                    }
                  </div>
                }

                @if (firstImage(); as img) {
                  <div class="dp-media-block">
                    <div class="dp-media-frame">
                      @if (isImageFailed(img.id)) {
                        <div
                          class="dp-broken-image"
                          role="img"
                          aria-label="Bilddatei nicht mehr verfügbar"
                          data-testid="discord-broken-image"
                        >
                          <z-icon name="broken_image" aria-hidden="true" />
                          <span class="dp-broken-image-text">Bilddatei nicht mehr verfügbar</span>
                        </div>
                      } @else {
                        <img
                          class="dp-media-img"
                          [src]="mediaUrl(img.id)"
                          [alt]="imageAlt(img)"
                          (error)="markImageFailed(img.id)"
                        />
                      }
                    </div>
                    @if (extraPreviewImages().length > 0 || hiddenImageCount() > 0) {
                      <div
                        class="z-cluster"
                        aria-label="Weitere Bildvorschauen"
                        data-testid="discord-media-thumbs"
                      >
                        @for (thumb of extraPreviewImages(); track thumb.id) {
                          <div class="dp-media-thumb-frame">
                            @if (isImageFailed(thumb.id)) {
                              <span
                                class="dp-broken-thumb"
                                role="img"
                                aria-label="Bilddatei nicht mehr verfügbar"
                                title="Bilddatei nicht mehr verfügbar"
                                data-testid="discord-broken-thumb"
                              >
                                <z-icon name="broken_image" size="sm" aria-hidden="true" />
                              </span>
                            } @else {
                              <img
                                class="dp-media-thumb-img"
                                [src]="mediaUrl(thumb.id)"
                                [alt]="imageAlt(thumb)"
                                (error)="markImageFailed(thumb.id)"
                              />
                            }
                          </div>
                        }
                        @if (hiddenImageCount() > 0) {
                          <div
                            class="dp-media-overflow"
                            [attr.aria-label]="'Weitere ' + hiddenImageCount() + ' Bilder'"
                            data-testid="discord-media-overflow"
                          >
                            +{{ hiddenImageCount() }}
                          </div>
                        }
                      </div>
                    }
                    <div class="z-cluster">
                      @if (visualMediaCount() > 0) {
                        @if (missingAltCount() === 0) {
                          <z-badge status="success" dot data-testid="discord-alt-badge">
                            Alt-Text vorhanden
                          </z-badge>
                        } @else if (visualMediaCount() === 1) {
                          <z-badge status="warning" dot data-testid="discord-alt-badge">
                            Alt-Text fehlt
                          </z-badge>
                        } @else {
                          <z-badge status="warning" dot data-testid="discord-alt-badge">
                            Alt-Text fehlt ({{ missingAltCount() }})
                          </z-badge>
                        }
                      }
                      @if (extraMediaCount() > 0) {
                        <z-badge status="neutral" data-testid="discord-media-count">
                          {{ extraMediaLabel() }}
                        </z-badge>
                      }
                      @if (nonImageMediaLabel(); as nonImgLabel) {
                        <z-badge status="neutral" data-testid="discord-non-image-badge">
                          {{ nonImgLabel }}
                        </z-badge>
                      }
                    </div>
                  </div>
                } @else if (readyMedia().length > 0) {
                  <div class="z-cluster">
                    <z-badge status="neutral" data-testid="discord-media-count">
                      {{ readyMediaLabel() }} angehängt
                    </z-badge>
                    @if (visualMediaCount() > 0) {
                      @if (missingAltCount() > 0) {
                        <z-badge status="warning" dot data-testid="discord-alt-badge">
                          Alt-Text fehlt ({{ missingAltCount() }})
                        </z-badge>
                      } @else {
                        <z-badge status="success" dot data-testid="discord-alt-badge">
                          Alt-Text vorhanden
                        </z-badge>
                      }
                    }
                  </div>
                }

                <div class="dp-embed-footer">
                  <span>ZenitCast</span>
                </div>
              </div>
            } @else {
              <div class="dp-plain" data-testid="discord-plain">
                @if (plainBody()) {
                  <p class="dp-text">{{ plainBody() }}</p>
                } @else {
                  <p class="dp-empty">Noch kein Nachrichtentext vorhanden.</p>
                }

                @if (trimmedLink()) {
                  <div class="dp-link-row">
                    <span aria-hidden="true">🔗</span>
                    @if (safeLink(); as href) {
                      <a [href]="href" target="_blank" rel="noopener noreferrer">
                        {{ trimmedLink() }}
                        <span class="z-visually-hidden"> (öffnet in neuem Tab)</span>
                      </a>
                    } @else {
                      <span>{{ trimmedLink() }}</span>
                    }
                  </div>
                }

                @if (readyImages().length > 0) {
                  <div class="dp-media-grid">
                    @for (img of readyImages(); track img.id) {
                      <div class="dp-media-block">
                        <div class="dp-media-frame">
                          @if (isImageFailed(img.id)) {
                            <div
                              class="dp-broken-image"
                              role="img"
                              aria-label="Bilddatei nicht mehr verfügbar"
                              data-testid="discord-broken-image"
                            >
                              <z-icon name="broken_image" aria-hidden="true" />
                              <span class="dp-broken-image-text">Bilddatei nicht mehr verfügbar</span>
                            </div>
                          } @else {
                            <img
                              class="dp-media-img"
                              [src]="mediaUrl(img.id)"
                              [alt]="imageAlt(img)"
                              (error)="markImageFailed(img.id)"
                            />
                          }
                        </div>
                        <div class="z-cluster">
                          @if (hasAltText(img)) {
                            <z-badge status="success" dot data-testid="discord-alt-badge">
                              Alt-Text vorhanden
                            </z-badge>
                          } @else {
                            <z-badge status="warning" dot data-testid="discord-alt-badge">
                              Alt-Text fehlt
                            </z-badge>
                          }
                        </div>
                      </div>
                    }
                  </div>
                }

                @if (readyMedia().length > 1 || (readyImages().length === 0 && readyMedia().length > 0)) {
                  <div class="z-cluster">
                    <z-badge status="neutral" data-testid="discord-media-count">
                      {{ readyMediaLabel() }}
                    </z-badge>
                    @if (nonImageMediaLabel(); as nonImgLabel) {
                      <z-badge status="neutral" data-testid="discord-non-image-badge">
                        {{ nonImgLabel }} angehängt
                      </z-badge>
                    }
                    @if (visualMediaCount() > 0) {
                      @if (readyImages().length === 0 && missingAltCount() > 0) {
                        <z-badge status="warning" dot data-testid="discord-alt-badge">
                          Alt-Text fehlt ({{ missingAltCount() }})
                        </z-badge>
                      } @else if (readyImages().length === 0) {
                        <z-badge status="success" dot data-testid="discord-alt-badge">
                          Alt-Text vorhanden
                        </z-badge>
                      } @else if (missingVideoAltCount() > 0) {
                        <z-badge status="warning" dot data-testid="discord-alt-badge">
                          Alt-Text fehlt ({{ missingVideoAltCount() }})
                        </z-badge>
                      }
                    }
                  </div>
                }
              </div>
            }

            @if (showActionRow()) {
              <div
                class="dp-action-row"
                role="group"
                aria-label="Interaktive Buttons"
                data-testid="discord-action-row"
              >
                @if (showCtaButton()) {
                  @if (safeLink(); as href) {
                    <a
                      zBtn="secondary"
                      size="sm"
                      data-testid="discord-cta-button"
                      [href]="href"
                      target="_blank"
                      rel="noopener noreferrer"
                    >
                      {{ trimmedCtaLabel() }}
                      <span aria-hidden="true">↗</span>
                      <span class="z-visually-hidden"> (öffnet in neuem Tab)</span>
                    </a>
                  } @else {
                    <button
                      zBtn="secondary"
                      size="sm"
                      type="button"
                      disabled
                      data-testid="discord-cta-button"
                    >
                      {{ trimmedCtaLabel() }}
                      <span aria-hidden="true">↗</span>
                    </button>
                  }
                }
                @if (showVoucherButton()) {
                  <button
                    zBtn="secondary"
                    size="sm"
                    type="button"
                    disabled
                    [attr.aria-label]="'Gutschein holen (' + trimmedVoucherSlug() + ')'"
                    data-testid="discord-voucher-button"
                  >
                    <span aria-hidden="true">🎟️</span>
                    Gutschein holen
                  </button>
                }
                @if (showHelpButton()) {
                  <button
                    zBtn="secondary"
                    size="sm"
                    type="button"
                    disabled
                    data-testid="discord-help-button"
                  >
                    <span aria-hidden="true">❓</span>
                    Hilfe
                  </button>
                }
                @if (showFeedbackButton()) {
                  <button
                    zBtn="secondary"
                    size="sm"
                    type="button"
                    disabled
                    data-testid="discord-feedback-button"
                  >
                    <span aria-hidden="true">💬</span>
                    Feedback
                  </button>
                }
              </div>
            }

            @if (normalizedReactions().length > 0) {
              <ul
                class="dp-reactions"
                aria-label="Automatische Reaktionen"
                data-testid="discord-reactions"
              >
                @for (emoji of normalizedReactions(); track emoji) {
                  <li class="dp-reaction-pill" data-testid="discord-reaction-pill">
                    <span aria-hidden="true">{{ emoji }}</span>
                    <span>1</span>
                    <span class="z-visually-hidden">Reaktion {{ emoji }}</span>
                  </li>
                }
              </ul>
            }
          </div>
        </article>

        @if (showHints()) {
          <div class="dp-hints">
            <div class="z-cluster">
              @if (channelType() === 'announcement' && autoCrosspost()) {
                <z-badge status="info">
                  Wird nach dem Senden automatisch in verknüpfte Server gecrosspostet
                </z-badge>
              }
              @if (autoThread() && channelType() !== 'forum') {
                <z-badge status="info">
                  Öffnet nach dem Senden automatisch einen Thread
                </z-badge>
              }
            </div>
            @if (charCounterOver()) {
              <z-alert
                status="danger"
                title="Zeichenlimit überschritten"
                icon="error"
                data-testid="discord-char-limit-warning"
              >
                @if (useEmbed()) {
                  Die Embed-Beschreibung hat {{ charCount() }} Zeichen und überschreitet Discords
                  Limit von {{ charLimit() }} Zeichen.
                } @else {
                  Die Nachricht hat {{ charCount() }} Zeichen und überschreitet Discords Limit von
                  {{ charLimit() }} Zeichen.
                }
              </z-alert>
            }
            @if (hasUnselectedReadyMedia()) {
              <z-alert
                status="warning"
                title="Medien noch nicht ausgewählt"
                icon="warning"
                data-testid="discord-unselected-media-warning"
              >
                Es sind fertige Medien im Medien-Studio vorhanden, aber noch keines ist für die
                Veröffentlichung ausgewählt. Wähle mindestens ein Medium aus, damit es mitgesendet
                wird.
              </z-alert>
            }
            @if (forumTitleMissing()) {
              <z-alert
                status="warning"
                title="Thread-Titel empfohlen"
                icon="warning"
                data-testid="discord-forum-warning"
              >
                Für Forum-Posts sollte ein aussagekräftiger Thread-Titel gesetzt werden. Ohne Titel
                nutzt ZenitCast die erste Textzeile als Fallback.
              </z-alert>
            }
          </div>
        }
      </div>

      @if (isBotAccount()) {
        <section
          class="dp-options"
          [attr.aria-labelledby]="optionsHeadingId"
          data-testid="discord-quick-options"
        >
          <h3 class="dp-options-heading" [id]="optionsHeadingId">Discord-Optionen für diesen Post</h3>

          <div class="dp-toggle-row">
            <z-toggle
              [checked]="useEmbed()"
              [ariaLabelledby]="embedLabelId"
              (checkedChange)="useEmbedChange.emit($event)"
            />
            <span [id]="embedLabelId">Rich Embed</span>
          </div>

          <z-field
            label="CTA-Button-Text"
            [for]="ctaInputId"
            hint="Optional (max. 80 Zeichen). Erscheint nur zusammen mit einem Link."
          >
            <input
              zInput
              [id]="ctaInputId"
              type="text"
              maxlength="80"
              [value]="ctaLabel()"
              (input)="onCtaInput($any($event.target).value)"
            />
          </z-field>

          @if (channelType() === 'forum' || autoThread()) {
            <z-field
              label="Thread-Titel"
              [for]="threadInputId"
              [hint]="
                channelType() === 'forum'
                  ? 'Pflichtfeld für übersichtliche Forum-Beiträge (max. 100 Zeichen). Ohne Eingabe: Auto-Titel aus Beitragstext.'
                  : 'Optionaler Titel für den automatisch erstellten Thread (max. 100 Zeichen).'
              "
              [error]="
                channelType() === 'forum' && !trimmedThreadTitle()
                  ? 'Bitte einen Thread-Titel für den Forum-Kanal angeben.'
                  : ''
              "
            >
              <input
                zInput
                [id]="threadInputId"
                type="text"
                maxlength="100"
                [invalid]="channelType() === 'forum' && !trimmedThreadTitle()"
                [value]="threadTitle()"
                (input)="onThreadTitleInput($any($event.target).value)"
              />
            </z-field>
          }

          @if (channelType() === 'forum' && availableTags().length > 0) {
            <fieldset class="dp-tags-fieldset">
              <legend class="dp-tags-legend">Forum-Tags</legend>
              <div class="z-cluster">
                @for (tag of availableTags(); track tag.id) {
                  <button
                    type="button"
                    class="dp-tag-chip"
                    [attr.aria-pressed]="isTagSelected(tag.id)"
                    (click)="toggleTag(tag.id)"
                  >
                    @if (tag.emoji) {
                      <span aria-hidden="true">{{ tag.emoji }}</span>
                    }
                    <span>{{ tag.name }}</span>
                  </button>
                }
              </div>
            </fieldset>
          }

          <div class="dp-community-options" data-testid="discord-community-options">
            <h4 class="dp-options-heading">Community &amp; Interaktionen</h4>

            <z-field
              label="Auto-Reaktionen"
              [for]="reactionsInputId"
              hint="Kommagetrennte Emojis (max. 10), z. B. 🔥, 🚀, 👍."
            >
              <input
                zInput
                [id]="reactionsInputId"
                type="text"
                data-testid="discord-auto-reactions-input"
                placeholder="🔥, 🚀"
                [value]="reactionsInputText()"
                (input)="onAutoReactionsInput($any($event.target).value)"
              />
            </z-field>

            @if (availableVouchers().length > 0) {
              <z-field
                label="Gutschein-Button"
                [for]="voucherInputId"
                hint="Zeigt den Button „Gutschein holen“ unter der Nachricht an."
              >
                <z-select>
                  <select
                    [id]="voucherInputId"
                    data-testid="discord-voucher-select"
                    [value]="voucherSlug()"
                    (change)="onVoucherSlugInput($any($event.target).value)"
                  >
                    <option value="" [selected]="!voucherSlug()">Kein Gutschein-Button</option>
                    @if (voucherSlugMissingFromList()) {
                      <option [value]="trimmedVoucherSlug()" selected>
                        {{ trimmedVoucherSlug() }}
                      </option>
                    }
                    @for (v of availableVouchers(); track v.id) {
                      <option [value]="v.slug" [selected]="v.slug === voucherSlug()">
                        {{ formatVoucherOption(v) }}
                      </option>
                    }
                  </select>
                </z-select>
              </z-field>
            } @else {
              <z-field
                label="Gutschein-Button (Slug)"
                [for]="voucherInputId"
                hint="Optionaler Gutschein-Slug. Zeigt den Button „Gutschein holen“ unter der Nachricht an."
              >
                <input
                  zInput
                  mono
                  [id]="voucherInputId"
                  type="text"
                  maxlength="64"
                  data-testid="discord-voucher-input"
                  placeholder="z. B. welcome-20"
                  [value]="voucherSlug()"
                  (input)="onVoucherSlugInput($any($event.target).value)"
                />
              </z-field>
            }

            <div class="dp-community-toggles">
              <div class="dp-toggle-row">
                <z-toggle
                  data-testid="discord-help-toggle"
                  [checked]="showHelpButton()"
                  [ariaLabelledby]="helpLabelId"
                  (checkedChange)="showHelpButton.set($event)"
                />
                <span [id]="helpLabelId">Hilfe-Button</span>
              </div>
              <div class="dp-toggle-row">
                <z-toggle
                  data-testid="discord-feedback-toggle"
                  [checked]="showFeedbackButton()"
                  [ariaLabelledby]="feedbackLabelId"
                  (checkedChange)="showFeedbackButton.set($event)"
                />
                <span [id]="feedbackLabelId">Feedback-Button</span>
              </div>
            </div>
          </div>
        </section>
      }
    </div>
  `,
})
export class DiscordPreview {
  private readonly api = inject(Api);
  private readonly uid = `dp-${++nextPreviewUid}`;

  protected readonly optionsHeadingId = `${this.uid}-options-heading`;
  protected readonly embedLabelId = `${this.uid}-embed-label`;
  protected readonly ctaInputId = `${this.uid}-cta`;
  protected readonly threadInputId = `${this.uid}-thread`;
  protected readonly reactionsInputId = `${this.uid}-reactions`;
  protected readonly voucherInputId = `${this.uid}-voucher`;
  protected readonly helpLabelId = `${this.uid}-help-label`;
  protected readonly feedbackLabelId = `${this.uid}-feedback-label`;

  readonly text = input<string>('');
  readonly hashtags = input<string[]>([]);
  readonly linkUrl = input<string>('');
  readonly media = input<MediaAsset[]>([]);
  readonly botName = input<string>('ZenitCast Bot');
  readonly botAvatarUrl = input<string | undefined>(undefined);
  readonly channelName = input<string>('');
  readonly channelType = input<DiscordChannelType>('text');
  readonly guildName = input<string>('');
  readonly isBotAccount = input<boolean>(false);
  readonly availableTags = input<DiscordForumTag[]>([]);
  readonly availableVouchers = input<CommunityVoucher[]>([]);
  readonly useEmbed = input<boolean>(true);
  readonly autoCrosspost = input<boolean>(false);
  readonly autoThread = input<boolean>(false);
  readonly ctaLabel = input<string>('');
  readonly threadTitle = input<string>('');
  readonly selectedTagIds = input<string[]>([]);

  readonly autoReactions = model<string[]>([]);
  readonly voucherSlug = model<string>('');
  readonly showHelpButton = model<boolean>(false);
  readonly showFeedbackButton = model<boolean>(false);

  readonly useEmbedChange = output<boolean>();
  readonly ctaLabelChange = output<string>();
  readonly threadTitleChange = output<string>();
  readonly selectedTagIdsChange = output<string[]>();

  private lastRawReactionsKey: string | null = null;
  protected readonly reactionsInputText = linkedSignal<string[], string>({
    source: () => this.autoReactions(),
    computation: (reactions, previous) => {
      const nextKey = reactionsKey(reactions);
      if (previous && this.lastRawReactionsKey === nextKey) {
        return previous.value;
      }
      this.lastRawReactionsKey = nextKey;
      return normalizeReactions(reactions).join(', ');
    },
  });

  private readonly failedImageIds = signal<ReadonlySet<string>>(new Set());
  private readonly failedAvatarUrl = signal<string | null>(null);

  protected readonly displayBotName = computed(() => this.botName().trim() || 'ZenitCast Bot');
  protected readonly botInitial = computed(() =>
    Array.from(this.displayBotName())[0]?.toUpperCase() ?? 'Z',
  );
  protected readonly safeBotAvatar = computed(() => safeAvatarUrl(this.botAvatarUrl()));

  protected readonly displayChannelName = computed(() => {
    const clean = this.channelName().trim().replace(/^#/, '');
    return clean || 'kanal';
  });

  protected readonly channelPrefix = computed(() => {
    switch (this.channelType()) {
      case 'announcement':
        return '📢';
      case 'forum':
        return '💬';
      default:
        return '#';
    }
  });

  protected readonly trimmedLink = computed(() => this.linkUrl().trim());
  protected readonly safeLink = computed(() => safeHttpUrl(this.trimmedLink()));
  protected readonly trimmedCtaLabel = computed(() =>
    truncate(this.ctaLabel().trim(), MAX_CTA_LABEL),
  );
  protected readonly trimmedThreadTitle = computed(() =>
    truncate(this.threadTitle().trim(), MAX_THREAD_TITLE),
  );

  protected readonly showCtaButton = computed(
    () => this.trimmedCtaLabel().length > 0 && this.trimmedLink().length > 0,
  );
  protected readonly trimmedVoucherSlug = computed(() =>
    sliceChars(this.voucherSlug().trim(), MAX_VOUCHER_SLUG),
  );
  protected readonly showVoucherButton = computed(() => this.trimmedVoucherSlug().length > 0);
  protected readonly voucherSlugMissingFromList = computed(() => {
    const slug = this.trimmedVoucherSlug();
    if (!slug || this.availableVouchers().length === 0) {
      return false;
    }
    return !this.availableVouchers().some((v) => v.slug === slug);
  });
  protected readonly showActionRow = computed(
    () =>
      this.showCtaButton() ||
      this.showVoucherButton() ||
      this.showHelpButton() ||
      this.showFeedbackButton(),
  );
  protected readonly normalizedReactions = computed(() => normalizeReactions(this.autoReactions()));

  private readonly parsedLines = computed(() => {
    const raw = this.text().replace(/\r\n/g, '\n').trim();
    if (!raw) {
      return { title: '', rest: '' };
    }
    const lines = raw.split('\n');
    const title = truncate(lines[0].trim(), MAX_EMBED_TITLE);
    const rest = lines.slice(1).join('\n').trim();
    return { title, rest };
  });

  protected readonly embedTitle = computed(() => this.parsedLines().title);

  private readonly rawEmbedDescription = computed(() => {
    const tags = formatHashtags(this.hashtags());
    const parts = [this.parsedLines().rest, tags].filter(Boolean);
    return parts.join('\n\n');
  });

  protected readonly embedDescription = computed(() =>
    truncate(this.rawEmbedDescription(), MAX_EMBED_DESCRIPTION),
  );

  protected readonly plainBody = computed(() => {
    const tags = formatHashtags(this.hashtags());
    return [this.text().trim(), tags].filter(Boolean).join('\n\n');
  });

  protected readonly charLimit = computed(() =>
    this.useEmbed() ? MAX_EMBED_DESCRIPTION : MAX_PLAIN_CONTENT,
  );

  protected readonly charCount = computed(() =>
    charLength(this.useEmbed() ? this.rawEmbedDescription() : this.plainBody()),
  );

  protected readonly charCounterOver = computed(() => this.charCount() > this.charLimit());

  protected readonly charCounterStatus = computed<'neutral' | 'warning' | 'danger'>(() => {
    const count = this.charCount();
    const limit = this.charLimit();
    if (count > limit) {
      return 'danger';
    }
    if (count >= Math.floor(limit * NEAR_LIMIT_RATIO)) {
      return 'warning';
    }
    return 'neutral';
  });

  protected readonly charCounterText = computed(() => {
    const count = this.charCount();
    const limit = this.charLimit();
    return count > limit
      ? `${count} / ${limit} (Limit überschritten)`
      : `${count} / ${limit}`;
  });

  protected readonly charCounterAriaLabel = computed(() => {
    const count = this.charCount();
    const limit = this.charLimit();
    const prefix = this.useEmbed() ? 'Embed-Beschreibung' : 'Nachrichtenlänge';
    if (count > limit) {
      return `${prefix}: ${count} von ${limit} Zeichen, Limit um ${count - limit} Zeichen überschritten`;
    }
    if (count >= Math.floor(limit * NEAR_LIMIT_RATIO)) {
      return `${prefix}: ${count} von ${limit} Zeichen, nahe am Limit`;
    }
    return `${prefix}: ${count} von ${limit} Zeichen`;
  });

  protected readonly readyMedia = computed(() =>
    this.media().filter((m) => m.status === 'ready' && m.selected),
  );

  protected readonly unselectedReadyCount = computed(
    () => this.media().filter((m) => m.status === 'ready' && !m.selected).length,
  );

  protected readonly hasUnselectedReadyMedia = computed(
    () => this.readyMedia().length === 0 && this.unselectedReadyCount() > 0,
  );

  protected readonly readyImages = computed(() =>
    this.readyMedia().filter((m) => m.kind === 'image'),
  );

  protected readonly firstImage = computed<MediaAsset | undefined>(() => this.readyImages()[0]);

  protected readonly extraPreviewImages = computed<MediaAsset[]>(() => {
    const extras = this.readyImages().slice(1);
    if (extras.length <= MAX_EMBED_EXTRA_SLOTS) {
      return extras;
    }
    return extras.slice(0, MAX_EMBED_EXTRA_SLOTS - 1);
  });

  protected readonly hiddenImageCount = computed(() => {
    const extras = this.readyImages().slice(1);
    if (extras.length <= MAX_EMBED_EXTRA_SLOTS) {
      return 0;
    }
    return extras.length - (MAX_EMBED_EXTRA_SLOTS - 1);
  });

  protected readonly extraMediaCount = computed(() => {
    const first = this.firstImage();
    if (!first) {
      return 0;
    }
    return Math.max(0, this.readyMedia().length - 1);
  });

  protected readonly readyMediaLabel = computed(() => formatMediaCount(this.readyMedia().length));

  protected readonly extraMediaLabel = computed(() =>
    formatExtraMediaCount(this.extraMediaCount()),
  );

  protected readonly nonImageMediaLabel = computed<string | null>(() => {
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

  protected readonly visualMediaCount = computed(
    () => this.readyMedia().filter((m) => m.kind === 'image' || m.kind === 'video').length,
  );

  protected readonly missingAltCount = computed(
    () =>
      this.readyMedia().filter((m) => (m.kind === 'image' || m.kind === 'video') && !this.hasAltText(m))
        .length,
  );

  protected readonly missingVideoAltCount = computed(
    () => this.readyMedia().filter((m) => m.kind === 'video' && !this.hasAltText(m)).length,
  );

  protected readonly selectedTags = computed(() => {
    const active = new Set(this.selectedTagIds());
    return this.availableTags().filter((t) => active.has(t.id));
  });

  protected readonly forumTitleMissing = computed(
    () => this.channelType() === 'forum' && this.trimmedThreadTitle().length === 0,
  );

  protected readonly showHints = computed(
    () =>
      (this.channelType() === 'announcement' && this.autoCrosspost()) ||
      (this.autoThread() && this.channelType() !== 'forum') ||
      this.charCounterOver() ||
      this.hasUnselectedReadyMedia() ||
      this.forumTitleMissing(),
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

  protected isAvatarFailed(url: string): boolean {
    return this.failedAvatarUrl() === url;
  }

  protected markAvatarFailed(url: string): void {
    this.failedAvatarUrl.set(url);
  }

  protected hasAltText(asset: MediaAsset): boolean {
    return (asset.altText ?? '').trim().length > 0;
  }

  protected imageAlt(asset: MediaAsset): string {
    return (asset.altText ?? '').trim() || 'Vorschaubild ohne Alt-Text';
  }

  protected isTagSelected(tagId: string): boolean {
    return this.selectedTagIds().includes(tagId);
  }

  protected toggleTag(tagId: string): void {
    const current = this.selectedTagIds();
    const next = current.includes(tagId)
      ? current.filter((id) => id !== tagId)
      : [...current, tagId];
    this.selectedTagIdsChange.emit(next);
  }

  protected onCtaInput(value: string): void {
    this.ctaLabelChange.emit(sliceChars(value, MAX_CTA_LABEL));
  }

  protected onThreadTitleInput(value: string): void {
    this.threadTitleChange.emit(sliceChars(value, MAX_THREAD_TITLE));
  }

  protected onAutoReactionsInput(value: string): void {
    const parsed = parseReactions(value);
    this.lastRawReactionsKey = reactionsKey(parsed);
    this.reactionsInputText.set(value);
    this.autoReactions.set(parsed);
  }

  protected onVoucherSlugInput(value: string): void {
    this.voucherSlug.set(sliceChars(value.trim(), MAX_VOUCHER_SLUG));
  }

  protected formatVoucherOption(voucher: CommunityVoucher): string {
    return voucher.discountLabel ? `${voucher.title} (${voucher.discountLabel})` : voucher.title;
  }
}
