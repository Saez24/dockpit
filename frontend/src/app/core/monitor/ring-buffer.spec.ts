import { RingBuffer } from './ring-buffer';

describe('RingBuffer', () => {
  const values = (b: RingBuffer) => Array.from({ length: b.length }, (_, i) => b.at(i));

  it('liefert Werte vom ältesten zum neuesten', () => {
    const b = new RingBuffer(3);
    b.push(1); b.push(2);
    expect(values(b)).toEqual([1, 2]);
  });

  it('überschreibt beim Überlauf den ältesten Wert, Länge bleibt fest', () => {
    const b = new RingBuffer(3);
    [1, 2, 3, 4, 5].forEach((v) => b.push(v));
    expect(b.length).toBe(3);
    expect(values(b)).toEqual([3, 4, 5]);
    expect(b.at(3)).toBeNaN();
    expect(b.at(-1)).toBeNaN();
  });

  it('clear() leert den Puffer', () => {
    const b = new RingBuffer(2);
    b.push(1); b.clear();
    expect(b.length).toBe(0);
  });
});
