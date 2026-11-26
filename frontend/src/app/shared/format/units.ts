import { FormatParams } from '../../core/i18n/locale.service';

/**
 * Reine Formatierfunktionen für Messwerte (docs/FRONTEND.md §6.6: keine Bibliothek).
 * Zahl locale-abhängig (`Intl.NumberFormat` mit `LOCALE_ID`, ohne Zusatzcode im Bundle), Einheit und Wortstellung aus i18n
 * (`units.*`, z. B. `"{value} MB"`). Ungültige Werte (null, NaN, ±Infinity, negativ) → `common.noValue`.
 */
export interface UnitContext {
  /** Angular-Locale-ID für Zahlen (Dezimal-/Tausendertrennzeichen). */
  readonly localeId: string;
  t(key: string): string;
  format(key: string, params: FormatParams): string;
}

/** Faktor 1024 (wie `df -h`, `free -h`); Beschriftung kommt aus i18n. */
const STEP = 1024;

/** i18n-Schlüssel je Stufe (B, KB, MB, GB, TB, PB). Statisch, damit i18n-keys.spec sie findet. */
const BYTE_KEYS = ['units.bytes.b', 'units.bytes.kb', 'units.bytes.mb', 'units.bytes.gb', 'units.bytes.tb', 'units.bytes.pb'] as const;
const RATE_KEYS = ['units.rate.b', 'units.rate.kb', 'units.rate.mb', 'units.rate.gb', 'units.rate.tb', 'units.rate.pb'] as const;

export function isMeasurable(v: number | null | undefined): v is number {
  return typeof v === 'number' && Number.isFinite(v) && v >= 0;
}

/** Ganze Bytes ohne Nachkommastelle, ab KB eine Nachkommastelle. */
function scaled(bytes: number, keys: readonly string[], ctx: UnitContext): string {
  let value = bytes;
  let i = 0;
  while (value >= STEP && i < keys.length - 1) { value /= STEP; i++; }
  const digits = i === 0 ? 0 : 1;
  // Rundung kann die Stufe sprengen (1023,96 KB → "1024,0 KB"): dann eine Stufe höher.
  if (i < keys.length - 1 && round(value, digits) >= STEP) { value /= STEP; i++; }
  const text = fixed(value, ctx.localeId, digits);
  return ctx.format(keys[i], { value: text });
}

/** Formatierer je Locale und Stellenzahl wiederverwenden (Aufruf pro Frame und Wert). */
const formatters = new Map<string, Intl.NumberFormat>();

/** Feste Nachkommastellen, auf 0–3 begrenzt (Intl wirft bei ungültigen Angaben). */
function fixed(v: number, localeId: string, digits: number): string {
  const d = Number.isFinite(digits) ? Math.min(3, Math.max(0, Math.trunc(digits))) : 0;
  const id = `${localeId}|${d}`;
  let f = formatters.get(id);
  if (!f) {
    f = new Intl.NumberFormat(localeId, { minimumFractionDigits: d, maximumFractionDigits: d });
    formatters.set(id, f);
  }
  return f.format(v);
}

function round(v: number, digits: number): number {
  const f = 10 ** digits;
  return Math.round(v * f) / f;
}

/** Bytes → „1,5 MB“. */
export function formatBytes(v: number | null | undefined, ctx: UnitContext): string {
  return isMeasurable(v) ? scaled(v, BYTE_KEYS, ctx) : ctx.t('common.noValue');
}

/** KiB (Angaben aus /proc, z. B. `mem.usedKB`) → „7,8 GB“. */
export function formatKib(v: number | null | undefined, ctx: UnitContext): string {
  return isMeasurable(v) ? scaled(v * STEP, BYTE_KEYS, ctx) : ctx.t('common.noValue');
}

/** Bytes pro Sekunde → „1,5 MB/s“. */
export function formatBytesPerSec(v: number | null | undefined, ctx: UnitContext): string {
  return isMeasurable(v) ? scaled(v, RATE_KEYS, ctx) : ctx.t('common.noValue');
}

/** Prozent (nicht begrenzt: Docker meldet bei mehreren Kernen > 100 %) → „42 %“. */
export function formatPercent(v: number | null | undefined, ctx: UnitContext, digits = 0): string {
  if (!isMeasurable(v)) return ctx.t('common.noValue');
  return ctx.format('units.percent', { value: fixed(v, ctx.localeId, digits) });
}

/** Watt mit einer Nachkommastelle → „12,3 W“. */
export function formatWatt(v: number | null | undefined, ctx: UnitContext, digits = 1): string {
  if (!isMeasurable(v)) return ctx.t('common.noValue');
  return ctx.format('units.watt', { value: fixed(v, ctx.localeId, digits) });
}

/** Temperatur in Grad Celsius mit einer Nachkommastelle. */
export function formatCelsius(v: number | null | undefined, ctx: UnitContext): string {
  if (typeof v !== 'number' || !Number.isFinite(v)) return ctx.t('common.noValue');
  return ctx.format('units.celsius', { value: fixed(v, ctx.localeId, 1) });
}

/** Dauer in Sekunden → „3 T 4 Std.“ / „2 Std. 5 Min.“ / „7 Min.“ (abgerundet). */
export function formatUptime(v: number | null | undefined, ctx: UnitContext): string {
  if (!isMeasurable(v)) return ctx.t('common.noValue');
  const s = Math.floor(v);
  const d = Math.floor(s / 86400), h = Math.floor((s % 86400) / 3600), min = Math.floor((s % 3600) / 60);
  if (d > 0) return ctx.format('units.duration.daysHours', { d, h });
  if (h > 0) return ctx.format('units.duration.hoursMinutes', { h, min });
  return ctx.format('units.duration.minutes', { min });
}

/** Reine Zahl mit festen Nachkommastellen (z. B. Load Average „0,52“, Frequenz „3.400“). */
export function formatNumber(v: number | null | undefined, ctx: UnitContext, digits = 0): string {
  return isMeasurable(v) ? fixed(v, ctx.localeId, digits) : ctx.t('common.noValue');
}

/** Verbindungsgeschwindigkeit in Mbit/s (`speedMbps`) → „100 Mbit/s“ / „2,5 Gbit/s“ (Faktor 1000 wie bei Netzwerkkarten). */
export function formatLinkSpeed(v: number | null | undefined, ctx: UnitContext): string {
  if (!isMeasurable(v) || v === 0) return ctx.t('common.noValue');
  if (v >= 1000) {
    const g = v / 1000;
    return ctx.format('units.link.gbit', { value: fixed(g, ctx.localeId, Number.isInteger(g) ? 0 : 1) });
  }
  return ctx.format('units.link.mbit', { value: fixed(v, ctx.localeId, 0) });
}
