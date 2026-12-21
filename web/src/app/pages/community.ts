import {
  Component,
  ElementRef,
  OnInit,
  computed,
  effect,
  inject,
  resource,
  signal,
  viewChild,
} from '@angular/core';
import { ActivatedRoute, Router, RouterLink } from '@angular/router';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZDialog,
  ZEmptyAction,
  ZEmptyState,
  ZFaq,
  ZField,
  ZIcon,
  ZInput,
  ZMetric,
  ZMetrics,
  ZNum,
  ZPageHeader,
  ZPanel,
  ZPanelActions,
  ZSelect,
  ZSetting,
  ZTabGroup,
  ZTabPanel,
  ZTable,
  ZTableContainer,
  ZToast,
  ZToggle,
} from 'zenit-ui';
import { Api } from '../core/api';
import {
  BadgeStatus,
  formatDateTime,
  formatDuration,
  formatNumber,
  fromLocalInput,
  splitList,
  toLocalInput,
} from '../core/format';
import {
  CommunityConfig,
  CommunityDMTemplateConfig,
  CommunityFAQ,
  CommunityFAQInput,
  CommunityInteractionLog,
  CommunityVoucher,
  CommunityVoucherClaim,
  CommunityVoucherInput,
  VoucherCodeMode,
} from '../core/models';
import { Session } from '../core/session';
import { actionErrorMessage } from '../shared/action-error';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { resourceValue } from '../shared/resource';

type CommunityTab = 'overview' | 'vouchers' | 'faqs' | 'instagram' | 'activity';
type DMTemplateKey = keyof CommunityDMTemplateConfig;

const VALID_TABS = new Set<CommunityTab>(['overview', 'vouchers', 'faqs', 'instagram', 'activity']);

const RATE_FMT = new Intl.NumberFormat('de-DE', {
  minimumFractionDigits: 1,
  maximumFractionDigits: 1,
});

const DM_PLACEHOLDERS: ReadonlyArray<{ token: string; label: string }> = [
  { token: '{{user}}', label: 'Benutzername' },
  { token: '{{title}}', label: 'Titel / Frage' },
  { token: '{{discount}}', label: 'Rabatt-Label' },
  { token: '{{code}}', label: 'Gutschein-Code' },
  { token: '{{url}}', label: 'Link / URL' },
  { token: '{{footer}}', label: 'Footer-Text' },
];

const TEMPLATE_LABELS: Record<DMTemplateKey, string> = {
  voucher: 'Gutschein-DM',
  faq: 'FAQ-DM',
  welcome: 'Willkommens-DM',
  supportConfirm: 'Support-Bestätigung',
};

const DEFAULT_CONFIG: CommunityConfig = {
  enabled: true,
  welcomeDmTemplate: '',
  discord: {
    enabled: true,
    autoReactionsDefault: [],
    autoThreadDefault: false,
    showHelpButtonDefault: true,
    showFeedbackButtonDefault: false,
    defaultVoucherSlug: '',
    helpIntro: '',
    tariffsIntro: '',
    publicCommandsEnabled: true,
    perUserCooldownSeconds: 30,
    dmFallbackEphemeral: true,
    footerText: '',
  },
  instagram: {
    enabled: false,
    autoReplyEnabled: false,
    commentKeywords: [],
    dmIntro: '',
    optInNotice: '',
  },
  dmTemplates: {
    voucher: '',
    faq: '',
    welcome: '',
    supportConfirm: '',
  },
  support: {
    enabled: false,
    escalationChannelId: '',
    ticketPrefix: 'ZC',
    responseSla: '',
    supportUrl: '',
    includeLiveContext: true,
    includeBrandProducts: true,
  },
  backend: {
    enabled: true,
    baseUrl: '',
    syncIntervalMinutes: 15,
    syncUtmCampaigns: true,
    allowLocalVouchers: false,
    timeoutSeconds: 10,
    allowPrivate: false,
  },
};

interface VoucherFormState {
  id: string | null;
  slug: string;
  title: string;
  description: string;
  codeMode: VoucherCodeMode;
  sharedCode: string;
  codePoolText: string;
  discountLabel: string;
  redeemUrl: string;
  maxClaims: number;
  perUserLimit: number;
  cooldownSeconds: number;
  startsAt: string;
  endsAt: string;
  active: boolean;
}

const EMPTY_VOUCHER_FORM: VoucherFormState = {
  id: null,
  slug: '',
  title: '',
  description: '',
  codeMode: 'shared',
  sharedCode: '',
  codePoolText: '',
  discountLabel: '',
  redeemUrl: '',
  maxClaims: 0,
  perUserLimit: 1,
  cooldownSeconds: 0,
  startsAt: '',
  endsAt: '',
  active: true,
};

interface FAQFormState {
  id: string | null;
  slug: string;
  topic: string;
  question: string;
  answer: string;
  keywordsText: string;
  actionLabel: string;
  actionUrl: string;
  priority: number;
  active: boolean;
}

const EMPTY_FAQ_FORM: FAQFormState = {
  id: null,
  slug: '',
  topic: '',
  question: '',
  answer: '',
  keywordsText: '',
  actionLabel: '',
  actionUrl: '',
  priority: 0,
  active: true,
};

interface SettingsFormState {
  enabled: boolean;
  welcomeDmTemplate: string;
  discordEnabled: boolean;
  publicCommandsEnabled: boolean;
  autoReactionsText: string;
  autoThreadDefault: boolean;
  showHelpButtonDefault: boolean;
  showFeedbackButtonDefault: boolean;
  defaultVoucherSlug: string;
  perUserCooldownSeconds: number;
  dmFallbackEphemeral: boolean;
  helpIntro: string;
  tariffsIntro: string;
  footerText: string;
  supportEnabled: boolean;
  supportEscalationChannelId: string;
  supportTicketPrefix: string;
  supportResponseSla: string;
  supportUrl: string;
  supportIncludeLiveContext: boolean;
  supportIncludeBrandProducts: boolean;
  backendEnabled: boolean;
  backendBaseUrl: string;
  backendSyncIntervalMinutes: number;
  backendSyncUtmCampaigns: boolean;
  backendAllowLocalVouchers: boolean;
  backendTimeoutSeconds: number;
  backendAllowPrivate: boolean;
  instagramEnabled: boolean;
  instagramAutoReplyEnabled: boolean;
  instagramCommentKeywordsText: string;
  instagramDmIntro: string;
  instagramOptInNotice: string;
  dmVoucher: string;
  dmFaq: string;
  dmWelcome: string;
  dmSupportConfirm: string;
}

function configToForm(cfg: CommunityConfig): SettingsFormState {
  const discord = cfg.discord ?? DEFAULT_CONFIG.discord;
  const instagram = cfg.instagram ?? DEFAULT_CONFIG.instagram;
  const dm = cfg.dmTemplates ?? DEFAULT_CONFIG.dmTemplates;
  const support = cfg.support ?? DEFAULT_CONFIG.support;
  const backend = cfg.backend ?? DEFAULT_CONFIG.backend!;
  const welcome = dm.welcome || cfg.welcomeDmTemplate || '';
  return {
    enabled: cfg.enabled ?? true,
    welcomeDmTemplate: cfg.welcomeDmTemplate || welcome,
    discordEnabled: discord.enabled ?? true,
    publicCommandsEnabled: discord.publicCommandsEnabled ?? true,
    autoReactionsText: (discord.autoReactionsDefault ?? []).join(', '),
    autoThreadDefault: discord.autoThreadDefault ?? false,
    showHelpButtonDefault: discord.showHelpButtonDefault ?? true,
    showFeedbackButtonDefault: discord.showFeedbackButtonDefault ?? false,
    defaultVoucherSlug: discord.defaultVoucherSlug ?? '',
    perUserCooldownSeconds: discord.perUserCooldownSeconds ?? 30,
    dmFallbackEphemeral: discord.dmFallbackEphemeral ?? true,
    helpIntro: discord.helpIntro ?? '',
    tariffsIntro: discord.tariffsIntro ?? '',
    footerText: discord.footerText ?? '',
    supportEnabled: support.enabled ?? false,
    supportEscalationChannelId: support.escalationChannelId ?? '',
    supportTicketPrefix: support.ticketPrefix ?? '',
    supportResponseSla: support.responseSla ?? '',
    supportUrl: support.supportUrl ?? '',
    supportIncludeLiveContext: support.includeLiveContext ?? true,
    supportIncludeBrandProducts: support.includeBrandProducts ?? true,
    backendEnabled: backend.enabled ?? true,
    backendBaseUrl: backend.baseUrl ?? '',
    backendSyncIntervalMinutes: backend.syncIntervalMinutes ?? 15,
    backendSyncUtmCampaigns: backend.syncUtmCampaigns ?? true,
    backendAllowLocalVouchers: backend.allowLocalVouchers ?? false,
    backendTimeoutSeconds: backend.timeoutSeconds ?? 10,
    backendAllowPrivate: backend.allowPrivate ?? false,
    instagramEnabled: instagram.enabled ?? false,
    instagramAutoReplyEnabled: instagram.autoReplyEnabled ?? false,
    instagramCommentKeywordsText: (instagram.commentKeywords ?? []).join(', '),
    instagramDmIntro: instagram.dmIntro ?? '',
    instagramOptInNotice: instagram.optInNotice ?? '',
    dmVoucher: dm.voucher ?? '',
    dmFaq: dm.faq ?? '',
    dmWelcome: welcome,
    dmSupportConfirm: dm.supportConfirm ?? '',
  };
}

function formToConfig(f: SettingsFormState): CommunityConfig {
  const welcome = f.dmWelcome.trim() ? f.dmWelcome : f.welcomeDmTemplate;
  return {
    enabled: f.enabled,
    welcomeDmTemplate: welcome,
    discord: {
      enabled: f.discordEnabled,
      autoReactionsDefault: splitList(f.autoReactionsText),
      autoThreadDefault: f.autoThreadDefault,
      showHelpButtonDefault: f.showHelpButtonDefault,
      showFeedbackButtonDefault: f.showFeedbackButtonDefault,
      defaultVoucherSlug: f.defaultVoucherSlug.trim(),
      helpIntro: f.helpIntro,
      tariffsIntro: f.tariffsIntro,
      publicCommandsEnabled: f.publicCommandsEnabled,
      perUserCooldownSeconds: Number.isFinite(f.perUserCooldownSeconds)
        ? Math.max(0, Math.trunc(f.perUserCooldownSeconds))
        : 0,
      dmFallbackEphemeral: f.dmFallbackEphemeral,
      footerText: f.footerText,
    },
    instagram: {
      enabled: f.instagramEnabled,
      autoReplyEnabled: f.instagramAutoReplyEnabled,
      commentKeywords: splitList(f.instagramCommentKeywordsText),
      dmIntro: f.instagramDmIntro,
      optInNotice: f.instagramOptInNotice,
    },
    dmTemplates: {
      voucher: f.dmVoucher,
      faq: f.dmFaq,
      welcome: f.dmWelcome,
      supportConfirm: f.dmSupportConfirm,
    },
    support: {
      enabled: f.supportEnabled,
      escalationChannelId: f.supportEscalationChannelId.trim(),
      ticketPrefix: f.supportTicketPrefix.trim(),
      responseSla: f.supportResponseSla.trim(),
      supportUrl: f.supportUrl.trim(),
      includeLiveContext: f.supportIncludeLiveContext,
      includeBrandProducts: f.supportIncludeBrandProducts,
    },
    backend: {
      enabled: f.backendEnabled,
      baseUrl: f.backendBaseUrl.trim(),
      syncIntervalMinutes: Number.isFinite(f.backendSyncIntervalMinutes)
        ? Math.max(0, Math.trunc(f.backendSyncIntervalMinutes))
        : 15,
      syncUtmCampaigns: f.backendSyncUtmCampaigns,
      allowLocalVouchers: f.backendAllowLocalVouchers,
      timeoutSeconds: Number.isFinite(f.backendTimeoutSeconds)
        ? Math.max(0, Math.trunc(f.backendTimeoutSeconds))
        : 10,
      allowPrivate: f.backendAllowPrivate,
    },
  };
}

function safeHttpUrl(raw: string | null | undefined): string | null {
  const value = raw?.trim();
  if (!value) {
    return null;
  }
  try {
    const parsed = new URL(value);
    return parsed.protocol === 'https:' || parsed.protocol === 'http:' ? parsed.href : null;
  } catch {
    return null;
  }
}

function splitLines(raw: string): string[] {
  return raw
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line.length > 0);
}

function maskCode(code: string | null | undefined): string {
  const trimmed = (code ?? '').trim();
  if (!trimmed) {
    return '–';
  }
  if (trimmed.length <= 4) {
    return '••••';
  }
  return `••••${trimmed.slice(-4)}`;
}

function slugify(value: string): string {
  return value
    .toLowerCase()
    .trim()
    .replace(/ä/g, 'ae')
    .replace(/ö/g, 'oe')
    .replace(/ü/g, 'ue')
    .replace(/ß/g, 'ss')
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '');
}

/**
 * Community & Interaktion (/community): manages Discord & Instagram community
 * automation, vouchers & claims, interactive FAQs, DM templates and live
 * interaction activity logs.
 */
