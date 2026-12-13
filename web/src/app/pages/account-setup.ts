import { PlatformAuth, PlatformInfo } from '../core/models';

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
  /** Where the user creates or finds credentials / app settings. */
  portalHint: string;
  /** Short media/capability badges shown in the guided wizard. */
  mediaTags: string[];
  /** Short ordered preparation steps shown in step 2 of the wizard. */
  checklist: string[];
  settings: SetupSetting[];
}

const GUIDE = 'docs/USER_GUIDE.md, Abschnitt „10. Plattformen verbinden“';

const SETUPS: Record<string, PlatformSetup> = {
  discord: {
    intro:
      'Lege in Discord unter Servereinstellungen → Integrationen → Webhooks einen Webhook für den Zielkanal an und kopiere die URL.',
    guide: 'Discord',
    needsClient: false,
    portalHint: 'Discord Servereinstellungen',
    mediaTags: ['Webhook', 'Text & Embed'],
    checklist: [
      'In Discord unter Servereinstellungen → Integrationen → Webhooks öffnen',
      'Zielkanal wählen und die Webhook-URL kopieren',
      'Anzeigenamen und HTTPS-Webhook-Adresse im nächsten Schritt eintragen',
    ],
    settings: [],
  },
  mastodon: {
    intro:
      'Gib die Adresse deiner Instanz an. ZenitCast registriert sich dort selbst, danach meldest du dich an und erlaubst den Zugriff.',
    guide: 'Mastodon',
    needsClient: false,
    portalHint: 'Eigene Mastodon-Instanz',
    mediaTags: ['Bilder & Video'],
    checklist: [
      'HTTPS-Adresse deiner Mastodon-Instanz bereithalten (z. B. https://mastodon.social)',
      'Im nächsten Schritt Instanz-Adresse angeben und Zugriff im Browser bestätigen',
    ],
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
    portalHint: 'Bluesky App-Passwörter',
    mediaTags: ['Bilder & Video'],
    checklist: [
      'In Bluesky unter Einstellungen → Datenschutz und Sicherheit → App-Passwörter ein neues App-Passwort erzeugen',
      'Handle (z. B. name.bsky.social) und App-Passwort bereithalten',
    ],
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
    portalHint: 'LinkedIn Developer Portal',
    mediaTags: ['Seite & Bilder'],
    checklist: [
      'App im LinkedIn Developer Portal mit Zugriff auf die Community Management API anlegen',
      'Redirect-URL kopieren und in den Auth-Einstellungen der App hinterlegen',
      'Client-ID und Client-Secret speichern und optional Seiten-ID angeben',
    ],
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
    portalHint: 'X Developer Portal',
    mediaTags: ['Kurztext & Medien'],
    checklist: [
      'App im X Developer Portal mit OAuth 2.0 („Read and write“) konfigurieren',
      'Redirect-URL kopieren und in den User authentication settings hinterlegen',
      'Client-ID und Client-Secret speichern und Anmeldung starten',
    ],
    settings: [],
  },
  reddit: {
    intro:
      'Du brauchst eine eigene App vom Typ „web app“. Reddit verlangt einen eindeutigen User-Agent.',
    guide: 'Reddit',
    needsClient: true,
    portalHint: 'Reddit App-Einstellungen',
    mediaTags: ['Subreddit & Link'],
    checklist: [
      'Unter reddit.com/prefs/apps eine neue App vom Typ „web app“ anlegen',
      'Redirect-URL als redirect uri eintragen sowie Client-ID und Secret speichern',
      'Optional Subreddit, User-Agent und Flair festlegen',
    ],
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
      'Du brauchst eine eigene App bei Meta for Developers mit Facebook Login und eine Facebook-Seite; für Instagram (Reels, Video & Carousel-Posts) ein damit verknüpftes professionelles Konto.',
    guide: 'Meta: Facebook-Seite und Instagram',
    needsClient: true,
    portalHint: 'Meta for Developers',
    mediaTags: ['Reels & Carousel', 'Video & Foto'],
    checklist: [
      'App bei Meta for Developers mit Produkt „Facebook Login“ anlegen',
      'Redirect-URL als gültige OAuth-Redirect-URI eintragen und App-ID/Secret speichern',
      'Ziel (Facebook-Seite oder Instagram) und optional Fallback-Bild-URL für Text-Posts festlegen',
    ],
    settings: [
      {
        key: 'target',
        label: 'Ziel',
        hint: 'Instagram unterstützt Reels, Video-Uploads, Einzelbilder und Carousel-Posts.',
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
        label: 'Fallback-Bild-URL für Instagram (optional)',
        hint: 'Optionale öffentliche HTTPS-Adresse eines JPEG-Bilds für rein textbasierte Posts ohne eigenes Medium.',
        kind: 'url',
      },
    ],
  },
  tiktok: {
    intro:
      'Du brauchst eine App bei TikTok for Developers mit aktivierter Content Posting API (Video- & Foto-Upload) und OAuth 2.0.',
    guide: 'TikTok',
    needsClient: true,
    portalHint: 'TikTok for Developers',
    mediaTags: ['Video & Foto'],
    checklist: [
      'App bei TikTok for Developers anlegen und „Content Posting API“ (video.publish / photo.publish) aktivieren',
      'Redirect-URL exakt hinterlegen sowie Client-Key (Client-ID) und Client-Secret speichern',
      'Standard-Sichtbarkeit wählen und Konto über TikTok OAuth verbinden',
    ],
    settings: [
      {
        key: 'privacyLevel',
        label: 'Standard-Sichtbarkeit',
        hint: 'Sichtbarkeit für veröffentlichte Videos und Foto-Posts (bei Sandbox-Apps oft auf „Nur für mich“ beschränkt).',
        kind: 'select',
        options: [
          { value: 'PUBLIC_TO_EVERYONE', label: 'Öffentlich (Alle)' },
          { value: 'MUTUAL_FOLLOW_FRIENDS', label: 'Freunde (gegenseitige Follower)' },
          { value: 'FOLLOWER_OF_CREATOR', label: 'Follower' },
          { value: 'SELF_ONLY', label: 'Nur für mich (Privat)' },
        ],
      },
    ],
  },
  youtube: {
    intro:
      'Du brauchst ein Google-Cloud-Projekt mit aktivierter YouTube Data API v3 und einem OAuth-2.0-Client vom Typ „Webanwendung“.',
    guide: 'YouTube Shorts',
    needsClient: true,
    portalHint: 'Google Cloud Console',
    mediaTags: ['Shorts 9:16', 'Video'],
    checklist: [
      'Google-Cloud-Projekt anlegen und „YouTube Data API v3“ aktivieren',
      'OAuth-2.0-Client (Webanwendung) mit Redirect-URL konfigurieren und Client-ID/Secret speichern',
      'Standard-Sichtbarkeit wählen und YouTube-Kanal über Google OAuth verbinden',
    ],
    settings: [
      {
        key: 'visibility',
        label: 'Standard-Sichtbarkeit',
        hint: 'Sichtbarkeit hochgeladener Shorts auf YouTube (Standard: Öffentlich).',
        kind: 'select',
        options: [
          { value: 'public', label: 'Öffentlich (public)' },
          { value: 'unlisted', label: 'Nicht gelistet (unlisted)' },
          { value: 'private', label: 'Privat (private)' },
        ],
      },
      {
        key: 'autoShortsTag',
        label: '#Shorts-Tag automatisch ergänzen',
        hint: 'Hängt #Shorts an Titel oder Beschreibung an, falls noch nicht vorhanden.',
        kind: 'select',
        options: [
          { value: 'true', label: 'Ja, #Shorts automatisch ergänzen (Standard)' },
          { value: 'false', label: 'Nein, nur manuelle Hashtags' },
        ],
      },
      {
        key: 'categoryId',
        label: 'Kategorie-ID (optional)',
        hint: 'YouTube-Videokategorie, z. B. 22 (People & Blogs) oder 28 (Science & Technology).',
        kind: 'text',
      },
    ],
  },
};

