import {
  countPost,
  countPostLength,
  linkLengthFor,
  measurePost,
  normalizeHashtag,
  renderPost,
} from './post-text';

describe('post-text', () => {
  describe('renderPost', () => {
    it('appends link and hashtags as paragraphs', () => {
      expect(renderPost(' Hallo Welt ', ['zenit', '#cast'], 'https://example.org')).toBe(
        'Hallo Welt\n\nhttps://example.org\n\n#zenit #cast',
      );
    });

    it('replaces the link placeholder and skips tags already in the text', () => {
      expect(renderPost('Neu: {{link}} #Zenit', ['zenit', 'neu', 'neu'], 'https://e.de')).toBe(
        'Neu: https://e.de #Zenit\n\n#neu',
      );
    });

    it('tidies spaces when the placeholder has no link', () => {
      expect(renderPost('Mehr dazu  {{link}} .', [], '')).toBe('Mehr dazu.');
    });

    it('does not append a link the text already contains', () => {
      expect(renderPost('Siehe https://e.de', [], 'https://e.de')).toBe('Siehe https://e.de');
      expect(renderPost('Siehe https://e.de.', [], 'https://e.de')).toBe('Siehe https://e.de.');
      expect(renderPost('Siehe https://e.de/foo', [], 'https://e.de')).toBe(
        'Siehe https://e.de/foo\n\nhttps://e.de',
      );
      expect(renderPost('Siehe foohttps://e.de', [], 'https://e.de')).toBe(
        'Siehe foohttps://e.de\n\nhttps://e.de',
      );
      expect(renderPost('(https://en.wikipedia.org/wiki/Foo_(bar)).', [], 'https://en.wikipedia.org/wiki/Foo_(bar)')).toBe(
        '(https://en.wikipedia.org/wiki/Foo_(bar)).',
      );
    });
  });

  it('normalizes hashtags', () => {
    expect(normalizeHashtag(' ##zen it ')).toBe('#zenit');
    expect(normalizeHashtag('#')).toBe('');
  });

  describe('linkLengthFor', () => {
    it('uses the capability, 23 on X, otherwise real length', () => {
      expect(linkLengthFor('mastodon', { linkLength: 23 })).toBe(23);
      expect(linkLengthFor('x', {})).toBe(23);
      expect(linkLengthFor('x')).toBe(23);
      expect(linkLengthFor('discord', { maxLength: 2000 })).toBe(0);
    });
  });

  describe('countPostLength', () => {
    const url = 'https://example.org/a/very/long/path?utm_source=x';

    it('counts URLs as-is without a link length using code points', () => {
      expect(countPostLength(`see ${url}`)).toBe(4 + url.length);
      expect(countPostLength('Hallo 👋🏽')).toBe(Array.from('Hallo 👋🏽').length);
    });

    it('counts every URL as the link length', () => {
      expect(countPostLength(`see ${url}`, 23)).toBe(4 + 23);
      expect(countPostLength('https://a.de, https://b.de', 23)).toBe(23 + 2 + 23);
      expect(countPostLength('(see https://example.com/x).', 23)).toBe(5 + 23 + 2);
      expect(countPostLength('https://en.wikipedia.org/wiki/Foo_(bar).', 23)).toBe(23 + 1);
    });

    it('counts remote mentions without their host when links are weighted', () => {
      expect(countPostLength('hi @ada@example.social', 23)).toBe('hi @ada'.length);
    });

    it('counts emojis as one character', () => {
      expect(countPostLength('🎉🎉', 23)).toBe(2);
    });
  });

  describe('measurePost', () => {
    it('is ok below 90 %', () => {
      expect(measurePost(449, 500)).toEqual({ used: 449, limit: 500, remaining: 51, level: 'ok' });
    });

    it('warns from 90 %', () => {
      expect(measurePost(450, 500).level).toBe('warning');
      expect(measurePost(500, 500).level).toBe('warning');
    });

    it('errors above the limit', () => {
      expect(measurePost(501, 500)).toEqual({
        used: 501,
        limit: 500,
        remaining: -1,
        level: 'error',
      });
    });

    it('never warns without a limit', () => {
      expect(measurePost(100000, null)).toEqual({
        used: 100000,
        limit: null,
        remaining: null,
        level: 'ok',
      });
    });
  });

  it('counts the rendered post with platform capabilities', () => {
    const content = {
      text: 'a'.repeat(250),
      hashtags: ['tag'],
      linkUrl: 'https://example.org/' + 'p'.repeat(40),
    };
    // 250 + 2 + 23 + 2 + 4 on X.
    expect(countPost('x', { maxLength: 280, linkLength: 23 }, content)).toEqual({
      used: 281,
      limit: 280,
      remaining: -1,
      level: 'error',
    });
    // Discord counts the URL with its real length.
    expect(countPost('discord', {}, content).used).toBe(250 + 2 + 60 + 2 + 4);
  });
});
