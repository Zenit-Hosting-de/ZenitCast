import {
  Component,
  DestroyRef,
  ElementRef,
  InjectionToken,
  Injector,
  OnInit,
  afterNextRender,
  computed,
  effect,
  inject,
  input,
  output,
  signal,
  viewChild,
} from '@angular/core';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZCheckbox,
  ZField,
  ZInput,
  ZToast,
  ZToggle,
} from 'zenit-ui';
import { Api } from '../core/api';
import { errorMessage } from '../core/api-client';
import { formatNumber } from '../core/format';
import {
  InstagramConnectItem,
  InstagramDiscoverPage,
  InstagramDiscoverySession,
  InstagramOneClickStatus,
  OAuthClientInfo,
  PlatformAccount,
  PlatformInfo,
} from '../core/models';
import { OAuthClientForm, browserOrigin, redirectWarning } from '../pages/oauth-client-form';
import { Loading } from './loading';

export const IG_OAUTH_NAVIGATE = new InjectionToken<(url: string) => void>('IG_OAUTH_NAVIGATE', {
  providedIn: 'root',
  factory: () => (url: string) => {
    globalThis.location.assign(url);
  },
});

const META_PLATFORM: PlatformInfo = {
  id: 'meta',
  displayName: 'Meta (Facebook & Instagram)',
  capabilities: {},
  auth: 'oauth',
};

const META_DEV_PORTAL_URL = 'https://developers.facebook.com/apps/';

function safeHttpsUrl(value: string | undefined): string | null {
  if (!value) {
    return null;
  }
  try {
    const parsed = new URL(value);
    return parsed.protocol === 'https:' && parsed.hostname.length > 0 ? value : null;
  } catch {
    return null;
  }
}

function isSafeOAuthUrl(value: string): boolean {
  if (!value || value.trim() !== value) {
    return false;
  }
  if (value.startsWith('/')) {
    if (value.startsWith('//') || value.includes('\\')) {
      return false;
    }
    for (let i = 0; i < value.length; i++) {
      const code = value.charCodeAt(i);
      if (code <= 0x1f || code === 0x7f) {
        return false;
      }
    }
    return true;
  }
  try {
    const parsed = new URL(value);
    return parsed.protocol === 'https:' && parsed.hostname.length > 0;
  } catch {
    return false;
  }
}

function selectionKey(pageId: string, target: 'instagram' | 'page'): string {
  return `${target}:${pageId}`;
}

/**
 * Zero-friction 3-step Instagram / Meta 1-Click connection wizard:
 * 1. Configure Meta App once (auto-collapses once configured; read-only summary for non-admins)
 * 2. Launch 1-Click Meta OAuth discovery with optional single-account auto-connect
 * 3. Multi-select discovered Instagram Business accounts & Facebook Pages
 */
