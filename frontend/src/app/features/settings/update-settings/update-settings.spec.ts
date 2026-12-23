import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import de from '../../../../i18n/de.json';
import { parseSettings, Settings } from '../../../core/api/settings';
import { AuthService } from '../../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../../core/i18n/locale-messages';
import { LocaleService } from '../../../core/i18n/locale.service';
import { UpdateSettings } from './update-settings';

const URL = '/api/settings';
const UPDATES = '/api/docker/updates';
const settings = (patch: Partial<Settings> = {}): Settings => ({
  updateIntervalHours: 24, source: 'default', enabled: true, reason: '',
  registries: [{ name: 'docker.io', source: 'policy' }, { name: 'gitea.example.org', source: 'credential' }],
  lastRunAt: '2026-12-22T03:00:00Z', nextRunAt: '2026-12-23T03:00:00Z', ...patch,
});
const updates = (running = false) => ({ enabled: true, reason: '', running, containers: [] });

describe('Einstellungen: Update-Prüfung', () => {
  let fixture: ComponentFixture<UpdateSettings>;
  let http: HttpTestingController;
  let el: HTMLElement;
  const elevated = signal(true);

  async function settle() {
    for (let i = 0; i < 4; i++) {
      TestBed.tick();
      await new Promise((r) => setTimeout(r, 0));
    }
    fixture.detectChanges();
  }
  const reply = async (method: string, url: string, body: object, status = 200, headers: Record<string, string> = {}) => {
    const r = await vi.waitFor(() => http.expectOne({ method, url }));
    r.flush(body, { status, statusText: 'x', headers });
    await settle();
    return r;
  };
  const q = <T extends Element = HTMLElement>(selector: string) => el.querySelector(selector) as unknown as T;
  const click = async (selector: string) => {
    q<HTMLButtonElement>(selector).click();
    await settle();
  };
  const choose = async (value: string) => {
    const select = q<HTMLSelectElement>('select');
    select.value = value;
    select.dispatchEvent(new Event('input'));
    select.dispatchEvent(new Event('change'));
    await settle();
  };

  async function open(value = settings()) {
    fixture = TestBed.createComponent(UpdateSettings);
    el = fixture.nativeElement;
    await settle();
    await reply('GET', URL, value);
    await reply('GET', UPDATES, updates());
  }

  beforeEach(async () => {
    elevated.set(true);
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(), provideHttpClientTesting(),
        { provide: LOCALE_LOADER, useValue: async () => de },
        { provide: AuthService, useValue: { elevated } },
      ],
    });
    await TestBed.inject(LocaleService).init();
    http = TestBed.inject(HttpTestingController);
  });
  afterEach(() => fixture?.destroy());

  it('prüft die Antwortform', () => {
    expect(parseSettings(settings())).toBeTruthy();
    expect(() => parseSettings({ ...settings(), source: 'x' })).toThrow();
    expect(() => parseSettings({ ...settings(), registries: [{ name: 'a' }] })).toThrow();
  });

  it('zeigt Intervall, Quelle, Zeiten und Registries', async () => {
    await open();
    expect(q<HTMLSelectElement>('select').value).toBe('24');
    expect([...el.querySelectorAll('option')].map((o) => o.value)).toEqual(['6', '12', '24', '48', '168']);
    expect(el.textContent).toContain(de['settings.updates.source.default']);
    expect(q('[data-last-run]').textContent).toContain('22.12.2026');
    expect(q('[data-next-run]').textContent).toContain('23.12.2026');
    expect(q('[data-registries]').textContent).toContain('gitea.example.org');
    expect(q('[data-registries]').textContent).toContain(de['settings.updates.registries.source.credential']);
  });

  it('ein Wert der Richtlinie außerhalb der Auswahl wird angezeigt und gewählt', async () => {
    await open(settings({ updateIntervalHours: 36, source: 'policy' }));
    expect(q<HTMLSelectElement>('select').value).toBe('36');
    expect([...el.querySelectorAll('option')].map((o) => o.value)).toEqual(['6', '12', '24', '36', '48', '168']);
  });

  it('speichert die Auswahl als Zahl und zeigt die Antwort', async () => {
    await open();
    await click('[data-action="save"]');
    http.expectNone(`${URL}/updates`);
    await choose('6');
    await click('[data-action="save"]');
    const next = settings({ updateIntervalHours: 6, source: 'ui' });
    const put = await reply('PUT', `${URL}/updates`, next);
    expect(put.request.body).toEqual({ intervalHours: 6 });
    await reply('GET', URL, next);
    expect(q<HTMLSelectElement>('select').value).toBe('6');
    expect(q('[data-saved]')).not.toBeNull();
    expect(el.textContent).toContain(de['settings.updates.source.ui']);
  });

  it('warnt bei 6 Stunden vor dem Kontingent', async () => {
    await open();
    expect(el.querySelector('[data-quota]')).toBeNull();
    await choose('6');
    expect(q('[data-quota]').textContent).toContain(de['settings.updates.quotaHint']);
  });

  it('nennt den Fehler beim Speichern', async () => {
    await open();
    await choose('48');
    await click('[data-action="save"]');
    await reply('PUT', `${URL}/updates`, { error: 'update_check_disabled' }, 422);
    expect(q('[data-error]').textContent).toContain(de['errors.update_check_disabled']);
  });

  it('ohne Verwaltungszugriff nur Anzeige', async () => {
    elevated.set(false);
    await open();
    expect(q('select')).toBeNull();
    expect(q('[data-action="save"]')).toBeNull();
    expect(q('[data-action="check"]')).toBeNull();
    expect(q('[data-interval]').textContent).toContain('24');
    expect(el.textContent).toContain(de['settings.updates.readOnly']);
  });

  it('„Jetzt prüfen“ startet den Lauf und lädt danach die Zeiten neu', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    await open();
    await click('[data-action="check"]');
    await reply('POST', `${UPDATES}/check`, { running: true }, 202);
    expect(q('[data-running]')).not.toBeNull();
    await vi.advanceTimersByTimeAsync(2000);
    await reply('GET', UPDATES, updates());
    await reply('GET', URL, settings({ lastRunAt: '2026-12-24T03:00:00Z' }));
    expect(q('[data-running]')).toBeNull();
    expect(q('[data-last-run]').textContent).toContain('24.12.2026');
    vi.useRealTimers();
  });

  it('nennt bei 429 die Wartezeit', async () => {
    await open();
    await click('[data-action="check"]');
    await reply('POST', `${UPDATES}/check`, { error: 'rate_limited' }, 429, { 'Retry-After': '600' });
    expect(q('[data-error]').textContent).toContain(de['updates.tooSoon'].replace('{minutes}', '10'));
  });

  it('ausgeschaltet: Grund als Text, kein „Jetzt prüfen“', async () => {
    await open(settings({ enabled: false, reason: 'registries_not_set', registries: [], nextRunAt: undefined }));
    expect(q('[data-off]').textContent).toContain(de['updates.off.registries_not_set']);
    expect(q('[data-action="check"]')).toBeNull();
    expect(q('[data-registries]').textContent).toContain(de['settings.updates.registries.none']);
  });
});
