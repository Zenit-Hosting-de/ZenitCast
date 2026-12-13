import {
  AdapterHealth,
  AspectRatio,
  DraftStatus,
  IdeaStatus,
  LLMCallStatus,
  LLMJobStatus,
  MCPTransport,
  MediaCapability,
  PlatformHealthStatus,
  PublicationStatus,
  Role,
  ScheduleStatus,
  SourceSyncHealthStatus,
} from './models';

export type BadgeStatus = 'neutral' | 'success' | 'warning' | 'danger' | 'info';

export interface StatusLabel {
  label: string;
  badge: BadgeStatus;
}

const dateTime = new Intl.DateTimeFormat('de-DE', {
  day: '2-digit',
  month: '2-digit',
  year: 'numeric',
  hour: '2-digit',
  minute: '2-digit',
});

const date = new Intl.DateTimeFormat('de-DE', {
  day: '2-digit',
  month: '2-digit',
  year: 'numeric',
});

const number = new Intl.NumberFormat('de-DE');

/** `18.09.2026, 15:55` in the browser's time zone; `–` for empty values. */
export function formatDateTime(value: string | null | undefined): string {
  if (!value) {
    return '–';
  }
  const d = new Date(value);
  return Number.isNaN(d.getTime()) ? '–' : dateTime.format(d);
}

/** `18.09.2026`; `–` for empty values. */
export function formatDate(value: string | null | undefined): string {
  if (!value) {
    return '–';
  }
  const d = new Date(value);
  return Number.isNaN(d.getTime()) ? '–' : date.format(d);
}

/** German number format with thousands separator. */
export function formatNumber(value: number | null | undefined): string {
  return value === null || value === undefined ? '–' : number.format(value);
}

/** Milliseconds as `850 ms` or `12,4 s` (non-breaking space before the unit). */
export function formatDuration(ms: number | null | undefined): string {
  if (ms === null || ms === undefined) {
    return '–';
  }
  if (ms < 1000) {
    return `${number.format(Math.round(ms))}\u00a0ms`;
  }
  return `${new Intl.NumberFormat('de-DE', { maximumFractionDigits: 1 }).format(ms / 1000)}\u00a0s`;
}

/** Value for `input[type=datetime-local]` from an RFC 3339 time, in local time. */
export function toLocalInput(value: string | null | undefined): string {
  if (!value) {
    return '';
  }
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) {
    return '';
  }
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** RFC 3339 UTC time from an `input[type=datetime-local]` value; `''` when empty or invalid. */
export function fromLocalInput(value: string): string {
  if (!value) {
    return '';
  }
  const d = new Date(value);
  return Number.isNaN(d.getTime()) ? '' : d.toISOString();
}

/** Comma separated text into a trimmed list without empty entries. */
export function splitList(value: string): string[] {
  return value
    .split(',')
    .map((part) => part.trim())
    .filter((part) => part.length > 0);
}

export const DRAFT_STATUS: Record<DraftStatus, StatusLabel> = {
  DRAFT: { label: 'Entwurf', badge: 'neutral' },
  IN_REVIEW: { label: 'In Prüfung', badge: 'info' },
  APPROVED: { label: 'Freigegeben', badge: 'success' },
  REJECTED: { label: 'Abgelehnt', badge: 'danger' },
  SCHEDULED: { label: 'Geplant', badge: 'info' },
  PUBLISHING: { label: 'Wird veröffentlicht', badge: 'warning' },
  PUBLISHED: { label: 'Veröffentlicht', badge: 'success' },
  FAILED: { label: 'Fehlgeschlagen', badge: 'danger' },
};

export const IDEA_STATUS: Record<IdeaStatus, StatusLabel> = {
  NEW: { label: 'Neu', badge: 'info' },
  ACCEPTED: { label: 'Angenommen', badge: 'success' },
  DISCARDED: { label: 'Verworfen', badge: 'neutral' },
};