@Component({
  selector: 'app-instagram-one-click-wizard',
  imports: [Loading, OAuthClientForm, ZAlert, ZBadge, ZButton, ZCheckbox, ZField, ZInput, ZToggle],
  styles: [
    `
      .igw-root,
      .igw-step,
      .igw-stepper,
      .igw-stack,
      .igw-list {
        display: grid;
        min-width: 0;
      }
      .igw-root {
        gap: var(--space-4);
      }
      .igw-stack {
        gap: var(--space-1);
      }
      .igw-g2 {
        gap: var(--space-2);
      }
      .igw-g3 {
        gap: var(--space-3);
      }
      .igw-m0 {
        margin: 0;
      }
      .igw-b {
        font-weight: 600;
      }
      .igw-sm {
        font-size: 0.875rem;
      }
      .igw-xs {
        font-size: 0.75rem;
      }
      .igw-wrap {
        overflow-wrap: anywhere;
      }
      .igw-stepper,
      .igw-list {
        list-style: none;
        padding: 0;
      }
      .igw-stepper {
        grid-template-columns: repeat(3, minmax(0, 1fr));
        gap: var(--space-2);
      }
      .igw-box,
      .igw-step {
        border: thin solid var(--border);
        min-width: 0;
      }
      .igw-box {
        padding: var(--space-3);
        border-radius: var(--radius-sm);
        background: var(--surface);
      }
      .igw-step {
        gap: var(--space-3);
        padding: var(--space-4);
        border-radius: var(--radius-md);
        background: var(--surface-raised);
      }
      .igw-stepper-item {
        display: flex;
        align-items: center;
        gap: var(--space-2);
        padding-block: var(--space-2);
        color: var(--text-muted);
      }
      .igw-active {
        border-color: var(--accent);
        background: var(--accent-subtle);
        color: var(--text);
      }
      .igw-done {
        border-color: var(--success);
        background: var(--success-subtle);
        color: var(--text);
      }
      .igw-num,
      .igw-avatar,
      .igw-avatar-fallback {
        border: thin solid var(--border);
        border-radius: var(--radius-full);
        flex-shrink: 0;
      }
      .igw-num,
      .igw-avatar-fallback {
        display: grid;
        place-items: center;
        font-weight: 600;
        color: var(--text);
      }
      .igw-num {
        inline-size: var(--space-5);
        block-size: var(--space-5);
        font-size: 0.875rem;
        background: var(--surface-raised);
      }
      .igw-avatar,
      .igw-avatar-fallback {
        inline-size: 2.75rem;
        block-size: 2.75rem;
      }
      .igw-avatar {
        object-fit: cover;
      }
      .igw-avatar-fallback {
        background: var(--accent-subtle);
      }
      .igw-between {
        justify-content: space-between;
        min-width: 0;
      }
      .igw-step-title {
        font-size: 1.05rem;
        flex: 1 1 12rem;
        min-width: 0;
      }
      .igw-guide {
        padding-inline-start: var(--space-5);
      }
      .igw-row {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: var(--space-3);
      }
      .igw-copy-row {
        display: flex;
        flex-wrap: wrap;
        align-items: end;
        gap: var(--space-2);
        min-width: 0;
      }
      .igw-copy-row > z-field {
        flex: 1 1 16rem;
        min-width: 0;
      }
      .igw-toggle-row > z-toggle {
        flex-shrink: 0;
      }
      .igw-toggle-label {
        gap: 0.125rem;
        flex: 1 1 12rem;
      }
      .igw-list {
        gap: var(--space-2);
      }
      .igw-card-head {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: var(--space-3);
      }
      .igw-card-meta {
        flex: 1 1 12rem;
        min-width: 0;
      }
      .igw-targets {
        display: grid;
        gap: var(--space-2);
        padding-top: var(--space-2);
        border-top: thin solid var(--border);
      }
      .igw-target {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: var(--space-2);
        min-width: 0;
      }
      .igw-target-meta {
        flex: 1 1 10rem;
        min-width: 0;
      }
      .igw-focus:focus {
        outline: none;
      }
      .igw-focus:focus-visible {
        outline: 0.125rem solid var(--focus);
        outline-offset: 0.125rem;
        border-radius: var(--radius-sm);
      }
      @media (width < 32rem) {
        .igw-stepper {
          grid-template-columns: minmax(0, 1fr);
        }
        .igw-step {
          padding: var(--space-3);
        }
        .igw-copy-row,
        .igw-row {
          flex-direction: column;
          align-items: stretch;
        }
        .igw-copy-row > z-field {
          flex: 1 1 auto;
        }
        .igw-copy-row > button,
        .igw-row > button {
          inline-size: 100%;
          justify-content: center;
        }
      }
    `,
  ],
  template: `
    <div class="igw-root" data-testid="instagram-one-click-wizard">
      @if (loadingStatus()) {
        <app-loading label="Instagram-Verbindungsstatus wird geladen" />
      } @else if (statusError()) {
        <z-alert role="alert" status="danger" title="Instagram-Status nicht geladen" icon="error">
          {{ statusError() }}
          <div>
            <button zBtn="secondary" size="sm" type="button" (click)="loadStatus()">
              Erneut versuchen
            </button>
          </div>
        </z-alert>
      } @else if (status(); as st) {
        @if (connectSummary()) {
          <z-alert
            #connectSummaryRef
            class="igw-focus"
            data-testid="ig-connect-summary"
            tabindex="-1"
            role="status"
            aria-live="polite"
            status="success"
            title="Konten verbunden"
          >
            {{ connectSummary() }}
          </z-alert>
        }

        @if (isAdmin()) {
          <ol class="igw-stepper igw-m0" aria-label="Einrichtungsfortschritt" data-testid="igw-stepper">
            <li
              class="igw-box igw-stepper-item"
              [class.igw-done]="st.appConfigured"
              [class.igw-active]="!st.appConfigured"
              [attr.aria-current]="!st.appConfigured ? 'step' : null"
            >
              <span class="igw-num" aria-hidden="true">{{ st.appConfigured ? '✓' : '1' }}</span>
              <span class="igw-stack">
                <span class="igw-sm igw-b igw-wrap">Meta-App</span>
                <span class="igw-xs z-muted">{{ st.appConfigured ? 'Eingerichtet' : 'Aktuell' }}</span>
              </span>
            </li>
            <li
              class="igw-box igw-stepper-item"
              [class.igw-done]="step2Done()"
              [class.igw-active]="st.appConfigured && !step2Done() && !discoveryToken()"
              [attr.aria-current]="st.appConfigured && !step2Done() && !discoveryToken() ? 'step' : null"
            >
              <span class="igw-num" aria-hidden="true">{{ step2Done() ? '✓' : '2' }}</span>
              <span class="igw-stack">
                <span class="igw-sm igw-b igw-wrap">1-Klick verbinden</span>
                <span class="igw-xs z-muted">
                  {{ step2Done() ? 'Verbunden' : st.appConfigured ? 'Bereit' : 'Offen' }}
                </span>
              </span>
            </li>
            <li
              class="igw-box igw-stepper-item"
              [class.igw-done]="st.connectedInstagramCount > 0 && !discoveryToken()"
              [class.igw-active]="!!discoveryToken()"
              [attr.aria-current]="discoveryToken() ? 'step' : null"
            >
              <span class="igw-num" aria-hidden="true">{{ st.connectedInstagramCount > 0 && !discoveryToken() ? '✓' : '3' }}</span>
              <span class="igw-stack">
                <span class="igw-sm igw-b igw-wrap">Konten auswählen</span>
                <span class="igw-xs z-muted">
                  @if (discoveryToken()) {
                    Aktuell
                  } @else if (st.connectedInstagramCount > 0) {
                    {{ st.connectedInstagramCount === 1 ? '1 Instagram' : st.connectedInstagramCount + ' Instagram' }}
                  } @else {
                    Offen
                  }
                </span>
              </span>
            </li>
          </ol>
        }

        <!-- Schritt 1: Meta-App (einmalig) / Read-only Status für Nicht-Admins -->
        <section class="igw-step" aria-labelledby="ig-step1-heading" data-testid="ig-step1">
          <div class="z-cluster igw-between">
            <h3 class="igw-step-title igw-m0 igw-b igw-wrap" id="ig-step1-heading">
              {{ isAdmin() ? 'Schritt 1 — Meta-App (einmalig)' : 'Instagram- & Meta-Status' }}
            </h3>
            <div class="z-cluster">
              @if (st.appConfigured) {
                <z-badge status="success" dot>Eingerichtet</z-badge>
              } @else {
                <z-badge status="warning" dot>Nicht eingerichtet</z-badge>
              }
              @if (isAdmin() && st.appConfigured) {
                <button
                  zBtn="ghost"
                  size="sm"
                  type="button"
                  data-testid="ig-toggle-app-form"
                  [attr.aria-expanded]="step1Expanded()"
                  aria-controls="ig-step1-body"
                  (click)="step1Expanded.set(!step1Expanded())"
                >
                  {{ step1Expanded() ? 'Einklappen' : 'App-Daten ändern' }}
                </button>
              }
            </div>
          </div>

          @if (!isAdmin()) {
            <div class="igw-box igw-stack igw-g2" data-testid="ig-readonly-status">
              <div class="z-cluster">
                <z-badge status="info">{{ instagramCountLabel() }}</z-badge>
                <z-badge status="neutral">{{ facebookCountLabel() }}</z-badge>
                <z-badge [status]="st.publicMediaReady ? 'success' : 'warning'" dot>
                  {{
                    st.publicMediaReady
                      ? 'Medien-URLs (HTTPS) bereit'
                      : 'Öffentliche HTTPS-URL fehlt'
                  }}
                </z-badge>
              </div>
              <p class="igw-m0 igw-sm z-muted">
                Nur Admins können die Meta-App-Daten verwalten und neue Instagram- oder
                Facebook-Konten verbinden.
              </p>
            </div>
          } @else if (step1Expanded()) {
            <div id="ig-step1-body" class="igw-stack igw-g3">
              <ol class="igw-stack igw-guide igw-m0 igw-sm z-muted">
                <li>
                  Öffne
                  <a [href]="devPortalUrl" target="_blank" rel="noopener noreferrer"
                    >Meta for Developers</a
                  >
                  und wähle oder erstelle deine App (Typ Business).
                </li>
                <li>
                  Aktiviere <strong>Facebook Login</strong> samt Berechtigungen für Facebook-Seiten
                  und verknüpfte Instagram-Business-Konten.
                </li>
                <li>
                  Trage die <strong>Redirect-URL</strong> unten in den OAuth-Einstellungen ein und
                  speichere anschließend App-ID sowie App-Secret.
                </li>
              </ol>

              <div class="igw-copy-row">
                <z-field
                  label="Redirect-URL"
                  for="ig-redirect-uri"
                  hint="Trage diese Adresse in deiner Meta-App unter Facebook Login → Gültige OAuth-Redirect-URIs ein."
                >
                  <input zInput mono readonly id="ig-redirect-uri" [value]="redirectUri()" />
                </z-field>
                <button
                  zBtn="secondary"
                  type="button"
                  data-testid="ig-copy-redirect-btn"
                  aria-label="Redirect-URL kopieren"
                  (click)="copyRedirectUri()"
                >
                  Kopieren
                </button>
              </div>
              @if (copyFeedback()) {
                <p class="igw-m0 igw-sm z-muted" role="status" aria-live="polite">
                  {{ copyFeedback() }}
                </p>
              }
              @if (redirectHint(); as warn) {
                <z-alert status="warning" title="Prüfe die Redirect-URL" icon="warning">
                  {{ warn }}
                </z-alert>
              }

              <app-oauth-client-form
                [platform]="metaPlatform"
                [client]="oauthClientInfo()"
                (saved)="onOAuthClientSaved($event)"
              />
            </div>
          } @else {
            <p class="igw-m0 igw-sm z-muted">
              Meta-App ist einsatzbereit{{ st.appId ? ' (App-ID: ' + st.appId + ')' : '' }}.
              Du kannst direkt in Schritt 2 verbinden.
            </p>
          }
        </section>

        @if (isAdmin()) {
          <!-- Schritt 2: 1-Klick verbinden -->
          <section class="igw-step" aria-labelledby="ig-step2-heading" data-testid="ig-step2">
            <div class="z-cluster igw-between">
              <h3 class="igw-step-title igw-m0 igw-b igw-wrap" id="ig-step2-heading">
                Schritt 2 — Mit Instagram / Meta verbinden (1-Klick)
              </h3>
              <z-badge [status]="st.publicMediaReady ? 'success' : 'warning'" dot>
                {{
                  st.publicMediaReady
                    ? 'HTTPS-Medien bereit'
                    : 'PUBLIC_URL (HTTPS) fehlt'
                }}
              </z-badge>
            </div>

            @if (!st.publicMediaReady) {
              <z-alert
                status="warning"
                title="Öffentliche HTTPS-URL erforderlich für Medien-Uploads"
                icon="warning"
                data-testid="ig-public-media-warning"
              >
                Instagram ruft Bilder und Videos über signierte HTTPS-URLs ab. Setze
                <code class="z-mono">ZENITCAST_PUBLIC_URL</code> (bzw.
                <code class="z-mono">publicUrl</code>) auf eine öffentlich erreichbare
                <code class="z-mono">https://</code>-Adresse, damit Medien automatisch hochgeladen
                werden können.
              </z-alert>
            }

            <div class="igw-box igw-row igw-between igw-toggle-row">
              <div class="igw-stack igw-toggle-label">
                <span id="ig-auto-connect-label">Einzelnes Instagram-Konto direkt verbinden</span>
                <span class="igw-sm z-muted">
                  Überspringt die Auswahlliste automatisch, wenn genau ein neues Instagram-Konto
                  gefunden wird.
                </span>
              </div>
              <z-toggle
                ariaLabelledby="ig-auto-connect-label"
                [checked]="autoConnectSingle()"
                (checkedChange)="autoConnectSingle.set($event)"
              />
            </div>

            @if (startError()) {
              <z-alert role="alert" status="danger" title="Verbindung nicht gestartet" icon="error">
                {{ startError() }}
              </z-alert>
            }

            <div class="igw-row">
              <button
                #oneClickBtn
                zBtn="primary"
                type="button"
                class="igw-focus"
                data-testid="ig-one-click-btn"
                [disabled]="!st.appConfigured || starting()"
                [loading]="starting()"
                (click)="startDiscover()"
              >
                Mit Instagram / Meta verbinden (1-Klick)
              </button>
              <button
                zBtn="ghost"
                size="sm"
                type="button"
                data-testid="ig-manual-fallback-btn"
                (click)="openManualFallback.emit()"
              >
                Manuell einrichten
              </button>
            </div>
          </section>

          <!-- Schritt 3: Erkannte Konten auswählen -->
          @if (discoveryToken(); as token) {
            <section
              class="igw-step"
              aria-labelledby="ig-step3-heading"
              data-testid="ig-step3"
            >
              <div class="z-cluster igw-between">
                <h3
                  #step3Heading
                  class="igw-step-title igw-m0 igw-b igw-wrap igw-focus"
                  id="ig-step3-heading"
                  tabindex="-1"
                >
                  Schritt 3 — Erkannte Konten auswählen
                </h3>
                @if (selectedCount() > 0) {
                  <z-badge status="info">{{ selectedCount() }} ausgewählt</z-badge>
                }
              </div>

              @if (loadingDiscovery()) {
                <app-loading label="Erkannte Konten werden geladen" />
              } @else if (discoveryError()) {
                <z-alert
                  role="alert"
                  status="danger"
                  title="Auswahl-Sitzung abgelaufen oder ungültig"
                  icon="error"
                  data-testid="ig-discovery-error"
                >
                  {{ discoveryError() }}
                  <div class="igw-row">
                    <button
                      zBtn="primary"
                      size="sm"
                      type="button"
                      [disabled]="!st.appConfigured || starting()"
                      [loading]="starting()"
                      (click)="retryDiscover()"
                    >
                      Erneut verbinden
                    </button>
                    <button
                      zBtn="ghost"
                      size="sm"
                      type="button"
                      (click)="cancelDiscovery()"
                    >
                      Abbrechen
                    </button>
                  </div>
                </z-alert>
              } @else if (discovery(); as session) {
                @if (session.pages.length === 0) {
                  <z-alert
                    status="warning"
                    title="Keine Facebook-Seiten oder Instagram-Konten gefunden"
                    icon="warning"
                  >
                    Stelle sicher, dass dein Meta-Konto Admin-Zugriff auf mindestens eine
                    Facebook-Seite hat und ein professionelles Instagram-Konto damit verknüpft ist.
                    <div class="igw-row">
                      <button
                        zBtn="secondary"
                        size="sm"
                        type="button"
                        [disabled]="starting()"
                        (click)="retryDiscover()"
                      >
                        Erneut prüfen
                      </button>
                      <button zBtn="ghost" size="sm" type="button" (click)="cancelDiscovery()">
                        Abbrechen
                      </button>
                    </div>
                  </z-alert>
                } @else {
                  <ul
                    class="igw-list igw-m0"
                    aria-label="Erkannte Instagram- und Facebook-Konten"
                    data-testid="ig-discovery-list"
                  >
                    @for (page of session.pages; track page.pageId) {
                      <li
                        class="igw-box igw-stack igw-g2"
                        [attr.data-page-id]="page.pageId"
                      >
                        <div class="igw-card-head">
                          @if (avatarUrl(page); as avatar) {
                            <img
                              class="igw-avatar"
                              [src]="avatar"
                              alt=""
                              (error)="markAvatarBroken(page.pageId)"
                            />
                          } @else {
                            <div class="igw-avatar-fallback" aria-hidden="true">
                              {{ pageInitial(page) }}
                            </div>
                          }
                          <div class="igw-stack igw-card-meta">
                            <span class="igw-b igw-wrap">
                              @if (page.hasInstagram) {
                                {{
                                  page.instagramUsername
                                    ? '@' + page.instagramUsername
                                    : page.instagramName || page.pageName
                                }}
                              } @else {
                                {{ page.pageName }}
                              }
                            </span>
                            <span class="igw-sm z-muted igw-wrap">
                              @if (page.hasInstagram && page.instagramName) {
                                {{ page.instagramName }} ·
                              }
                              Facebook-Seite: {{ page.pageName }}
                              @if (page.followersCount !== undefined) {
                                · {{ formatCount(page.followersCount) }} Follower
                              }
                            </span>
                          </div>
                        </div>

                        <div class="igw-targets">
                          @if (page.hasInstagram) {
                            <div class="igw-target">
                              <z-checkbox
                                [checked]="isSelected(page.pageId, 'instagram')"
                                [disabled]="page.alreadyConnectedInstagram"
                                [ariaLabel]="instagramCheckboxLabel(page)"
                                (checkedChange)="toggleTarget(page.pageId, 'instagram', $event)"
                              />
                              <span class="igw-sm igw-target-meta igw-wrap">
                                <strong>Instagram Business</strong>
                                @if (page.instagramUsername) {
                                  (@{{ page.instagramUsername }})
                                }
                              </span>
                              @if (page.alreadyConnectedInstagram) {
                                <z-badge status="success" dot>Bereits verbunden</z-badge>
                              }
                            </div>
                          }
                          <div class="igw-target">
                            <z-checkbox
                              [checked]="isSelected(page.pageId, 'page')"
                              [disabled]="page.alreadyConnectedPage"
                              [ariaLabel]="'Facebook-Seite ' + page.pageName + ' verbinden'"
                              (checkedChange)="toggleTarget(page.pageId, 'page', $event)"
                            />
                            <span class="igw-sm igw-target-meta igw-wrap">
                              <strong>Facebook-Seite</strong> ({{ page.pageName }})
                            </span>
                            @if (page.alreadyConnectedPage) {
                              <z-badge status="success" dot>Bereits verbunden</z-badge>
                            }
                          </div>
                        </div>
                      </li>
                    }
                  </ul>

                  @if (connectError()) {
                    <z-alert role="alert" status="danger" title="Verbindung fehlgeschlagen" icon="error">
                      {{ connectError() }}
                    </z-alert>
                  }

                  <div class="igw-row">
                    <button
                      zBtn="primary"
                      type="button"
                      data-testid="ig-connect-selected-btn"
                      [disabled]="selectedCount() === 0 || connecting()"
                      [loading]="connecting()"
                      (click)="connectSelected(token)"
                    >
                      Ausgewählte Konten verbinden ({{ selectedCount() }})
                    </button>
                    <button
                      zBtn="ghost"
                      type="button"
                      data-testid="ig-cancel-discovery-btn"
                      [disabled]="connecting()"
                      (click)="cancelDiscovery()"
                    >
                      Abbrechen
                    </button>
                  </div>
                }
              }
            </section>
          }
        }
      }
    </div>
  `,
})
export class InstagramOneClickWizard implements OnInit {
  private readonly api = inject(Api);
  private readonly toast = inject(ZToast);
  private readonly destroyRef = inject(DestroyRef);
  private readonly injector = inject(Injector);
  private readonly navigate = inject(IG_OAUTH_NAVIGATE);

