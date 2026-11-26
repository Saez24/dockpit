import { DOCUMENT } from '@angular/common';
import { HttpErrorResponse, HttpHeaders } from '@angular/common/http';
import { provideZonelessChangeDetection } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { LOCALE_LOADER, LocaleLoader, LocaleMessages, isSupportedLang } from './locale-messages';
import { LocaleService } from './locale.service';

/** Testwörterbuch – unabhängig vom echten de.json. */
const MESSAGES: LocaleMessages = {
  'dashboard.title': 'Übersicht',
  'dashboard.greeting': 'Hallo {name}, {count} Container laufen',
  'dashboard.repeat': '{n} + {n}',
  'errors.unknown': 'Unbekannter Fehler',
  'errors.network': 'Keine Verbindung',
  'errors.invalid_input': 'Ungültige Eingabe',
  'errors.rate_limited': 'Zu viele Versuche',
  'errors.rate_limited_wait': 'Bitte {seconds} s warten',
  'errors.elevation_required': 'Verwaltungszugriff nötig',
};

const STORAGE_KEY = 'dockpit-lang';

async function setup(messages: LocaleMessages = MESSAGES): Promise<{ locale: LocaleService; loader: ReturnType<typeof vi.fn> }> {
  const loader = vi.fn<LocaleLoader>(async () => messages);
  TestBed.configureTestingModule({
    providers: [provideZonelessChangeDetection(), { provide: LOCALE_LOADER, useValue: loader }],
  });
  const locale = TestBed.inject(LocaleService);
  await locale.init();
  return { locale, loader };
}

function httpError(status: number, body: unknown, headers?: Record<string, string>): HttpErrorResponse {
  return new HttpErrorResponse({ status, error: body, headers: new HttpHeaders(headers ?? {}) });
}

