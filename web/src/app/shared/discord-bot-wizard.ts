import {
  Component,
  DestroyRef,
  ElementRef,
  Injector,
  OnInit,
  afterNextRender,
  computed,
  inject,
  input,
  output,
  signal,
  viewChild,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZCheckbox,
  ZDialog,
  ZDisclosure,
  ZField,
  ZInput,
  ZSegment,
  ZSegmentOption,
  ZSelect,
  ZToast,
  ZToggle,
} from 'zenit-ui';
import { Api } from '../core/api';
import { errorMessage } from '../core/api-client';
import { BadgeStatus, formatDateTime, formatDuration, splitList } from '../core/format';
import {
  DiscordBotConfigInput,
  DiscordBotStatus,
  DiscordChannel,
  DiscordChannelConnectItem,
  DiscordChannelTestResult,
  DiscordChannelType,
  DiscordCommandSyncResult,
  DiscordForumTag,
  DiscordGuild,
  PlatformAccount,
} from '../core/models';
import { Loading } from './loading';

type ChannelFilter = 'all' | DiscordChannelType;

const CHANNEL_FILTERS: ZSegmentOption[] = [
  { value: 'all', label: 'Alle' },
  { value: 'text', label: 'Text' },
  { value: 'announcement', label: 'Announcement' },
  { value: 'forum', label: 'Forum' },
];

const SYNC_SCOPES: ZSegmentOption[] = [
  { value: 'global', label: 'Global' },
  { value: 'guild', label: 'Aktueller Server' },
];

const CHANNEL_PREFIX: Record<DiscordChannelType, string> = {
  text: '#',
  announcement: '📢',
  forum: '💬',
};

const CHANNEL_TYPE_LABEL: Record<DiscordChannelType, string> = {
  text: 'Text',
  announcement: 'Announcement',
  forum: 'Forum',
};

const DISCORD_DEV_PORTAL_URL = 'https://discord.com/developers/applications';

const SLASH_COMMANDS: readonly { command: string; description: string }[] = [
  { command: '/zenitcast status', description: 'Ideen, Review, geplante Beiträge & Autopilot' },
  { command: '/zenitcast queue', description: 'Bis zu 5 Entwürfe, die auf Freigabe warten' },
  { command: '/zenitcast next', description: 'Die nächsten 5 geplanten Veröffentlichungen' },
  { command: '/zenitcast idea', description: 'Neue Content-Idee mit Thema anlegen' },
  { command: '/zenitcast help', description: 'Kurzübersicht aller ZenitCast-Befehle' },
  { command: '/zenitcast hilfe', description: 'Community-Hilfe und weiterführende Links anzeigen' },
  { command: '/zenitcast gutschein', description: 'Aktiven Community-Gutschein abrufen' },
  { command: '/zenitcast tarife', description: 'Aktuelle Tarife und Leistungen anzeigen' },
  { command: '/zenitcast support', description: 'Support-Kontakt und Ticket-Hinweise anzeigen' },
];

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

/**
 * Zero-friction 3-step Discord Bot setup wizard:
 * 1. Connect Bot (App ID, write-only token & optional public key; read-only card for non-admins)
 * 2. Invite Bot to Discord server (1 click)
 * 3. Multi-select channels with permission badges, quick toggles & inline test message
 * Plus collapsible Bot-Extras for Slash-Command sync & team review configuration.
 */
