/**
 * Fester Ringpuffer für Verlaufskurven: ein `Float32Array`, kein Wachstum, keine
 * Allokation pro Frame. Fehlende Werte als `NaN` (Lücke in der Kurve).
 */
export class RingBuffer {
  private readonly data: Float32Array;
  private next = 0;
  private count = 0;

  constructor(readonly capacity: number) {
    this.data = new Float32Array(capacity);
  }

  /** Anzahl gültiger Werte (höchstens `capacity`). */
  get length(): number {
    return this.count;
  }

  push(value: number): void {
    this.data[this.next] = value;
    this.next = (this.next + 1) % this.capacity;
    if (this.count < this.capacity) this.count++;
  }

  /** Wert `i` in zeitlicher Reihenfolge (0 = ältester); außerhalb → `NaN`. */
  at(i: number): number {
    if (i < 0 || i >= this.count) return NaN;
    return this.data[(this.next - this.count + i + this.capacity) % this.capacity];
  }

  clear(): void {
    this.next = 0;
    this.count = 0;
  }
}