  private readonly step3Heading = viewChild<ElementRef<HTMLElement>>('step3Heading');
  private readonly oneClickBtn = viewChild<ElementRef<HTMLButtonElement>>('oneClickBtn');
  private readonly connectSummaryRef = viewChild('connectSummaryRef', {
    read: ElementRef<HTMLElement>,
  });

  readonly isAdmin = input<boolean>(false);
  readonly discoveryToken = input<string | null>(null);

  readonly accountsConnected = output<PlatformAccount[]>();
  readonly discoveryCleared = output<void>();
  readonly openManualFallback = output<void>();
  readonly oauthClientSaved = output<OAuthClientInfo>();

  protected readonly metaPlatform = META_PLATFORM;
  protected readonly devPortalUrl = META_DEV_PORTAL_URL;
  protected readonly formatCount = formatNumber;

  protected readonly status = signal<InstagramOneClickStatus | null>(null);
  protected readonly loadingStatus = signal(true);
  protected readonly statusError = signal('');
  protected readonly step1Expanded = signal(true);
  protected readonly copyFeedback = signal('');

  protected readonly autoConnectSingle = signal(true);
  protected readonly starting = signal(false);
  protected readonly startError = signal('');

  protected readonly discovery = signal<InstagramDiscoverySession | null>(null);
  protected readonly loadingDiscovery = signal(false);
  protected readonly discoveryError = signal('');
  protected readonly selectedKeys = signal<Set<string>>(new Set());
  protected readonly brokenAvatars = signal<Set<string>>(new Set());
  protected readonly connecting = signal(false);
  protected readonly connectError = signal('');
  protected readonly connectSummary = signal('');