@Component({
  selector: 'app-discord-bot-wizard',
  imports: [
    Loading,
    ZAlert,
    ZBadge,
    ZButton,
    ZCheckbox,
    ZDisclosure,
    ZField,
    ZInput,
    ZSegment,
    ZSelect,
    ZToggle,
  ],
  styles: [
    `
      .dbw-root,
      .dbw-step,
      .dbw-stepper,
      .dbw-cmd-list,
      .dbw-stack,
      .dbw-channel-list,
      .dbw-empty-state {
        display: grid;
        min-width: 0;
      }
      .dbw-root {
        gap: var(--space-5);
      }
      .dbw-root .app-form,
      .dbw-root .app-row > z-field,
      .dbw-stack > * {
        min-width: 0;
      }
      .dbw-stack {
        gap: var(--space-1);
      }
      .dbw-g2 {
        gap: var(--space-2);
      }
      .dbw-g3 {
        gap: var(--space-3);
      }
      .dbw-m0 {
        margin: 0;
      }
      .dbw-b {
        font-weight: 600;
      }
      .dbw-wrap {
        overflow-wrap: anywhere;
      }
      .dbw-sm {
        font-size: 0.875rem;
      }
      .dbw-xs {
        font-size: 0.75rem;
      }
      .dbw-box {
        padding: var(--space-3);
        border: 0.0625rem solid var(--border);
        border-radius: var(--radius-sm);
        background: var(--surface);
        min-width: 0;
      }
      .dbw-step {
        gap: var(--space-4);
        padding: var(--space-4);
        border: 0.0625rem solid var(--border);
        border-radius: var(--radius-md);
        background: var(--surface-raised);
      }
      .dbw-stepper,
      .dbw-cmd-list {
        list-style: none;
        padding: 0;
      }
      .dbw-stepper {
        grid-template-columns: repeat(3, minmax(0, 1fr));
        gap: var(--space-2);
      }
      .dbw-cmd-list {
        gap: var(--space-1);
      }
      .dbw-cmd-item {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-1) var(--space-2);
        align-items: baseline;
      }
      .dbw-cmd-item > code {
        font-family: var(--font-mono);
      }
      .dbw-stepper-item {
        display: flex;
        align-items: center;
        gap: var(--space-2);
        padding-block: var(--space-2);
        color: var(--text-muted);
      }
      .dbw-active,
      .dbw-tag-chip[aria-pressed='true'] {
        border-color: var(--accent);
        background: var(--accent-subtle);
      }
      .dbw-done {
        border-color: var(--success);
        background: var(--success-subtle);
      }
      .dbw-active,
      .dbw-done,
      .dbw-num,
      .dbw-avatar-fallback,
      .dbw-tag-chip {
        color: var(--text);
      }
      .dbw-num,
      .dbw-avatar,
      .dbw-avatar-fallback {
        border: 0.0625rem solid var(--border);
        border-radius: var(--radius-full);
        flex-shrink: 0;
      }
      .dbw-num,
      .dbw-avatar-fallback {
        display: grid;
        place-items: center;
        font-weight: 600;
      }
      .dbw-num {
        inline-size: var(--space-5);
        block-size: var(--space-5);
        font-size: 0.875rem;
        background: var(--surface-raised);
      }
      .dbw-avatar,
      .dbw-avatar-fallback {
        inline-size: 2.5rem;
        block-size: 2.5rem;
      }
      .dbw-avatar {
        object-fit: cover;
      }
      .dbw-avatar-fallback {
        background: var(--accent-subtle);
      }
      .dbw-between {
        justify-content: space-between;
        min-width: 0;
      }
      .dbw-step-title {
        font-size: 1.05rem;
        flex: 1 1 12rem;
        min-width: 0;
      }
      .dbw-guide {
        padding-inline-start: var(--space-5);
      }
      .dbw-row {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: var(--space-3);
      }
      .dbw-bot-meta {
        flex: 1 1 14rem;
      }
      .dbw-copy-row {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: end;
        min-width: 0;
      }
      .dbw-copy-row > z-field {
        flex: 1 1 18rem;
        min-width: 0;
      }
      .dbw-meter,
      .dbw-meter-fill {
        border-radius: var(--radius-full);
      }
      .dbw-meter {
        inline-size: 100%;
        block-size: var(--space-2);
        background: var(--surface-raised);
        border: 0.0625rem solid var(--border);
        overflow: hidden;
      }
      .dbw-meter-fill {
        block-size: 100%;
        background: var(--success);
        transition: inline-size 160ms ease;
      }
      .dbw-meter-fill--warn {
        background: var(--warning);
      }
      .dbw-meter-fill--none {
        background: var(--danger);
      }
      .dbw-channel-list {
        list-style: none;
        padding: var(--space-1);
        gap: var(--space-2);
        max-block-size: 26rem;
        overflow-y: auto;
      }
      .dbw-ch-main,
      .dbw-ch-left {
        display: flex;
        align-items: flex-start;
      }
      .dbw-ch-main {
        flex-wrap: wrap;
        justify-content: space-between;
        gap: var(--space-3);
      }
      .dbw-ch-left {
        gap: var(--space-2);
        flex: 1 1 16rem;
        min-width: 0;
      }
      .dbw-toggle-row > z-toggle {
        flex-shrink: 0;
      }
      .dbw-toggle-label {
        gap: 0.125rem;
        flex: 1 1 12rem;
      }
      .dbw-tag-chip {
        display: inline-flex;
        align-items: center;
        gap: var(--space-1);
        min-block-size: var(--control-sm);
        border: 0.0625rem solid var(--border-control);
        border-radius: var(--radius-full);
        background: var(--surface-raised);
        padding: var(--space-1) var(--space-3);
        font: inherit;
        cursor: pointer;
      }
      .dbw-tag-chip:hover {
        background: var(--surface-hover);
      }
      .dbw-sub {
        font-size: 0.95rem;
      }
      .dbw-ok {
        color: var(--success);
      }
      .dbw-err {
        color: var(--danger);
      }
      .dbw-empty-state {
        gap: var(--space-3);
        padding: var(--space-4);
        border: 0.0625rem dashed var(--border-control);
        border-radius: var(--radius-sm);
        background: var(--surface);
        justify-items: start;
      }
      .dbw-focus:focus {
        outline: none;
      }
      .dbw-tag-chip:focus-visible,
      .dbw-focus:focus-visible {
        outline: 0.125rem solid var(--focus);
        outline-offset: 0.125rem;
      }
      .dbw-focus:focus-visible {
        border-radius: var(--radius-sm);
      }
      @media (width < 32rem) {
        .dbw-root {
          gap: var(--space-4);
        }
        .dbw-stepper {
          grid-template-columns: minmax(0, 1fr);
        }
        .dbw-step,
        .dbw-empty-state {
          padding: var(--space-3);
          gap: var(--space-3);
        }
        .dbw-copy-row,
        .dbw-row,
        .dbw-ch-main {
          flex-direction: column;
          align-items: stretch;
        }
        .dbw-copy-row > z-field,
        .dbw-ch-left {
          flex: 1 1 auto;
        }
        .dbw-copy-row > button,
        .dbw-row > button,
        .dbw-row > a,
        .dbw-ch-act > button {
          inline-size: 100%;
          justify-content: center;
        }
        .dbw-ch-main {
          gap: var(--space-2);
        }
        .dbw-ch-act {
          inline-size: 100%;
        }
        .dbw-channel-list {
          max-block-size: 22rem;
        }
        .dbw-empty-state {
          justify-items: stretch;
        }
      }
      @media (prefers-reduced-motion: reduce) {
        .dbw-meter-fill {
          transition: none;
        }
      }
    `,
  ],
  template: `
    <div class="dbw-root" data-testid="discord-bot-wizard">
      @if (loadingStatus()) {
        <app-loading label="Discord-Bot-Status wird geladen" />
      } @else if (statusError()) {
        <z-alert role="alert" status="danger" title="Bot-Status nicht geladen" icon="error">
          {{ statusError() }}
          <div>
            <button zBtn="secondary" size="sm" type="button" (click)="loadStatus()">
              Erneut versuchen
            </button>
          </div>
        </z-alert>
      } @else {
        @if (isAdmin()) {
          <ol class="dbw-stepper dbw-m0" aria-label="Einrichtungsfortschritt" data-testid="dbw-stepper">
            <li
              class="dbw-box dbw-stepper-item"
              [class.dbw-done]="step1Done()"
              [class.dbw-active]="!step1Done()"
              [attr.aria-current]="!step1Done() ? 'step' : null"
            >
              <span class="dbw-num" aria-hidden="true">{{ step1Done() ? '✓' : '1' }}</span>
              <span class="dbw-stack">
                <span class="dbw-sm dbw-b dbw-wrap">Bot verbinden</span>
                <span class="dbw-xs z-muted">{{ step1Done() ? 'Fertig' : 'Aktuell' }}</span>
              </span>
            </li>
            <li
              class="dbw-box dbw-stepper-item"
              [class.dbw-done]="step2Done()"
              [class.dbw-active]="step1Done() && !step2Done()"
              [attr.aria-current]="step1Done() && !step2Done() ? 'step' : null"
            >
              <span class="dbw-num" aria-hidden="true">{{ step2Done() ? '✓' : '2' }}</span>
              <span class="dbw-stack">
                <span class="dbw-sm dbw-b dbw-wrap">Server einladen</span>
                <span class="dbw-xs z-muted">
                  {{ step2Done() ? 'Fertig' : step1Done() ? 'Aktuell' : 'Offen' }}
                </span>
              </span>
            </li>
            <li
              class="dbw-box dbw-stepper-item"
              [class.dbw-done]="step3Done()"
              [class.dbw-active]="step2Done() && !step3Done()"
              [attr.aria-current]="step2Done() && !step3Done() ? 'step' : null"
            >
              <span class="dbw-num" aria-hidden="true">{{ step3Done() ? '✓' : '3' }}</span>
              <span class="dbw-stack">
                <span class="dbw-sm dbw-b dbw-wrap">Kanäle verbinden</span>
                <span class="dbw-xs z-muted">
                  @if (step3Done()) {
                    {{ connectedCount() === 1 ? '1 verbunden' : connectedCount() + ' verbunden' }}
                  } @else if (step2Done()) {
                    Aktuell
                  } @else {
                    Offen
                  }
                </span>
              </span>
            </li>
          </ol>
        }

        <!-- Schritt 1: Bot verbinden / Read-only Status für Nicht-Admins -->
        <section class="dbw-step" aria-labelledby="dbw-step1-heading">
          <div class="z-cluster dbw-between">
            <h3 class="dbw-step-title dbw-m0 dbw-b dbw-wrap" id="dbw-step1-heading">
              {{
                isAdmin() ? 'Schritt 1 — Bot einmalig verbinden (~30 Sek.)' : 'Discord-Bot-Status'
              }}
            </h3>
            @if (status()?.configured) {
              <z-badge status="success" dot>Verbunden</z-badge>
            } @else {
              <z-badge status="neutral" dot>Nicht eingerichtet</z-badge>
            }
          </div>

          @if (status()?.lastError; as err) {
            <z-alert role="alert" status="warning" title="Letzter Verbindungsfehler" icon="warning">
              {{ err }}
            </z-alert>
          }

          @if (status(); as st) {
            <div class="dbw-box dbw-row" data-testid="discord-bot-status-card">
              @if (safeUrl(st.botUser?.avatarUrl); as avatar) {
                <img class="dbw-avatar" [src]="avatar" alt="" />
              } @else {
                <div class="dbw-avatar-fallback" aria-hidden="true">{{ botInitial() }}</div>
              }
              <div class="dbw-stack dbw-bot-meta">
                <span class="dbw-b dbw-wrap">
                  @if (st.configured) {
                    {{ st.botUser?.globalName || st.botUser?.username || 'Discord-Bot' }}
                  } @else {
                    Noch kein Discord-Bot verbunden
                  }
                </span>
                <div class="z-cluster">
                  @if (st.configured) {
                    <z-badge status="info">{{ guildCountLabel() }}</z-badge>
                  }
                  <z-badge [status]="st.interactionsConfigured ? 'success' : 'neutral'" dot>
                    {{
                      st.interactionsConfigured
                        ? 'Interactions aktiv'
                        : 'Interactions nicht konfiguriert'
                    }}
                  </z-badge>
                  @if (st.commandsSyncedAt) {
                    <z-badge status="neutral">
                      Commands: {{ formatDate(st.commandsSyncedAt) }}
                    </z-badge>
                  }
                </div>
              </div>
            </div>
          }

          @if (!isAdmin()) {
            <p class="dbw-m0 z-muted">
              Nur Admins können Bot-Token, Public Key und Kanal-Verbindungen verwalten.
            </p>
          } @else {
            <ol class="dbw-stack dbw-guide dbw-m0 z-muted">
              <li>
                Öffne das
                <a [href]="devPortalUrl" target="_blank" rel="noopener noreferrer"
                  >Discord Developer Portal</a
                >
                und wähle oder erstelle deine App.
              </li>
              <li>
                Kopiere die <strong>Application ID</strong> (General Information) sowie das
                <strong>Bot-Token</strong> (Reiter „Bot“).
              </li>
              <li>
                Optional für Slash-Commands &amp; Team-Review: Trage den
                <strong>Public Key</strong> ein und hinterlege die Interactions Endpoint URL unten.
              </li>
            </ol>

            <div class="dbw-copy-row">
              <z-field
                label="Interactions Endpoint URL"
                for="dbw-interactions-url"
                hint="Trage diese Adresse in Discord unter General Information → Interactions Endpoint URL ein."
              >
                <input zInput mono readonly id="dbw-interactions-url" [value]="interactionsUrl()" />
              </z-field>
              <button
                zBtn="secondary"
                type="button"
                (click)="copyInteractionsUrl()"
                [attr.aria-label]="'Interactions Endpoint URL kopieren'"
              >
                Kopieren
              </button>
            </div>
            @if (copyFeedback()) {
              <p class="dbw-m0 z-muted" role="status" aria-live="polite">{{ copyFeedback() }}</p>
            }

            @if (deleteFeedback()) {
              <z-alert role="status" aria-live="polite" status="info" title="Bot entfernt">
                {{ deleteFeedback() }}
              </z-alert>
            }

            <form class="app-form" novalidate (submit)="$event.preventDefault(); saveConfig()">
              <z-field
                label="Application ID"
                for="dbw-app-id"
                hint="Numerische ID deiner Discord-App."
                [error]="configFieldErrors()['applicationId'] ?? ''"
              >
                <input
                  #appIdInput
                  zInput
                  mono
                  id="dbw-app-id"
                  autocomplete="off"
                  [invalid]="!!configFieldErrors()['applicationId']"
                  [value]="applicationId()"
                  (input)="
                    applicationId.set($any($event.target).value); clearConfigError('applicationId')
                  "
                />
              </z-field>

              <z-field
                label="Bot-Token"
                for="dbw-bot-token"
                [hint]="
                  status()?.configured
                    ? 'Gespeichertes Token bleibt erhalten, wenn dieses Feld leer bleibt.'
                    : 'Wird verschlüsselt gespeichert und nie wieder angezeigt.'
                "
                [error]="configFieldErrors()['botToken'] ?? ''"
              >
                <input
                  zInput
                  mono
                  id="dbw-bot-token"
                  type="password"
                  autocomplete="off"
                  [placeholder]="
                    status()?.configured
                      ? 'Leer lassen, um gespeichertes Token zu behalten'
                      : 'Bot-Token einfügen'
                  "
                  [invalid]="!!configFieldErrors()['botToken']"
                  [value]="botToken()"
                  (input)="botToken.set($any($event.target).value); clearConfigError('botToken')"
                />
              </z-field>

              <z-field
                label="Public Key (optional)"
                for="dbw-public-key"
                [hint]="
                  status()?.interactionsConfigured
                    ? 'Gespeicherter Public Key bleibt erhalten, wenn dieses Feld leer bleibt.'
                    : 'Nur für Slash-Commands (/zenitcast) & Team-Review per Interactions-Webhook.'
                "
                [error]="configFieldErrors()['publicKey'] ?? ''"
              >
                <input
                  zInput
                  mono
                  id="dbw-public-key"
                  type="password"
                  autocomplete="off"
                  [placeholder]="
                    status()?.interactionsConfigured
                      ? 'Leer lassen, um gespeicherten Public Key zu behalten'
                      : '64-stelliger Hex-Key (optional)'
                  "
                  [invalid]="!!configFieldErrors()['publicKey']"
                  [value]="publicKey()"
                  (input)="publicKey.set($any($event.target).value); clearConfigError('publicKey')"
                />
              </z-field>

              @if (configError()) {
                <span class="z-field__error" role="alert">{{ configError() }}</span>
              }

              <div class="dbw-row">
                <button
                  zBtn="primary"
                  type="submit"
                  [loading]="savingConfig()"
                  [disabled]="deletingConfig()"
                >
                  Speichern &amp; prüfen
                </button>
                @if (status()?.configured) {
                  <button
                    zBtn="secondary"
                    type="button"
                    [loading]="testingBot()"
                    [disabled]="deletingConfig()"
                    (click)="testConnection()"
                  >
                    Verbindung testen
                  </button>
                  <button
                    zBtn="ghost"
                    type="button"
                    [disabled]="deletingConfig()"
                    (click)="confirmDeleteConfig()"
                  >
                    Bot-Konfiguration entfernen
                  </button>
                }
              </div>
            </form>

            @if (testFeedback()) {
              <p
                class="dbw-m0 z-muted"
                [class.dbw-ok]="testOk() === true"
                [class.dbw-err]="testOk() === false"
                role="status"
                aria-live="polite"
              >
                {{ testFeedback() }}
              </p>
            }
          }
        </section>

        <!-- Schritt 2 & 3 + Extras: nur für Admins wenn Bot konfiguriert ist -->
        @if (isAdmin() && status()?.configured) {
          <section class="dbw-step" aria-labelledby="dbw-step2-heading">
            <div class="z-cluster dbw-between">
              <h3 class="dbw-step-title dbw-m0 dbw-b dbw-wrap" id="dbw-step2-heading">
                Schritt 2 — Bot auf Server einladen (1 Klick)
              </h3>
            </div>
            <p class="dbw-m0 z-muted">
              Erteile dem Bot mit einem Klick die minimal nötigen Kanal-Rechte auf deinem
              Discord-Server. Danach kannst du die Serverliste sofort aktualisieren.
            </p>
            <div class="dbw-row">
              @if (safeUrl(status()?.inviteUrl); as invite) {
                <a
                  zBtn="primary"
                  [href]="invite"
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  Bot auf Discord-Server einladen
                </a>
              }
              <button
                zBtn="secondary"
                type="button"
                [loading]="loadingGuilds()"
                (click)="loadGuilds()"
              >
                Server aktualisieren
              </button>
            </div>
          </section>

          <section class="dbw-step" aria-labelledby="dbw-step3-heading">
            <div class="z-cluster dbw-between">
              <h3 class="dbw-step-title dbw-m0 dbw-b dbw-wrap" id="dbw-step3-heading">
                Schritt 3 — Kanäle per 1 Klick verbinden (Multi-Select)
              </h3>
              @if (selectedChannelIds().size > 0) {
                <z-badge status="info">{{ selectedChannelIds().size }} ausgewählt</z-badge>
              }
            </div>

            @if (guildsError()) {
              <z-alert role="alert" status="danger" title="Server nicht geladen" icon="error">
                {{ guildsError() }}
              </z-alert>
            }

            @if (loadingGuilds() && guilds().length === 0) {
              <app-loading label="Discord-Server werden geladen" />
            } @else if (guilds().length === 0) {
              <p class="dbw-m0 z-muted">
                Der Bot ist noch auf keinem Server. Lade ihn in Schritt 2 ein und klicke dann auf
                „Server aktualisieren“.
              </p>
            } @else {
              <div class="dbw-stack dbw-g3">
                <z-field label="Discord-Server" for="dbw-guild">
                  <z-select>
                    <select
                      id="dbw-guild"
                      [value]="selectedGuildId()"
                      (change)="onGuildChange($any($event.target).value)"
                    >
                      @for (g of guilds(); track g.id) {
                        <option [value]="g.id" [selected]="g.id === selectedGuildId()">
                          {{ g.name }}
                        </option>
                      }
                    </select>
                  </z-select>
                </z-field>

                @if (channels().length > 0) {
                  <div class="app-row app-row--top">
                    <z-field label="Kanäle filtern" for="dbw-channel-search">
                      <input
                        #channelSearchInput
                        zInput
                        id="dbw-channel-search"
                        type="search"
                        placeholder="Kanalname, Kategorie oder Thema"
                        [value]="channelSearch()"
                        (input)="channelSearch.set($any($event.target).value)"
                      />
                    </z-field>
                  </div>

                  <z-segment
                    [options]="channelFilters"
                    [value]="channelTypeFilter()"
                    (valueChange)="onChannelFilterChange($event)"
                    ariaLabel="Kanaltyp filtern"
                  />
                }
              </div>

              @if (channelsError()) {
                <z-alert role="alert" status="danger" title="Kanäle nicht geladen" icon="error">
                  {{ channelsError() }}
                  <div class="dbw-row">
                    <button
                      zBtn="secondary"
                      size="sm"
                      type="button"
                      [loading]="loadingChannels()"
                      (click)="loadChannels(selectedGuildId())"
                    >
                      Erneut versuchen
                    </button>
                  </div>
                </z-alert>
              } @else if (loadingChannels()) {
                <app-loading label="Kanäle werden geladen" />
              } @else if (channels().length === 0) {
                <div class="dbw-empty-state" data-testid="dbw-empty-channels" role="status">
                  <p class="dbw-m0 dbw-b">Keine beschreibbaren Kanäle auf diesem Server gefunden</p>
                  <p class="dbw-m0 z-muted">
                    Auf diesem Server gibt es aktuell keine Text-, Announcement- oder Forum-Kanäle,
                    die der Bot sehen kann. Prüfe die Rollen- und Kanal-Rechte in Discord (z. B.
                    „Kanäle ansehen“ und „Nachrichten senden“) und aktualisiere die Liste.
                  </p>
                  <div class="dbw-row">
                    <button
                      zBtn="secondary"
                      size="sm"
                      type="button"
                      [loading]="loadingChannels()"
                      (click)="loadChannels(selectedGuildId())"
                    >
                      Kanäle aktualisieren
                    </button>
                  </div>
                </div>
              } @else {
                @if (publishableChannelsCount() === 0) {
                  <z-alert
                    role="status"
                    status="warning"
                    title="0 beschreibbare Kanäle auf diesem Server"
                    icon="warning"
                    data-testid="dbw-no-publishable-alert"
                  >
                    In keinem der {{ channels().length }} gefundenen Kanäle hat der Bot aktuell
                    Sende-Rechte. Prüfe die fehlenden Berechtigungen in der Liste unten, passe sie
                    in Discord an und aktualisiere anschließend die Kanäle.
                    <div class="dbw-row">
                      <button
                        zBtn="secondary"
                        size="sm"
                        type="button"
                        [loading]="loadingChannels()"
                        (click)="loadChannels(selectedGuildId())"
                      >
                        Kanäle aktualisieren
                      </button>
                    </div>
                  </z-alert>
                } @else {
                  <div class="dbw-box dbw-stack dbw-g2" data-testid="dbw-channel-progress">
                    <div class="z-cluster dbw-between dbw-sm">
                      <span>
                        <strong>{{ publishableChannelsCount() }}</strong> von
                        {{ channels().length }} Kanälen bereit
                        @if (blockedChannelsCount() > 0) {
                          <span class="z-muted">
                            · {{ blockedChannelsCount() }} ohne Sende-Rechte
                          </span>
                        }
                      </span>
                      <span class="z-muted">{{ publishablePercent() }}&nbsp;%</span>
                    </div>
                    <div
                      class="dbw-meter"
                      role="progressbar"
                      aria-label="Anteil beschreibbarer Kanäle"
                      [attr.aria-valuenow]="publishablePercent()"
                      aria-valuemin="0"
                      aria-valuemax="100"
                    >
                      <div
                        class="dbw-meter-fill"
                        [class.dbw-meter-fill--warn]="publishablePercent() < 100"
                        [class.dbw-meter-fill--none]="publishablePercent() === 0"
                        [style.inline-size.%]="publishablePercent()"
                      ></div>
                    </div>
                  </div>
                }

                @if (filteredChannels().length === 0) {
                  <div class="dbw-empty-state" data-testid="dbw-empty-filtered" role="status">
                    <p class="dbw-m0 dbw-b">Keine passenden Kanäle gefunden</p>
                    <p class="dbw-m0 z-muted">
                      Keiner der {{ channels().length }} Kanäle entspricht deinem aktuellen Filter.
                    </p>
                    @if (hasActiveChannelFilter()) {
                      <div class="dbw-row">
                        <button
                          zBtn="secondary"
                          size="sm"
                          type="button"
                          (click)="resetChannelFilters()"
                        >
                          Filter zurücksetzen
                        </button>
                      </div>
                    }
                  </div>
                } @else {
                  <ul class="dbw-channel-list dbw-m0" aria-label="Verfügbare Discord-Kanäle">
                  @for (ch of filteredChannels(); track ch.id) {
                    <li
                      class="dbw-box dbw-stack dbw-g2"
                      [class.dbw-active]="isChannelSelected(ch.id)"
                      [attr.data-channel-id]="ch.id"
                    >
                      <div class="dbw-ch-main">
                        <div class="dbw-ch-left">
                          <z-checkbox
                            [checked]="isChannelSelected(ch.id)"
                            [disabled]="!ch.canSend"
                            [ariaLabel]="'Kanal ' + ch.name + ' auswählen'"
                            (checkedChange)="toggleChannel(ch.id, $event)"
                          />
                          <div class="dbw-stack">
                            <div class="z-cluster dbw-b dbw-wrap">
                              <span aria-hidden="true">{{ prefix(ch.type) }}</span>
                              <span>{{ ch.name }}</span>
                              <z-badge status="neutral">{{ typeLabel(ch.type) }}</z-badge>
                              @if (ch.parentName) {
                                <span class="z-muted">{{ ch.parentName }}</span>
                              }
                            </div>
                            @if (ch.topic) {
                              <p class="dbw-m0 dbw-wrap z-muted">{{ ch.topic }}</p>
                            }
                            <div class="z-cluster">
                              <z-badge [status]="permBadge(ch)" dot>
                                {{ permLabel(ch) }}
                              </z-badge>
                              @if ((ch.missingPermissions ?? []).length > 0) {
                                <span class="dbw-sm z-muted">
                                  Fehlt: {{ (ch.missingPermissions ?? []).join(', ') }}
                                </span>
                              }
                            </div>
                          </div>
                        </div>
                        <div class="z-cluster dbw-ch-act">
                          <button
                            zBtn="secondary"
                            size="sm"
                            type="button"
                            [disabled]="!ch.canSend"
                            [loading]="testingChannelId() === ch.id"
                            [attr.aria-label]="'Test-Nachricht an ' + ch.name + ' senden'"
                            (click)="sendTestMessage(ch)"
                          >
                            Test-Nachricht
                          </button>
                        </div>
                      </div>

                      @if (channelTestResult(ch.id); as res) {
                        <div class="z-cluster">
                          <p
                            class="dbw-m0 z-muted"
                            [class.dbw-ok]="res.ok"
                            [class.dbw-err]="!res.ok"
                            role="status"
                            aria-live="polite"
                          >
                            {{ res.message }}
                            @if (res.ok && res.latencyMs > 0) {
                              ({{ duration(res.latencyMs) }})
                            }
                            @if (safeUrl(res.url); as msgUrl) {
                              —
                              <a
                                [href]="msgUrl"
                                target="_blank"
                                rel="noopener noreferrer"
                                >Nachricht öffnen</a
                              >
                            }
                          </p>
                          @if (res.ok && res.messageId; as msgId) {
                            <button
                              zBtn="ghost"
                              size="sm"
                              type="button"
                              [loading]="deletingMessageChannelId() === ch.id"
                              [attr.aria-label]="'Test-Nachricht in ' + ch.name + ' löschen'"
                              (click)="deleteTestMessage(ch.id, msgId)"
                            >
                              Löschen
                            </button>
                          }
                        </div>
                        @if (channelDeleteError(ch.id); as delErr) {
                          <span class="z-field__error" role="alert">{{ delErr }}</span>
                        }
                      }
                    </li>
                  }
                  </ul>
                }

                @if (publishableChannelsCount() > 0) {
                  <div class="dbw-box dbw-stack dbw-g3">
                <h4 class="dbw-m0 dbw-b dbw-sub">Optionen für ausgewählte Kanäle</h4>

                <div class="dbw-row dbw-between dbw-toggle-row">
                  <div class="dbw-stack dbw-toggle-label">
                    <span id="dbw-opt-embed">Rich Embed</span>
                    <span class="dbw-sm z-muted">
                      Sendet Beiträge als formatierte Karte mit Titel, Bild und Footer.
                    </span>
                  </div>
                  <z-toggle
                    ariaLabelledby="dbw-opt-embed"
                    [checked]="optUseEmbed()"
                    (checkedChange)="optUseEmbed.set($event)"
                  />
                </div>

                <div class="dbw-row dbw-between dbw-toggle-row">
                  <div class="dbw-stack dbw-toggle-label">
                    <span id="dbw-opt-crosspost">Auto-Crosspost (Announcements)</span>
                    <span class="dbw-sm z-muted">
                      Veröffentlicht Beiträge in Announcement-Kanälen automatisch an
                      Follower-Server.
                    </span>
                  </div>
                  <z-toggle
                    ariaLabelledby="dbw-opt-crosspost"
                    [checked]="optAutoCrosspost()"
                    (checkedChange)="optAutoCrosspost.set($event)"
                  />
                </div>

                <div class="dbw-row dbw-between dbw-toggle-row">
                  <div class="dbw-stack dbw-toggle-label">
                    <span id="dbw-opt-thread">Auto-Thread (Text &amp; Announcement)</span>
                    <span class="dbw-sm z-muted">
                      Eröffnet unter jedem Post automatisch einen Diskussions-Thread.
                    </span>
                  </div>
                  <z-toggle
                    ariaLabelledby="dbw-opt-thread"
                    [checked]="optAutoThread()"
                    (checkedChange)="optAutoThread.set($event)"
                  />
                </div>

                <div class="app-row app-row--top">
                  <z-field
                    label="Thread-Namensvorlage (optional)"
                    for="dbw-opt-thread-tpl"
                    hint="Platzhalter: {{ '{{title}}' }}, {{ '{{date}}' }}."
                  >
                    <input
                      zInput
                      id="dbw-opt-thread-tpl"
                      [value]="optThreadNameTemplate()"
                      (input)="optThreadNameTemplate.set($any($event.target).value)"
                    />
                  </z-field>
                  <z-field
                    label="CTA-Button-Text (optional)"
                    for="dbw-opt-cta"
                    hint="Erscheint als Link-Button, wenn der Post eine URL enthält."
                  >
                    <input
                      zInput
                      id="dbw-opt-cta"
                      maxlength="80"
                      [value]="optCtaLabel()"
                      (input)="optCtaLabel.set($any($event.target).value)"
                    />
                  </z-field>
                </div>

                @if (selectedForumTags().length > 0) {
                  <div>
                    <p class="dbw-sm z-muted" id="dbw-forum-tags-label">
                      Standard-Forum-Tags für ausgewählte Forum-Kanäle
                    </p>
                    <div class="z-cluster" role="group" aria-labelledby="dbw-forum-tags-label">
                      @for (tag of selectedForumTags(); track tag.id) {
                        <button
                          type="button"
                          class="dbw-tag-chip"
                          [attr.aria-pressed]="optForumTagIds().has(tag.id)"
                          (click)="toggleForumTag(tag.id)"
                        >
                          @if (tag.emoji) {
                            <span aria-hidden="true">{{ tag.emoji }} </span>
                          }
                          {{ tag.name }}
                        </button>
                      }
                    </div>
                  </div>
                }
                </div>
              }

              @if (connectError()) {
                <z-alert
                  role="alert"
                  status="danger"
                  title="Verbindung fehlgeschlagen"
                  icon="error"
                >
                  {{ connectError() }}
                </z-alert>
              }

              @if (connectSummary()) {
                <z-alert
                  #connectSummaryRef
                  class="dbw-focus"
                  data-testid="dbw-connect-summary"
                  tabindex="-1"
                  role="status"
                  aria-live="polite"
                  status="success"
                  title="Kanäle verarbeitet"
                >
                  {{ connectSummary() }}
                </z-alert>
              }

              @if (publishableChannelsCount() > 0) {
                <div class="dbw-row">
                  <button
                    zBtn="primary"
                    type="button"
                    [disabled]="selectedChannelIds().size === 0"
                    [loading]="connecting()"
                    (click)="connectSelected()"
                  >
                    Ausgewählte Kanäle verbinden ({{ selectedChannelIds().size }})
                  </button>
                </div>
              }
              }
            }
          </section>

          <z-disclosure
            title="Bot-Extras (Slash-Commands & Team-Review)"
            summary="Slash-Commands synchronisieren, Review-Kanal & Berechtigungen festlegen"
          >
            <div class="dbw-root">
              <div class="dbw-box dbw-stack dbw-g3">
                <h4 class="dbw-m0 dbw-b dbw-sub">Slash-Commands (/zenitcast)</h4>
                <ul
                  class="dbw-cmd-list dbw-m0"
                  aria-label="Registrierte Slash-Commands"
                  data-testid="dbw-slash-commands"
                >
                  @for (cmd of slashCommands; track cmd.command) {
                    <li class="dbw-cmd-item dbw-sm">
                      <code class="dbw-b dbw-wrap">{{ cmd.command }}</code>
                      <span class="z-muted dbw-wrap">{{ cmd.description }}</span>
                    </li>
                  }
                </ul>
                <z-segment
                  [options]="syncScopes"
                  [value]="syncScope()"
                  (valueChange)="onSyncScopeChange($event)"
                  ariaLabel="Scope für Slash-Commands"
                />
                <div class="dbw-row">
                  <button
                    zBtn="secondary"
                    type="button"
                    [loading]="syncingCommands()"
                    [disabled]="syncScope() === 'guild' && !selectedGuildId()"
                    (click)="syncCommands()"
                  >
                    Slash-Commands (/zenitcast) synchronisieren
                  </button>
                  @if (status()?.commandsSyncedAt; as syncedAt) {
                    <span class="dbw-sm z-muted">
                      Zuletzt synchronisiert: {{ formatDate(syncedAt) }}
                    </span>
                  }
                </div>
                @if (syncResult(); as sr) {
                  <p
                    class="dbw-m0 z-muted"
                    [class.dbw-ok]="sr.ok"
                    [class.dbw-err]="!sr.ok"
                    role="status"
                    aria-live="polite"
                  >
                    {{ sr.message }} ({{ sr.commandCount }} Commands, Scope: {{ sr.scope }})
                  </p>
                }
                @if (syncError()) {
                  <span class="z-field__error" role="alert">{{ syncError() }}</span>
                }
              </div>

              <form class="app-form" novalidate (submit)="$event.preventDefault(); saveExtras()">
                <h4 class="dbw-m0 dbw-b dbw-sub">Team-Review &amp; Standards</h4>
                <div class="app-row app-row--top">
                  <z-field label="Review-Server-ID (optional)" for="dbw-extra-guild">
                    <input
                      zInput
                      mono
                      id="dbw-extra-guild"
                      [value]="reviewGuildId()"
                      (input)="reviewGuildId.set($any($event.target).value)"
                    />
                  </z-field>
                  <z-field label="Review-Kanal-ID (optional)" for="dbw-extra-channel">
                    <input
                      zInput
                      mono
                      id="dbw-extra-channel"
                      [value]="reviewChannelId()"
                      (input)="reviewChannelId.set($any($event.target).value)"
                    />
                  </z-field>
                </div>

                @if (channels().length > 0) {
                  <z-field
                    label="Review-Kanal aus geladenem Server übernehmen"
                    for="dbw-extra-channel-pick"
                  >
                    <z-select>
                      <select
                        id="dbw-extra-channel-pick"
                        (change)="pickReviewChannel($any($event.target).value)"
                      >
                        <option value="">Kanal wählen…</option>
                        @for (ch of channels(); track ch.id) {
                          <option [value]="ch.id" [selected]="ch.id === reviewChannelId()">
                            {{ prefix(ch.type) }} {{ ch.name }}
                          </option>
                        }
                      </select>
                    </z-select>
                  </z-field>
                }

                <z-field label="Erlaubte Discord-Rollen-IDs (kommagetrennt)" for="dbw-extra-roles">
                  <input
                    zInput
                    mono
                    id="dbw-extra-roles"
                    [value]="allowedRoleIds()"
                    (input)="allowedRoleIds.set($any($event.target).value)"
                  />
                </z-field>

                <z-field label="Erlaubte Discord-User-IDs (kommagetrennt)" for="dbw-extra-users">
                  <input
                    zInput
                    mono
                    id="dbw-extra-users"
                    [value]="allowedUserIds()"
                    (input)="allowedUserIds.set($any($event.target).value)"
                  />
                </z-field>

                <z-field
                  label="Standard-Embed-Farbe (optional)"
                  for="dbw-extra-color"
                  hint="Hex-Format mit oder ohne #, z. B. #5865F2."
                >
                  <input
                    zInput
                    mono
                    id="dbw-extra-color"
                    placeholder="#5865F2"
                    [value]="defaultEmbedColor()"
                    (input)="defaultEmbedColor.set($any($event.target).value)"
                  />
                </z-field>

                <div class="dbw-row dbw-between dbw-toggle-row">
                  <div class="dbw-stack dbw-toggle-label">
                    <span id="dbw-extra-everyone">Erlaube &#64;everyone/&#64;here</span>
                    <span class="dbw-sm z-muted">
                      Standardmäßig deaktiviert zum Schutz vor ungewollten Massen-Pings.
                    </span>
                  </div>
                  <z-toggle
                    ariaLabelledby="dbw-extra-everyone"
                    [checked]="allowEveryoneMentions()"
                    (checkedChange)="allowEveryoneMentions.set($event)"
                  />
                </div>

                @if (extrasError()) {
                  <span class="z-field__error" role="alert">{{ extrasError() }}</span>
                }
                @if (extrasFeedback()) {
                  <p class="dbw-m0 dbw-ok" role="status" aria-live="polite">
                    {{ extrasFeedback() }}
                  </p>
                }

                <div class="dbw-row">
                  <button
                    zBtn="secondary"
                    type="submit"
                    [loading]="savingExtras()"
                    [disabled]="deletingConfig()"
                  >
                    Bot-Extras speichern
                  </button>
                  @if (reviewChannelId().trim()) {
                    <button
                      zBtn="secondary"
                      type="button"
                      [loading]="testingReviewCard()"
                      [disabled]="deletingConfig()"
                      (click)="sendTestReviewCard()"
                    >
                      Test-Review-Karte senden
                    </button>
                  }
                </div>
                @if (reviewTestResult(); as rtr) {
                  <p
                    class="dbw-m0 z-muted"
                    [class.dbw-ok]="rtr.ok"
                    [class.dbw-err]="!rtr.ok"
                    role="status"
                    aria-live="polite"
                  >
                    {{ rtr.message }}
                    @if (rtr.ok && rtr.latencyMs > 0) {
                      ({{ duration(rtr.latencyMs) }})
                    }
                    @if (safeUrl(rtr.url); as msgUrl) {
                      —
                      <a
                        [href]="msgUrl"
                        target="_blank"
                        rel="noopener noreferrer"
                        >Nachricht öffnen</a
                      >
                    }
                  </p>
                }
                @if (reviewTestError()) {
                  <span class="z-field__error" role="alert">{{ reviewTestError() }}</span>
                }
              </form>
            </div>
          </z-disclosure>
        }
      }
    </div>
  `,
})
export class DiscordBotWizard implements OnInit {
  private readonly api = inject(Api);
  private readonly dialog = inject(ZDialog);
  private readonly toast = inject(ZToast);
  private readonly destroyRef = inject(DestroyRef);
  private readonly injector = inject(Injector);

