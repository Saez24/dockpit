import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import de from '../../../i18n/de.json';
import { RegistryEntry } from '../../core/api/registry';
import { AuthService } from '../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../core/i18n/locale-messages';
import { LocaleService } from '../../core/i18n/locale.service';
import { Settings } from './settings';

const URL = '/api/registries';
const entry = (patch: Partial<RegistryEntry> = {}): RegistryEntry => ({
  registry: 'ghcr.io', username: 'alex', updatedAt: '2026-12-22T10:00:00Z', updatedBy: 'admin', lastError: '',
  usedBy: { count: 1, names: ['web-app-1'], complete: true }, ...patch,
});

describe('Settings (Registry-Anmeldung)', () => {
  let fixture: ComponentFixture<Settings>;
  let http: HttpTestingController;
  let el: HTMLElement;
  const elevated = signal(true);
  const canElevate = signal(true);
  const requestElevation = vi.fn(async () => true);

  async function settle() {
    for (let i = 0; i < 4; i++) {
      TestBed.tick();
      await new Promise((r) => setTimeout(r, 0));
    }
    fixture.detectChanges();
  }
  const request = (method: string, url = URL) => vi.waitFor(() => http.expectOne({ method, url }));
  const reply = async (method: string, url: string, body: object, status = 200, headers: Record<string, string> = {}) => {
    const r = await request(method, url);
    r.flush(body, { status, statusText: 'x', headers });
    await settle();
    return r;
  };
  const q = <T extends Element = HTMLElement>(selector: string) =>
    (el.querySelector(selector) ?? document.querySelector(selector)) as unknown as T;
  const click = async (selector: string) => {
    q<HTMLButtonElement>(selector).click();
    await settle();
  };
  const type = async (selector: string, value: string) => {
    const input = q<HTMLInputElement>(selector);
    input.value = value;
    input.dispatchEvent(new Event('input'));
    await settle();
  };
  const fill = async (prefix: string, values: { registry?: string; username?: string; token?: string }) => {
    for (const [key, value] of Object.entries(values)) await type(`#${prefix}-${key}`, value);
  };
  const submitNew = () => click('app-registry-form.add [data-action="save"]');

  async function open(list: RegistryEntry[] = [entry()]) {
    fixture = TestBed.createComponent(Settings);
    el = fixture.nativeElement;
    await settle();
    await reply('GET', URL, list);
  }

  beforeEach(async () => {
    elevated.set(true);
    canElevate.set(true);
    requestElevation.mockClear();
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(), provideHttpClientTesting(),
        { provide: LOCALE_LOADER, useValue: async () => de },
        { provide: AuthService, useValue: { user: signal('admin'), canElevate, elevated, requestElevation } },
      ],
    });
    await TestBed.inject(LocaleService).init();
    http = TestBed.inject(HttpTestingController);
  });
  afterEach(() => {
    fixture.destroy();
    document.querySelectorAll('.cdk-overlay-container').forEach((e) => e.remove());
  });

  it('ohne Verwaltungszugriff gesperrt: keine Anfrage, keine Liste, kein Formular', async () => {
    elevated.set(false);
    fixture = TestBed.createComponent(Settings);
    el = fixture.nativeElement;
    await settle();
    expect(q('[data-state="elevation"]')).not.toBeNull();
    expect(q('form')).toBeNull();
    http.expectNone(URL);
    await click('[data-action="elevate"]');
    expect(requestElevation).toHaveBeenCalled();
    canElevate.set(false);
    await settle();
    expect(q('[data-action="elevate"]')).toBeNull();
  });

  it('läuft die Erhöhung ab, verschwinden Liste und Formulare', async () => {
    await open();
    expect(el.textContent).toContain('web-app-1');
    elevated.set(false);
    await settle();
    expect(q('form')).toBeNull();
    expect(el.textContent).not.toContain('web-app-1');
  });

  it('Anlegen: Token nach dem Absenden geleert, Ergebnis mit Hinweisen, Liste neu', async () => {
    await open([]);
    expect(q('[data-empty]')).not.toBeNull();
    expect(q<HTMLInputElement>('#registry-new-token').type).toBe('password');
    await fill('registry-new', { registry: 'ghcr.io', username: 'alex', token: 'secret-token-1' });
    await submitNew();
    expect(q<HTMLInputElement>('#registry-new-token').value).toBe('');
    const put = await reply('PUT', `${URL}/ghcr.io`,
      { registry: 'ghcr.io', result: 'created', unverified: true, registryAllowed: true });
    expect(put.request.body).toEqual({ username: 'alex', token: 'secret-token-1' });
    await reply('GET', URL, [entry()]);
    expect(q('[data-notice]').textContent).toContain('ghcr.io');
    expect(q('[data-unverified]')).not.toBeNull();
    expect(q('[data-allowed]')).not.toBeNull();
    expect(q<HTMLInputElement>('#registry-new-username').value).toBe('');
    expect(el.innerHTML).not.toContain('secret-token-1');
  });

  it('Ersetzen: Benutzer vorbelegt, Token nie', async () => {
    await open();
    await click('[data-action="replace"]');
    expect(q<HTMLInputElement>('#registry-replace-username').value).toBe('alex');
    expect(q<HTMLInputElement>('#registry-replace-token').value).toBe('');
    expect(q('#registry-replace-registry')).toBeNull();
    await fill('registry-replace', { token: 'secret-token-2' });
    await click('[data-registry] app-registry-form [data-action="save"]');
    await reply('PUT', `${URL}/ghcr.io`, { registry: 'ghcr.io', result: 'replaced', unverified: false, registryAllowed: false });
    await reply('GET', URL, [entry()]);
    expect(q('#registry-replace-token')).toBeNull();
    expect(q('[data-notice]').textContent).toContain('ersetzt');
  });

  it('Eingabefehler: keine Anfrage, Token trotzdem geleert', async () => {
    await open();
    await fill('registry-new', { registry: 'ghcr.io', username: 'ghp_abc', token: 'kurz' });
    await submitNew();
    expect(q<HTMLInputElement>('#registry-new-token').value).toBe('');
    expect(el.textContent).toContain(de['settings.registries.error.registry.exists']);
    expect(el.textContent).toContain(de['settings.registries.error.username.token']);
    expect(el.textContent).toContain(de['settings.registries.error.token.format']);
    http.expectNone({ method: 'PUT' });
  });

  it('Serverfehler: Text am Formular, Token leer; 429 sperrt Speichern', async () => {
    await open([]);
    await fill('registry-new', { registry: 'ghcr.io', username: 'alex', token: 'secret-token-1' });
    await submitNew();
    await reply('PUT', `${URL}/ghcr.io`, { error: 'registry_auth_failed' }, 422);
    expect(q('[data-form-error]').textContent).toContain(de['errors.registry_auth_failed']);
    expect(q<HTMLInputElement>('#registry-new-token').value).toBe('');
    await fill('registry-new', { token: 'secret-token-1' });
    await submitNew();
    await reply('PUT', `${URL}/ghcr.io`, { error: 'rate_limited' }, 429, { 'Retry-After': '60' });
    expect(q<HTMLButtonElement>('app-registry-form [data-action="save"]').getAttribute('aria-disabled')).toBe('true');
  });

  it('Entfernen erst nach Eingabe des Namens', async () => {
    await open([entry({ usedBy: { count: 3, names: ['web-app-1'], complete: false } })]);
    await click('[data-action="remove"]');
    const confirm = () => q<HTMLButtonElement>('app-confirm-name-dialog [data-action="confirm"]');
    await vi.waitFor(() => expect(confirm()).not.toBeNull());
    const text = q('app-confirm-name-dialog').textContent!;
    expect(text).toContain('web-app-1');
    expect(text).toContain('+ 2 weitere');
    expect(text).toContain(de['settings.registries.usedBy.incomplete']);
    expect(confirm().disabled).toBe(true);
    await type('#confirm-name', 'ghcr.io');
    await click('app-confirm-name-dialog [data-action="confirm"]');
    const del = await reply('DELETE', `${URL}/ghcr.io`, {});
    expect(del.request.body).toEqual({ confirmName: 'ghcr.io' });
    await reply('GET', URL, []);
    expect(q('[data-notice]').textContent).toContain('entfernt');
  });

  it('lastError und unvollständige Liste stehen als Text da', async () => {
    await open([
      entry({ lastError: 'registry_auth_failed', usedBy: { count: 0, names: [], complete: false } }),
      entry({ registry: 'docker.io', lastError: 'registry_auth_mirror' }),
    ]);
    expect(el.textContent).toContain(de['errors.registry_auth_failed']);
    expect(el.textContent).toContain(de['errors.registry_auth_mirror']);
    expect(el.textContent).toContain(de['settings.registries.usedBy.incomplete']);
    expect(el.textContent).not.toContain('0 Container');
  });

  it('credentials_unavailable: Fehlertext, kein Formular', async () => {
    fixture = TestBed.createComponent(Settings);
    el = fixture.nativeElement;
    await settle();
    await reply('GET', URL, { error: 'credentials_unavailable' }, 503);
    expect(q('[data-state="unavailable"]').textContent).toContain(de['errors.credentials_unavailable']);
    expect(q('form')).toBeNull();
  });

  it('anderer Ladefehler: erneut versuchen', async () => {
    fixture = TestBed.createComponent(Settings);
    el = fixture.nativeElement;
    await settle();
    await reply('GET', URL, { error: 'helper_unavailable' }, 502);
    await click('[data-action="retry"]');
    await reply('GET', URL, []);
    expect(q('[data-empty]')).not.toBeNull();
  });
});
