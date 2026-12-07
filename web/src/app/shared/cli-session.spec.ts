import { stripControl } from './cli-session';

describe('stripControl', () => {
  it('removes ANSI colour codes and control characters', () => {
    expect(stripControl('\u001b[32mOK\u001b[0m fertig\u0007')).toBe('OK fertig');
    expect(stripControl('Zeile\tmit Tab')).toBe('Zeile\tmit Tab');
  });
});