  private statusAbort?: AbortController;
  private discoveryAbort?: AbortController;
  private initializedStep1 = false;
  private destroyed = false;

  protected readonly redirectUri = computed(
    () => this.status()?.redirectUri || `${browserOrigin()}/api/oauth/meta/callback`,
  );

  protected readonly redirectHint = computed(() =>
    redirectWarning(this.redirectUri(), browserOrigin()),
  );

  protected readonly oauthClientInfo = computed<OAuthClientInfo | null>(() => {
    const st = this.status();
    if (!st) {
      return null;
    }
    return {
      clientId: st.appId ?? '',
      configured: st.appConfigured,
      redirectUri: '',
    };
  });

  protected readonly instagramCountLabel = computed(() => {
    const n = this.status()?.connectedInstagramCount ?? 0;
    return n === 1 ? '1 Instagram-Konto' : `${n} Instagram-Konten`;
  });

  protected readonly facebookCountLabel = computed(() => {
    const n = this.status()?.connectedFacebookCount ?? 0;
    return n === 1 ? '1 Facebook-Seite' : `${n} Facebook-Seiten`;
  });

  protected readonly step2Done = computed(() => {
    const st = this.status();
    return Boolean(
      st && st.appConfigured && (st.connectedInstagramCount > 0 || st.connectedFacebookCount > 0),
    );
  });