export const SCHEDULE_STATUS: Record<ScheduleStatus, StatusLabel> = {
  PLANNED: { label: 'Geplant', badge: 'info' },
  DUE: { label: 'Fällig', badge: 'warning' },
  DONE: { label: 'Erledigt', badge: 'success' },
  CANCELLED: { label: 'Abgesagt', badge: 'neutral' },
  FAILED: { label: 'Fehlgeschlagen', badge: 'danger' },
};

export const PUBLICATION_STATUS: Record<PublicationStatus, StatusLabel> = {
  PENDING: { label: 'Ausstehend', badge: 'warning' },
  PUBLISHED: { label: 'Veröffentlicht', badge: 'success' },
  FAILED: { label: 'Fehlgeschlagen', badge: 'danger' },
};

export const ADAPTER_HEALTH: Record<AdapterHealth, StatusLabel> = {
  NOT_INSTALLED: { label: 'Nicht installiert', badge: 'neutral' },
  NOT_LOGGED_IN: { label: 'Nicht angemeldet', badge: 'warning' },
  UP: { label: 'Bereit', badge: 'success' },
  PAUSED: { label: 'Pausiert', badge: 'warning' },
  UNREACHABLE: { label: 'Nicht erreichbar', badge: 'danger' },
  DISABLED: { label: 'Deaktiviert', badge: 'neutral' },
};

export const CALL_STATUS: Record<LLMCallStatus, StatusLabel> = {
  SUCCESS: { label: 'Erfolgreich', badge: 'success' },
  INVALID_JSON: { label: 'Ungültiges JSON', badge: 'warning' },
  TIMEOUT: { label: 'Zeitüberschreitung', badge: 'warning' },
  LIMIT: { label: 'Limit erreicht', badge: 'warning' },
  AUTH: { label: 'Nicht angemeldet', badge: 'danger' },
  ERROR: { label: 'Fehler', badge: 'danger' },
};

export const JOB_STATUS: Record<LLMJobStatus, StatusLabel> = {
  QUEUED: { label: 'Wartet', badge: 'neutral' },
  RUNNING: { label: 'Läuft', badge: 'info' },
  DONE: { label: 'Fertig', badge: 'success' },
  FAILED: { label: 'Fehlgeschlagen', badge: 'danger' },
};

export const SOURCE_SYNC_HEALTH: Record<SourceSyncHealthStatus, StatusLabel> = {
  healthy: { label: 'Gesund', badge: 'success' },
  degraded: { label: 'RSS-Fallback aktiv', badge: 'warning' },
  error: { label: 'Fehler', badge: 'danger' },
  idle: { label: 'Wartet', badge: 'neutral' },
};

export const ROLE_LABEL: Record<Role, string> = {
  ADMIN: 'Admin',
  EDITOR: 'Redaktion',
  REVIEWER: 'Freigabe',
};

export const MCP_TRANSPORTS: readonly MCPTransport[] = ['http', 'sse', 'stdio'];

export const MCP_TRANSPORT_LABEL: Record<MCPTransport, string> = {
  http: 'HTTP',
  sse: 'SSE',
  stdio: 'Stdio',
};

export const MEDIA_CAPABILITIES: readonly MediaCapability[] = ['image', 'video', 'audio'];

export const MEDIA_CAPABILITY_LABEL: Record<MediaCapability, string> = {
  image: 'Bild',
  video: 'Video',
  audio: 'Audio',
};

export const ASPECT_RATIOS: readonly AspectRatio[] = ['9:16', '4:5', '1:1', '16:9'];

export const ASPECT_RATIO_LABEL: Record<AspectRatio, string> = {
  '9:16': '9:16 (Hochformat / TikTok & Reels)',
  '4:5': '4:5 (Instagram-Portrait)',
  '1:1': '1:1 (Quadrat)',
  '16:9': '16:9 (Querformat / YouTube & LinkedIn)',
};

const SAFE_MEDIA_URL_RE = /^(?:https?:\/\/|\/|blob:|data:)/i;

