import { hasHiddenChars, textSegments } from './safe-text';

describe('textSegments (B2-5)', () => {
  it('ersetzt Bidi- und Nullbreitenzeichen durch sichtbare Marken', () => {
    expect(textSegments('a‮gpj​b')).toEqual([
      { hidden: false, value: 'a' }, { hidden: true, value: 'U+202E' }, { hidden: false, value: 'gpj' },
      { hidden: true, value: 'U+200B' }, { hidden: false, value: 'b' },
    ]);
  });

  it('lässt Zeilenumbruch, Tab und CRLF unmarkiert', () => {
    expect(hasHiddenChars('a\r\nb\tc\n')).toBe(false);
    expect(hasHiddenChars('a\u2028b')).toBe(true);
    expect(hasHiddenChars('a\rb')).toBe(true);
  });
});