describe('LocaleService', () => {
  let locale: LocaleService;
  let loader: ReturnType<typeof vi.fn>;
  let warn: ReturnType<typeof vi.spyOn>;

  beforeEach(async () => {
    localStorage.removeItem(STORAGE_KEY);
    warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined);
    ({ locale, loader } = await setup());
  });

  afterEach(() => {
    warn.mockRestore();
    localStorage.removeItem(STORAGE_KEY);
  });

  describe('init() / setLang()', () => {
    it('lädt die Standardsprache, setzt <html lang> und merkt den Code', () => {
      expect(loader).toHaveBeenCalledWith('de');
      expect(locale.currentLang()).toBe('de');
      expect(TestBed.inject(DOCUMENT).documentElement.lang).toBe('de');
      expect(localStorage.getItem(STORAGE_KEY)).toBe('de');
    });

    it('ignoriert unbekannte oder manipulierte gespeicherte Sprachcodes', async () => {
      TestBed.resetTestingModule();
      localStorage.setItem(STORAGE_KEY, '../../evil');
      const fresh = await setup();
      expect(fresh.loader).toHaveBeenCalledWith('de');
      expect(localStorage.getItem(STORAGE_KEY)).toBe('de');
    });

    it('setLang() mit unbekanntem Code fällt auf Deutsch zurück', async () => {
      await locale.setLang('xx');
      expect(loader).toHaveBeenLastCalledWith('de');
      expect(locale.currentLang()).toBe('de');
    });

    it('übersteht einen gesperrten localStorage', async () => {
      const spy = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
        throw new Error('blocked');
      });
      await expect(locale.setLang('de')).resolves.toBeUndefined();
      spy.mockRestore();
    });

    it('kennt nur die Whitelist-Sprachen', () => {
      expect(isSupportedLang('de')).toBe(true);
      expect(isSupportedLang('en')).toBe(false);
      expect(isSupportedLang('constructor')).toBe(false);
      expect(isSupportedLang(42)).toBe(false);
    });
  });

  describe('t() / format()', () => {
    it('liefert den Text zum Schlüssel', () => {
      expect(locale.t('dashboard.title')).toBe('Übersicht');
    });

    it('ersetzt {name}-Platzhalter mit Strings und Zahlen', () => {
      expect(locale.format('dashboard.greeting', { name: 'Ada', count: 3 })).toBe('Hallo Ada, 3 Container laufen');
    });

    it('ersetzt mehrfach vorkommende Platzhalter', () => {
      expect(locale.format('dashboard.repeat', { n: 0 })).toBe('0 + 0');
    });

    it('lässt Platzhalter ohne Parameter stehen', () => {
      expect(locale.format('dashboard.greeting', { name: 'Ada' })).toBe('Hallo Ada, {count} Container laufen');
      expect(locale.format('dashboard.greeting')).toBe('Hallo {name}, {count} Container laufen');
      expect(locale.t('dashboard.greeting')).toBe('Hallo {name}, {count} Container laufen');
    });

    it('ignoriert geerbte Eigenschaften als Parameter', () => {
      const inherited = Object.create({ name: 'Geerbt' }) as Record<string, string>;
      expect(locale.format('dashboard.greeting', inherited)).toBe('Hallo {name}, {count} Container laufen');
    });

    it('gibt bei fehlendem Schlüssel den Schlüssel zurück und warnt einmal (Dev-Modus)', () => {
      expect(locale.t('does.not.exist')).toBe('does.not.exist');
      expect(locale.format('does.not.exist', { a: 1 })).toBe('does.not.exist');
      expect(warn).toHaveBeenCalledTimes(1);
      expect(String(warn.mock.calls[0][0])).toContain('does.not.exist');
    });

    it('behandelt Object.prototype-Namen als fehlende Schlüssel', () => {
      expect(locale.t('toString')).toBe('toString');
      expect(locale.has('constructor')).toBe(false);
    });

    it('warnt nicht, solange noch kein Wörterbuch geladen ist', () => {
      TestBed.resetTestingModule();
      TestBed.configureTestingModule({
        providers: [provideZonelessChangeDetection(), { provide: LOCALE_LOADER, useValue: async () => MESSAGES }],
      });
      const unloaded = TestBed.inject(LocaleService);
      warn.mockClear();
      expect(unloaded.t('dashboard.title')).toBe('dashboard.title');
      expect(warn).not.toHaveBeenCalled();
    });
  });

  describe('errorText()', () => {
    it('Status 0 → errors.network', () => {
      expect(locale.errorText(httpError(0, null))).toBe('Keine Verbindung');
    });

    it('kein HttpErrorResponse → errors.unknown', () => {
      expect(locale.errorText(new Error('boom'))).toBe('Unbekannter Fehler');
      expect(locale.errorText('text')).toBe('Unbekannter Fehler');
      expect(locale.errorText(undefined)).toBe('Unbekannter Fehler');
    });

    it('Körper ohne ApiError-Form → errors.unknown', () => {
      expect(locale.errorText(httpError(500, '<html>Server error</html>'))).toBe('Unbekannter Fehler');
      expect(locale.errorText(httpError(500, { error: 42 }))).toBe('Unbekannter Fehler');
      expect(locale.errorText(httpError(500, null))).toBe('Unbekannter Fehler');
    });

    it('bekannter Code → errors.<code>, Server-Text wird ignoriert', () => {
      const err = httpError(403, { error: 'elevation_required', message: '<b>Serverdetail</b>' });
      expect(locale.errorText(err)).toBe('Verwaltungszugriff nötig');
    });

    it('unbekannter Code → errors.unknown, ohne Warnung', () => {
      expect(locale.errorText(httpError(418, { error: 'teapot' }))).toBe('Unbekannter Fehler');
      expect(warn).not.toHaveBeenCalled();
    });

    it('Code mit ungültigen Zeichen wird nicht als Schlüssel benutzt', () => {
      expect(locale.errorText(httpError(400, { error: 'rate_limited_wait.x' }))).toBe('Unbekannter Fehler');
      expect(locale.errorText(httpError(400, { error: '__proto__' }))).toBe('Unbekannter Fehler');
    });

    it('invalid_input → message als Text', () => {
      const err = httpError(400, { error: 'invalid_input', message: 'Name ist zu lang' });
      expect(locale.errorText(err)).toBe('Name ist zu lang');
    });

    it('invalid_input ohne message → errors.invalid_input', () => {
      expect(locale.errorText(httpError(400, { error: 'invalid_input' }))).toBe('Ungültige Eingabe');
      expect(locale.errorText(httpError(400, { error: 'invalid_input', message: '' }))).toBe('Ungültige Eingabe');
    });

    it('rate_limited mit Retry-After → errors.rate_limited_wait mit {seconds}', () => {
      const err = httpError(429, { error: 'rate_limited' }, { 'Retry-After': '30' });
      expect(locale.errorText(err)).toBe('Bitte 30 s warten');
    });

    it('rate_limited ohne oder mit ungültigem Retry-After → errors.rate_limited', () => {
      expect(locale.errorText(httpError(429, { error: 'rate_limited' }))).toBe('Zu viele Versuche');
      const dated = httpError(429, { error: 'rate_limited' }, { 'Retry-After': 'Wed, 21 Oct 2026 07:28:00 GMT' });
      expect(locale.errorText(dated)).toBe('Zu viele Versuche');
      const negative = httpError(429, { error: 'rate_limited' }, { 'Retry-After': '-5' });
      expect(locale.errorText(negative)).toBe('Zu viele Versuche');
    });

    it('fehlt errors.unknown im Wörterbuch, kommt der Schlüssel zurück', async () => {
      TestBed.resetTestingModule();
      const bare = await setup({});
      expect(bare.locale.errorText(new Error('x'))).toBe('errors.unknown');
    });
  });
});