  protected readonly selectedCount = computed(() => this.selectedKeys().size);

  constructor() {
    effect(() => {
      const token = this.discoveryToken()?.trim() || null;
      const admin = this.isAdmin();
      if (!token || !admin) {
        this.discoveryAbort?.abort();
        this.discovery.set(null);
        this.discoveryError.set('');
        this.selectedKeys.set(new Set());
        this.loadingDiscovery.set(false);
        return;
      }
      void this.loadDiscovery(token);
    });
  }

  ngOnInit(): void {
    this.destroyRef.onDestroy(() => {
      this.destroyed = true;
      this.statusAbort?.abort();
      this.discoveryAbort?.abort();
    });
    void this.loadStatus();
  }

  protected async loadStatus(silent = false): Promise<void> {
    this.statusAbort?.abort();
    const abort = new AbortController();
    this.statusAbort = abort;
    if (!silent) {
      this.loadingStatus.set(true);
      this.statusError.set('');
    }
    try {
      const st = await this.api.instagramStatus(abort.signal);
      if (abort.signal.aborted) {
        return;
      }
      this.status.set(st);
      if (!this.initializedStep1) {
        this.step1Expanded.set(!st.appConfigured);
        this.initializedStep1 = true;
      }
    } catch (e) {
      if (!abort.signal.aborted && !silent) {
        this.statusError.set(errorMessage(e));
      }
    } finally {
      if (!abort.signal.aborted && !silent) {
        this.loadingStatus.set(false);
      }
    }
  }