  private readonly appIdInput = viewChild<ElementRef<HTMLInputElement>>('appIdInput');
  private readonly channelSearchInput =
    viewChild<ElementRef<HTMLInputElement>>('channelSearchInput');
  private readonly connectSummaryRef = viewChild('connectSummaryRef', {
    read: ElementRef<HTMLElement>,
  });

  readonly isAdmin = input<boolean>(false);
  readonly connected = output<PlatformAccount[]>();

  protected readonly devPortalUrl = DISCORD_DEV_PORTAL_URL;
  protected readonly slashCommands = SLASH_COMMANDS;
  protected readonly channelFilters = CHANNEL_FILTERS;
  protected readonly syncScopes = SYNC_SCOPES;
  protected readonly formatDate = formatDateTime;
  protected readonly duration = formatDuration;
  protected readonly safeUrl = safeHttpsUrl;

  protected readonly interactionsUrl = signal(
    `${globalThis.location?.origin ?? ''}/api/discord/interactions`,
  );

  // Status & step 1 config
  protected readonly status = signal<DiscordBotStatus | null>(null);
  protected readonly loadingStatus = signal(true);
  protected readonly statusError = signal('');
  protected readonly applicationId = signal('');
  protected readonly botToken = signal('');
  protected readonly publicKey = signal('');
  protected readonly savingConfig = signal(false);
  protected readonly configError = signal('');
  protected readonly configFieldErrors = signal<Record<string, string>>({});
  protected readonly testingBot = signal(false);
  protected readonly testFeedback = signal('');
  protected readonly testOk = signal<boolean | null>(null);
  protected readonly deletingConfig = signal(false);
  protected readonly deleteFeedback = signal('');
  protected readonly copyFeedback = signal('');

