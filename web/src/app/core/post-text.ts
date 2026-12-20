import { characterLimit, countCharacters } from './format';

/**
 * Client-side mirror of internal/publish/content.go: builds the final post
 * text and counts it the way the platform does, so the editor can show a live
 * counter before the server validates the saved version.
 */

/** Marks where the link is inserted into the text (publish.LinkPlaceholder). */
export const LINK_PLACEHOLDER = '{{link}}';

/** Fixed URL length on X when the platform reports no `linkLength` capability. */
export const X_LINK_LENGTH = 23;

const URL_RE = /https?:\/\/[^\s<>"]+/gu;
const MENTION_RE = /(^|[^\p{L}\p{N}_/])(@[\p{L}\p{N}_]+)@[\p{L}\p{N}.-]*[\p{L}\p{N}]/gu;
const HASHTAG_RE = /(?:^|[^\p{L}\p{N}_&/])(#[\p{L}\p{N}_]+)/gu;
const WORD_CHAR_END_RE = /[\p{L}\p{N}_]$/u;

/**
 * Port of trailingURLPunct from internal/publish/content.go: returns trailing
 * punctuation of a urlRe match that Mastodon does not treat as part of the URL.
 */
function trailingURLPunct(u: string): string {
  let end = u.length;
  while (end > 0) {
    const ch = u[end - 1];
    if (`.,;:!?'`.includes(ch)) {
      end--;
      continue;
    }
    if (ch === ')') {
      const prefix = u.slice(0, end);
      const opens = (prefix.match(/\(/g) ?? []).length;
      const closes = (prefix.match(/\)/g) ?? []).length;
      if (opens < closes) {
        end--;
        continue;
      }
    }
    break;
  }
  return u.slice(end);
}

/** Port of containsLink from internal/publish/content.go. */
function containsLink(text: string, link: string): boolean {
  if (!link) {
    return false;
  }
  for (const match of text.matchAll(URL_RE)) {
    const start = match.index ?? 0;
    if (start > 0 && WORD_CHAR_END_RE.test(text.slice(0, start))) {
      continue;
    }
    const m = match[0];
    const punct = trailingURLPunct(m);
    const trimmed = punct ? m.slice(0, -punct.length) : m;
    if (trimmed === link || m === link) {
      return true;
    }
  }
  return false;
}

/** "#tag" for "tag", "#tag" or " ##tag ", without inner whitespace; "" for an empty tag. */
export function normalizeHashtag(tag: string): string {
  const t = tag.trim().replace(/^#+/, '').replace(/\s+/gu, '');
  return t ? `#${t}` : '';
}

/**
 * Final post text: the link replaces every {{link}} (or is appended as its own
 * paragraph), hashtags not yet in the text are appended as the last paragraph.
 */
export function renderPost(text: string, hashtags: readonly string[], linkUrl: string): string {
  const link = linkUrl.trim();
  let out = text.trim();
  if (out.includes(LINK_PLACEHOLDER)) {
    out = out.split(LINK_PLACEHOLDER).join(link);
    if (!link) {
      out = tidySpaces(out);
    }
  } else if (link && !containsLink(out, link)) {
    out = joinParagraphs(out, link);
  }
  const tags = renderHashtags(out, hashtags);
  return tags ? joinParagraphs(out, tags) : out;
}

/**
 * Fixed length every URL counts as on this platform: the `linkLength`
 * capability of GET /api/platforms, 23 on X without one, else 0 (URLs count as
 * they are).
 */
export function linkLengthFor(platform: string, capabilities?: Record<string, unknown>): number {
  const fromCaps = capabilities?.['linkLength'];
  if (typeof fromCaps === 'number' && fromCaps > 0) {
    return fromCaps;
  }
  return platform === 'x' ? X_LINK_LENGTH : 0;
}

/**
 * Length of a post: user-perceived characters, every URL counted as
 * `linkLength` when that is > 0 (remote mentions then count without their host,
 * as Mastodon does).
 */
export function countPostLength(text: string, linkLength = 0): number {
  if (linkLength <= 0) {
    return Array.from(text).length;
  }
  let urls = 0;
  const rest = text
    .replace(URL_RE, (url) => {
      urls++;
      // Trailing punctuation belongs to the sentence, not to the URL.
      return trailingURLPunct(url);
    })
    .replace(MENTION_RE, '$1$2');
  return countCharacters(rest) + urls * linkLength;
}

export type CounterLevel = 'ok' | 'warning' | 'error';

export interface PostCount {
  /** Counted characters of the rendered post. */
  used: number;
  /** Limit of the platform, null when unknown or unlimited. */
  limit: number | null;
  /** Characters left (negative when over the limit), null without limit. */
  remaining: number | null;
  /** warning from 90 % of the limit, error above it. */
  level: CounterLevel;
}

/** Share of the limit from which the counter warns. */
export const WARNING_RATIO = 0.9;

export function measurePost(used: number, limit: number | null): PostCount {
  if (limit === null) {
    return { used, limit, remaining: null, level: 'ok' };
  }
  const remaining = limit - used;
  const level: CounterLevel =
    used > limit ? 'error' : used >= limit * WARNING_RATIO ? 'warning' : 'ok';
  return { used, limit, remaining, level };
}

/** Renders and counts a post for a platform with the capabilities of GET /api/platforms. */
export function countPost(
  platform: string,
  capabilities: Record<string, unknown> | undefined,
  content: { text: string; hashtags: readonly string[]; linkUrl: string },
): PostCount {
  const rendered = renderPost(content.text, content.hashtags, content.linkUrl);
  return measurePost(
    countPostLength(rendered, linkLengthFor(platform, capabilities)),
    characterLimit(platform, capabilities),
  );
}

function renderHashtags(text: string, tags: readonly string[]): string {
  const present = new Set<string>();
  for (const m of text.matchAll(HASHTAG_RE)) {
    present.add(m[1].toLowerCase());
  }
  const out: string[] = [];
  for (const raw of tags) {
    const t = normalizeHashtag(raw);
    const key = t.toLowerCase();
    if (!t || present.has(key)) {
      continue;
    }
    present.add(key);
    out.push(t);
  }
  return out.join(' ');
}

function joinParagraphs(a: string, b: string): string {
  return a ? `${a}\n\n${b}` : b;
}

function tidySpaces(s: string): string {
  return s
    .split('\n')
    .map((l) =>
      l
        .replace(/[ \t]{2,}/g, ' ')
        .replace(/[ \t]+([.,;:!?)])/g, '$1')
        .trim(),
    )
    .join('\n')
    .trim();
}
