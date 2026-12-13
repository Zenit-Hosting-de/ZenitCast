import { AUTH_LABELS, guideRef, platformSetup } from './account-setup';

describe('platformSetup', () => {
  it('knows platform specific texts and settings', () => {
    const mastodon = platformSetup('mastodon', 'oauth');
    expect(mastodon.needsClient).toBe(false);
    expect(mastodon.settings.map((s) => [s.key, s.required])).toEqual([['instanceUrl', true]]);
    expect(platformSetup('x', 'oauth').needsClient).toBe(true);
  });

  it('describes the default Reddit user agent', () => {
    const ua = platformSetup('reddit', 'oauth').settings.find((s) => s.key === 'userAgent');
    expect(ua?.required).toBeFalsy();
    expect(ua?.hint).toBe(
      'Optional; Standard: web:<Host>:zenitcast:<Version>. Mit (by /u/deinname) bevorzugt Reddit eigene Angaben.',
    );
  });

  it('falls back to the texts of the auth kind for unknown platforms', () => {
    expect(platformSetup('neu', 'oauth').needsClient).toBe(true);
    expect(platformSetup('neu', 'app-password').intro).toContain('App-Passwort');
    expect(platformSetup('neu', 'webhook').settings).toEqual([]);
  });

  it('falls back to webhook for an unknown auth kind', () => {
    expect(platformSetup('neu', 'magic' as never)).toBe(platformSetup('neu', 'webhook'));
  });

  it('defines YouTube Shorts setup with OAuth client and Shorts settings', () => {
    const yt = platformSetup('youtube', 'oauth');
    expect(yt.needsClient).toBe(true);
    expect(yt.intro).toContain('YouTube Data API v3');
    expect(guideRef(yt)).toMatch(/„YouTube Shorts“$/);
    expect(yt.settings.map((s) => [s.key, s.kind])).toEqual([
      ['visibility', 'select'],
      ['autoShortsTag', 'select'],
      ['categoryId', 'text'],
    ]);
    const visibility = yt.settings.find((s) => s.key === 'visibility');
    expect(visibility?.options?.map((o) => o.value)).toEqual(['public', 'unlisted', 'private']);
  });
});

describe('guideRef', () => {
  it('names the subsection when there is one', () => {
    expect(guideRef(platformSetup('bluesky', 'app-password'))).toMatch(/„Bluesky“$/);
    expect(guideRef(platformSetup('neu', 'webhook'))).toBe(
      'docs/USER_GUIDE.md, Abschnitt „10. Plattformen verbinden“',
    );
  });

  it('labels every auth kind', () => {
    expect(Object.keys(AUTH_LABELS).sort()).toEqual(['app-password', 'oauth', 'webhook']);
  });
});