  // Step 2 & 3 guilds / channels
  protected readonly guilds = signal<DiscordGuild[]>([]);
  protected readonly loadingGuilds = signal(false);
  protected readonly guildsError = signal('');
  protected readonly selectedGuildId = signal('');
  protected readonly channels = signal<DiscordChannel[]>([]);
  protected readonly loadingChannels = signal(false);
  protected readonly channelsError = signal('');
  protected readonly channelSearch = signal('');
  protected readonly channelTypeFilter = signal<ChannelFilter>('all');
  protected readonly selectedChannelIds = signal<Set<string>>(new Set());
  protected readonly testingChannelId = signal<string | null>(null);
  protected readonly channelTestResults = signal<Record<string, DiscordChannelTestResult>>({});
  protected readonly deletingMessageChannelId = signal<string | null>(null);
  protected readonly channelDeleteErrors = signal<Record<string, string>>({});

  // Connection options
  protected readonly optUseEmbed = signal(true);
  protected readonly optAutoCrosspost = signal(false);
  protected readonly optAutoThread = signal(false);
  protected readonly optThreadNameTemplate = signal('');
  protected readonly optCtaLabel = signal('');
  protected readonly optForumTagIds = signal<Set<string>>(new Set());
  protected readonly connecting = signal(false);
  protected readonly connectError = signal('');
  protected readonly connectSummary = signal('');
  protected readonly connectedCount = signal(0);