  protected onOAuthClientSaved(info: OAuthClientInfo): void {
    this.status.update((prev) =>
      prev
        ? {
            ...prev,
            appConfigured: info.configured,
            appId: info.clientId,
            redirectUri: info.redirectUri || prev.redirectUri,
          }
        : {
            appConfigured: info.configured,
            appId: info.clientId,
            redirectUri: info.redirectUri,
            publicMediaReady: false,
            connectedInstagramCount: 0,
            connectedFacebookCount: 0,
            accounts: [],
          },
    );
    this.step1Expanded.set(!info.configured);
    this.initializedStep1 = true;
    this.oauthClientSaved.emit(info);
    this.focusAfterRender(() => this.oneClickBtn()?.nativeElement);
    void this.loadStatus(true);
  }

  protected async copyRedirectUri(): Promise<void> {
    const uri = this.redirectUri();
    try {
      const clipboard = globalThis.navigator?.clipboard;
      if (!clipboard?.writeText) {
        this.copyFeedback.set('Bitte kopiere die Redirect-URL manuell aus dem Eingabefeld.');
        return;
      }
      await clipboard.writeText(uri);
      this.copyFeedback.set('Redirect-URL kopiert.');
    } catch {
      this.copyFeedback.set('Kopieren fehlgeschlagen. Bitte manuell kopieren.');
    }
  }

