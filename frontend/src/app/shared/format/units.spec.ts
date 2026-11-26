import { registerLocaleData } from '@angular/common';
import localeDe from '@angular/common/locales/de';
import de from '../../../i18n/de.json';
import { UnitContext, formatBytes, formatBytesPerSec, formatKib, formatLinkSpeed, formatNumber, formatPercent, formatUptime, formatWatt, isMeasurable } from './units';

registerLocaleData(localeDe);

const dict: Readonly<Record<string, string>> = de;
/** Kontext mit dem echten Wörterbuch – prüft zugleich, dass alle Einheiten-Schlüssel existieren. */
const ctx: UnitContext = {
  localeId: 'de',
  t: (key) => {
    if (!Object.hasOwn(dict, key)) throw new Error(`fehlender Schlüssel ${key}`);
    return dict[key];
  },
  format: (key, params) => ctx.t(key).replace(/\{(\w+)\}/g, (m, n: string) => (Object.hasOwn(params, n) ? String(params[n]) : m)),
};
const NO = de['common.noValue'];
const INVALID = [null, undefined, NaN, Infinity, -Infinity, -1, -0.001];

describe('isMeasurable', () => {
  it('nur endliche Zahlen ≥ 0', () => {
    expect(isMeasurable(0)).toBe(true);
    expect(isMeasurable(1e18)).toBe(true);
    for (const v of INVALID) expect(isMeasurable(v), String(v)).toBe(false);
  });
});

describe('formatBytes', () => {
  it.each([
    [0, '0\u00a0B'],
    [1, '1\u00a0B'],
    [1023, '1.023\u00a0B'],
    [1024, '1,0\u00a0KiB'],
    [1536, '1,5\u00a0KiB'],
    [1024 ** 2 - 1, '1,0\u00a0MiB'], // 1023,999 KB würde zu „1024,0 KB“ gerundet → Stufe höher
    [1024 * 1023.94, '1.023,9\u00a0KiB'],
    [1024 * 1023.96, '1,0\u00a0MiB'],
    [1024 ** 2, '1,0\u00a0MiB'],
    [5.25 * 1024 ** 3, '5,3\u00a0GiB'],
    [2 * 1024 ** 4, '2,0\u00a0TiB'],
    [3 * 1024 ** 5, '3,0\u00a0PiB'],
    [2048 * 1024 ** 5, '2.048,0\u00a0PiB'], // größte Stufe: kein Überlauf, nur Tausendertrennung
  ])('%d → %s', (v, out) => {
    expect(formatBytes(v, ctx)).toBe(out);
  });

  it('ungültige Werte → Platzhalter', () => {
    for (const v of INVALID) expect(formatBytes(v, ctx), String(v)).toBe(NO);
  });

  it('Bruchteile eines Bytes werden gerundet', () => {
    expect(formatBytes(0.4, ctx)).toBe('0\u00a0B');
    expect(formatBytes(1022.6, ctx)).toBe('1.023\u00a0B');
  });
});

describe('formatKib', () => {
  it('rechnet KiB in Bytes um', () => {
    expect(formatKib(0, ctx)).toBe('0\u00a0B');
    expect(formatKib(1, ctx)).toBe('1,0\u00a0KiB');
    expect(formatKib(1023, ctx)).toBe('1.023,0\u00a0KiB');
    expect(formatKib(1024, ctx)).toBe('1,0\u00a0MiB');
    expect(formatKib(16 * 1024 ** 2, ctx)).toBe('16,0\u00a0GiB');
  });

  it('ungültige Werte → Platzhalter', () => {
    for (const v of INVALID) expect(formatKib(v, ctx), String(v)).toBe(NO);
  });
});

describe('formatBytesPerSec', () => {
  it('Einheit pro Sekunde aus i18n', () => {
    expect(formatBytesPerSec(0, ctx)).toBe('0\u00a0B/s');
    expect(formatBytesPerSec(1023, ctx)).toBe('1.023\u00a0B/s');
    expect(formatBytesPerSec(1024, ctx)).toBe('1,0\u00a0KiB/s');
    expect(formatBytesPerSec(12.5 * 1024 ** 2, ctx)).toBe('12,5\u00a0MiB/s');
    expect(formatBytesPerSec(1.25 * 1024 ** 3, ctx)).toBe('1,3\u00a0GiB/s');
  });

  it('ungültige Werte → Platzhalter', () => {
    for (const v of INVALID) expect(formatBytesPerSec(v, ctx), String(v)).toBe(NO);
  });
});