  // Extras
  protected readonly syncScope = signal<'global' | 'guild'>('global');
  protected readonly syncingCommands = signal(false);
  protected readonly syncResult = signal<DiscordCommandSyncResult | null>(null);
  protected readonly syncError = signal('');
  protected readonly reviewGuildId = signal('');
  protected readonly reviewChannelId = signal('');
  protected readonly allowedRoleIds = signal('');
  protected readonly allowedUserIds = signal('');
  protected readonly defaultEmbedColor = signal('');
  protected readonly allowEveryoneMentions = signal(false);
  protected readonly savingExtras = signal(false);
  protected readonly extrasError = signal('');
  protected readonly extrasFeedback = signal('');
  protected readonly testingReviewCard = signal(false);
  protected readonly reviewTestResult = signal<DiscordChannelTestResult | null>(null);
  protected readonly reviewTestError = signal('');

  private statusAbort?: AbortController;
  private guildsAbort?: AbortController;
  private channelsAbort?: AbortController;
  private destroyed = false;
  private configEpoch = 0;
  private guildEpoch = 0;

  protected readonly botInitial = computed(() => {
    const name = this.status()?.botUser?.globalName || this.status()?.botUser?.username || 'B';
    return name.slice(0, 1).toUpperCase();
  });

  protected readonly guildCountLabel = computed(() => {
    const count = this.status()?.guildCount;
    if (count === undefined || count === null) {
      return 'Server: –';
    }
    return count === 1 ? '1 Server' : `${count} Server`;
  });

