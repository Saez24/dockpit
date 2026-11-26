import { InjectionToken } from '@angular/core';

/** Flaches Wörterbuch `semantischer.schlüssel → Text` (eine Datei je Sprache: src/i18n/<lang>.json). */
export type LocaleMessages = Readonly<Record<string, string>>;

/**
 * Unterstützte Sprachen. Weitere Sprache = Datei `src/i18n/<lang>.json` + eine Zeile hier.
 * Die Zuordnung ist zugleich die Whitelist: Nur diese Codes werden geladen oder gespeichert.
 */
const DICTIONARIES = {
  de: () => import('../../../i18n/de.json'),
} satisfies Record<string, () => Promise<{ default: LocaleMessages }>>;

export type Lang = keyof typeof DICTIONARIES;
export const DEFAULT_LANG: Lang = 'de';

export function isSupportedLang(value: unknown): value is Lang {
  return typeof value === 'string' && Object.hasOwn(DICTIONARIES, value);
}

/** Lädt das Wörterbuch einer Sprache (eigener, gebündelter Chunk – CSP-konform, kein CDN). */
export type LocaleLoader = (lang: Lang) => Promise<LocaleMessages>;

export const LOCALE_LOADER = new InjectionToken<LocaleLoader>('LOCALE_LOADER', {
  providedIn: 'root',
  factory: () => async (lang) => (await DICTIONARIES[lang]()).default,
});
