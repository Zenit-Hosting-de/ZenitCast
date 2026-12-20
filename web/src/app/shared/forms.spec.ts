import { fieldError } from './forms';

function field(touched: boolean, messages: (string | undefined)[]) {
  return {
    touched: () => touched,
    errors: () => messages.map((message) => ({ message })),
  };
}

describe('fieldError', () => {
  it('stays empty until the field was touched', () => {
    expect(fieldError(field(false, ['Pflichtfeld']))).toBe('');
  });

  it('shows the first message of a touched field', () => {
    expect(fieldError(field(true, ['Erste', 'Zweite']))).toBe('Erste');
  });

  it('is empty for a touched valid field or an error without message', () => {
    expect(fieldError(field(true, []))).toBe('');
    expect(fieldError(field(true, [undefined]))).toBe('');
  });

  it('skips leading errors without message and returns the first message', () => {
    expect(fieldError(field(true, [undefined, '', 'Zweite']))).toBe('Zweite');
  });
});