/** Returns `url` if it uses a safe scheme/relative path, otherwise `fallback`. */
export function safeMediaUrl(url: string | undefined, fallback: string): string {
  return url && SAFE_MEDIA_URL_RE.test(url) ? url : fallback;
}

/** True when mutating a draft in this status withdraws an existing approval/schedule. */
export function withdrawsDraftApproval(status: DraftStatus | undefined): boolean {
  return status === 'APPROVED' || status === 'SCHEDULED' || status === 'FAILED';
}

/** Formats byte counts using German locale and non-breaking spaces before units. */
export function formatBytes(bytes: number | null | undefined): string {
  if (bytes === null || bytes === undefined || !Number.isFinite(bytes) || bytes < 0) {
    return '–';
  }
  if (bytes < 1024) {
    return `${number.format(Math.round(bytes))}\u00a0B`;
  }
  const dec = new Intl.NumberFormat('de-DE', { maximumFractionDigits: 1 });
  if (bytes < 1024 * 1024) {
    return `${dec.format(bytes / 1024)}\u00a0KB`;
  }
  if (bytes < 1024 * 1024 * 1024) {
    return `${dec.format(bytes / (1024 * 1024))}\u00a0MB`;
  }
  return `${dec.format(bytes / (1024 * 1024 * 1024))}\u00a0GB`;
}

export const ACCOUNT_HEALTH: Record<PlatformHealthStatus, StatusLabel> = {
  connected: { label: 'Verbunden', badge: 'success' },
  expiring: { label: 'Läuft bald ab', badge: 'warning' },
  expired: { label: 'Abgelaufen', badge: 'danger' },
  error: { label: 'Fehler', badge: 'danger' },
};
/** Status of a platform account as a word. */
export function accountStatus(status: string): StatusLabel {
  return statusOf(ACCOUNT_HEALTH, status);
}

/** Fallback lookup with neutral badge for unknown values. */
export function statusOf<K extends string>(
  table: Record<K, StatusLabel>,
  value: string | null | undefined,
): StatusLabel {
  return (
    (value && (table as Record<string, StatusLabel>)[value]) || {
      label: value || 'Unbekannt',
      badge: 'neutral',
    }
  );
}

const PLATFORM_NAMES: Record<string, string> = {
  discord: 'Discord',
  mastodon: 'Mastodon',
  bluesky: 'Bluesky',
  meta: 'Meta',
  linkedin: 'LinkedIn',
  x: 'X',
  reddit: 'Reddit',
  tiktok: 'TikTok',
  instagram: 'Instagram',
  youtube: 'YouTube Shorts',
};

export function platformName(id: string): string {
  return PLATFORM_NAMES[id] ?? id;
}

export const WEEKDAYS = [
  'Sonntag',
  'Montag',
  'Dienstag',
  'Mittwoch',
  'Donnerstag',
  'Freitag',
  'Samstag',
];

/** Default character limits per platform, used when the platform has no capability value. */
const DEFAULT_LIMITS: Record<string, number> = {
  discord: 2000,
  mastodon: 500,
  bluesky: 300,
  x: 280,
  linkedin: 3000,
  meta: 2200,
  reddit: 40000,
  tiktok: 2200,
  instagram: 2200,
  youtube: 5000,
};

/** Character limit from the capabilities of `/api/platforms`, falling back to known defaults. */
export function characterLimit(
  platform: string,
  capabilities?: Record<string, unknown>,
): number | null {
  const fromCaps =
    capabilities?.['maxLength'] ?? capabilities?.['maxChars'] ?? capabilities?.['textLimit'];
  if (typeof fromCaps === 'number' && fromCaps > 0) {
    return fromCaps;
  }
  return DEFAULT_LIMITS[platform] ?? null;
}

/** Number of user-perceived characters (grapheme clusters, so emojis count once). */
export function countCharacters(text: string): number {
  if (typeof Intl.Segmenter === 'function') {
    return Array.from(new Intl.Segmenter('de', { granularity: 'grapheme' }).segment(text)).length;
  }
  return Array.from(text).length;
}
