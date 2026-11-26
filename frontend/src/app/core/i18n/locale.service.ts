import { DOCUMENT, isPlatformBrowser } from '@angular/common';
import { HttpErrorResponse } from '@angular/common/http';
import { Injectable, PLATFORM_ID, inject, isDevMode, signal } from '@angular/core';
import { isApiError } from '../api/api-error';
import { DEFAULT_LANG, LOCALE_LOADER, Lang, LocaleMessages, isSupportedLang } from './locale-messages';

export type FormatParams = Readonly<Record<string, string | number>>;

const STORAGE_KEY = 'dockpit-lang';
/** Nur Kleinbuchstaben und Unterstrich: verhindert beliebige Schlüssel aus Serverdaten. */
const ERROR_CODE = /^[a-z][a-z_]{0,63}$/;
/** Retry-After nur als Sekundenzahl (das sendet dockpitd). */
const RETRY_AFTER_SECONDS = /^\d{1,6}$/;
const PLACEHOLDER = /\{(\w+)\}/g;

/**
 * Laufzeit-Übersetzung nach `devteam:angular-standards` §6 (DataForge-Muster, kein @angular/localize).
 * Start: `provideAppInitializer(() => inject(LocaleService).init())`.
 */
@Injectable({ providedIn: 'root' })
export class LocaleService {
  private readonly loader = inject(LOCALE_LOADER);
  private readonly document = inject(DOCUMENT);
  private readonly isBrowser = isPlatformBrowser(inject(PLATFORM_ID));
  private readonly translations = signal<LocaleMessages>({});
  private readonly warned = new Set<string>();
  private loaded = false;

  readonly currentLang = signal<Lang>(DEFAULT_LANG);

  /** Text zum Schlüssel; fehlt er, kommt der Schlüssel selbst zurück (Warnung nur im Dev-Modus). */
  t(key: string): string {
    const dict = this.translations();
    if (Object.hasOwn(dict, key)) return dict[key];
    this.warnMissing(key);
    return key;
  }

  /** Text mit `{platzhalter}`-Ersetzung; Platzhalter ohne Parameter bleiben stehen. */
  format(key: string, params: FormatParams = {}): string {
    return this.t(key).replace(PLACEHOLDER, (match, name: string) =>
      Object.hasOwn(params, name) ? String(params[name]) : match,
    );
  }

  /** Ob ein Schlüssel im geladenen Wörterbuch steht. */
  has(key: string): boolean {
    return Object.hasOwn(this.translations(), key);
  }

  /** Lädt die Sprache, merkt sie (nur den Code) und setzt `<html lang>`. Unbekannte Codes → Standard. */
  async setLang(lang: string): Promise<void> {
    const next = isSupportedLang(lang) ? lang : DEFAULT_LANG;
    this.translations.set(await this.loader(next));
    this.loaded = true;
    this.currentLang.set(next);
    this.document.documentElement.lang = next;
    if (this.isBrowser) {
      try { localStorage.setItem(STORAGE_KEY, next); } catch { /* Speicher gesperrt */ }
    }
  }

  /** Einmal beim Start: gespeicherte Sprache laden (sonst Standard). */
  init(): Promise<void> {
    return this.setLang(this.storedLang());
  }

  /**
   * Anzeigetext für einen API-Fehler. Verzweigt nur über den `error`-Code;
   * Server-Text (`message`) wird ausschließlich bei `invalid_input` gezeigt.
   */
  errorText(err: unknown): string {
    if (!(err instanceof HttpErrorResponse)) return this.t('errors.unknown');
    if (err.status === 0) return this.t('errors.network');

    const body: unknown = err.error;
    if (!isApiError(body) || !ERROR_CODE.test(body.error)) return this.t('errors.unknown');

    const code = body.error;
    if (code === 'invalid_input' && body.message) return body.message;

    if (code === 'rate_limited') {
      const retry = err.headers.get('Retry-After')?.trim();
      if (retry && RETRY_AFTER_SECONDS.test(retry)) {
        return this.format('errors.rate_limited_wait', { seconds: Number(retry) });
      }
    }

    const key = `errors.${code}`;
    return this.has(key) ? this.t(key) : this.t('errors.unknown');
  }

  private storedLang(): string {
    if (!this.isBrowser) return DEFAULT_LANG;
    try {
      return localStorage.getItem(STORAGE_KEY) ?? DEFAULT_LANG;
    } catch {
      return DEFAULT_LANG;
    }
  }

  private warnMissing(key: string): void {
    if (!this.loaded || !isDevMode() || this.warned.has(key)) return;
    this.warned.add(key);
    console.warn(`[i18n] Fehlender Schlüssel: ${key}`);
  }
}
