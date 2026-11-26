import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import de from '../../../i18n/de.json';
import { LOCALE_LOADER } from '../../core/i18n/locale-messages';
import { LocaleService } from '../../core/i18n/locale.service';
import { Setup } from './setup';

describe('Setup', () => {
  let fixture: ComponentFixture<Setup>;
  let ctrl: HttpTestingController;
  let el: HTMLElement;
  let navigate: ReturnType<typeof vi.spyOn>;

  const input = (id: string) => el.querySelector<HTMLInputElement>(`#${id}`)!;
  const type = (id: string, value: string) => {
    input(id).value = value;
    input(id).dispatchEvent(new Event('input'));
  };
  const submitForm = () => el.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
  const fill = (password2: string) => {
    type('setup-c', 'ABCD-EFGH');
    type('setup-u', 'alex');
    type('setup-p', 'ein-langes-passwort');
    type('setup-p2', password2);
  };

  beforeEach(async () => {
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([]),
        { provide: LOCALE_LOADER, useValue: async () => de },
      ],
    });
    await TestBed.inject(LocaleService).init();
    ctrl = TestBed.inject(HttpTestingController);
    navigate = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);

    fixture = TestBed.createComponent(Setup);
    el = fixture.nativeElement;
    fixture.detectChanges();
    ctrl.expectOne('/api/setup/status').flush({ needed: true });
    await fixture.whenStable();
  });

  afterEach(() => ctrl.verify());

  it('Passwort-Wiederholung abweichend: Fehler am Feld, kein Request', async () => {
    fill('etwas-anderes');
    submitForm();
    await fixture.whenStable();
    ctrl.expectNone('/api/setup');

    const p2 = input('setup-p2');
    expect(p2.getAttribute('aria-invalid')).toBe('true');
    expect(p2.getAttribute('aria-describedby')).toBe('setup-p2-err');
    expect(el.querySelector('#setup-p2-err')?.textContent).toContain(de['setup.passwordsMismatch']);
    expect(input('setup-p').getAttribute('aria-invalid')).toBe('false');
  });

  it('Fehler verschwindet, sobald die Passwörter übereinstimmen', async () => {
    fill('etwas-anderes');
    submitForm();
    await fixture.whenStable();
    ctrl.expectNone('/api/setup');
    type('setup-p2', 'ein-langes-passwort');
    fixture.detectChanges();
    expect(el.querySelector('#setup-p2-err')).toBeNull();
    expect(input('setup-p2').getAttribute('aria-invalid')).toBe('false');
  });

  it('sendet nur die API-Felder, leert die Passwörter und leitet zum Login', async () => {
    fill('ein-langes-passwort');
    submitForm();
    const req = ctrl.expectOne('/api/setup');
    expect(req.request.method).toBe('POST');
    expect(req.request.body).toEqual({ code: 'ABCD-EFGH', username: 'alex', password: 'ein-langes-passwort', sudo: true });
    req.flush({ ok: true });
    await fixture.whenStable();
    expect(navigate).toHaveBeenCalledWith(['/login'], { queryParams: { setup: 'ok' } });
    fixture.detectChanges();
    expect(input('setup-p').value).toBe('');
    expect(input('setup-p2').value).toBe('');
  });

  it('zeigt invalid_input-Meldung als Text', async () => {
    fill('ein-langes-passwort');
    submitForm();
    ctrl.expectOne('/api/setup').flush(
      { error: 'invalid_input', message: 'Benutzername ist bereits vergeben' },
      { status: 422, statusText: 'Unprocessable Entity' },
    );
    await fixture.whenStable();
    expect(el.querySelector('[role=alert]')?.textContent).toContain('Benutzername ist bereits vergeben');
  });

  it('429 mit Retry-After deaktiviert den Button', async () => {
    fill('ein-langes-passwort');
    submitForm();
    ctrl.expectOne('/api/setup').flush(
      { error: 'rate_limited' },
      { status: 429, statusText: 'Too Many Requests', headers: { 'Retry-After': '900' } },
    );
    await fixture.whenStable();
    expect(el.querySelector<HTMLButtonElement>('button[type=submit]')!.disabled).toBe(true);
    expect(el.textContent).toContain(de['common.retryIn'].replace('{seconds}', '900'));
    fixture.destroy();
  });
});