  protected async startDiscover(): Promise<void> {
    if (this.starting() || !this.status()?.appConfigured) {
      return;
    }
    this.starting.set(true);
    this.startError.set('');
    this.connectSummary.set('');
    try {
      const { authorizeUrl } = await this.api.startInstagramDiscover(this.autoConnectSingle());
      if (this.destroyed) {
        return;
      }
      if (!isSafeOAuthUrl(authorizeUrl)) {
        this.startError.set('Die erhaltene Anmelde-URL ist ungültig.');
        return;
      }
      this.navigate(authorizeUrl);
    } catch (e) {
      if (!this.destroyed) {
        this.startError.set(errorMessage(e));
      }
    } finally {
      if (!this.destroyed) {
        this.starting.set(false);
      }
    }
  }

  protected async retryDiscover(): Promise<void> {
    this.discoveryCleared.emit();
    await this.startDiscover();
  }

  protected cancelDiscovery(): void {
    this.discoveryError.set('');
    this.connectError.set('');
    this.discoveryCleared.emit();
  }

  protected avatarUrl(page: InstagramDiscoverPage): string | null {
    if (this.brokenAvatars().has(page.pageId)) {
      return null;
    }
    return safeHttpsUrl(page.profilePictureUrl);
  }

  protected markAvatarBroken(pageId: string): void {
    this.brokenAvatars.update((prev) => {
      const next = new Set(prev);
      next.add(pageId);
      return next;
    });
  }