const GENERIC: Record<PlatformAuth, PlatformSetup> = {
  webhook: {
    intro: 'Füge die Webhook-Adresse des Zielkanals ein.',
    guide: '',
    needsClient: false,
    portalHint: 'Webhook-URL',
    mediaTags: ['Webhook'],
    checklist: ['Webhook-URL im Zielsystem anlegen und im nächsten Schritt einfügen'],
    settings: [],
  },
  oauth: {
    intro: 'Du meldest dich beim Anbieter an und erlaubst ZenitCast den Zugriff.',
    guide: '',
    needsClient: true,
    portalHint: 'Developer-Portal',
    mediaTags: ['OAuth'],
    checklist: [
      'OAuth-App beim Anbieter mit der kopierten Redirect-URL anlegen',
      'Client-ID und Client-Secret speichern und Anmeldung starten',
    ],
    settings: [],
  },
  'app-password': {
    intro: 'Melde dich mit deinem Konto und einem App-Passwort an, nicht mit deinem Hauptpasswort.',
    guide: '',
    needsClient: false,
    portalHint: 'App-Passwort',
    mediaTags: ['Direkt'],
    checklist: ['App-Passwort im Konto des Anbieters erzeugen und im nächsten Schritt eintragen'],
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

/** Concise capability/media tags for one platform in the selection cards. */
export function platformFeatureTags(platform: PlatformInfo, setup: PlatformSetup): string[] {
  const tags = [...setup.mediaTags];
  const caps = platform.capabilities ?? {};
  if (caps['supportsMetrics'] === true && tags.length < 2) {
    tags.push('Metriken');
  }
  return tags.slice(0, 2);
}

export const AUTH_LABELS: Record<PlatformAuth, string> = {
  webhook: 'Webhook',
  oauth: 'OAuth',
  'app-password': 'App-Passwort',
};