@Component({
  selector: 'app-community-page',
  imports: [
    LoadError,
    Loading,
    RouterLink,
    ZAlert,
    ZBadge,
    ZButton,
    ZEmptyAction,
    ZEmptyState,
    ZFaq,
    ZField,
    ZIcon,
    ZInput,
    ZMetric,
    ZMetrics,
    ZNum,
    ZPageHeader,
    ZPanel,
    ZPanelActions,
    ZSelect,
    ZSetting,
    ZTabGroup,
    ZTabPanel,
    ZTable,
    ZTableContainer,
    ZToggle,
  ],
  styles: [
    `
      .community-section-head {
        display: flex;
        flex-wrap: wrap;
        justify-content: space-between;
        align-items: center;
        gap: var(--space-3);
      }

      .community-settings-list {
        display: grid;
        gap: var(--space-3);
      }

      .community-grid {
        display: grid;
        gap: var(--space-4);
        grid-template-columns: repeat(auto-fit, minmax(min(100%, 26ch), 1fr));
        align-items: start;
      }

      .community-grid > z-field {
        min-inline-size: 0;
      }

      .community-filter-bar {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-3);
        align-items: end;
      }

      .community-filter-bar > z-field {
        flex: 1 1 18ch;
        min-inline-size: 0;
        max-inline-size: 28ch;
      }

      .community-toggle-inline {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: center;
        min-block-size: var(--control-md);
      }

      .community-chip-bar {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: center;
      }

      .community-faq-preview {
        display: grid;
        gap: var(--space-2);
      }

      .community-faq-answer {
        display: grid;
        gap: var(--space-2);
        max-inline-size: var(--measure);
        white-space: pre-wrap;
      }

      .community-cell-wrap {
        white-space: normal;
        min-inline-size: 16ch;
        max-inline-size: 38ch;
        overflow-wrap: anywhere;
      }

      .community-code-cell {
        display: inline-flex;
        align-items: center;
        gap: var(--space-1);
      }

      .community-link {
        color: var(--info);
        text-decoration: underline;
        text-underline-offset: 0.2em;
      }

      .community-link:hover {
        color: var(--text);
      }

      .community-link:focus-visible {
        outline: 0.125rem solid var(--focus);
        outline-offset: 0.125rem;
        border-radius: var(--radius-sm);
      }

      .community-sticky-save {
        display: flex;
        flex-wrap: wrap;
        justify-content: flex-end;
        align-items: center;
        gap: var(--space-3);
      }

      .community-dm-preview {
        padding: var(--space-4);
        border: 0.0625rem solid var(--border);
        border-radius: var(--radius-md);
        background: var(--surface-sunken);
        white-space: pre-wrap;
        overflow-wrap: anywhere;
        max-inline-size: var(--measure);
      }

      .community-generator-row {
        display: flex;
        flex-wrap: wrap;
        align-items: end;
        gap: var(--space-3);
      }

      .community-generator-row > z-field {
        flex: 1 1 14ch;
        min-inline-size: 0;
        max-inline-size: 22ch;
      }
    `,
  ],
  template: `
    <z-page-header
      title="Community &amp; Interaktion"
      sub="Gutscheine, Hilfe &amp; FAQ, Discord- &amp; Instagram-Automatisierung, DM-Vorlagen und Live-Aktivitätslog."
    />

    <z-tab-group
      ariaLabel="Bereiche für Community und Interaktion"
      [value]="tab()"
      (valueChange)="changeTab($event)"
    >
      <!-- ================================================================ -->
      <!-- TAB 1: Übersicht & Einstellungen                                  -->
      <!-- ================================================================ -->
      <z-tab-panel value="overview" label="Übersicht &amp; Einstellungen">
        @if (tab() === 'overview') {
          <div class="app-content">
            <div class="community-section-head">
              <h2 class="app-subheading">Kennzahlen</h2>
              <button
                zBtn="ghost"
                size="sm"
                type="button"
                [loading]="overviewRes.isLoading()"
                (click)="refreshOverviewAndSettings()"
              >
                <z-icon name="refresh" size="sm" />
                Aktualisieren
              </button>
            </div>

            @if (overviewRes.error()) {
              <app-load-error
                [error]="overviewRes.error()"
                title="Community-Übersicht konnte nicht geladen werden"
                (retry)="overviewRes.reload()"
              />
            } @else if (overviewRes.isLoading() && !overviewRes.hasValue()) {
              <app-loading label="Community-Übersicht wird geladen" [rows]="2" />
            } @else if (overview(); as ov) {
              <section aria-label="Community-Kennzahlen">
                <z-panel flush>
                  <z-metrics>
                    <z-metric
                      label="Aktive Gutscheine"
                      [value]="num(ov.vouchersActive)"
                      [unit]="'/ ' + num(ov.vouchersTotal)"
                      sub="Gesamt angelegt"
                    />
                    <z-metric
                      label="Einlösungen (24h)"
                      [value]="num(ov.claims24h)"
                      [sub]="'Gesamt: ' + num(ov.totalClaims)"
                    />
                    <z-metric
                      label="Aktive FAQs"
                      [value]="num(ov.faqsActive)"
                      sub="Interaktive Einträge"
                    />
                    <z-metric
                      label="Interaktionen (24h)"
                      [value]="num(ov.interactions24h)"
                      sub="Bot- &amp; DM-Aktionen"
                    />
                    <z-metric
                      label="DM-Zustellrate"
                      [value]="formatRate(ov.dmSuccessRate)"
                      sub="Erfolgreiche DMs"
                    />
                  </z-metrics>
                </z-panel>
              </section>
            }

            <section aria-label="Discord-Bot-Status">
              <z-panel title="Discord-Bot-Status" headingLevel="2">
                <ng-container zPanelActions>
                  @if (isAdmin() && discordBotStatus()?.configured) {
                    <button
                      zBtn="secondary"
                      size="sm"
                      type="button"
                      [loading]="syncingCommands()"
                      [disabled]="syncingCommands()"
                      (click)="syncCommands()"
                    >
                      <z-icon name="sync" size="sm" />
                      Slash-Commands synchronisieren
                    </button>
                  }
                  <a zBtn="ghost" size="sm" routerLink="/accounts">Konten öffnen</a>
                </ng-container>
                @if (discordBotRes.isLoading() && !discordBotRes.hasValue()) {
                  <app-loading label="Bot-Status wird geladen" [rows]="1" />
                } @else if (discordBotStatus(); as bot) {
                  @if (bot.configured) {
                    <div class="community-section-head">
                      <div class="community-chip-bar">
                        <z-badge status="success" dot>Verbunden</z-badge>
                        <strong>{{
                          bot.botUser?.globalName || bot.botUser?.username || 'Discord-Bot'
                        }}</strong>
                        @if (bot.guildCount !== undefined) {
                          <span class="z-subtle">{{ num(bot.guildCount) }} Server</span>
                        }
                        <z-badge [status]="bot.interactionsConfigured ? 'info' : 'warning'">
                          {{
                            bot.interactionsConfigured ? 'Interactions aktiv' : 'Interactions offen'
                          }}
                        </z-badge>
                      </div>
                      @if (bot.commandsSyncedAt) {
                        <span class="z-subtle"
                          >Zuletzt synchronisiert: {{ dateTime(bot.commandsSyncedAt) }}</span
                        >
                      }
                    </div>
                  } @else {
                    <z-alert status="info" icon="info" title="Kein Discord-Bot verbunden">
                      Verbinde deinen Discord-Bot unter
                      <a class="community-link" routerLink="/accounts">Konten</a>, um
                      Slash-Commands, DMs und Auto-Reaktionen live zu nutzen.
                    </z-alert>
                  }
                } @else {
                  <span class="z-subtle">Bot-Status aktuell nicht abrufbar.</span>
                }
              </z-panel>
            </section>

            @if (settingsRes.error()) {
              <app-load-error
                [error]="settingsRes.error()"
                title="Community-Einstellungen konnten nicht geladen werden"
                (retry)="settingsRes.reload()"
              />
            } @else if (settingsRes.isLoading() && !settingsRes.hasValue()) {
              <app-loading label="Community-Einstellungen werden geladen" [rows]="4" />
            } @else {
              <form
                class="app-content"
                novalidate
                (submit)="$event.preventDefault(); saveSettings()"
              >
                @if (settingsError()) {
                  <z-alert
                    role="alert"
                    status="danger"
                    icon="error"
                    title="Einstellungen nicht gespeichert"
                  >
                    {{ settingsError() }}
                  </z-alert>
                }

                <z-panel title="Discord-Standardwerte" headingLevel="2">
                  <div class="app-content">
                    <div class="community-settings-list">
                      <z-setting
                        title="Community-Hub aktiv"
                        key="enabled"
                        description="Aktiviert Gutscheine, FAQs und automatisierte Community-Interaktionen global."
                        titleId="cm-global-enabled-lbl"
                      >
                        <z-toggle
                          [checked]="settingsForm().enabled"
                          [disabled]="!canEdit() || savingSettings()"
                          ariaLabelledby="cm-global-enabled-lbl"
                          (checkedChange)="patchSettings('enabled', $event)"
                        />
                      </z-setting>

                      <z-setting
                        title="Discord-Automatisierung aktiv"
                        key="discord.enabled"
                        description="Steuert automatische Reaktionen, Threads und interaktive Buttons auf Discord."
                        titleId="cm-dc-enabled-lbl"
                      >
                        <z-toggle
                          [checked]="settingsForm().discordEnabled"
                          [disabled]="!canEdit() || savingSettings()"
                          ariaLabelledby="cm-dc-enabled-lbl"
                          (checkedChange)="patchSettings('discordEnabled', $event)"
                        />
                      </z-setting>

                      <z-setting
                        title="Öffentliche Slash-Commands"
                        key="discord.publicCommandsEnabled"
                        description="Erlaubt Mitgliedern das Aufrufen von öffentlichen Gutschein-, Tarif- und FAQ-Befehlen."
                        titleId="cm-dc-public-lbl"
                      >
                        <z-toggle
                          [checked]="settingsForm().publicCommandsEnabled"
                          [disabled]="!canEdit() || savingSettings()"
                          ariaLabelledby="cm-dc-public-lbl"
                          (checkedChange)="patchSettings('publicCommandsEnabled', $event)"
                        />
                      </z-setting>

                      <z-setting
                        title="Standard: Auto-Thread"
                        key="discord.autoThreadDefault"
                        description="Erstellt bei neuen Veröffentlichungen standardmäßig einen Diskussions-Thread."
                        titleId="cm-dc-thread-lbl"
                      >
                        <z-toggle
                          [checked]="settingsForm().autoThreadDefault"
                          [disabled]="!canEdit() || savingSettings()"
                          ariaLabelledby="cm-dc-thread-lbl"
                          (checkedChange)="patchSettings('autoThreadDefault', $event)"
                        />
                      </z-setting>

                      <z-setting
                        title="Standard: Hilfe-Button anzeigen"
                        key="discord.showHelpButtonDefault"
                        description="Hängt einen interaktiven Hilfe-/FAQ-Button an neue Discord-Beiträge."
                        titleId="cm-dc-help-btn-lbl"
                      >
                        <z-toggle
                          [checked]="settingsForm().showHelpButtonDefault"
                          [disabled]="!canEdit() || savingSettings()"
                          ariaLabelledby="cm-dc-help-btn-lbl"
                          (checkedChange)="patchSettings('showHelpButtonDefault', $event)"
                        />
                      </z-setting>

                      <z-setting
                        title="Standard: Feedback-Button anzeigen"
                        key="discord.showFeedbackButtonDefault"
                        description="Fügt einen Feedback-Button an Posts an (nur aktiv, wenn das optionale Support-Modul aktiviert ist)."
                        titleId="cm-dc-feedback-btn-lbl"
                      >
                        <z-toggle
                          [checked]="settingsForm().showFeedbackButtonDefault && settingsForm().supportEnabled"
                          [disabled]="!canEdit() || savingSettings() || !settingsForm().supportEnabled"
                          ariaLabelledby="cm-dc-feedback-btn-lbl"
                          (checkedChange)="patchSettings('showFeedbackButtonDefault', $event)"
                        />
                      </z-setting>

                      <z-setting
                        title="Ephemeral-Fallback bei gesperrten DMs"
                        key="discord.dmFallbackEphemeral"
                        description="Zeigt Inhalte nur für den Benutzer sichtbar (ephemeral), falls Direktnachrichten deaktiviert sind."
                        titleId="cm-dc-fallback-lbl"
                      >
                        <z-toggle
                          [checked]="settingsForm().dmFallbackEphemeral"
                          [disabled]="!canEdit() || savingSettings()"
                          ariaLabelledby="cm-dc-fallback-lbl"
                          (checkedChange)="patchSettings('dmFallbackEphemeral', $event)"
                        />
                      </z-setting>
                    </div>

                    <div class="community-grid">
                      <z-field
                        label="Standard-Reaktionen (kommagetrennt)"
                        for="cm-dc-reactions"
                        hint="z. B. 🔥, ❤️, 🎉"
                      >
                        <input
                          zInput
                          id="cm-dc-reactions"
                          type="text"
                          [disabled]="!canEdit() || savingSettings()"
                          [value]="settingsForm().autoReactionsText"
                          (input)="patchSettings('autoReactionsText', $any($event.target).value)"
                        />
                      </z-field>

                      <z-field
                        label="Standard-Gutschein-Slug"
                        for="cm-dc-default-voucher"
                        hint="Optionaler Fallback für allgemeine Gutschein-Buttons."
                      >
                        <input
                          zInput
                          mono
                          id="cm-dc-default-voucher"
                          type="text"
                          list="cm-voucher-slugs"
                          [disabled]="!canEdit() || savingSettings()"
                          [value]="settingsForm().defaultVoucherSlug"
                          (input)="patchSettings('defaultVoucherSlug', $any($event.target).value)"
                        />
                        <datalist id="cm-voucher-slugs">
                          @for (v of vouchers(); track v.id) {
                            <option [value]="v.slug">{{ v.title }}</option>
                          }
                        </datalist>
                      </z-field>

                      <z-field
                        label="Cooldown pro Benutzer (Sekunden)"
                        for="cm-dc-cooldown"
                        hint="Schützt vor Spam bei Button-Klicks und Commands."
                      >
                        <input
                          zInput
                          mono
                          id="cm-dc-cooldown"
                          type="number"
                          min="0"
                          step="1"
                          [disabled]="!canEdit() || savingSettings()"
                          [value]="settingsForm().perUserCooldownSeconds"
                          (input)="
                            patchSettings(
                              'perUserCooldownSeconds',
                              asInt($any($event.target).value, 0)
                            )
                          "
                        />
                      </z-field>
                    </div>

                    <div class="community-grid">
                      <z-field label="Einleitungstext Hilfe" for="cm-dc-help-intro">
                        <textarea
                          zInput
                          id="cm-dc-help-intro"
                          rows="3"
                          [disabled]="!canEdit() || savingSettings()"
                          [value]="settingsForm().helpIntro"
                          (input)="patchSettings('helpIntro', $any($event.target).value)"
                        ></textarea>
                      </z-field>

                      <z-field label="Einleitungstext Tarife" for="cm-dc-tariffs-intro">
                        <textarea
                          zInput
                          id="cm-dc-tariffs-intro"
                          rows="3"
                          [disabled]="!canEdit() || savingSettings()"
                          [value]="settingsForm().tariffsIntro"
                          (input)="patchSettings('tariffsIntro', $any($event.target).value)"
                        ></textarea>
                      </z-field>
                    </div>

                    <z-field label="Footer-Text" for="cm-dc-footer">
                      <input
                        zInput
                        id="cm-dc-footer"
                        type="text"
                        [disabled]="!canEdit() || savingSettings()"
                        [value]="settingsForm().footerText"
                        (input)="patchSettings('footerText', $any($event.target).value)"
                      />
                    </z-field>
                  </div>
                </z-panel>

                <z-panel title="Zenit-Hosting Backend (Rabatte &amp; Kampagnen)" headingLevel="2">
                  <div class="app-content">
                    <z-alert status="info" icon="info" title="Backend-orientierter Modus">
                      Alle finanziellen Aktionen, Rabatt-Kampagnen, Eckdaten und echten
                      Gutscheincodes werden ausschließlich vom Zenit-Hosting-Backend verwaltet.
                      Posts, Reels, KI-Bilder und Ausspielung bleiben vollständig in ZenitCast.
                    </z-alert>

                    @if (backendStatus(); as bs) {
                      <div class="z-cluster">
                        <z-badge
                          [status]="
                            bs.lastError
                              ? 'danger'
                              : bs.configured
                                ? 'success'
                                : 'neutral'
                          "
                          dot
                        >
                          {{
                            bs.lastError
                              ? 'Sync-Fehler'
                              : bs.configured
                                ? 'Verbunden'
                                : 'Nicht konfiguriert'
                          }}
                        </z-badge>
                        <z-badge status="neutral">
                          {{ bs.hasApiKey ? 'API-Key gespeichert' : 'Kein API-Key' }}
                        </z-badge>
                        @if (bs.lastSyncAt) {
                          <span class="caption z-muted">
                            Letzter Sync: {{ dateTime(bs.lastSyncAt) }} ({{
                              bs.campaignsSynced
                            }}
                            Kampagne(n))
                          </span>
                        }
                      </div>
                      @if (bs.lastError) {
                        <z-alert status="danger" icon="error" title="Letzter Sync-Fehler">
                          {{ bs.lastError }}
                        </z-alert>
                      }
                    }

                    <div class="community-settings-list">
                      <z-setting
                        title="Backend-Anbindung aktivieren"
                        key="backend.enabled"
                        description="Synchronisiert Kampagnen-Eckdaten und bezieht Gutscheincodes live vom Zenit-Hosting-Backend."
                        titleId="cm-be-enabled-lbl"
                      >
                        <z-toggle
                          [checked]="settingsForm().backendEnabled"
                          [disabled]="!canEdit() || savingSettings()"
                          ariaLabelledby="cm-be-enabled-lbl"
                          (checkedChange)="patchSettings('backendEnabled', $event)"
                        />
                      </z-setting>

                      <z-setting
                        title="UTM-Kampagnen mitsynchronisieren"
                        key="backend.syncUtmCampaigns"
                        description="Spiegelt aktive Backend-Kampagnen automatisch nach /campaigns für UTM-Tracking in Posts, Reels und Bildern."
                        titleId="cm-be-utm-lbl"
                      >
                        <z-toggle
                          [checked]="settingsForm().backendSyncUtmCampaigns"
                          [disabled]="!canEdit() || savingSettings()"
                          ariaLabelledby="cm-be-utm-lbl"
                          (checkedChange)="patchSettings('backendSyncUtmCampaigns', $event)"
                        />
                      </z-setting>

                      <z-setting
                        title="Interne / Cluster-URLs erlauben"
                        key="backend.allowPrivate"
                        description="Erlaubt private Kubernetes-Service-URLs (z. B. http://backend.zenit.svc.cluster.local)."
                        titleId="cm-be-priv-lbl"
                      >
                        <z-toggle
                          [checked]="settingsForm().backendAllowPrivate"
                          [disabled]="!canEdit() || savingSettings()"
                          ariaLabelledby="cm-be-priv-lbl"
                          (checkedChange)="patchSettings('backendAllowPrivate', $event)"
                        />
                      </z-setting>
                    </div>

                    <div class="community-grid">
                      <z-field
                        label="Backend-Basis-URL"
                        for="cm-be-url"
                        hint="Ohne abschließenden Slash, z. B. https://api.zenit-hosting.de/internal/zenitcast"
                      >
                        <input
                          zInput
                          mono
                          id="cm-be-url"
                          type="url"
                          [disabled]="!canEdit() || savingSettings()"
                          [value]="settingsForm().backendBaseUrl"
                          (input)="patchSettings('backendBaseUrl', $any($event.target).value)"
                        />
                      </z-field>

                      <z-field
                        label="Sync-Intervall (Minuten)"
                        for="cm-be-interval"
                        hint="Wie oft ZenitCast Kampagnen-Eckdaten abruft (Standard: 15)."
                      >
                        <input
                          zInput
                          mono
                          id="cm-be-interval"
                          type="number"
                          min="0"
                          max="1440"
                          [disabled]="!canEdit() || savingSettings()"
                          [value]="settingsForm().backendSyncIntervalMinutes"
                          (input)="
                            patchSettings(
                              'backendSyncIntervalMinutes',
                              asInt($any($event.target).value, 15)
                            )
                          "
                        />
                      </z-field>
                    </div>

                    @if (isAdmin()) {
                      <div class="community-grid">
                        <z-field
                          label="Backend API-Key (nur schreiben)"
                          for="cm-be-key"
                          hint="Wird verschlüsselt im Vault gespeichert und nie wieder im Klartext angezeigt."
                        >
                          <input
                            zInput
                            mono
                            id="cm-be-key"
                            type="password"
                            autocomplete="new-password"
                            placeholder="Neuen API-Key eingeben …"
                            [disabled]="savingBackendKey()"
                            [value]="backendApiKeyInput()"
                            (input)="backendApiKeyInput.set($any($event.target).value)"
                          />
                        </z-field>
                      </div>
                      <div class="z-cluster">
                        <button
                          zBtn="secondary"
                          size="sm"
                          type="button"
                          [loading]="savingBackendKey()"
                          [disabled]="savingBackendKey() || !backendApiKeyInput().trim()"
                          (click)="saveBackendKey()"
                        >
                          API-Key speichern
                        </button>
                        @if (backendStatus()?.hasApiKey) {
                          <button
                            zBtn="ghost"
                            size="sm"
                            type="button"
                            [disabled]="savingBackendKey()"
                            (click)="clearBackendKey()"
                          >
                            API-Key entfernen
                          </button>
                        }
                        <button
                          zBtn="ghost"
                          size="sm"
                          type="button"
                          [loading]="testingBackend()"
                          [disabled]="testingBackend()"
                          (click)="testBackend()"
                        >
                          Verbindung testen
                        </button>
                      </div>
                    }

                    @if (canEdit()) {
                      <div class="z-cluster">
                        <button
                          zBtn="secondary"
                          size="sm"
                          type="button"
                          [loading]="syncingBackend()"
                          [disabled]="syncingBackend()"
                          (click)="syncBackend()"
                        >
                          <z-icon name="refresh" size="sm" />
                          Kampagnen jetzt synchronisieren
                        </button>
                      </div>
                    }
                  </div>
                </z-panel>

                <z-panel title="Support-Modul (optional)" headingLevel="2">
                  <div class="app-content">
                    <div class="community-settings-list">
                      <z-setting
                        title="Support-Modul aktivieren"
                        key="support.enabled"
                        description="Standardmäßig aus – ZenitCast übernimmt Werbung &amp; Marketing, Support läuft über das Haupt-Backend."
                        titleId="cm-sup-enabled-lbl"
                      >
                        <z-toggle
                          [checked]="settingsForm().supportEnabled"
                          [disabled]="!canEdit() || savingSettings()"
                          ariaLabelledby="cm-sup-enabled-lbl"
                          (checkedChange)="patchSettings('supportEnabled', $event)"
                        />
                      </z-setting>
                    </div>

                    @if (settingsForm().supportEnabled) {
                      <div class="community-grid">
                        <z-field
                          label="Eskalations-Kanal-ID"
                          for="cm-sup-channel"
                          hint="Discord-Kanal-ID für offene Support-Anfragen."
                        >
                          <input
                            zInput
                            mono
                            id="cm-sup-channel"
                            type="text"
                            [disabled]="!canEdit() || savingSettings()"
                            [value]="settingsForm().supportEscalationChannelId"
                            (input)="
                              patchSettings('supportEscalationChannelId', $any($event.target).value)
                            "
                          />
                        </z-field>

                        <z-field label="Ticket-Präfix" for="cm-sup-prefix" hint="z. B. ZC oder SUP">
                          <input
                            zInput
                            mono
                            id="cm-sup-prefix"
                            type="text"
                            [disabled]="!canEdit() || savingSettings()"
                            [value]="settingsForm().supportTicketPrefix"
                            (input)="patchSettings('supportTicketPrefix', $any($event.target).value)"
                          />
                        </z-field>

                        <z-field
                          label="Reaktionszeit (SLA)"
                          for="cm-sup-sla"
                          hint="z. B. innerhalb von 24 Stunden"
                        >
                          <input
                            zInput
                            id="cm-sup-sla"
                            type="text"
                            [disabled]="!canEdit() || savingSettings()"
                            [value]="settingsForm().supportResponseSla"
                            (input)="patchSettings('supportResponseSla', $any($event.target).value)"
                          />
                        </z-field>

                        <z-field
                          label="Support-URL"
                          for="cm-sup-url"
                          hint="Externe Helpdesk- oder Ticket-Seite (https://...)."
                        >
                          <input
                            zInput
                            id="cm-sup-url"
                            type="url"
                            [disabled]="!canEdit() || savingSettings()"
                            [value]="settingsForm().supportUrl"
                            (input)="patchSettings('supportUrl', $any($event.target).value)"
                          />
                        </z-field>
                      </div>
                    }

                    <div class="community-settings-list">
                      <z-setting
                        title="Live-Kontext einbeziehen"
                        key="support.includeLiveContext"
                        description="Nutzt aktuelle Kanal- und Status-Kontexte bei Produkt-FAQs und Aktionshinweisen."
                        titleId="cm-sup-live-lbl"
                      >
                        <z-toggle
                          [checked]="settingsForm().supportIncludeLiveContext"
                          [disabled]="!canEdit() || savingSettings()"
                          ariaLabelledby="cm-sup-live-lbl"
                          (checkedChange)="patchSettings('supportIncludeLiveContext', $event)"
                        />
                      </z-setting>

                      <z-setting
                        title="Marken-Produkte einbeziehen"
                        key="support.includeBrandProducts"
                        description="Berücksichtigt konfigurierte Tarife und Produkte in Produkt-FAQs und Tarifübersichten."
                        titleId="cm-sup-brand-lbl"
                      >
                        <z-toggle
                          [checked]="settingsForm().supportIncludeBrandProducts"
                          [disabled]="!canEdit() || savingSettings()"
                          ariaLabelledby="cm-sup-brand-lbl"
                          (checkedChange)="patchSettings('supportIncludeBrandProducts', $event)"
                        />
                      </z-setting>
                    </div>
                  </div>
                </z-panel>

                @if (canEdit()) {
                  <div class="community-sticky-save">
                    <span class="z-subtle">Konfigurationsversion {{ settingsVersion() }}</span>
                    @if (settingsDirty()) {
                      <button
                        zBtn="ghost"
                        type="button"
                        [disabled]="savingSettings()"
                        (click)="resetSettings()"
                      >
                        Zurücksetzen
                      </button>
                    }
                    <button
                      zBtn="primary"
                      type="submit"
                      [loading]="savingSettings()"
                      [disabled]="savingSettings()"
                    >
                      Einstellungen speichern
                    </button>
                  </div>
                }
              </form>

              <section class="app-content" aria-labelledby="cm-diag-heading">
                <h2 id="cm-diag-heading" class="app-subheading">Discord-Diagnosetools</h2>
                <div class="app-columns">
                  <z-panel title="Test-DM senden" headingLevel="3">
                    <form
                      class="app-form"
                      novalidate
                      (submit)="$event.preventDefault(); sendTestDm()"
                    >
                      <z-field
                        label="Discord-Benutzer-ID"
                        for="cm-diag-dm-user"
                        hint="Numerische Snowflake-ID des Empfängers."
                      >
                        <input
                          zInput
                          mono
                          id="cm-diag-dm-user"
                          type="text"
                          autocomplete="off"
                          [disabled]="!canEdit() || testingDm()"
                          [value]="dmTestUserId()"
                          (input)="dmTestUserId.set($any($event.target).value)"
                        />
                      </z-field>
                      <z-field label="Test-Nachricht" for="cm-diag-dm-msg">
                        <textarea
                          zInput
                          id="cm-diag-dm-msg"
                          rows="3"
                          [disabled]="!canEdit() || testingDm()"
                          [value]="dmTestMessage()"
                          (input)="dmTestMessage.set($any($event.target).value)"
                        ></textarea>
                      </z-field>
                      @if (dmTestStatus(); as res) {
                        <z-alert
                          [attr.role]="res.ok ? 'status' : 'alert'"
                          [status]="res.ok ? 'success' : 'danger'"
                          [icon]="res.ok ? 'check' : 'error'"
                          [title]="res.ok ? 'Test-DM gesendet' : 'Test-DM fehlgeschlagen'"
                        >
                          {{ res.message }}
                        </z-alert>
                      }
                      <div class="z-cluster">
                        <button
                          zBtn="secondary"
                          type="submit"
                          [loading]="testingDm()"
                          [disabled]="
                            !canEdit() ||
                            testingDm() ||
                            !dmTestUserId().trim() ||
                            !dmTestMessage().trim()
                          "
                        >
                          Test-DM senden
                        </button>
                      </div>
                    </form>
                  </z-panel>

                  <z-panel title="Test-Reaktionen hinzufügen" headingLevel="3">
                    <form
                      class="app-form"
                      novalidate
                      (submit)="$event.preventDefault(); sendTestReactions()"
                    >
                      <z-field label="Kanal-ID" for="cm-diag-react-ch">
                        <input
                          zInput
                          mono
                          id="cm-diag-react-ch"
                          type="text"
                          autocomplete="off"
                          [disabled]="!canEdit() || testingReact()"
                          [value]="reactTestChannelId()"
                          (input)="reactTestChannelId.set($any($event.target).value)"
                        />
                      </z-field>
                      <z-field label="Nachrichten-ID" for="cm-diag-react-msg">
                        <input
                          zInput
                          mono
                          id="cm-diag-react-msg"
                          type="text"
                          autocomplete="off"
                          [disabled]="!canEdit() || testingReact()"
                          [value]="reactTestMessageId()"
                          (input)="reactTestMessageId.set($any($event.target).value)"
                        />
                      </z-field>
                      <z-field
                        label="Emojis (kommagetrennt)"
                        for="cm-diag-react-emojis"
                        hint="z. B. 🔥, ✅, 🎉"
                      >
                        <input
                          zInput
                          id="cm-diag-react-emojis"
                          type="text"
                          [disabled]="!canEdit() || testingReact()"
                          [value]="reactTestEmojis()"
                          (input)="reactTestEmojis.set($any($event.target).value)"
                        />
                      </z-field>
                      @if (reactTestStatus(); as res) {
                        <z-alert
                          [attr.role]="res.ok ? 'status' : 'alert'"
                          [status]="res.ok ? 'success' : 'danger'"
                          [icon]="res.ok ? 'check' : 'error'"
                          [title]="
                            res.ok ? 'Test-Reaktionen gesetzt' : 'Test-Reaktionen fehlgeschlagen'
                          "
                        >
                          {{ res.message }}
                        </z-alert>
                      }
                      <div class="z-cluster">
                        <button
                          zBtn="secondary"
                          type="submit"
                          [loading]="testingReact()"
                          [disabled]="
                            !canEdit() ||
                            testingReact() ||
                            !reactTestChannelId().trim() ||
                            !reactTestMessageId().trim() ||
                            !reactTestEmojis().trim()
                          "
                        >
                          Test-Reaktionen testen
                        </button>
                      </div>
                    </form>
                  </z-panel>
                </div>
              </section>
            }
          </div>
        }
      </z-tab-panel>

      <!-- ================================================================ -->
      <!-- TAB 2: Kampagnen & Gutscheine                                     -->
      <!-- ================================================================ -->
      <z-tab-panel value="vouchers" label="Kampagnen &amp; Gutscheine">
        @if (tab() === 'vouchers') {
          <div class="app-content">
            @if (!settingsForm().backendAllowLocalVouchers) {
              <z-alert status="info" icon="info" title="Schreibgeschützt — verwaltet vom Backend">
                Rabattcodes, Budgets und Kampagnen-Eckdaten stammen ausschließlich vom
                Zenit-Hosting-Backend. Posts, Reels, KI-Bilder und Distribution erzeugst du weiter
                hier in ZenitCast.
              </z-alert>
            }

            <div class="community-section-head">
              <div class="community-toggle-inline">
                <z-toggle
                  [checked]="vouchersActiveOnly()"
                  ariaLabelledby="cm-vouchers-active-filter"
                  (checkedChange)="vouchersActiveOnly.set($event)"
                />
                <span id="cm-vouchers-active-filter">Nur aktive Kampagnen</span>
              </div>
              <div class="z-cluster">
                @if (canEdit() && !settingsForm().backendAllowLocalVouchers) {
                  <button
                    zBtn="secondary"
                    size="sm"
                    type="button"
                    [loading]="syncingBackend()"
                    [disabled]="syncingBackend()"
                    (click)="syncBackend()"
                  >
                    <z-icon name="refresh" size="sm" />
                    Jetzt synchronisieren
                  </button>
                }
                <button
                  zBtn="ghost"
                  size="sm"
                  type="button"
                  [loading]="vouchersRes.isLoading()"
                  (click)="vouchersRes.reload()"
                >
                  <z-icon name="refresh" size="sm" />
                  Aktualisieren
                </button>
                @if (canEdit() && settingsForm().backendAllowLocalVouchers) {
                  <button zBtn="primary" size="sm" type="button" (click)="openNewVoucher()">
                    <z-icon name="add" size="sm" />
                    Neuer Gutschein
                  </button>
                }
              </div>
            </div>

            @if (voucherEditorOpen()) {
              <z-panel
                [title]="voucherForm().id ? 'Gutschein bearbeiten' : 'Neuen Gutschein anlegen'"
                headingLevel="2"
              >
                <form
                  #voucherEditorEl
                  class="app-content"
                  novalidate
                  (submit)="$event.preventDefault(); saveVoucher()"
                >
                  @if (voucherError()) {
                    <z-alert
                      role="alert"
                      status="danger"
                      icon="error"
                      title="Gutschein nicht gespeichert"
                    >
                      {{ voucherError() }}
                    </z-alert>
                  }

                  <div class="community-grid">
                    <z-field label="Titel" for="cm-v-title">
                      <input
                        zInput
                        #voucherTitleInput
                        id="cm-v-title"
                        type="text"
                        required
                        [disabled]="savingVoucher()"
                        [value]="voucherForm().title"
                        (input)="onVoucherTitleInput($any($event.target).value)"
                      />
                    </z-field>

                    <z-field
                      label="Slug"
                      for="cm-v-slug"
                      hint="Eindeutige ID für Commands &amp; Buttons."
                    >
                      <input
                        zInput
                        mono
                        id="cm-v-slug"
                        type="text"
                        required
                        [disabled]="savingVoucher()"
                        [value]="voucherForm().slug"
                        (input)="patchVoucher('slug', $any($event.target).value)"
                      />
                    </z-field>

                    <z-field
                      label="Rabatt-Label"
                      for="cm-v-discount"
                      hint="z. B. 15 % Rabatt oder 5 € Guthaben"
                    >
                      <input
                        zInput
                        id="cm-v-discount"
                        type="text"
                        required
                        [disabled]="savingVoucher()"
                        [value]="voucherForm().discountLabel"
                        (input)="patchVoucher('discountLabel', $any($event.target).value)"
                      />
                    </z-field>

                    <z-field label="Code-Modus" for="cm-v-mode">
                      <z-select>
                        <select
                          id="cm-v-mode"
                          [disabled]="savingVoucher()"
                          [value]="voucherForm().codeMode"
                          (change)="patchVoucher('codeMode', $any($event.target).value)"
                        >
                          <option value="shared">Shared (ein gemeinsamer Code)</option>
                          <option value="unique_pool">Unique Pool (einmalige Codes)</option>
                        </select>
                      </z-select>
                    </z-field>
                  </div>

                  <z-field label="Beschreibung (optional)" for="cm-v-desc">
                    <textarea
                      zInput
                      id="cm-v-desc"
                      rows="2"
                      [disabled]="savingVoucher()"
                      [value]="voucherForm().description"
                      (input)="patchVoucher('description', $any($event.target).value)"
                    ></textarea>
                  </z-field>

                  @if (voucherForm().codeMode === 'shared') {
                    <z-field
                      label="Shared-Code"
                      for="cm-v-shared-code"
                      hint="Dieser Code wird an alle Berechtigten ausgegeben. Wird nicht in Logs geschrieben."
                    >
                      <input
                        zInput
                        mono
                        id="cm-v-shared-code"
                        type="text"
                        autocomplete="off"
                        [disabled]="savingVoucher()"
                        [value]="voucherForm().sharedCode"
                        (input)="patchVoucher('sharedCode', $any($event.target).value)"
                      />
                    </z-field>
                  } @else {
                    <div class="app-content">
                      <div class="community-generator-row">
                        <z-field label="Code-Präfix" for="cm-v-gen-prefix">
                          <input
                            zInput
                            mono
                            id="cm-v-gen-prefix"
                            type="text"
                            maxlength="16"
                            autocomplete="off"
                            [disabled]="savingVoucher()"
                            [value]="poolGenPrefix()"
                            (input)="poolGenPrefix.set($any($event.target).value)"
                          />
                        </z-field>
                        <z-field label="Anzahl (5–100)" for="cm-v-gen-count">
                          <input
                            zInput
                            mono
                            id="cm-v-gen-count"
                            type="number"
                            min="5"
                            max="100"
                            step="1"
                            [disabled]="savingVoucher()"
                            [value]="poolGenCount()"
                            (input)="poolGenCount.set(asInt($any($event.target).value, 20))"
                          />
                        </z-field>
                        <button
                          zBtn="secondary"
                          type="button"
                          [disabled]="savingVoucher()"
                          (click)="generatePoolCodes()"
                        >
                          <z-icon name="add" size="sm" />
                          Codes generieren
                        </button>
                      </div>
                      <z-field
                        label="Code-Pool (ein Code pro Zeile)"
                        for="cm-v-code-pool"
                        [hint]="poolLineCountHint()"
                      >
                        <textarea
                          zInput
                          mono
                          id="cm-v-code-pool"
                          rows="5"
                          autocomplete="off"
                          [disabled]="savingVoucher()"
                          [value]="voucherForm().codePoolText"
                          (input)="patchVoucher('codePoolText', $any($event.target).value)"
                        ></textarea>
                      </z-field>
                    </div>
                  }

                  <div class="community-grid">
                    <z-field
                      label="Max. Claims (0 = unbegrenzt)"
                      for="cm-v-max-claims"
                      hint="Relevant im Shared-Modus."
                    >
                      <input
                        zInput
                        mono
                        id="cm-v-max-claims"
                        type="number"
                        min="0"
                        step="1"
                        [disabled]="savingVoucher()"
                        [value]="voucherForm().maxClaims"
                        (input)="patchVoucher('maxClaims', asInt($any($event.target).value, 0))"
                      />
                    </z-field>

                    <z-field label="Limit pro Benutzer" for="cm-v-per-user">
                      <input
                        zInput
                        mono
                        id="cm-v-per-user"
                        type="number"
                        min="1"
                        step="1"
                        [disabled]="savingVoucher()"
                        [value]="voucherForm().perUserLimit"
                        (input)="patchVoucher('perUserLimit', asInt($any($event.target).value, 1))"
                      />
                    </z-field>

                    <z-field label="Cooldown (Sekunden)" for="cm-v-cooldown">
                      <input
                        zInput
                        mono
                        id="cm-v-cooldown"
                        type="number"
                        min="0"
                        step="1"
                        [disabled]="savingVoucher()"
                        [value]="voucherForm().cooldownSeconds"
                        (input)="
                          patchVoucher('cooldownSeconds', asInt($any($event.target).value, 0))
                        "
                      />
                    </z-field>

                    <z-field
                      label="Einlöse-URL (optional)"
                      for="cm-v-redeem-url"
                      hint="https://..."
                    >
                      <input
                        zInput
                        id="cm-v-redeem-url"
                        type="url"
                        [disabled]="savingVoucher()"
                        [value]="voucherForm().redeemUrl"
                        (input)="patchVoucher('redeemUrl', $any($event.target).value)"
                      />
                    </z-field>

                    <z-field label="Gültig ab (optional)" for="cm-v-starts">
                      <input
                        zInput
                        id="cm-v-starts"
                        type="datetime-local"
                        [disabled]="savingVoucher()"
                        [value]="voucherForm().startsAt"
                        (input)="patchVoucher('startsAt', $any($event.target).value)"
                      />
                    </z-field>

                    <z-field label="Gültig bis (optional)" for="cm-v-ends">
                      <input
                        zInput
                        id="cm-v-ends"
                        type="datetime-local"
                        [disabled]="savingVoucher()"
                        [value]="voucherForm().endsAt"
                        (input)="patchVoucher('endsAt', $any($event.target).value)"
                      />
                    </z-field>
                  </div>

                  <div class="community-toggle-inline">
                    <z-toggle
                      [checked]="voucherForm().active"
                      [disabled]="savingVoucher()"
                      ariaLabelledby="cm-v-active-lbl"
                      (checkedChange)="patchVoucher('active', $event)"
                    />
                    <span id="cm-v-active-lbl">Gutschein aktiv</span>
                  </div>

                  <div class="app-actions">
                    <button
                      zBtn="ghost"
                      type="button"
                      [disabled]="savingVoucher()"
                      (click)="closeVoucherEditor()"
                    >
                      Abbrechen
                    </button>
                    <button
                      zBtn="primary"
                      type="submit"
                      [loading]="savingVoucher()"
                      [disabled]="savingVoucher()"
                    >
                      {{ voucherForm().id ? 'Änderungen speichern' : 'Gutschein erstellen' }}
                    </button>
                  </div>
                </form>
              </z-panel>
            }

            @if (vouchersRes.error()) {
              <app-load-error
                [error]="vouchersRes.error()"
                title="Gutscheine konnten nicht geladen werden"
                (retry)="vouchersRes.reload()"
              />
            } @else if (vouchersRes.isLoading() && !vouchersRes.hasValue()) {
              <app-loading label="Gutscheine werden geladen" />
            } @else if (vouchers().length === 0) {
              <z-panel title="Keine Gutscheine" headingLevel="2">
                <z-empty-state title="Noch keine Gutscheine vorhanden">
                  Lege einen Gutschein mit gemeinsamem Code oder einmaligem Code-Pool an, damit
                  deine Community ihn über Discord oder Instagram abrufen kann.
                  @if (canEdit()) {
                    <button zEmptyAction zBtn="primary" type="button" (click)="openNewVoucher()">
                      Gutschein anlegen
                    </button>
                  }
                </z-empty-state>
              </z-panel>
            } @else {
              <z-panel title="Alle Gutscheine" headingLevel="2" flush>
                <z-table-container>
                  <table zTable aria-label="Gutscheine">
                    <thead>
                      <tr>
                        <th scope="col">Titel</th>
                        <th scope="col">Slug</th>
                        <th scope="col">Modus</th>
                        <th scope="col">Rabatt</th>
                        <th scope="col" zNum>Verfügbar / Claims</th>
                        <th scope="col">Status</th>
                        <th scope="col"><span class="z-visually-hidden">Aktionen</span></th>
                      </tr>
                    </thead>
                    <tbody>
                      @for (v of vouchers(); track v.id) {
                        <tr>
                          <td class="community-cell-wrap">
                            <div>{{ v.title }}</div>
                            @if (v.productFocus) {
                              <div class="caption z-muted">Fokus: {{ v.productFocus }}</div>
                            }
                            @if (v.keyPoints && v.keyPoints.length > 0) {
                              <div class="caption z-muted">{{ v.keyPoints.join(' · ') }}</div>
                            }
                          </td>
                          <td class="z-mono">{{ v.slug }}</td>
                          <td>
                            <z-badge [status]="v.codeMode === 'external' ? 'info' : 'neutral'">{{
                              v.codeMode === 'external'
                                ? 'Backend (Live)'
                                : v.codeMode === 'unique_pool'
                                  ? 'Unique Pool'
                                  : 'Shared'
                            }}</z-badge>
                          </td>
                          <td>{{ v.discountLabel }}</td>
                          <td class="z-mono" zNum>{{ voucherAvailability(v) }}</td>
                          <td>
                            <z-badge [status]="v.active ? 'success' : 'neutral'" dot>{{
                              v.active ? 'Aktiv' : 'Inaktiv'
                            }}</z-badge>
                          </td>
                          <td>
                            <div class="app-actions app-actions--nowrap">
                              <button
                                zBtn="ghost"
                                size="sm"
                                type="button"
                                (click)="openVoucherClaims(v)"
                              >
                                Claims ansehen
                              </button>
                              @if (canEdit() && settingsForm().backendAllowLocalVouchers && v.codeMode !== 'external') {
                                <button
                                  zBtn="ghost"
                                  iconOnly
                                  size="sm"
                                  type="button"
                                  [attr.aria-label]="'Gutschein bearbeiten: ' + v.title"
                                  (click)="openEditVoucher(v)"
                                >
                                  <z-icon name="edit" size="sm" />
                                </button>
                                <button
                                  zBtn="ghost"
                                  iconOnly
                                  size="sm"
                                  type="button"
                                  [disabled]="deletingVoucherId() === v.id"
                                  [attr.aria-label]="'Gutschein löschen: ' + v.title"
                                  (click)="confirmDeleteVoucher(v)"
                                >
                                  <z-icon name="delete" size="sm" />
                                </button>
                              }
                            </div>
                          </td>
                        </tr>
                      }
                    </tbody>
                  </table>
                </z-table-container>
              </z-panel>
            }

            @if (selectedVoucherForClaims(); as target) {
              <z-panel [title]="'Claims: ' + target.title" headingLevel="2" flush>
                <ng-container zPanelActions>
                  @if (claims().length > 0) {
                    <button
                      zBtn="secondary"
                      size="sm"
                      type="button"
                      (click)="exportClaimsCsv(target)"
                    >
                      <z-icon name="download" size="sm" />
                      Als CSV exportieren
                    </button>
                  }
                  <button
                    zBtn="ghost"
                    size="sm"
                    type="button"
                    [loading]="claimsLoading()"
                    (click)="openVoucherClaims(target)"
                  >
                    Aktualisieren
                  </button>
                  <button zBtn="ghost" size="sm" type="button" (click)="closeVoucherClaims()">
                    Schließen
                  </button>
                </ng-container>

                @if (claimsError()) {
                  <div class="app-panel-inset">
                    <z-alert
                      role="alert"
                      status="danger"
                      icon="error"
                      title="Claims konnten nicht geladen werden"
                    >
                      {{ claimsError() }}
                    </z-alert>
                  </div>
                } @else if (claimsLoading()) {
                  <div class="app-panel-inset">
                    <app-loading label="Claims werden geladen" [rows]="2" />
                  </div>
                } @else if (claims().length === 0) {
                  <z-empty-state title="Noch keine Einlösungen">
                    Für diesen Gutschein wurden bisher keine Codes ausgegeben.
                  </z-empty-state>
                } @else {
                  <z-table-container>
                    <table zTable aria-label="Gutschein-Einlösungen">
                      <thead>
                        <tr>
                          <th scope="col">Zeit</th>
                          <th scope="col">Plattform</th>
                          <th scope="col">Benutzer</th>
                          <th scope="col">Code</th>
                          <th scope="col">Zustellung</th>
                        </tr>
                      </thead>
                      <tbody>
                        @for (c of claims(); track c.id) {
                          <tr>
                            <td class="z-mono">{{ dateTime(c.createdAt) }}</td>
                            <td>
                              <z-badge status="neutral">{{ c.platform }}</z-badge>
                            </td>
                            <td>{{ c.username || c.externalUserId }}</td>
                            <td>
                              <span class="community-code-cell">
                                <span class="z-mono">{{
                                  isClaimCodeVisible(c.id) ? c.codeIssued : maskCode(c.codeIssued)
                                }}</span>
                                <button
                                  zBtn="ghost"
                                  iconOnly
                                  size="sm"
                                  type="button"
                                  [attr.aria-label]="
                                    isClaimCodeVisible(c.id) ? 'Code verbergen' : 'Code anzeigen'
                                  "
                                  (click)="toggleClaimCodeVisibility(c.id)"
                                >
                                  <z-icon
                                    [name]="
                                      isClaimCodeVisible(c.id) ? 'visibility_off' : 'visibility'
                                    "
                                    size="sm"
                                  />
                                </button>
                              </span>
                            </td>
                            <td>
                              <div class="z-cluster">
                                @if (c.dmSent) {
                                  <z-badge status="success" dot>DM gesendet</z-badge>
                                } @else if (c.dmFallback) {
                                  <z-badge status="warning" dot>Ephemeral-Fallback</z-badge>
                                } @else {
                                  <z-badge status="neutral" dot>Ausstehend</z-badge>
                                }
                              </div>
                            </td>
                          </tr>
                        }
                      </tbody>
                    </table>
                  </z-table-container>
                }
              </z-panel>
            }
          </div>
        }
      </z-tab-panel>

      <!-- ================================================================ -->
      <!-- TAB 3: Hilfe & FAQ                                                -->
      <!-- ================================================================ -->
      <z-tab-panel value="faqs" label="Hilfe &amp; FAQ">
        @if (tab() === 'faqs') {
          <div class="app-content">
            <div class="community-section-head">
              <div class="community-filter-bar">
                <z-field label="FAQs durchsuchen" for="cm-faq-search">
                  <input
                    zInput
                    size="sm"
                    id="cm-faq-search"
                    type="search"
                    [value]="faqSearch()"
                    (input)="faqSearch.set($any($event.target).value)"
                  />
                </z-field>
                <div class="community-toggle-inline">
                  <z-toggle
                    [checked]="faqsActiveOnly()"
                    ariaLabelledby="cm-faqs-active-filter"
                    (checkedChange)="faqsActiveOnly.set($event)"
                  />
                  <span id="cm-faqs-active-filter">Nur aktive FAQs</span>
                </div>
              </div>
              <div class="z-cluster">
                <button
                  zBtn="ghost"
                  size="sm"
                  type="button"
                  [loading]="faqsRes.isLoading()"
                  (click)="faqsRes.reload()"
                >
                  <z-icon name="refresh" size="sm" />
                  Aktualisieren
                </button>
                @if (canEdit()) {
                  <button zBtn="primary" size="sm" type="button" (click)="openNewFaq()">
                    <z-icon name="add" size="sm" />
                    Neue FAQ
                  </button>
                }
              </div>
            </div>

            @if (faqEditorOpen()) {
              <z-panel
                [title]="faqForm().id ? 'FAQ bearbeiten' : 'Neue FAQ anlegen'"
                headingLevel="2"
              >
                <form
                  #faqEditorEl
                  class="app-content"
                  novalidate
                  (submit)="$event.preventDefault(); saveFaq()"
                >
                  @if (faqError()) {
                    <z-alert
                      role="alert"
                      status="danger"
                      icon="error"
                      title="FAQ nicht gespeichert"
                    >
                      {{ faqError() }}
                    </z-alert>
                  }

                  <z-field label="Frage" for="cm-f-question">
                    <input
                      zInput
                      #faqQuestionInput
                      id="cm-f-question"
                      type="text"
                      required
                      [disabled]="savingFaq()"
                      [value]="faqForm().question"
                      (input)="onFaqQuestionInput($any($event.target).value)"
                    />
                  </z-field>

                  <z-field label="Antwort" for="cm-f-answer">
                    <textarea
                      zInput
                      id="cm-f-answer"
                      rows="4"
                      required
                      [disabled]="savingFaq()"
                      [value]="faqForm().answer"
                      (input)="patchFaq('answer', $any($event.target).value)"
                    ></textarea>
                  </z-field>

                  <div class="community-grid">
                    <z-field
                      label="Thema"
                      for="cm-f-topic"
                      hint="z. B. Tarife, Support, Gutscheine"
                    >
                      <input
                        zInput
                        id="cm-f-topic"
                        type="text"
                        [disabled]="savingFaq()"
                        [value]="faqForm().topic"
                        (input)="patchFaq('topic', $any($event.target).value)"
                      />
                    </z-field>

                    <z-field label="Slug" for="cm-f-slug">
                      <input
                        zInput
                        mono
                        id="cm-f-slug"
                        type="text"
                        required
                        [disabled]="savingFaq()"
                        [value]="faqForm().slug"
                        (input)="patchFaq('slug', $any($event.target).value)"
                      />
                    </z-field>

                    <z-field
                      label="Keywords (kommagetrennt)"
                      for="cm-f-keywords"
                      hint="Für die automatische Treffer-Erkennung."
                    >
                      <input
                        zInput
                        id="cm-f-keywords"
                        type="text"
                        [disabled]="savingFaq()"
                        [value]="faqForm().keywordsText"
                        (input)="patchFaq('keywordsText', $any($event.target).value)"
                      />
                    </z-field>

                    <z-field
                      label="Priorität"
                      for="cm-f-priority"
                      hint="Höhere Zahl erscheint zuerst."
                    >
                      <input
                        zInput
                        mono
                        id="cm-f-priority"
                        type="number"
                        step="1"
                        [disabled]="savingFaq()"
                        [value]="faqForm().priority"
                        (input)="patchFaq('priority', asInt($any($event.target).value, 0))"
                      />
                    </z-field>

                    <z-field label="Aktions-Button-Label (optional)" for="cm-f-action-label">
                      <input
                        zInput
                        id="cm-f-action-label"
                        type="text"
                        [disabled]="savingFaq()"
                        [value]="faqForm().actionLabel"
                        (input)="patchFaq('actionLabel', $any($event.target).value)"
                      />
                    </z-field>

                    <z-field
                      label="Aktions-URL (optional)"
                      for="cm-f-action-url"
                      hint="https://..."
                    >
                      <input
                        zInput
                        id="cm-f-action-url"
                        type="url"
                        [disabled]="savingFaq()"
                        [value]="faqForm().actionUrl"
                        (input)="patchFaq('actionUrl', $any($event.target).value)"
                      />
                    </z-field>
                  </div>

                  <div class="community-toggle-inline">
                    <z-toggle
                      [checked]="faqForm().active"
                      [disabled]="savingFaq()"
                      ariaLabelledby="cm-f-active-lbl"
                      (checkedChange)="patchFaq('active', $event)"
                    />
                    <span id="cm-f-active-lbl">FAQ aktiv</span>
                  </div>

                  <div class="app-actions">
                    <button
                      zBtn="ghost"
                      type="button"
                      [disabled]="savingFaq()"
                      (click)="closeFaqEditor()"
                    >
                      Abbrechen
                    </button>
                    <button
                      zBtn="primary"
                      type="submit"
                      [loading]="savingFaq()"
                      [disabled]="savingFaq()"
                    >
                      {{ faqForm().id ? 'Änderungen speichern' : 'FAQ erstellen' }}
                    </button>
                  </div>
                </form>
              </z-panel>
            }

            @if (faqsRes.error()) {
              <app-load-error
                [error]="faqsRes.error()"
                title="FAQs konnten nicht geladen werden"
                (retry)="faqsRes.reload()"
              />
            } @else if (faqsRes.isLoading() && !faqsRes.hasValue()) {
              <app-loading label="FAQs werden geladen" />
            } @else if (filteredFaqs().length === 0) {
              <z-panel title="Keine FAQs gefunden" headingLevel="2">
                <z-empty-state title="Keine passenden FAQ-Einträge">
                  Erstelle eine FAQ, damit Nutzer über Slash-Commands, Buttons oder Keywords sofort
                  verlässliche Antworten erhalten.
                  @if (canEdit() && !faqSearch().trim()) {
                    <button zEmptyAction zBtn="primary" type="button" (click)="openNewFaq()">
                      FAQ anlegen
                    </button>
                  }
                </z-empty-state>
              </z-panel>
            } @else {
              <z-panel title="Alle FAQs" headingLevel="2" flush>
                <z-table-container>
                  <table zTable aria-label="Hilfe und FAQ">
                    <thead>
                      <tr>
                        <th scope="col">Frage</th>
                        <th scope="col">Thema</th>
                        <th scope="col">Slug</th>
                        <th scope="col">Keywords</th>
                        <th scope="col" zNum>Priorität</th>
                        <th scope="col" zNum>Hits</th>
                        <th scope="col">Status</th>
                        <th scope="col"><span class="z-visually-hidden">Aktionen</span></th>
                      </tr>
                    </thead>
                    <tbody>
                      @for (f of filteredFaqs(); track f.id) {
                        <tr>
                          <td class="community-cell-wrap">{{ f.question }}</td>
                          <td>{{ f.topic || '–' }}</td>
                          <td class="z-mono">{{ f.slug }}</td>
                          <td class="community-cell-wrap">
                            @if (f.keywords.length > 0) {
                              <span class="z-cluster">
                                @for (kw of f.keywords; track kw) {
                                  <z-badge status="neutral">{{ kw }}</z-badge>
                                }
                              </span>
                            } @else {
                              –
                            }
                          </td>
                          <td class="z-mono" zNum>{{ num(f.priority) }}</td>
                          <td class="z-mono" zNum>{{ num(f.hitCount) }}</td>
                          <td>
                            <z-badge [status]="f.active ? 'success' : 'neutral'" dot>{{
                              f.active ? 'Aktiv' : 'Inaktiv'
                            }}</z-badge>
                          </td>
                          <td>
                            @if (canEdit()) {
                              <div class="app-actions app-actions--nowrap">
                                <button
                                  zBtn="ghost"
                                  iconOnly
                                  size="sm"
                                  type="button"
                                  [attr.aria-label]="'FAQ bearbeiten: ' + f.question"
                                  (click)="openEditFaq(f)"
                                >
                                  <z-icon name="edit" size="sm" />
                                </button>
                                <button
                                  zBtn="ghost"
                                  iconOnly
                                  size="sm"
                                  type="button"
                                  [disabled]="deletingFaqId() === f.id"
                                  [attr.aria-label]="'FAQ löschen: ' + f.question"
                                  (click)="confirmDeleteFaq(f)"
                                >
                                  <z-icon name="delete" size="sm" />
                                </button>
                              </div>
                            }
                          </td>
                        </tr>
                      }
                    </tbody>
                  </table>
                </z-table-container>
              </z-panel>

              <z-panel title="Live-Vorschau" headingLevel="2">
                <div class="community-faq-preview">
                  @for (f of previewFaqs(); track f.id; let first = $first) {
                    <z-faq [question]="f.question" headingLevel="3" [open]="first">
                      <div class="community-faq-answer">
                        <p class="app-text">{{ f.answer }}</p>
                        @if (safeUrl(f.actionUrl); as href) {
                          <div>
                            <a
                              class="community-link"
                              [href]="href"
                              target="_blank"
                              rel="noopener noreferrer"
                            >
                              {{ f.actionLabel || 'Mehr erfahren' }}
                            </a>
                          </div>
                        }
                      </div>
                    </z-faq>
                  }
                </div>
              </z-panel>
            }
          </div>
        }
      </z-tab-panel>

      <!-- ================================================================ -->
      <!-- TAB 4: Instagram & DM-Vorlagen                                    -->
      <!-- ================================================================ -->
      <z-tab-panel value="instagram" label="Instagram &amp; DM-Vorlagen">
        @if (tab() === 'instagram') {
          <div class="app-content">
            <z-alert
              status="info"
              icon="info"
              title="Bestehende Meta-OAuth-Scopes bleiben unverändert"
            >
              Diese Instagram-Community-Einstellungen arbeiten strikt im Opt-in-Verfahren und nehmen
              keine globalen Änderungen an bestehenden Meta-OAuth-<span class="z-mono"
                >DefaultScopes</span
              >
              vor. Bestehende Verbindungen bleiben vollständig erhalten.
            </z-alert>

            <section aria-label="Discord-Bot-Status">
              <z-panel title="Discord-Bot-Status" headingLevel="2">
                <ng-container zPanelActions>
                  @if (isAdmin() && discordBotStatus()?.configured) {
                    <button
                      zBtn="secondary"
                      size="sm"
                      type="button"
                      [loading]="syncingCommands()"
                      [disabled]="syncingCommands()"
                      (click)="syncCommands()"
                    >
                      <z-icon name="sync" size="sm" />
                      Slash-Commands synchronisieren
                    </button>
                  }
                  <a zBtn="ghost" size="sm" routerLink="/accounts">Konten öffnen</a>
                </ng-container>
                @if (discordBotRes.isLoading() && !discordBotRes.hasValue()) {
                  <app-loading label="Bot-Status wird geladen" [rows]="1" />
                } @else if (discordBotStatus(); as bot) {
                  @if (bot.configured) {
                    <div class="community-section-head">
                      <div class="community-chip-bar">
                        <z-badge status="success" dot>Verbunden</z-badge>
                        <strong>{{
                          bot.botUser?.globalName || bot.botUser?.username || 'Discord-Bot'
                        }}</strong>
                        @if (bot.guildCount !== undefined) {
                          <span class="z-subtle">{{ num(bot.guildCount) }} Server</span>
                        }
                        <z-badge [status]="bot.interactionsConfigured ? 'info' : 'warning'">
                          {{
                            bot.interactionsConfigured ? 'Interactions aktiv' : 'Interactions offen'
                          }}
                        </z-badge>
                      </div>
                      @if (bot.commandsSyncedAt) {
                        <span class="z-subtle"
                          >Zuletzt synchronisiert: {{ dateTime(bot.commandsSyncedAt) }}</span
                        >
                      }
                    </div>
                  } @else {
                    <z-alert status="info" icon="info" title="Kein Discord-Bot verbunden">
                      Verbinde deinen Discord-Bot unter
                      <a class="community-link" routerLink="/accounts">Konten</a>, um
                      Slash-Commands, DMs und Auto-Reaktionen live zu nutzen.
                    </z-alert>
                  }
                } @else {
                  <span class="z-subtle">Bot-Status aktuell nicht abrufbar.</span>
                }
              </z-panel>
            </section>

            @if (settingsRes.error()) {
              <app-load-error
                [error]="settingsRes.error()"
                title="Einstellungen konnten nicht geladen werden"
                (retry)="settingsRes.reload()"
              />
            } @else if (settingsRes.isLoading() && !settingsRes.hasValue()) {
              <app-loading label="Einstellungen werden geladen" [rows]="4" />
            } @else {
              <form
                class="app-content"
                novalidate
                (submit)="$event.preventDefault(); saveSettings()"
              >
                @if (settingsError()) {
                  <z-alert
                    role="alert"
                    status="danger"
                    icon="error"
                    title="Einstellungen nicht gespeichert"
                  >
                    {{ settingsError() }}
                  </z-alert>
                }

                <z-panel title="Instagram Opt-in &amp; Auto-Antwort" headingLevel="2">
                  <div class="app-content">
                    <div class="community-settings-list">
                      <z-setting
                        title="Instagram-Community-Modul aktiv"
                        key="instagram.enabled"
                        description="Schaltet die vorbereitete Opt-in-Konfiguration für Instagram-Interaktionen frei."
                        titleId="cm-ig-enabled-lbl"
                      >
                        <z-toggle
                          [checked]="settingsForm().instagramEnabled"
                          [disabled]="!canEdit() || savingSettings()"
                          ariaLabelledby="cm-ig-enabled-lbl"
                          (checkedChange)="patchSettings('instagramEnabled', $event)"
                        />
                      </z-setting>

                      <z-setting
                        title="Automatische Antwort auf Kommentar-Keywords"
                        key="instagram.autoReplyEnabled"
                        description="Beantwortet passende Kommentare nur nach explizitem Opt-in und vorhandenen Rechten."
                        titleId="cm-ig-autoreply-lbl"
                      >
                        <z-toggle
                          [checked]="settingsForm().instagramAutoReplyEnabled"
                          [disabled]="!canEdit() || savingSettings()"
                          ariaLabelledby="cm-ig-autoreply-lbl"
                          (checkedChange)="patchSettings('instagramAutoReplyEnabled', $event)"
                        />
                      </z-setting>
                    </div>

                    <z-field
                      label="Kommentar-Keywords (kommagetrennt)"
                      for="cm-ig-keywords"
                      hint="z. B. GUTSCHEIN, CODE, HILFE, INFO"
                    >
                      <input
                        zInput
                        id="cm-ig-keywords"
                        type="text"
                        [disabled]="!canEdit() || savingSettings()"
                        [value]="settingsForm().instagramCommentKeywordsText"
                        (input)="
                          patchSettings('instagramCommentKeywordsText', $any($event.target).value)
                        "
                      />
                    </z-field>

                    <div class="community-grid">
                      <z-field label="DM-Einleitungstext" for="cm-ig-dm-intro">
                        <textarea
                          zInput
                          id="cm-ig-dm-intro"
                          rows="3"
                          [disabled]="!canEdit() || savingSettings()"
                          [value]="settingsForm().instagramDmIntro"
                          (input)="patchSettings('instagramDmIntro', $any($event.target).value)"
                        ></textarea>
                      </z-field>

                      <z-field label="Opt-in-Hinweis" for="cm-ig-optin">
                        <textarea
                          zInput
                          id="cm-ig-optin"
                          rows="3"
                          [disabled]="!canEdit() || savingSettings()"
                          [value]="settingsForm().instagramOptInNotice"
                          (input)="patchSettings('instagramOptInNotice', $any($event.target).value)"
                        ></textarea>
                      </z-field>
                    </div>
                  </div>
                </z-panel>

                <z-panel title="DM-Vorlagen" headingLevel="2">
                  <div class="app-content">
                    <div class="app-content">
                      <span class="z-subtle">
                        Klicke einen Platzhalter an, um ihn in das zuletzt fokussierte Vorlagenfeld
                        (<span class="z-mono">{{ activeTemplateLabel() }}</span
                        >) einzufügen:
                      </span>
                      <div class="community-chip-bar" role="group" aria-label="DM-Platzhalter">
                        @for (p of placeholders; track p.token) {
                          <button
                            zBtn="secondary"
                            size="sm"
                            type="button"
                            [disabled]="!canEdit() || savingSettings()"
                            [attr.aria-label]="
                              'Platzhalter ' + p.token + ' (' + p.label + ') einfügen'
                            "
                            (click)="insertPlaceholder(p.token)"
                          >
                            <span class="z-mono">{{ p.token }}</span>
                          </button>
                        }
                      </div>
                      <span class="z-visually-hidden" role="status" aria-live="polite">{{
                        placeholderAnnouncement()
                      }}</span>
                    </div>

                    <div class="community-grid">
                      <z-field label="Gutschein-DM (voucher)" for="cm-dm-voucher">
                        <textarea
                          zInput
                          #dmVoucherEl
                          id="cm-dm-voucher"
                          rows="5"
                          [disabled]="!canEdit() || savingSettings()"
                          [value]="settingsForm().dmVoucher"
                          (focus)="activeTemplate.set('voucher')"
                          (input)="patchSettings('dmVoucher', $any($event.target).value)"
                        ></textarea>
                      </z-field>

                      <z-field label="FAQ-DM (faq)" for="cm-dm-faq">
                        <textarea
                          zInput
                          #dmFaqEl
                          id="cm-dm-faq"
                          rows="5"
                          [disabled]="!canEdit() || savingSettings()"
                          [value]="settingsForm().dmFaq"
                          (focus)="activeTemplate.set('faq')"
                          (input)="patchSettings('dmFaq', $any($event.target).value)"
                        ></textarea>
                      </z-field>

                      <z-field label="Willkommens-DM (welcome)" for="cm-dm-welcome">
                        <textarea
                          zInput
                          #dmWelcomeEl
                          id="cm-dm-welcome"
                          rows="5"
                          [disabled]="!canEdit() || savingSettings()"
                          [value]="settingsForm().dmWelcome"
                          (focus)="activeTemplate.set('welcome')"
                          (input)="patchSettings('dmWelcome', $any($event.target).value)"
                        ></textarea>
                      </z-field>

                      <z-field label="Support-Bestätigung (supportConfirm)" for="cm-dm-support">
                        <textarea
                          zInput
                          #dmSupportEl
                          id="cm-dm-support"
                          rows="5"
                          [disabled]="!canEdit() || savingSettings()"
                          [value]="settingsForm().dmSupportConfirm"
                          (focus)="activeTemplate.set('supportConfirm')"
                          (input)="patchSettings('dmSupportConfirm', $any($event.target).value)"
                        ></textarea>
                      </z-field>
                    </div>

                    <div role="region" aria-label="DM-Vorschau" class="app-content">
                      <span class="z-subtle">Live-Vorschau: {{ activeTemplateLabel() }}</span>
                      <div class="community-dm-preview">{{ dmPreviewText() }}</div>
                    </div>
                  </div>
                </z-panel>

                @if (canEdit()) {
                  <div class="community-sticky-save">
                    <span class="z-subtle">Konfigurationsversion {{ settingsVersion() }}</span>
                    @if (settingsDirty()) {
                      <button
                        zBtn="ghost"
                        type="button"
                        [disabled]="savingSettings()"
                        (click)="resetSettings()"
                      >
                        Zurücksetzen
                      </button>
                    }
                    <button
                      zBtn="primary"
                      type="submit"
                      [loading]="savingSettings()"
                      [disabled]="savingSettings()"
                    >
                      Einstellungen speichern
                    </button>
                  </div>
                }
              </form>
            }
          </div>
        }
      </z-tab-panel>

      <!-- ================================================================ -->
      <!-- TAB 5: Live-Aktivitätslog                                         -->
      <!-- ================================================================ -->
      <z-tab-panel value="activity" label="Live-Aktivitätslog">
        @if (tab() === 'activity') {
          <div class="app-content">
            <div class="community-section-head">
              <div class="community-filter-bar">
                <z-field label="Plattform" for="cm-act-platform">
                  <z-select size="sm">
                    <select
                      id="cm-act-platform"
                      [value]="activityPlatform()"
                      (change)="activityPlatform.set($any($event.target).value)"
                    >
                      <option value="">Alle Plattformen</option>
                      <option value="discord">Discord</option>
                      <option value="instagram">Instagram</option>
                      <option value="web">Web</option>
                    </select>
                  </z-select>
                </z-field>

                <z-field label="Typ" for="cm-act-kind">
                  <z-select size="sm">
                    <select
                      id="cm-act-kind"
                      [value]="activityKind()"
                      (change)="activityKind.set($any($event.target).value)"
                    >
                      <option value="">Alle Typen</option>
                      <option value="voucher">Gutschein</option>
                      <option value="faq">FAQ</option>
                      <option value="welcome">Willkommen</option>
                      <option value="support">Support</option>
                      <option value="reaction">Reaktion</option>
                      <option value="dm_test">DM-Test</option>
                      <option value="react_test">Reaktions-Test</option>
                    </select>
                  </z-select>
                </z-field>

                <z-field label="Einträge" for="cm-act-limit">
                  <z-select size="sm">
                    <select
                      id="cm-act-limit"
                      [value]="activityLimit()"
                      (change)="activityLimit.set(asInt($any($event.target).value, 100))"
                    >
                      <option value="50">50</option>
                      <option value="100">100</option>
                      <option value="200">200</option>
                    </select>
                  </z-select>
                </z-field>
              </div>

              <button
                zBtn="secondary"
                size="sm"
                type="button"
                [loading]="activityRes.isLoading()"
                (click)="activityRes.reload()"
              >
                <z-icon name="refresh" size="sm" />
                Aktualisieren
              </button>
            </div>

            @if (activityRes.error()) {
              <app-load-error
                [error]="activityRes.error()"
                title="Aktivitätslog konnte nicht geladen werden"
                (retry)="activityRes.reload()"
              />
            } @else if (activityRes.isLoading() && !activityRes.hasValue()) {
              <app-loading label="Aktivitätslog wird geladen" />
            } @else if (activity().length === 0) {
              <z-panel title="Keine Aktivitäten" headingLevel="2">
                <z-empty-state title="Keine Einträge für diesen Filter">
                  Sobald Community-Befehle, Gutschein-Claims oder Diagnose-Tests ausgeführt werden,
                  erscheinen sie hier.
                </z-empty-state>
              </z-panel>
            } @else {
              <z-panel title="Live-Aktivitäten" headingLevel="2" flush>
                <z-table-container>
                  <table zTable aria-label="Live-Aktivitätslog">
                    <thead>
                      <tr>
                        <th scope="col">Zeit</th>
                        <th scope="col">Plattform</th>
                        <th scope="col">Typ</th>
                        <th scope="col">Aktion</th>
                        <th scope="col">Benutzer</th>
                        <th scope="col">Ergebnis</th>
                        <th scope="col">Detail</th>
                        <th scope="col" zNum>Latenz</th>
                      </tr>
                    </thead>
                    <tbody>
                      @for (entry of activity(); track entry.id) {
                        <tr>
                          <td class="z-mono">{{ dateTime(entry.createdAt) }}</td>
                          <td>
                            <z-badge status="neutral">{{ entry.platform }}</z-badge>
                          </td>
                          <td class="z-mono">{{ entry.kind }}</td>
                          <td>{{ entry.action }}</td>
                          <td>{{ entry.username || entry.externalUserId || '–' }}</td>
                          <td>
                            <z-badge [status]="outcomeBadge(entry.outcome)" dot>{{
                              entry.outcome
                            }}</z-badge>
                          </td>
                          <td class="community-cell-wrap">{{ entry.detail || '–' }}</td>
                          <td class="z-mono" zNum>{{ duration(entry.latencyMs) }}</td>
                        </tr>
                      }
                    </tbody>
                  </table>
                </z-table-container>
              </z-panel>
            }
          </div>
        }
      </z-tab-panel>
    </z-tab-group>
  `,
})
export class CommunityPage implements OnInit {
  private readonly api = inject(Api);
  private readonly dialog = inject(ZDialog);
  private readonly toast = inject(ZToast);
  private readonly session = inject(Session);
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);

  private readonly voucherEditorEl = viewChild<ElementRef<HTMLFormElement>>('voucherEditorEl');
  private readonly voucherTitleInput = viewChild<ElementRef<HTMLInputElement>>('voucherTitleInput');
  private readonly faqEditorEl = viewChild<ElementRef<HTMLFormElement>>('faqEditorEl');
  private readonly faqQuestionInput = viewChild<ElementRef<HTMLInputElement>>('faqQuestionInput');
  private readonly dmVoucherEl = viewChild<ElementRef<HTMLTextAreaElement>>('dmVoucherEl');
  private readonly dmFaqEl = viewChild<ElementRef<HTMLTextAreaElement>>('dmFaqEl');
  private readonly dmWelcomeEl = viewChild<ElementRef<HTMLTextAreaElement>>('dmWelcomeEl');
  private readonly dmSupportEl = viewChild<ElementRef<HTMLTextAreaElement>>('dmSupportEl');

  protected readonly canEdit = computed(() => this.session.hasRole('ADMIN', 'EDITOR'));
  protected readonly isAdmin = computed(() => this.session.hasRole('ADMIN'));
  protected readonly tab = signal<CommunityTab>('overview');
  protected readonly placeholders = DM_PLACEHOLDERS;

  // Resources
  protected readonly discordBotRes = resource({
    loader: ({ abortSignal }) => this.api.discordBotStatus(abortSignal).catch(() => null),
  });
  protected readonly discordBotStatus = computed(() => resourceValue(this.discordBotRes) ?? null);
  protected readonly syncingCommands = signal(false);

  protected readonly backendStatusRes = resource({
    loader: ({ abortSignal }) => this.api.communityBackendStatus(abortSignal).catch(() => null),
  });
  protected readonly backendStatus = computed(() => resourceValue(this.backendStatusRes) ?? null);
  protected readonly backendApiKeyInput = signal('');
  protected readonly savingBackendKey = signal(false);
  protected readonly testingBackend = signal(false);
  protected readonly syncingBackend = signal(false);

  protected readonly overviewRes = resource({
    loader: ({ abortSignal }) => this.api.communityOverview(abortSignal),
  });
  protected readonly settingsRes = resource({
    loader: ({ abortSignal }) => this.api.communitySettings(abortSignal),
  });

  protected readonly vouchersActiveOnly = signal(false);
  protected readonly vouchersRes = resource({
    params: () => ({ activeOnly: this.vouchersActiveOnly() }),
    loader: ({ params, abortSignal }) => this.api.communityVouchers(params.activeOnly, abortSignal),
  });

  protected readonly faqsActiveOnly = signal(false);
  protected readonly faqSearch = signal('');
  protected readonly faqsRes = resource({
    params: () => ({ activeOnly: this.faqsActiveOnly() }),
    loader: ({ params, abortSignal }) => this.api.communityFaqs(params.activeOnly, abortSignal),
  });

  protected readonly activityPlatform = signal('');
  protected readonly activityKind = signal('');
  protected readonly activityLimit = signal(100);
  protected readonly activityRes = resource({
    params: () => ({
      active: this.tab() === 'activity',
      platform: this.activityPlatform(),
      kind: this.activityKind(),
      limit: this.activityLimit(),
    }),
    loader: ({ params, abortSignal }) =>
      params.active
        ? this.api.communityActivity(
            {
              limit: params.limit,
              platform: params.platform || undefined,
              kind: params.kind || undefined,
            },
            abortSignal,
          )
        : Promise.resolve<CommunityInteractionLog[]>([]),
  });

  protected readonly overview = computed(() => resourceValue(this.overviewRes));
  protected readonly vouchers = computed(() => resourceValue(this.vouchersRes) ?? []);
  protected readonly faqs = computed(() => resourceValue(this.faqsRes) ?? []);
  protected readonly activity = computed(() => resourceValue(this.activityRes) ?? []);

  protected readonly filteredFaqs = computed(() => {
    const query = this.faqSearch().trim().toLowerCase();
    const list = this.faqs();
    if (!query) {
      return list;
    }
    return list.filter(
      (f) =>
        f.question.toLowerCase().includes(query) ||
        f.answer.toLowerCase().includes(query) ||
        f.topic.toLowerCase().includes(query) ||
        f.slug.toLowerCase().includes(query) ||
        f.keywords.some((k) => k.toLowerCase().includes(query)),
    );
  });

  protected readonly previewFaqs = computed(() =>
    [...this.filteredFaqs()].sort((a, b) => b.priority - a.priority),
  );

  // Settings form state
  protected readonly settingsForm = signal<SettingsFormState>(configToForm(DEFAULT_CONFIG));
  protected readonly settingsVersion = signal(0);
  protected readonly settingsDirty = signal(false);
  protected readonly savingSettings = signal(false);
  protected readonly settingsError = signal('');

  // Diagnostic tools
  protected readonly dmTestUserId = signal('');
  protected readonly dmTestMessage = signal(
    'Hallo! Dies ist eine Test-DM aus ZenitCast Community & Interaktion.',
  );
  protected readonly testingDm = signal(false);
  protected readonly dmTestStatus = signal<{ ok: boolean; message: string } | null>(null);

  protected readonly reactTestChannelId = signal('');
  protected readonly reactTestMessageId = signal('');
  protected readonly reactTestEmojis = signal('🔥, ✅');
  protected readonly testingReact = signal(false);
  protected readonly reactTestStatus = signal<{ ok: boolean; message: string } | null>(null);

  // DM template editor state
  protected readonly activeTemplate = signal<DMTemplateKey>('voucher');
  protected readonly activeTemplateLabel = computed(() => TEMPLATE_LABELS[this.activeTemplate()]);
  protected readonly placeholderAnnouncement = signal('');
  protected readonly dmPreviewText = computed(() => {
    const f = this.settingsForm();
    const raw =
      this.activeTemplate() === 'voucher'
        ? f.dmVoucher
        : this.activeTemplate() === 'faq'
          ? f.dmFaq
          : this.activeTemplate() === 'welcome'
            ? f.dmWelcome
            : f.dmSupportConfirm;
    const footer = f.footerText.trim() || 'ZenitCast Community · Zenit-Hosting';
    return raw
      .replaceAll('{{user}}', 'Alex')
      .replaceAll('{{title}}', 'Winter-Aktion 10 %')
      .replaceAll('{{discount}}', '10 % Rabatt')
      .replaceAll('{{code}}', 'ZENIT-DEMO-2026')
      .replaceAll('{{url}}', 'https://zenit-hosting.de/gutschein')
      .replaceAll('{{footer}}', footer);
  });

  // Bulk pool code generator state
  protected readonly poolGenPrefix = signal('ZENIT');
  protected readonly poolGenCount = signal(20);

  // Voucher editor & claims state
  protected readonly voucherEditorOpen = signal(false);
  protected readonly voucherForm = signal<VoucherFormState>({ ...EMPTY_VOUCHER_FORM });
  private voucherSlugTouched = false;
  protected readonly savingVoucher = signal(false);
  protected readonly voucherError = signal('');
  protected readonly deletingVoucherId = signal<string | null>(null);
  protected readonly poolLineCountHint = computed(() => {
    const count = splitLines(this.voucherForm().codePoolText).length;
    return `${formatNumber(count)} ${count === 1 ? 'Code' : 'Codes'} im Pool.`;
  });

  protected readonly selectedVoucherForClaims = signal<CommunityVoucher | null>(null);
  protected readonly claims = signal<CommunityVoucherClaim[]>([]);
  protected readonly claimsLoading = signal(false);
  protected readonly claimsError = signal('');
  private readonly visibleClaimCodes = signal<ReadonlySet<string>>(new Set());

  // FAQ editor state
  protected readonly faqEditorOpen = signal(false);
  protected readonly faqForm = signal<FAQFormState>({ ...EMPTY_FAQ_FORM });
  private faqSlugTouched = false;
  protected readonly savingFaq = signal(false);
  protected readonly faqError = signal('');
  protected readonly deletingFaqId = signal<string | null>(null);

  constructor() {
    effect(() => {
      const loaded = resourceValue(this.settingsRes);
      if (loaded && !this.settingsDirty()) {
        this.settingsForm.set(configToForm(loaded.data));
        this.settingsVersion.set(loaded.version);
      }
    });
  }

  ngOnInit(): void {
    const initialTab = this.route.snapshot.queryParamMap.get('tab');
    if (initialTab && VALID_TABS.has(initialTab as CommunityTab)) {
      this.tab.set(initialTab as CommunityTab);
    }
  }

  protected changeTab(next: string): void {
    if (!VALID_TABS.has(next as CommunityTab) || next === this.tab()) {
      return;
    }
    this.tab.set(next as CommunityTab);
    void this.router.navigate([], {
      relativeTo: this.route,
      queryParams: { tab: next === 'overview' ? null : next },
      queryParamsHandling: 'merge',
      replaceUrl: true,
    });
  }

  protected refreshOverviewAndSettings(): void {
    this.overviewRes.reload();
    this.settingsRes.reload();
    this.vouchersRes.reload();
  }

  // Formatting helpers
  protected num(value: number | null | undefined): string {
    return formatNumber(value);
  }

  protected dateTime(value: string | null | undefined): string {
    return formatDateTime(value);
  }

  protected duration(ms: number | null | undefined): string {
    return formatDuration(ms);
  }

  protected formatRate(rate: number | null | undefined): string {
    if (rate === null || rate === undefined || !Number.isFinite(rate)) {
      return '–';
    }
    const pct = rate > 1 ? rate : rate * 100;
    return `${RATE_FMT.format(pct)}\u00a0%`;
  }

  protected safeUrl(raw: string | null | undefined): string | null {
    return safeHttpUrl(raw);
  }

  protected maskCode(code: string | null | undefined): string {
    return maskCode(code);
  }

  protected asInt(raw: string, fallback: number): number {
    const n = Number.parseInt(raw, 10);
    return Number.isFinite(n) ? n : fallback;
  }

  protected voucherAvailability(v: CommunityVoucher): string {
    if (v.codeMode === 'external') {
      return `Live / ${formatNumber(v.claimedCount)} genutzt`;
    }
    if (v.codeMode === 'unique_pool') {
      const remaining = v.codePool?.length ?? 0;
      return `${formatNumber(remaining)} frei / ${formatNumber(v.claimedCount)} genutzt`;
    }
    if (v.maxClaims <= 0) {
      return `∞ / ${formatNumber(v.claimedCount)}`;
    }
    const remaining = Math.max(0, v.maxClaims - v.claimedCount);
    return `${formatNumber(remaining)} / ${formatNumber(v.claimedCount)}`;
  }

  protected outcomeBadge(outcome: string): BadgeStatus {
    const value = (outcome ?? '').toLowerCase();
    if (
      value === 'ok' ||
      value === 'success' ||
      value === 'sent' ||
      value === 'dm_sent' ||
      value === 'claimed'
    ) {
      return 'success';
    }
    if (value === 'fallback' || value === 'cooldown' || value === 'skipped' || value === 'warn') {
      return 'warning';
    }
    if (value === 'error' || value === 'failed' || value === 'denied' || value === 'limit') {
      return 'danger';
    }
    return 'info';
  }

  // Settings actions
  protected patchSettings<K extends keyof SettingsFormState>(
    key: K,
    value: SettingsFormState[K],
  ): void {
    this.settingsForm.update((current) => ({ ...current, [key]: value }));
    this.settingsDirty.set(true);
    this.settingsError.set('');
  }

  protected resetSettings(): void {
    const loaded = resourceValue(this.settingsRes);
    this.settingsForm.set(configToForm(loaded?.data ?? DEFAULT_CONFIG));
    this.settingsDirty.set(false);
    this.settingsError.set('');
  }

  protected async saveBackendKey(): Promise<void> {
    const key = this.backendApiKeyInput().trim();
    if (!key || this.savingBackendKey() || !this.isAdmin()) {
      return;
    }
    this.savingBackendKey.set(true);
    try {
      await this.api.saveCommunityBackendKey(key);
      this.backendApiKeyInput.set('');
      this.backendStatusRes.reload();
      this.toast.success('Backend API-Key verschlüsselt gespeichert');
    } catch (err) {
      this.toast.error(actionErrorMessage(err));
    } finally {
      this.savingBackendKey.set(false);
    }
  }

  protected async clearBackendKey(): Promise<void> {
    if (this.savingBackendKey() || !this.isAdmin()) {
      return;
    }
    this.savingBackendKey.set(true);
    try {
      await this.api.saveCommunityBackendKey('');
      this.backendStatusRes.reload();
      this.toast.success('Backend API-Key entfernt');
    } catch (err) {
      this.toast.error(actionErrorMessage(err));
    } finally {
      this.savingBackendKey.set(false);
    }
  }

  protected async testBackend(): Promise<void> {
    if (this.testingBackend() || !this.isAdmin()) {
      return;
    }
    this.testingBackend.set(true);
    try {
      const res = await this.api.testCommunityBackend();
      if (res.ok) {
        this.toast.success(res.message || `Verbindung erfolgreich (${res.latencyMs} ms)`);
      } else {
        this.toast.error(res.message || 'Backend nicht erreichbar');
      }
    } catch (err) {
      this.toast.error(actionErrorMessage(err));
    } finally {
      this.testingBackend.set(false);
    }
  }

  protected async syncBackend(): Promise<void> {
    if (this.syncingBackend() || !this.canEdit()) {
      return;
    }
    this.syncingBackend.set(true);
    try {
      const res = await this.api.syncCommunityBackend();
      this.backendStatusRes.reload();
      this.vouchersRes.reload();
      this.overviewRes.reload();
      this.toast.success(res.message || `${res.campaignsSynced} Kampagne(n) synchronisiert`);
    } catch (err) {
      this.backendStatusRes.reload();
      this.toast.error(actionErrorMessage(err));
    } finally {
      this.syncingBackend.set(false);
    }
  }

  protected async saveSettings(): Promise<void> {
    if (this.savingSettings() || !this.canEdit()) {
      return;
    }
    this.savingSettings.set(true);
    this.settingsError.set('');
    try {
      const payload = formToConfig(this.settingsForm());
      const res = await this.api.saveCommunitySettings(payload, this.settingsVersion());
      this.settingsVersion.set(res.version);
      this.settingsForm.set(configToForm(res.data));
      this.settingsDirty.set(false);
      this.settingsRes.reload();
      this.overviewRes.reload();
      this.backendStatusRes.reload();
      this.toast.success('Community-Einstellungen gespeichert');
    } catch (e) {
      const msg = actionErrorMessage(e);
      this.settingsError.set(msg);
      this.toast.error(msg);
    } finally {
      this.savingSettings.set(false);
    }
  }

  // DM template placeholder insertion
  protected insertPlaceholder(token: string): void {
    const key = this.activeTemplate();
    const fieldMap: Record<DMTemplateKey, keyof SettingsFormState> = {
      voucher: 'dmVoucher',
      faq: 'dmFaq',
      welcome: 'dmWelcome',
      supportConfirm: 'dmSupportConfirm',
    };
    const elMap: Record<DMTemplateKey, ElementRef<HTMLTextAreaElement> | undefined> = {
      voucher: this.dmVoucherEl(),
      faq: this.dmFaqEl(),
      welcome: this.dmWelcomeEl(),
      supportConfirm: this.dmSupportEl(),
    };
    const fieldKey = fieldMap[key];
    const current = String(this.settingsForm()[fieldKey] ?? '');
    const textarea = elMap[key]?.nativeElement;

    if (textarea && typeof textarea.selectionStart === 'number') {
      const start = textarea.selectionStart;
      const end = textarea.selectionEnd ?? start;
      const next = `${current.slice(0, start)}${token}${current.slice(end)}`;
      this.patchSettings(fieldKey, next as SettingsFormState[typeof fieldKey]);
      const caret = start + token.length;
      setTimeout(() => {
        textarea.focus();
        textarea.setSelectionRange(caret, caret);
      });
    } else {
      const sep =
        current.length > 0 && !current.endsWith(' ') && !current.endsWith('\n') ? ' ' : '';
      this.patchSettings(
        fieldKey,
        `${current}${sep}${token}` as SettingsFormState[typeof fieldKey],
      );
    }
    this.placeholderAnnouncement.set(`${token} in ${TEMPLATE_LABELS[key]} eingefügt.`);
  }

  // Diagnostic tools
  protected async sendTestDm(): Promise<void> {
    if (this.testingDm() || !this.canEdit()) {
      return;
    }
    const userId = this.dmTestUserId().trim();
    const message = this.dmTestMessage().trim();
    if (!userId || !message) {
      return;
    }
    this.testingDm.set(true);
    this.dmTestStatus.set(null);
    try {
      const res = await this.api.communityDiscordDMTest(userId, message);
      if (res.ok) {
        this.dmTestStatus.set({ ok: true, message: 'Die Test-DM wurde erfolgreich zugestellt.' });
        this.toast.success('Test-DM gesendet');
      } else {
        this.dmTestStatus.set({
          ok: false,
          message: 'Die Test-DM konnte nicht zugestellt werden (DMs ggf. deaktiviert).',
        });
        this.toast.error('Test-DM konnte nicht zugestellt werden');
      }
      this.overviewRes.reload();
    } catch (e) {
      const msg = actionErrorMessage(e);
      this.dmTestStatus.set({ ok: false, message: msg });
      this.toast.error(msg);
    } finally {
      this.testingDm.set(false);
    }
  }

  protected async sendTestReactions(): Promise<void> {
    if (this.testingReact() || !this.canEdit()) {
      return;
    }
    const channelId = this.reactTestChannelId().trim();
    const messageId = this.reactTestMessageId().trim();
    const emojis = splitList(this.reactTestEmojis());
    if (!channelId || !messageId || emojis.length === 0) {
      return;
    }
    this.testingReact.set(true);
    this.reactTestStatus.set(null);
    try {
      const res = await this.api.communityDiscordReactTest(channelId, messageId, emojis);
      const appliedText = res.applied && res.applied.length > 0 ? res.applied.join(' ') : 'keine';
      if (res.ok) {
        this.reactTestStatus.set({
          ok: true,
          message: `Angewendete Reaktionen: ${appliedText}`,
        });
        this.toast.success('Test-Reaktionen gesetzt');
      } else {
        this.reactTestStatus.set({
          ok: false,
          message: `Nicht alle Reaktionen konnten gesetzt werden (${appliedText}).`,
        });
        this.toast.error('Test-Reaktionen fehlgeschlagen');
      }
      this.overviewRes.reload();
    } catch (e) {
      const msg = actionErrorMessage(e);
      this.reactTestStatus.set({ ok: false, message: msg });
      this.toast.error(msg);
    } finally {
      this.testingReact.set(false);
    }
  }

  // Voucher CRUD & Claims
  protected openNewVoucher(): void {
    this.voucherForm.set({ ...EMPTY_VOUCHER_FORM });
    this.voucherSlugTouched = false;
    this.voucherError.set('');
    this.voucherEditorOpen.set(true);
    setTimeout(() => {
      this.voucherEditorEl()?.nativeElement.scrollIntoView?.({ block: 'nearest' });
      this.voucherTitleInput()?.nativeElement.focus();
    });
  }

  protected openEditVoucher(v: CommunityVoucher): void {
    this.voucherForm.set({
      id: v.id,
      slug: v.slug,
      title: v.title,
      description: v.description ?? '',
      codeMode: v.codeMode,
      sharedCode: v.sharedCode ?? '',
      codePoolText: (v.codePool ?? []).join('\n'),
      discountLabel: v.discountLabel,
      redeemUrl: v.redeemUrl ?? '',
      maxClaims: v.maxClaims,
      perUserLimit: v.perUserLimit,
      cooldownSeconds: v.cooldownSeconds,
      startsAt: toLocalInput(v.startsAt),
      endsAt: toLocalInput(v.endsAt),
      active: v.active,
    });
    this.voucherSlugTouched = true;
    this.voucherError.set('');
    this.voucherEditorOpen.set(true);
    setTimeout(() => {
      this.voucherEditorEl()?.nativeElement.scrollIntoView?.({ block: 'nearest' });
      this.voucherTitleInput()?.nativeElement.focus();
    });
  }

  protected closeVoucherEditor(): void {
    this.voucherEditorOpen.set(false);
    this.voucherError.set('');
  }

  protected onVoucherTitleInput(title: string): void {
    this.voucherForm.update((f) => ({
      ...f,
      title,
      slug: this.voucherSlugTouched ? f.slug : slugify(title),
    }));
  }

  protected patchVoucher<K extends keyof VoucherFormState>(
    key: K,
    value: VoucherFormState[K],
  ): void {
    if (key === 'slug') {
      this.voucherSlugTouched = true;
    }
    this.voucherForm.update((current) => ({ ...current, [key]: value }));
    this.voucherError.set('');
  }

  protected async saveVoucher(): Promise<void> {
    if (this.savingVoucher() || !this.canEdit()) {
      return;
    }
    const f = this.voucherForm();
    const title = f.title.trim();
    const slug = f.slug.trim();
    const discountLabel = f.discountLabel.trim();
    if (!title || !slug || !discountLabel) {
      this.voucherError.set('Titel, Slug und Rabatt-Label sind Pflichtfelder.');
      return;
    }
    const payload: CommunityVoucherInput = {
      slug,
      title,
      description: f.description.trim() || undefined,
      codeMode: f.codeMode,
      discountLabel,
      redeemUrl: f.redeemUrl.trim() || undefined,
      maxClaims: Math.max(0, Math.trunc(f.maxClaims)),
      perUserLimit: Math.max(1, Math.trunc(f.perUserLimit)),
      cooldownSeconds: Math.max(0, Math.trunc(f.cooldownSeconds)),
      startsAt: fromLocalInput(f.startsAt) || (f.id ? null : undefined),
      endsAt: fromLocalInput(f.endsAt) || (f.id ? null : undefined),
      active: f.active,
    };
    if (f.codeMode === 'shared') {
      const code = f.sharedCode.trim();
      if (!code) {
        this.voucherError.set('Bitte gib einen Shared-Code ein.');
        return;
      }
      payload.sharedCode = code;
      payload.codePool = [];
    } else {
      const pool = splitLines(f.codePoolText);
      payload.codePool = pool;
      payload.sharedCode = '';
    }

    this.savingVoucher.set(true);
    this.voucherError.set('');
    try {
      if (f.id) {
        await this.api.updateCommunityVoucher(f.id, payload);
        this.toast.success('Gutschein aktualisiert');
      } else {
        await this.api.createCommunityVoucher(payload);
        this.toast.success('Gutschein erstellt');
      }
      this.voucherEditorOpen.set(false);
      this.vouchersRes.reload();
      this.overviewRes.reload();
    } catch (e) {
      const msg = actionErrorMessage(e);
      this.voucherError.set(msg);
      this.toast.error(msg);
    } finally {
      this.savingVoucher.set(false);
    }
  }

  protected confirmDeleteVoucher(v: CommunityVoucher): void {
    this.dialog
      .confirm({
        title: 'Gutschein löschen?',
        body: `Der Gutschein „${v.title}“ (${v.slug}) wird dauerhaft entfernt.`,
        confirmLabel: 'Löschen',
        cancelLabel: 'Abbrechen',
        danger: true,
      })
      .subscribe(async (ok) => {
        if (!ok || this.deletingVoucherId()) {
          return;
        }
        this.deletingVoucherId.set(v.id);
        try {
          await this.api.deleteCommunityVoucher(v.id);
          if (this.selectedVoucherForClaims()?.id === v.id) {
            this.closeVoucherClaims();
          }
          if (this.voucherForm().id === v.id) {
            this.closeVoucherEditor();
          }
          this.toast.success('Gutschein gelöscht');
          this.vouchersRes.reload();
          this.overviewRes.reload();
        } catch (e) {
          this.toast.error(actionErrorMessage(e));
        } finally {
          this.deletingVoucherId.set(null);
        }
      });
  }

  protected async openVoucherClaims(v: CommunityVoucher): Promise<void> {
    this.selectedVoucherForClaims.set(v);
    this.claimsLoading.set(true);
    this.claimsError.set('');
    this.visibleClaimCodes.set(new Set());
    try {
      const items = await this.api.communityVoucherClaims(v.id, 100);
      this.claims.set(items ?? []);
    } catch (e) {
      this.claimsError.set(actionErrorMessage(e));
    } finally {
      this.claimsLoading.set(false);
    }
  }

  protected closeVoucherClaims(): void {
    this.selectedVoucherForClaims.set(null);
    this.claims.set([]);
    this.claimsError.set('');
    this.visibleClaimCodes.set(new Set());
  }

  protected isClaimCodeVisible(id: string): boolean {
    return this.visibleClaimCodes().has(id);
  }

  protected toggleClaimCodeVisibility(id: string): void {
    this.visibleClaimCodes.update((prev) => {
      const next = new Set(prev);
      if (next.has(id)) {
        next.delete(id);
      } else {
        next.add(id);
      }
      return next;
    });
  }

  // FAQ CRUD
  protected openNewFaq(): void {
    this.faqForm.set({ ...EMPTY_FAQ_FORM });
    this.faqSlugTouched = false;
    this.faqError.set('');
    this.faqEditorOpen.set(true);
    setTimeout(() => {
      this.faqEditorEl()?.nativeElement.scrollIntoView?.({ block: 'nearest' });
      this.faqQuestionInput()?.nativeElement.focus();
    });
  }

  protected openEditFaq(f: CommunityFAQ): void {
    this.faqForm.set({
      id: f.id,
      slug: f.slug,
      topic: f.topic,
      question: f.question,
      answer: f.answer,
      keywordsText: (f.keywords ?? []).join(', '),
      actionLabel: f.actionLabel ?? '',
      actionUrl: f.actionUrl ?? '',
      priority: f.priority,
      active: f.active,
    });
    this.faqSlugTouched = true;
    this.faqError.set('');
    this.faqEditorOpen.set(true);
    setTimeout(() => {
      this.faqEditorEl()?.nativeElement.scrollIntoView?.({ block: 'nearest' });
      this.faqQuestionInput()?.nativeElement.focus();
    });
  }

  protected closeFaqEditor(): void {
    this.faqEditorOpen.set(false);
    this.faqError.set('');
  }

  protected onFaqQuestionInput(question: string): void {
    this.faqForm.update((f) => ({
      ...f,
      question,
      slug: this.faqSlugTouched ? f.slug : slugify(question).slice(0, 64),
    }));
  }

  protected patchFaq<K extends keyof FAQFormState>(key: K, value: FAQFormState[K]): void {
    if (key === 'slug') {
      this.faqSlugTouched = true;
    }
    this.faqForm.update((current) => ({ ...current, [key]: value }));
    this.faqError.set('');
  }

  protected async saveFaq(): Promise<void> {
    if (this.savingFaq() || !this.canEdit()) {
      return;
    }
    const f = this.faqForm();
    const question = f.question.trim();
    const answer = f.answer.trim();
    const slug = f.slug.trim();
    if (!question || !answer || !slug) {
      this.faqError.set('Frage, Antwort und Slug sind Pflichtfelder.');
      return;
    }
    const payload: CommunityFAQInput = {
      slug,
      topic: f.topic.trim(),
      question,
      answer,
      keywords: splitList(f.keywordsText),
      actionLabel: f.actionLabel.trim() || undefined,
      actionUrl: f.actionUrl.trim() || undefined,
      priority: Math.trunc(f.priority),
      active: f.active,
    };

    this.savingFaq.set(true);
    this.faqError.set('');
    try {
      if (f.id) {
        await this.api.updateCommunityFaq(f.id, payload);
        this.toast.success('FAQ aktualisiert');
      } else {
        await this.api.createCommunityFaq(payload);
        this.toast.success('FAQ erstellt');
      }
      this.faqEditorOpen.set(false);
      this.faqsRes.reload();
      this.overviewRes.reload();
    } catch (e) {
      const msg = actionErrorMessage(e);
      this.faqError.set(msg);
      this.toast.error(msg);
    } finally {
      this.savingFaq.set(false);
    }
  }

  protected async syncCommands(): Promise<void> {
    if (this.syncingCommands() || !this.isAdmin()) {
      return;
    }
    this.syncingCommands.set(true);
    try {
      const res = await this.api.syncDiscordCommands();
      this.toast.success(
        `${formatNumber(res.commandCount)} Slash-Commands synchronisiert (${res.scope}).`,
      );
      this.discordBotRes.reload();
    } catch (e) {
      this.toast.error(actionErrorMessage(e));
    } finally {
      this.syncingCommands.set(false);
    }
  }

  protected generatePoolCodes(): void {
    const alphabet = 'ABCDEFGHJKLMNPQRSTUVWXYZ23456789';
    const rawPrefix = this.poolGenPrefix()
      .toUpperCase()
      .replace(/[^A-Z0-9_-]/g, '')
      .slice(0, 16);
    const prefix = rawPrefix || 'ZENIT';
    const count = Math.min(100, Math.max(5, Math.trunc(this.poolGenCount() || 20)));
    const existing = splitLines(this.voucherForm().codePoolText);
    const seen = new Set(existing.map((c) => c.toUpperCase()));
    const added: string[] = [];
    const bytes = new Uint8Array(8);
    let attempts = 0;
    while (added.length < count && attempts < count * 5) {
      attempts++;
      globalThis.crypto.getRandomValues(bytes);
      let part = '';
      for (let i = 0; i < 8; i++) {
        if (i === 4) {
          part += '-';
        }
        part += alphabet[bytes[i] % alphabet.length];
      }
      const code = `${prefix}-${part}`;
      if (!seen.has(code)) {
        seen.add(code);
        added.push(code);
      }
    }
    this.patchVoucher('codePoolText', [...existing, ...added].join('\n'));
    this.toast.success(`${formatNumber(added.length)} Codes zum Pool hinzugefügt.`);
  }

  protected exportClaimsCsv(voucher: CommunityVoucher): void {
    const escapeCell = (value: string): string => {
      const neutralized = /^[=+\-@\t\r]/.test(value) ? `'${value}` : value;
      return `"${neutralized.replaceAll('"', '""')}"`;
    };
    const header = [
      'Zeit',
      'Gutschein-Slug',
      'Plattform',
      'Benutzername',
      'Externe ID',
      'Code',
      'DM gesendet',
      'Ephemeral-Fallback',
    ];
    const rows = this.claims().map((c) =>
      [
        c.createdAt,
        c.voucherSlug,
        c.platform,
        c.username || '',
        c.externalUserId,
        c.codeIssued,
        c.dmSent ? 'ja' : 'nein',
        c.dmFallback ? 'ja' : 'nein',
      ]
        .map(escapeCell)
        .join(','),
    );
    const csv = `\uFEFF${[header.map(escapeCell).join(','), ...rows].join('\r\n')}\r\n`;
    const blob = new Blob([csv], { type: 'text/csv;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `claims-${voucher.slug || 'export'}.csv`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
  }

  protected confirmDeleteFaq(f: CommunityFAQ): void {
    this.dialog
      .confirm({
        title: 'FAQ löschen?',
        body: `Die FAQ „${f.question}“ (${f.slug}) wird dauerhaft entfernt.`,
        confirmLabel: 'Löschen',
        cancelLabel: 'Abbrechen',
        danger: true,
      })
      .subscribe(async (ok) => {
        if (!ok || this.deletingFaqId()) {
          return;
        }
        this.deletingFaqId.set(f.id);
        try {
          await this.api.deleteCommunityFaq(f.id);
          if (this.faqForm().id === f.id) {
            this.closeFaqEditor();
          }
          this.toast.success('FAQ gelöscht');
          this.faqsRes.reload();
          this.overviewRes.reload();
        } catch (e) {
          this.toast.error(actionErrorMessage(e));
        } finally {
          this.deletingFaqId.set(null);
        }
      });
  }
}
