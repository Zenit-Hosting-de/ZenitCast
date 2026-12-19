import { PlatformAuth } from '../core/models';

/** An extra setting asked for before connecting (OAuth start or app password). */
export interface SetupSetting {
  key: string;
  label: string;
  hint: string;
  kind: 'url' | 'text' | 'select';
  required?: boolean;
  options?: { value: string; label: string }[];
}

/** Connect help of one platform. Unknown platforms get the generic texts of their auth kind. */
export interface PlatformSetup {
  /** One or two sentences shown above the connect form. */
  intro: string;
  /** Subsection of docs/USER_GUIDE.md, chapter 10 „Plattformen verbinden“. */
  guide: string;
  /** False for OAuth platforms that register their app themselves (Mastodon). */
  needsClient: boolean;
  settings: SetupSetting[];
}

const GUIDE = 'docs/USER_GUIDE.md, Abschnitt „10. Plattformen verbinden“';

const SETUPS: Record<string, PlatformSetup> = {
  discord: {
    intro:
      'Legacy-Webhook: Lege in Discord unter Servereinstellungen → Integrationen → Webhooks einen Webhook für den Zielkanal an und kopiere die URL. Für Auto-Thread, Crosspost und Buttons nutze den Discord Bot.',
    guide: 'Discord',
    needsClient: false,
    settings: [],
  },
  mastodon: {
    intro:
      'Gib die Adresse deiner Instanz an. ZenitCast registriert sich dort selbst, danach meldest du dich an und erlaubst den Zugriff.',
    guide: 'Mastodon',
    needsClient: false,
    settings: [
      {
        key: 'instanceUrl',
        label: 'Instanz-Adresse',
        hint: 'Zum Beispiel https://mastodon.social.',
        kind: 'url',
        required: true,
      },
    ],
  },
  bluesky: {
    intro:
      'Nutze ein App-Passwort, nicht dein Hauptpasswort. Du legst es in Bluesky unter Einstellungen → Datenschutz und Sicherheit → App-Passwörter an.',
    guide: 'Bluesky',
    needsClient: false,
    settings: [
      {
        key: 'service',
        label: 'Server (optional)',
        hint: 'Nur für einen eigenen PDS, zum Beispiel https://pds.example.com. Leer lassen für bsky.social.',
        kind: 'url',
      },
    ],
  },
  linkedin: {
    intro:
      'Gepostet wird als Unternehmensseite. Du brauchst eine eigene App mit Zugriff auf die Community Management API und eine Admin-Rolle auf der Seite.',
    guide: 'LinkedIn',
    needsClient: true,
    settings: [
      {
        key: 'organizationId',
        label: 'Unternehmensseite (optional)',
        hint: 'Numerische ID oder Adresse der Seite. Leer lassen, um die erste Seite zu nehmen, die du verwaltest.',
        kind: 'text',
      },
    ],
  },
  x: {
    intro:
      'Du brauchst eine eigene App im X Developer Portal mit OAuth 2.0 und der Berechtigung „Read and write“. Kennzeichne automatisierte Konten mit dem Automated-Label.',
    guide: 'X',
    needsClient: true,
    settings: [],
  },
  reddit: {
    intro:
      'Du brauchst eine eigene App vom Typ „web app“. Reddit verlangt einen eindeutigen User-Agent.',
    guide: 'Reddit',
    needsClient: true,
    settings: [
      {
        key: 'subreddit',
        label: 'Subreddit (optional)',
        hint: 'Zum Beispiel r/zenitcast. Leer lassen, um in dein Profil zu posten.',
        kind: 'text',
      },
      {
        key: 'userAgent',
        label: 'User-Agent',
        hint: 'Optional; Standard: web:<Host>:zenitcast:<Version>. Mit (by /u/deinname) bevorzugt Reddit eigene Angaben.',
        kind: 'text',
      },
      {
        key: 'flairId',
        label: 'Flair-ID (optional)',
        hint: 'Manche Subreddits verlangen ein Flair. Die ID steht in den Flair-Einstellungen des Subreddits.',
        kind: 'text',
      },
      {
        key: 'flairText',
        label: 'Flair-Text (optional)',
        hint: 'Nur für Flairs mit frei wählbarem Text.',
        kind: 'text',
      },
    ],
  },
  meta: {
    intro:
      'Du brauchst eine eigene App bei Meta for Developers mit Facebook Login und eine Facebook-Seite; für Instagram ein damit verknüpftes professionelles Konto.',
    guide: 'Meta: Facebook-Seite und Instagram',
    needsClient: true,
    settings: [
      {
        key: 'target',
        label: 'Ziel',
        hint: 'Instagram braucht zusätzlich eine Bild-URL.',
        kind: 'select',
        options: [
          { value: 'page', label: 'Facebook-Seite' },
          { value: 'instagram', label: 'Instagram' },
        ],
      },
      {
        key: 'pageId',
        label: 'Seiten-ID (optional)',
        hint: 'Leer lassen, um die erste Seite zu nehmen, die du verwaltest.',
        kind: 'text',
      },
      {
        key: 'imageUrl',
        label: 'Bild-URL für Instagram',
        hint: 'Öffentliche HTTPS-Adresse eines JPEG-Bilds, das jeder Instagram-Post verwendet.',
        kind: 'url',
      },
    ],
  },
};