describe('formatPercent', () => {
  it('rundet auf ganze Prozent (Standard)', () => {
    expect(formatPercent(0, ctx)).toBe('0\u00a0%');
    expect(formatPercent(0.4, ctx)).toBe('0\u00a0%');
    expect(formatPercent(42.5, ctx)).toBe('43\u00a0%');
    expect(formatPercent(99.6, ctx)).toBe('100\u00a0%');
    expect(formatPercent(100, ctx)).toBe('100\u00a0%');
  });

  it('Nachkommastellen und Werte über 100 (Docker, mehrere Kerne)', () => {
    expect(formatPercent(12.345, ctx, 1)).toBe('12,3\u00a0%');
    expect(formatPercent(350.06, ctx, 1)).toBe('350,1\u00a0%');
    expect(formatPercent(1234.5, ctx, 1)).toBe('1.234,5\u00a0%');
  });

  it('ungültige Nachkommastellen werden begrenzt statt zu werfen', () => {
    expect(formatPercent(1.23456, ctx, 9)).toBe('1,235\u00a0%');
    expect(formatPercent(1.6, ctx, -2)).toBe('2\u00a0%');
    expect(formatPercent(1.6, ctx, NaN)).toBe('2\u00a0%');
  });

  it('ungültige Werte → Platzhalter', () => {
    for (const v of INVALID) expect(formatPercent(v, ctx), String(v)).toBe(NO);
  });
});

describe('formatWatt', () => {
  it('eine Nachkommastelle (Standard)', () => {
    expect(formatWatt(0, ctx)).toBe('0,0\u00a0W');
    expect(formatWatt(12.34, ctx)).toBe('12,3\u00a0W');
    expect(formatWatt(12.35, ctx)).toBe('12,4\u00a0W');
    expect(formatWatt(1500, ctx)).toBe('1.500,0\u00a0W');
    expect(formatWatt(7.6, ctx, 0)).toBe('8\u00a0W');
  });

  it('ungültige Werte → Platzhalter', () => {
    for (const v of INVALID) expect(formatWatt(v, ctx), String(v)).toBe(NO);
  });
});

describe('formatUptime', () => {
  it.each([
    [0, '0\u00a0Min.'],
    [59, '0\u00a0Min.'],
    [60, '1\u00a0Min.'],
    [3599, '59\u00a0Min.'],
    [3600, '1\u00a0Std. 0\u00a0Min.'],
    [3600 + 5 * 60 + 59, '1\u00a0Std. 5\u00a0Min.'],
    [86399, '23\u00a0Std. 59\u00a0Min.'],
    [86400, '1\u00a0Tg. 0\u00a0Std.'],
    [3 * 86400 + 4 * 3600 + 59 * 60, '3\u00a0Tg. 4\u00a0Std.'],
    [400 * 86400, '400\u00a0Tg. 0\u00a0Std.'],
    [90.9, '1\u00a0Min.'],
  ])('%d s → %s', (v, out) => {
    expect(formatUptime(v, ctx)).toBe(out);
  });

  it('ungültige Werte → Platzhalter', () => {
    for (const v of INVALID) expect(formatUptime(v, ctx), String(v)).toBe(NO);
  });
});

describe('formatNumber', () => {
  it('feste Nachkommastellen mit deutschem Komma, ungültig → Platzhalter', () => {
    expect(formatNumber(0.5, ctx, 2)).toBe('0,50');
    expect(formatNumber(3.074, ctx, 2)).toBe('3,07');
    expect(formatNumber(3400, ctx)).toBe('3.400');
    for (const v of INVALID) expect(formatNumber(v, ctx, 2), String(v)).toBe(NO);
  });
});

describe('formatLinkSpeed', () => {
  it('Mbit/s bis 999, darüber Gbit/s; 0 und ungültig → Platzhalter', () => {
    expect(formatLinkSpeed(100, ctx)).toBe('100\u00a0Mbit/s');
    expect(formatLinkSpeed(1000, ctx)).toBe('1\u00a0Gbit/s');
    expect(formatLinkSpeed(2500, ctx)).toBe('2,5\u00a0Gbit/s');
    expect(formatLinkSpeed(10000, ctx)).toBe('10\u00a0Gbit/s');
    expect(formatLinkSpeed(0, ctx)).toBe(NO);
    for (const v of INVALID) expect(formatLinkSpeed(v, ctx), String(v)).toBe(NO);
  });
});