  protected pageInitial(page: InstagramDiscoverPage): string {
    const label = page.instagramUsername || page.instagramName || page.pageName || 'M';
    return label.slice(0, 1).toUpperCase();
  }

  protected instagramCheckboxLabel(page: InstagramDiscoverPage): string {
    const name = page.instagramUsername ? `@${page.instagramUsername}` : page.pageName;
    return `Instagram Business ${name} verbinden`;
  }

  protected isSelected(pageId: string, target: 'instagram' | 'page'): boolean {
    return this.selectedKeys().has(selectionKey(pageId, target));
  }

  protected toggleTarget(pageId: string, target: 'instagram' | 'page', checked: boolean): void {
    const key = selectionKey(pageId, target);
    this.selectedKeys.update((prev) => {
      const next = new Set(prev);
      if (checked) {
        next.add(key);
      } else {
        next.delete(key);
      }
      return next;
    });
  }

  protected async connectSelected(token: string): Promise<void> {
    const session = this.discovery();
    if (!session || this.connecting() || this.selectedKeys().size === 0) {
      return;
    }
    const items: InstagramConnectItem[] = [];
    const selected = this.selectedKeys();
    for (const page of session.pages) {
      if (
        page.hasInstagram &&
        !page.alreadyConnectedInstagram &&
        selected.has(selectionKey(page.pageId, 'instagram'))
      ) {
        const imageUrl = safeHttpsUrl(page.profilePictureUrl) ?? undefined;
        items.push({
          pageId: page.pageId,
          target: 'instagram',
          displayName: page.instagramUsername
            ? `@${page.instagramUsername}`
            : page.instagramName || page.pageName,
          ...(imageUrl ? { imageUrl } : {}),
        });
      }
      if (!page.alreadyConnectedPage && selected.has(selectionKey(page.pageId, 'page'))) {
        items.push({
          pageId: page.pageId,
          target: 'page',
          displayName: page.pageName,
        });
      }
    }
    if (items.length === 0) {
      return;
    }
    this.connecting.set(true);
    this.connectError.set('');
    try {
      const res = await this.api.connectInstagramAccounts({ discoveryToken: token, items });
      if (this.destroyed) {
        return;
      }
      const created = res.accounts.length;
      const skipped = res.skipped.length;
      const summary =
        skipped > 0
          ? `${created} ${created === 1 ? 'Konto' : 'Konten'} verbunden, ${skipped} übersprungen.`
          : `${created} ${created === 1 ? 'Konto' : 'Konten'} erfolgreich verbunden.`;
      this.connectSummary.set(summary);
      this.toast.success(summary);
      this.accountsConnected.emit(res.accounts);
      this.discoveryCleared.emit();
      this.focusAfterRender(() => this.connectSummaryRef()?.nativeElement);
      void this.loadStatus(true);
    } catch (e) {
      if (!this.destroyed) {
        this.connectError.set(errorMessage(e));
      }
    } finally {
      if (!this.destroyed) {
        this.connecting.set(false);
      }
    }
  }

  private async loadDiscovery(token: string): Promise<void> {
    this.discoveryAbort?.abort();
    const abort = new AbortController();
    this.discoveryAbort = abort;
    this.loadingDiscovery.set(true);
    this.discoveryError.set('');
    this.connectError.set('');
    this.brokenAvatars.set(new Set());
    try {
      const session = await this.api.getInstagramDiscovery(token, abort.signal);
      if (abort.signal.aborted) {
        return;
      }
      this.discovery.set(session);
      const defaults = new Set<string>();
      for (const page of session.pages) {
        if (page.hasInstagram && !page.alreadyConnectedInstagram) {
          defaults.add(selectionKey(page.pageId, 'instagram'));
        }
      }
      this.selectedKeys.set(defaults);
      this.focusAfterRender(() => this.step3Heading()?.nativeElement);
    } catch (e) {
      if (!abort.signal.aborted) {
        this.discovery.set(null);
        this.discoveryError.set(errorMessage(e));
        this.focusAfterRender(() => this.step3Heading()?.nativeElement);
      }
    } finally {
      if (!abort.signal.aborted) {
        this.loadingDiscovery.set(false);
      }
    }
  }

  private focusAfterRender(target: () => HTMLElement | undefined): void {
    afterNextRender(
      () => {
        if (!this.destroyed) {
          target()?.focus();
        }
      },
      { injector: this.injector },
    );
  }
}