const GENERIC: Record<PlatformAuth, PlatformSetup> = {
  webhook: {
    intro: 'Füge die Webhook-Adresse des Zielkanals ein.',
    guide: '',
    needsClient: false,
    settings: [],
  },
  oauth: {
    intro: 'Du meldest dich beim Anbieter an und erlaubst ZenitCast den Zugriff.',
    guide: '',
    needsClient: true,
    settings: [],
  },
  'app-password': {
    intro: 'Melde dich mit deinem Konto und einem App-Passwort an, nicht mit deinem Hauptpasswort.',
    guide: '',
    needsClient: false,
    settings: [],
  },
};

export function platformSetup(id: string, auth: PlatformAuth): PlatformSetup {
  return SETUPS[id] ?? GENERIC[auth] ?? GENERIC.webhook;
}

/** Where the user guide explains the platform. */
export function guideRef(setup: PlatformSetup): string {
  return setup.guide ? `${GUIDE}, „${setup.guide}“` : GUIDE;
}

export const AUTH_LABELS: Record<PlatformAuth, string> = {
  webhook: 'Webhook',
  oauth: 'OAuth',
  'app-password': 'App-Passwort',
};

export type DiscordConnectMode = 'bot' | 'webhook';

/** Validation limits for inline Discord Bot account settings. */
export const DISCORD_DISPLAY_NAME_MAX = 200;
export const DISCORD_THREAD_TEMPLATE_MAX = 100;
export const DISCORD_CTA_LABEL_MAX = 80;
export const DISCORD_CTA_LABEL_WARN_AT = 64;

const HEX_COLOR_RE = /^#?([0-9a-fA-F]{6})$/;

/**
 * Validates and normalizes an optional Discord embed color to uppercase `#RRGGBB`.
 * Returns `''` when empty, or `null` when the input is not a 6-digit hex color.
 */
export function normalizeDiscordEmbedColor(value: string): string | null {
  const trimmed = value.trim();
  if (!trimmed) {
    return '';
  }
  const match = HEX_COLOR_RE.exec(trimmed);
  return match ? `#${match[1].toUpperCase()}` : null;
}

/** Describes inline validation status for the optional Discord embed color field. */
export function discordEmbedColorFeedback(value: string): {
  status: 'empty' | 'valid' | 'invalid';
  normalized: string;
  message: string;
} {
  const normalized = normalizeDiscordEmbedColor(value);
  if (normalized === '') {
    return { status: 'empty', normalized: '', message: '' };
  }
  if (normalized === null) {
    return {
      status: 'invalid',
      normalized: '',
      message: 'Ungültiges Format – erwartet wird #RRGGBB (z. B. #5865F2).',
    };
  }
  return {
    status: 'valid',
    normalized,
    message: `Gültige Farbe: ${normalized}`,
  };
}