  protected readonly filteredChannels = computed(() => {
    const query = this.channelSearch().trim().toLowerCase();
    const type = this.channelTypeFilter();
    return this.channels().filter((ch) => {
      if (type !== 'all' && ch.type !== type) {
        return false;
      }
      if (!query) {
        return true;
      }
      return (
        ch.name.toLowerCase().includes(query) ||
        (ch.parentName ?? '').toLowerCase().includes(query) ||
        (ch.topic ?? '').toLowerCase().includes(query)
      );
    });
  });

  protected readonly publishableChannelsCount = computed(
    () => this.channels().filter((ch) => ch.canSend).length,
  );

  protected readonly blockedChannelsCount = computed(
    () => this.channels().filter((ch) => !ch.canSend).length,
  );

  protected readonly publishablePercent = computed(() => {
    const total = this.channels().length;
    if (total === 0) {
      return 0;
    }
    return Math.round((this.publishableChannelsCount() / total) * 100);
  });

  protected readonly hasActiveChannelFilter = computed(
    () => this.channelSearch().trim().length > 0 || this.channelTypeFilter() !== 'all',
  );

  protected readonly step1Done = computed(() => Boolean(this.status()?.configured));
  protected readonly step2Done = computed(() => this.step1Done() && this.guilds().length > 0);
  protected readonly step3Done = computed(() => this.step2Done() && this.connectedCount() > 0);

  protected readonly selectedForumTags = computed<DiscordForumTag[]>(() => {
    const ids = this.selectedChannelIds();
    const seen = new Map<string, DiscordForumTag>();
    for (const ch of this.channels()) {
      if (ch.type !== 'forum' || !ids.has(ch.id)) {
        continue;
      }
      for (const tag of ch.availableTags ?? []) {
        if (!seen.has(tag.id)) {
          seen.set(tag.id, tag);
        }
      }
    }
    return [...seen.values()];
  });

  ngOnInit(): void {
    this.destroyRef.onDestroy(() => {
      this.destroyed = true;
      this.statusAbort?.abort();
      this.guildsAbort?.abort();
      this.channelsAbort?.abort();
    });
    void this.loadStatus();
  }

  protected prefix(type: DiscordChannelType): string {
    return CHANNEL_PREFIX[type] ?? '#';
  }

  protected typeLabel(type: DiscordChannelType): string {
    return CHANNEL_TYPE_LABEL[type] ?? type;
  }

  protected permBadge(ch: DiscordChannel): BadgeStatus {
    if (!ch.canSend) {
      return 'danger';
    }
    return (ch.missingPermissions ?? []).length > 0 ? 'warning' : 'success';
  }

  protected permLabel(ch: DiscordChannel): string {
    if (!ch.canSend) {
      return 'Senden nicht möglich';
    }
    return (ch.missingPermissions ?? []).length > 0 ? 'Eingeschränkte Rechte' : 'Bereit';
  }

  protected isChannelSelected(channelId: string): boolean {
    return this.selectedChannelIds().has(channelId);
  }

  protected channelTestResult(channelId: string): DiscordChannelTestResult | undefined {
    return this.channelTestResults()[channelId];
  }

  protected channelDeleteError(channelId: string): string | undefined {
    return this.channelDeleteErrors()[channelId];
  }

  protected clearConfigError(field: string): void {
    if (this.configFieldErrors()[field]) {
      this.configFieldErrors.update((all) => {
        const next = { ...all };
        delete next[field];
        return next;
      });
    }
  }

  protected onChannelFilterChange(value: string): void {
    if (value === 'all' || value === 'text' || value === 'announcement' || value === 'forum') {
      this.channelTypeFilter.set(value);
    }
  }

