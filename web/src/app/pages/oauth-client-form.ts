import { Component, inject, input, linkedSignal, output, signal } from '@angular/core';
import { ZAlert, ZBadge, ZButton, ZField, ZIcon, ZInput, ZToast } from 'zenit-ui';
import { Api } from '../core/api';
import { errorMessage } from '../core/api-client';
import { OAuthClientInfo, PlatformInfo } from '../core/models';
import { guideRef, platformSetup } from './account-setup';

/**
 * Warns when the redirect URI the server builds from ZENITCAST_PUBLIC_URL
 * does not fit the address in the browser (`origin`), or uses plain HTTP
 * for a host other than localhost. Returns '' when there is nothing to say.
 * Only a hint: connecting stays possible.
 */
export function redirectWarning(redirectUri: string, origin: string): string {
  let url: URL;
  try {
    url = new URL(redirectUri);
  } catch {
    return '';
  }
  const out: string[] = [];
  if (origin && url.origin !== origin) {
    out.push(
      `Du nutzt ZenitCast unter ${origin}, die Redirect-URL zeigt auf ${url.origin}. ` +
        'Setz ZENITCAST_PUBLIC_URL bzw. publicUrl auf die Adresse, die du im Browser nutzt.',
    );
  }
  if (url.protocol === 'http:' && url.hostname !== 'localhost' && url.hostname !== '127.0.0.1') {
    out.push('Die Redirect-URL nutzt http://. LinkedIn, X, Meta und TikTok verlangen HTTPS.');
  }
  return out.join(' ');
}

/** The address of the app in the browser. */
export function browserOrigin(): string {
  return globalThis.location?.origin ?? '';
}

/** Client ID and secret of the own OAuth app of one platform (admin). The secret is write-only. */
@Component({
  selector: 'app-oauth-client-form',
  imports: [ZAlert, ZBadge, ZButton, ZField, ZIcon, ZInput],
  template: `
    <form class="app-form" novalidate (submit)="$event.preventDefault(); save()">
      <div class="app-row">
        <h3 class="app-subheading">{{ platform().displayName }}</h3>
        @if (client()?.configured) {
          <z-badge status="success" dot>Eingerichtet</z-badge>
        } @else if (loadFailed()) {
          <z-badge status="neutral" dot>Nicht geladen</z-badge>
        } @else {
          <z-badge status="warning" dot>Fehlt</z-badge>
        }
      </div>
      @if (client()?.redirectUri; as uri) {
        <z-field
          label="Redirect-URL"
          [for]="id('redirect')"
          hint="Trage diese Adresse in deiner App beim Anbieter als Redirect- bzw. Callback-URL ein."
        >
          <div class="app-copy-row">
            <input zInput mono readonly [id]="id('redirect')" [value]="uri" />
            <button
              zBtn="secondary"
              size="sm"
              type="button"
              [attr.aria-label]="'Redirect-URL für ' + platform().displayName + ' kopieren'"
              (click)="copyRedirectUri(uri)"
            >
              <z-icon name="content_copy" size="sm" />
              Kopieren
            </button>
          </div>
        </z-field>
        @if (warning(uri); as text) {
          <z-alert status="warning" title="Prüfe die Redirect-URL" icon="warning">
            {{ text }}
          </z-alert>
        }
      }
      <z-field label="Client-ID" [for]="id('client-id')" [error]="idError()">
        <input
          zInput
          mono
          autocomplete="off"
          [id]="id('client-id')"
          [invalid]="!!idError()"
          [value]="clientId()"
          (input)="clientId.set($any($event.target).value)"
        />
      </z-field>
      <z-field
        label="Client-Secret"
        [for]="id('client-secret')"
        [hint]="
          client()?.configured
            ? 'Ist gespeichert und wird nie angezeigt. Leer lassen, um es zu behalten.'
            : 'Wird verschlüsselt gespeichert und nie wieder angezeigt.'
        "
      >
        <input
          zInput
          mono
          type="password"
          autocomplete="new-password"
          [id]="id('client-secret')"
          [value]="clientSecret()"
          (input)="clientSecret.set($any($event.target).value)"
        />
      </z-field>
      <p class="app-text z-muted">
        Anleitung: <span class="z-mono">{{ guide() }}</span>
      </p>
      @if (error()) {
        <span class="z-field__error" role="alert">{{ error() }}</span>
      }
      <div>
        <button zBtn="secondary" type="submit" [loading]="busy()">
          App von {{ platform().displayName }} speichern
        </button>
      </div>
    </form>
  `,
})
export class OAuthClientForm {
  private readonly api = inject(Api);
  private readonly toast = inject(ZToast);

  readonly platform = input.required<PlatformInfo>();
  readonly client = input<OAuthClientInfo | null>(null);
  /** The state of the app could not be loaded: it is unknown, not missing. */
  readonly loadFailed = input(false);
  /** Prefix for DOM ids so multiple instances for the same platform never collide. */
  readonly idPrefix = input('oauth');
  readonly saved = output<OAuthClientInfo>();

  protected readonly clientId = linkedSignal(() => this.client()?.clientId ?? '');
  protected readonly clientSecret = signal('');
  protected readonly idError = signal('');
  protected readonly error = signal('');
  protected readonly busy = signal(false);

  protected warning(uri: string): string {
    return redirectWarning(uri, browserOrigin());
  }

  protected id(part: string): string {
    return `${this.idPrefix()}-${this.platform().id}-${part}`;
  }

  protected guide(): string {
    const p = this.platform();
    return guideRef(platformSetup(p.id, p.auth));
  }

  protected async copyRedirectUri(uri: string): Promise<void> {
    try {
      const writeText = globalThis.navigator?.clipboard?.writeText;
      if (typeof writeText !== 'function') {
        throw new Error('clipboard unavailable');
      }
      await writeText.call(globalThis.navigator.clipboard, uri);
      this.toast.success('Redirect-URL kopiert');
    } catch {
      this.toast.error('Redirect-URL konnte nicht automatisch kopiert werden.');
    }
  }

  protected async save(): Promise<void> {
    const clientId = this.clientId().trim();
    if (!clientId) {
      this.idError.set('Gib die Client-ID deiner App ein.');
      return;
    }
    this.idError.set('');
    const secret = this.clientSecret().trim();
    if (!secret && !this.client()?.configured) {
      this.error.set('Gib das Client-Secret deiner App ein.');
      return;
    }
    this.error.set('');
    this.busy.set(true);
    try {
      const info = await this.api.saveOAuthClient(this.platform().id, {
        clientId,
        ...(secret ? { clientSecret: secret } : {}),
      });
      this.clientSecret.set('');
      this.toast.success(`App für ${this.platform().displayName} gespeichert`);
      this.saved.emit(info);
    } catch (e) {
      this.error.set(errorMessage(e));
    } finally {
      this.busy.set(false);
    }
  }
}