/** Mode choices shown when adding or configuring a Discord account. */
export const DISCORD_CONNECT_MODES: { value: DiscordConnectMode; label: string }[] = [
  { value: 'bot', label: 'Discord Bot (Empfohlen — 1-Klick-Kanalwahl)' },
  { value: 'webhook', label: 'Einfacher Webhook (Legacy)' },
];

const DISCORD_CHANNEL_TYPE_LABELS: Record<string, string> = {
  text: 'Text',
  announcement: 'Announcement',
  forum: 'Forum',
};

/** Describes whether a Discord account uses Bot mode or a legacy Webhook. */
export function discordAccountMeta(settings: Record<string, unknown> | undefined): {
  isBot: boolean;
  label: string;
  detail: string;
} {
  const channelId = typeof settings?.['channelId'] === 'string' ? settings['channelId'].trim() : '';
  const channelName =
    typeof settings?.['channelName'] === 'string' ? settings['channelName'].trim() : '';
  const guildName = typeof settings?.['guildName'] === 'string' ? settings['guildName'].trim() : '';
  const channelType =
    typeof settings?.['channelType'] === 'string' ? settings['channelType'].trim() : '';
  const isBot = channelId.length > 0 || channelName.length > 0;
  if (!isBot) {
    return { isBot: false, label: 'Webhook (Legacy)', detail: '' };
  }
  const parts: string[] = [];
  if (channelName) {
    const prefix = channelType === 'announcement' ? '📢' : channelType === 'forum' ? '💬' : '#';
    parts.push(`${prefix}${channelName}`);
  }
  if (guildName) {
    parts.push(guildName);
  }
  if (channelType) {
    parts.push(DISCORD_CHANNEL_TYPE_LABELS[channelType] ?? channelType);
  }
  return { isBot: true, label: 'Bot', detail: parts.join(' · ') };
}

export type MetaConnectMode = 'oneclick' | 'manual';

/** Validation limit for inline Meta/Instagram account display names. */
export const META_DISPLAY_NAME_MAX = 200;

/** Mode choices shown when adding or configuring a Meta/Instagram account. */
export const META_CONNECT_MODES: { value: MetaConnectMode; label: string }[] = [
  { value: 'oneclick', label: '1-Klick verbinden (Empfohlen)' },
  { value: 'manual', label: 'Manuell / OAuth-Dialog' },
];

/** Describes whether a Meta account targets Instagram Business or a Facebook Page. */
export function metaAccountMeta(settings: Record<string, unknown> | undefined): {
  isInstagram: boolean;
  label: string;
  detail: string;
} {
  const target =
    typeof settings?.['target'] === 'string' ? settings['target'].trim().toLowerCase() : '';
  const username =
    typeof settings?.['instagramUsername'] === 'string'
      ? settings['instagramUsername'].trim().replace(/^@+/, '')
      : '';
  const instagramUserId =
    typeof settings?.['instagramUserId'] === 'string' ? settings['instagramUserId'].trim() : '';
  const pageName =
    typeof settings?.['pageName'] === 'string' ? settings['pageName'].trim() : '';
  const pageId = typeof settings?.['pageId'] === 'string' ? settings['pageId'].trim() : '';
  const isInstagram =
    target === 'instagram' || (!target && (username.length > 0 || instagramUserId.length > 0));
  const parts: string[] = [];
  if (isInstagram && username) {
    parts.push(`@${username}`);
  }
  if (pageName) {
    parts.push(pageName);
  }
  if (pageId) {
    parts.push(pageId);
  }
  return {
    isInstagram,
    label: isInstagram ? 'Instagram' : 'Facebook-Seite',
    detail: parts.join(' · '),
  };
}