  protected resetChannelFilters(): void {
    this.channelSearch.set('');
    this.channelTypeFilter.set('all');
    this.focusAfterRender(() => this.channelSearchInput()?.nativeElement);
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

  protected onSyncScopeChange(value: string): void {
    if (value === 'global' || value === 'guild') {
      this.syncScope.set(value);
    }
  }

  protected async copyInteractionsUrl(): Promise<void> {
    const url = this.interactionsUrl();
    try {
      const clipboard = globalThis.navigator?.clipboard;
      if (!clipboard?.writeText) {
        this.copyFeedback.set('Bitte kopiere die URL manuell aus dem Eingabefeld.');
        return;
      }
      await clipboard.writeText(url);
      this.copyFeedback.set('Interactions Endpoint URL kopiert.');
    } catch {
      this.copyFeedback.set('Kopieren fehlgeschlagen. Bitte manuell kopieren.');
    }
  }

  protected async loadStatus(): Promise<void> {
    this.statusAbort?.abort();
    const abort = new AbortController();
    this.statusAbort = abort;
    this.loadingStatus.set(true);
    this.statusError.set('');
    this.deleteFeedback.set('');
    try {
      const st = await this.api.discordBotStatus(abort.signal);
      if (abort.signal.aborted) {
        return;
      }
      this.applyStatus(st);
      if (this.isAdmin() && st.configured) {
        void this.loadGuilds();
      }
    } catch (e) {
      if (!abort.signal.aborted) {
        this.statusError.set(errorMessage(e));
      }
    } finally {
      if (!abort.signal.aborted) {
        this.loadingStatus.set(false);
      }
    }
  }

  private applyStatus(st: DiscordBotStatus): void {
    this.status.set(st);
    this.applicationId.set(st.applicationId ?? '');
    this.reviewGuildId.set(st.reviewGuildId ?? '');
    this.reviewChannelId.set(st.reviewChannelId ?? '');
    this.allowedRoleIds.set((st.allowedDiscordRoleIds ?? []).join(', '));
    this.allowedUserIds.set((st.allowedDiscordUserIds ?? []).join(', '));
    this.defaultEmbedColor.set(st.defaultEmbedColor ?? '');
    this.allowEveryoneMentions.set(Boolean(st.allowEveryoneMentions));
  }

  protected async saveConfig(): Promise<void> {
    if (this.savingConfig() || this.deletingConfig()) {
      return;
    }
    const appId = this.applicationId().trim();
    const token = this.botToken().trim();
    const pubKey = this.publicKey().trim();
    const errors: Record<string, string> = {};
    if (!appId) {
      errors['applicationId'] = 'Gib die Application ID ein.';
    }
    if (!token && !this.status()?.configured) {
      errors['botToken'] = 'Gib das Bot-Token ein.';
    }
    if (Object.keys(errors).length > 0) {
      this.configFieldErrors.set(errors);
      this.configError.set('');
      return;
    }
    this.configFieldErrors.set({});
    this.configError.set('');
    this.deleteFeedback.set('');
    this.testFeedback.set('');
    this.testOk.set(null);
    const reqEpoch = ++this.configEpoch;
    this.savingConfig.set(true);
    try {
      const payload: DiscordBotConfigInput = {
        applicationId: appId,
        ...(token ? { botToken: token } : {}),
        ...(pubKey ? { publicKey: pubKey } : {}),
      };
      const st = await this.api.saveDiscordBotConfig(payload);
      if (this.destroyed || this.configEpoch !== reqEpoch) {
        return;
      }
      this.botToken.set('');
      this.publicKey.set('');
      this.applyStatus(st);
      if (st.lastError) {
        this.testOk.set(false);
        this.testFeedback.set(st.lastError);
      } else {
        const name = st.botUser?.globalName || st.botUser?.username || 'Discord-Bot';
        this.testOk.set(true);
        this.testFeedback.set(`Bot „${name}“ gespeichert und geprüft (${this.guildCountLabel()}).`);
        this.toast.success(`Discord-Bot „${name}“ verbunden`);
      }
      if (st.configured) {
        void this.loadGuilds();
      }
    } catch (e) {
      if (!this.destroyed && this.configEpoch === reqEpoch) {
        this.configError.set(errorMessage(e));
      }
    } finally {
      if (!this.destroyed && this.configEpoch === reqEpoch) {
        this.savingConfig.set(false);
      }
    }
  }

  protected async testConnection(): Promise<void> {
    if (this.testingBot() || this.deletingConfig()) {
      return;
    }
    const reqEpoch = this.configEpoch;
    this.testingBot.set(true);
    this.testFeedback.set('');
    this.testOk.set(null);
    try {
      const res = await this.api.testDiscordBot();
      if (this.destroyed || this.configEpoch !== reqEpoch) {
        return;
      }
      this.testOk.set(res.ok);
      this.testFeedback.set(
        `${res.message} (${res.guildCount === 1 ? '1 Server' : `${res.guildCount} Server`}, ${formatDuration(res.latencyMs)})`,
      );
      this.status.update((prev) =>
        prev
          ? {
              ...prev,
              botUser: res.botUser ?? prev.botUser,
              guildCount: res.guildCount,
              lastError: res.ok ? undefined : res.message,
            }
          : prev,
      );
    } catch (e) {
      if (!this.destroyed && this.configEpoch === reqEpoch) {
        this.testOk.set(false);
        this.testFeedback.set(errorMessage(e));
      }
    } finally {
      if (!this.destroyed) {
        this.testingBot.set(false);
      }
    }
  }

  protected confirmDeleteConfig(): void {
    this.dialog
      .confirm({
        title: 'Discord-Bot-Konfiguration entfernen?',
        body: 'Das gespeicherte Bot-Token und der Public Key werden entfernt. Bereits verbundene Discord-Konten funktionieren danach erst wieder, wenn ein Bot konfiguriert ist.',
        confirmLabel: 'Konfiguration entfernen',
        cancelLabel: 'Abbrechen',
        danger: true,
      })
      .pipe(takeUntilDestroyed(this.destroyRef))
      .subscribe(async (ok) => {
        if (!ok || this.destroyed) {
          return;
        }
        this.configEpoch += 1;
        this.guildEpoch += 1;
        this.deletingConfig.set(true);
        try {
          await this.api.deleteDiscordBotConfig();
          if (this.destroyed) {
            return;
          }
          this.statusAbort?.abort();
          this.guildsAbort?.abort();
          this.channelsAbort?.abort();
          this.loadingChannels.set(false);
          this.status.set({ configured: false, interactionsConfigured: false });
          this.applicationId.set('');
          this.botToken.set('');
          this.publicKey.set('');
          this.configError.set('');
          this.configFieldErrors.set({});
          this.guilds.set([]);
          this.guildsError.set('');
          this.selectedGuildId.set('');
          this.channels.set([]);
          this.channelsError.set('');
          this.channelSearch.set('');
          this.channelTypeFilter.set('all');
          this.selectedChannelIds.set(new Set());
          this.optForumTagIds.set(new Set());
          this.channelTestResults.set({});
          this.channelDeleteErrors.set({});
          this.testFeedback.set('');
          this.testOk.set(null);
          this.connectError.set('');
          this.connectSummary.set('');
          this.connectedCount.set(0);
          this.syncResult.set(null);
          this.syncError.set('');
          this.reviewGuildId.set('');
          this.reviewChannelId.set('');
          this.allowedRoleIds.set('');
          this.allowedUserIds.set('');
          this.defaultEmbedColor.set('');
          this.allowEveryoneMentions.set(false);
          this.extrasError.set('');
          this.extrasFeedback.set('');
          this.reviewTestResult.set(null);
          this.reviewTestError.set('');
          this.deleteFeedback.set(
            'Bot-Konfiguration wurde entfernt. Verbinde bei Bedarf eine neue Discord-App.',
          );
          this.toast.success('Discord-Bot-Konfiguration entfernt');
          this.focusAfterRender(() => this.appIdInput()?.nativeElement);
        } catch (e) {
          if (!this.destroyed) {
            this.toast.error(errorMessage(e));
          }
        } finally {
          if (!this.destroyed) {
            this.deletingConfig.set(false);
          }
        }
      });
  }

  protected async loadGuilds(): Promise<void> {
    this.guildsAbort?.abort();
    const abort = new AbortController();
    this.guildsAbort = abort;
    this.loadingGuilds.set(true);
    this.guildsError.set('');
    try {
      const res = await this.api.discordBotGuilds(abort.signal);
      if (abort.signal.aborted) {
        return;
      }
      const guilds = res.guilds ?? [];
      this.guilds.set(guilds);
      const current = this.selectedGuildId();
      const stillExists = guilds.some((g) => g.id === current);
      const nextId = stillExists ? current : (guilds[0]?.id ?? '');
      this.selectedGuildId.set(nextId);
      if (nextId) {
        void this.loadChannels(nextId);
      } else {
        this.channelsAbort?.abort();
        this.loadingChannels.set(false);
        this.channelsError.set('');
        this.channels.set([]);
        this.selectedChannelIds.set(new Set());
        this.optForumTagIds.set(new Set());
      }
    } catch (e) {
      if (!abort.signal.aborted) {
        this.guildsError.set(errorMessage(e));
      }
    } finally {
      if (!abort.signal.aborted) {
        this.loadingGuilds.set(false);
      }
    }
  }

  protected onGuildChange(guildId: string): void {
    this.guildEpoch += 1;
    this.channelsAbort?.abort();
    this.loadingChannels.set(false);
    this.channelsError.set('');
    this.selectedGuildId.set(guildId);
    this.selectedChannelIds.set(new Set());
    this.optForumTagIds.set(new Set());
    this.channels.set([]);
    this.connectError.set('');
    this.connectSummary.set('');
    if (guildId) {
      void this.loadChannels(guildId);
    }
  }

  protected async loadChannels(guildId: string): Promise<void> {
    this.channelsAbort?.abort();
    const abort = new AbortController();
    this.channelsAbort = abort;
    this.loadingChannels.set(true);
    this.channelsError.set('');
    try {
      const res = await this.api.discordBotChannels(guildId, abort.signal);
      if (abort.signal.aborted) {
        return;
      }
      const channels = res.channels ?? [];
      this.channels.set(channels);
      const sendableIds = new Set(channels.filter((ch) => ch.canSend).map((ch) => ch.id));
      this.selectedChannelIds.update((prev) => {
        const next = new Set([...prev].filter((id) => sendableIds.has(id)));
        return next.size === prev.size ? prev : next;
      });
    } catch (e) {
      if (!abort.signal.aborted) {
        this.channelsError.set(errorMessage(e));
      }
    } finally {
      if (!abort.signal.aborted) {
        this.loadingChannels.set(false);
      }
    }
  }

  protected toggleChannel(channelId: string, checked: boolean): void {
    this.selectedChannelIds.update((prev) => {
      const next = new Set(prev);
      if (checked) {
        next.add(channelId);
      } else {
        next.delete(channelId);
      }
      return next;
    });
    this.connectError.set('');
  }

  protected toggleForumTag(tagId: string): void {
    this.optForumTagIds.update((prev) => {
      const next = new Set(prev);
      if (next.has(tagId)) {
        next.delete(tagId);
      } else {
        next.add(tagId);
      }
      return next;
    });
  }

  protected async sendTestMessage(ch: DiscordChannel): Promise<void> {
    if (this.testingChannelId()) {
      return;
    }
    this.testingChannelId.set(ch.id);
    this.channelDeleteErrors.update((prev) => {
      if (!(ch.id in prev)) {
        return prev;
      }
      const next = { ...prev };
      delete next[ch.id];
      return next;
    });
    try {
      const res = await this.api.testDiscordChannelMessage(ch.id);
      this.channelTestResults.update((prev) => ({ ...prev, [ch.id]: res }));
    } catch (e) {
      this.channelTestResults.update((prev) => ({
        ...prev,
        [ch.id]: { ok: false, latencyMs: 0, message: errorMessage(e) },
      }));
    } finally {
      this.testingChannelId.set(null);
    }
  }

  protected async deleteTestMessage(channelId: string, messageId: string): Promise<void> {
    if (this.deletingMessageChannelId()) {
      return;
    }
    this.deletingMessageChannelId.set(channelId);
    this.channelDeleteErrors.update((prev) => {
      if (!(channelId in prev)) {
        return prev;
      }
      const next = { ...prev };
      delete next[channelId];
      return next;
    });
    try {
      await this.api.deleteDiscordChannelMessage(channelId, messageId);
      this.channelTestResults.update((prev) => ({
        ...prev,
        [channelId]: {
          ok: true,
          latencyMs: 0,
          message: 'Test-Nachricht gelöscht',
        },
      }));
    } catch (e) {
      this.channelDeleteErrors.update((prev) => ({
        ...prev,
        [channelId]: errorMessage(e),
      }));
    } finally {
      this.deletingMessageChannelId.set(null);
    }
  }

  protected async connectSelected(): Promise<void> {
    const guildId = this.selectedGuildId();
    const guild = this.guilds().find((g) => g.id === guildId);
    const ids = this.selectedChannelIds();
    if (!guild || ids.size === 0 || this.connecting()) {
      return;
    }
    const threadTpl = this.optThreadNameTemplate().trim();
    const ctaLabel = this.optCtaLabel().trim();
    const validTagIds = new Set(this.selectedForumTags().map((t) => t.id));
    const forumTagIds = [...this.optForumTagIds()].filter((id) => validTagIds.has(id));
    const items: DiscordChannelConnectItem[] = this.channels()
      .filter((ch) => ch.canSend && ids.has(ch.id))
      .map((ch) => ({
        channelId: ch.id,
        channelName: ch.name,
        channelType: ch.type,
        useEmbed: this.optUseEmbed(),
        ...(ch.type === 'announcement' ? { autoCrosspost: this.optAutoCrosspost() } : {}),
        ...(ch.type !== 'forum' ? { autoThread: this.optAutoThread() } : {}),
        ...(threadTpl ? { threadNameTemplate: threadTpl } : {}),
        ...(ch.type === 'forum' && forumTagIds.length > 0 ? { forumTagIds } : {}),
        ...(ctaLabel ? { ctaLabel } : {}),
      }));
    if (items.length === 0) {
      return;
    }

    const reqConfigEpoch = this.configEpoch;
    const reqGuildEpoch = this.guildEpoch;
    this.connecting.set(true);
    this.connectError.set('');
    this.connectSummary.set('');
    try {
      const res = await this.api.connectDiscordChannels({
        guildId: guild.id,
        guildName: guild.name,
        channels: items,
      });
      if (this.destroyed || this.configEpoch !== reqConfigEpoch || this.guildEpoch !== reqGuildEpoch) {
        return;
      }
      const parts: string[] = [];
      parts.push(
        res.accounts.length === 1
          ? '1 Kanal verbunden.'
          : `${res.accounts.length} Kanäle verbunden.`,
      );
      if (res.skipped.length > 0) {
        parts.push(
          `${res.skipped.length} übersprungen (${res.skipped.map((s) => s.reason).join('; ')}).`,
        );
      }
      this.connectSummary.set(parts.join(' '));
      this.selectedChannelIds.set(new Set());
      if (res.accounts.length > 0) {
        this.connectedCount.update((prev) => prev + res.accounts.length);
        this.toast.success(
          res.accounts.length === 1
            ? `Kanal ${res.accounts[0].displayName} verbunden`
            : `${res.accounts.length} Discord-Kanäle verbunden`,
        );
        this.connected.emit(res.accounts);
      }
      this.focusAfterRender(() => this.connectSummaryRef()?.nativeElement);
    } catch (e) {
      if (!this.destroyed && this.configEpoch === reqConfigEpoch && this.guildEpoch === reqGuildEpoch) {
        this.connectError.set(errorMessage(e));
      }
    } finally {
      if (!this.destroyed) {
        this.connecting.set(false);
      }
    }
  }

  protected async syncCommands(): Promise<void> {
    if (this.syncingCommands()) {
      return;
    }
    const guildId = this.syncScope() === 'guild' ? this.selectedGuildId() || undefined : undefined;
    this.syncingCommands.set(true);
    this.syncError.set('');
    this.syncResult.set(null);
    try {
      const res = await this.api.syncDiscordCommands(guildId);
      this.syncResult.set(res);
      this.status.update((prev) => (prev ? { ...prev, commandsSyncedAt: res.syncedAt } : prev));
      this.toast.success('Slash-Commands synchronisiert');
    } catch (e) {
      this.syncError.set(errorMessage(e));
    } finally {
      this.syncingCommands.set(false);
    }
  }

  protected pickReviewChannel(channelId: string): void {
    this.reviewChannelId.set(channelId);
    if (channelId && this.selectedGuildId()) {
      this.reviewGuildId.set(this.selectedGuildId());
    }
  }

  protected async sendTestReviewCard(): Promise<void> {
    if (this.testingReviewCard() || this.deletingConfig() || !this.reviewChannelId().trim()) {
      return;
    }
    const reqEpoch = this.configEpoch;
    this.testingReviewCard.set(true);
    this.reviewTestResult.set(null);
    this.reviewTestError.set('');
    try {
      const res = await this.api.testDiscordReviewCard();
      if (this.destroyed || this.configEpoch !== reqEpoch) {
        return;
      }
      this.reviewTestResult.set(res);
    } catch (e) {
      if (!this.destroyed && this.configEpoch === reqEpoch) {
        this.reviewTestError.set(errorMessage(e));
      }
    } finally {
      if (!this.destroyed) {
        this.testingReviewCard.set(false);
      }
    }
  }

  protected async saveExtras(): Promise<void> {
    const appId = this.applicationId().trim() || this.status()?.applicationId || '';
    if (!appId || this.savingExtras() || this.deletingConfig()) {
      return;
    }
    const reqEpoch = this.configEpoch;
    this.savingExtras.set(true);
    this.extrasError.set('');
    this.extrasFeedback.set('');
    try {
      const payload: DiscordBotConfigInput = {
        applicationId: appId,
        reviewGuildId: this.reviewGuildId().trim() || undefined,
        reviewChannelId: this.reviewChannelId().trim() || undefined,
        allowedDiscordRoleIds: splitList(this.allowedRoleIds()),
        allowedDiscordUserIds: splitList(this.allowedUserIds()),
        defaultEmbedColor: this.defaultEmbedColor().trim() || undefined,
        allowEveryoneMentions: this.allowEveryoneMentions(),
      };
      const st = await this.api.saveDiscordBotConfig(payload);
      if (this.destroyed || this.configEpoch !== reqEpoch) {
        return;
      }
      this.applyStatus(st);
      this.extrasFeedback.set('Bot-Extras gespeichert.');
      this.toast.success('Bot-Extras gespeichert');
    } catch (e) {
      if (!this.destroyed && this.configEpoch === reqEpoch) {
        this.extrasError.set(errorMessage(e));
      }
    } finally {
      if (!this.destroyed) {
        this.savingExtras.set(false);
      }
    }
  }
}
