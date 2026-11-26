import { columnCountFor, splitIntoColumns } from './dashboard';

describe('Dashboard-Spalten', () => {
  it('wählt die Spaltenzahl nach Breite (45rem / 68rem)', () => {
    expect(columnCountFor(0, 16)).toBe(1);
    expect(columnCountFor(45 * 16 - 1, 16)).toBe(1);
    expect(columnCountFor(45 * 16, 16)).toBe(2);
    expect(columnCountFor(68 * 16, 16)).toBe(3);
    expect(columnCountFor(68 * 20, 20)).toBe(3);
  });

  it('verteilt der Reihe nach von oben nach unten, unabhängig von Höhen', () => {
    const tiles = ['mb', 'cpu', 'containers', 'net', 'disks', 'ram'];
    expect(splitIntoColumns(tiles, 3)).toEqual([['mb', 'cpu'], ['containers', 'net'], ['disks', 'ram']]);
    expect(splitIntoColumns(tiles, 2)).toEqual([['mb', 'cpu', 'containers'], ['net', 'disks', 'ram']]);
    expect(splitIntoColumns(tiles, 1)).toEqual([tiles]);
  });

  it('erzeugt keine leeren Spalten bei wenigen Kacheln', () => {
    expect(splitIntoColumns(['a', 'b'], 3)).toEqual([['a'], ['b']]);
    expect(splitIntoColumns([], 3)).toEqual([[]]);
  });
});
