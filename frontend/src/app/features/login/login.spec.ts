import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import de from '../../../i18n/de.json';
import { LOCALE_LOADER } from '../../core/i18n/locale-messages';
import { LocaleService } from '../../core/i18n/locale.service';
import { Login } from './login';

describe('Login', () => {
  let fixture: ComponentFixture<Login>;
  let ctrl: HttpTestingController;
  let el: HTMLElement;

  const input = (id: string) => el.querySelector<HTMLInputElement>(`#${id}`)!;
  const button = () => el.querySelector<HTMLButtonElement>('button[type=submit]')!;
  const type = (id: string, value: string) => {
    input(id).value = value;
    input(id).dispatchEvent(new Event('input'));
  };
  const submitForm = () => el.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));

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
    vi.spyOn(TestBed.inject(Router), 'navigateByUrl').mockResolvedValue(true);
    vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);

    fixture = TestBed.createComponent(Login);
    el = fixture.nativeElement;
    fixture.detectChanges();
    ctrl.expectOne('/api/setup/status').flush({ needed: false });
    await fixture.whenStable();
  });

  afterEach(() => ctrl.verify());

  it('leitet zur Ersteinrichtung, wenn noch kein Administrator existiert', async () => {
    const f2 = TestBed.createComponent(Login);
    f2.detectChanges();
    ctrl.expectOne('/api/setup/status').flush({ needed: true });
    await new Promise((r) => setTimeout(r)); // Promise-Kette in ngOnInit abschließen
    expect(TestBed.inject(Router).navigate).toHaveBeenCalledWith(['/setup']);
  });

  it('sendet ohne Eingaben nichts und markiert die Felder', async () => {
    submitForm();
    await fixture.whenStable();
    ctrl.expectNone('/api/auth/login');
    expect(input('login-u').getAttribute('aria-invalid')).toBe('true');
    expect(input('login-u').getAttribute('aria-describedby')).toBe('login-u-err');
    expect(el.querySelector('#login-u-err')?.textContent).toContain(de['form.required']);
  });

  it('meldet über AuthService an und leert das Passwort', async () => {
    type('login-u', 'alex');
    type('login-p', 'geheim');
    submitForm();
    const req = ctrl.expectOne('/api/auth/login');
    expect(req.request.body).toEqual({ username: 'alex', password: 'geheim' });
    req.flush({ user: 'alex', csrfToken: 't', canElevate: true, elevated: false, elevatedUntil: 0 });
    await fixture.whenStable();
    expect(TestBed.inject(Router).navigateByUrl).toHaveBeenCalledWith('/dashboard');
    expect(input('login-p').value).toBe('');
  });

  it('zeigt bei 401 den Fehlertext und leert das Passwort', async () => {
    type('login-u', 'alex');
    type('login-p', 'falsch');
    submitForm();
    ctrl.expectOne('/api/auth/login').flush({ error: 'invalid_credentials' }, { status: 401, statusText: 'Unauthorized' });
    await fixture.whenStable();
    expect(el.querySelector('[role=alert]')?.textContent).toContain(de['errors.invalid_credentials']);
    expect(input('login-p').value).toBe('');
    expect(input('login-p').getAttribute('aria-invalid')).toBe('false');
    expect(button().disabled).toBe(false);
  });

  it('429 mit Retry-After: Countdown anzeigen, Button bis 0 deaktiviert', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] });
    try {
      type('login-u', 'alex');
      type('login-p', 'falsch');
      submitForm();
      ctrl.expectOne('/api/auth/login').flush(
        { error: 'rate_limited' },
        { status: 429, statusText: 'Too Many Requests', headers: { 'Retry-After': '3' } },
      );
      await fixture.whenStable();
      expect(button().disabled).toBe(true);
      expect(el.textContent).toContain(de['common.retryIn'].replace('{seconds}', '3'));
      expect(el.querySelector('[role=alert]')?.textContent).toContain(de['errors.rate_limited']);

      // Absenden während der Sperre schickt nichts.
      type('login-p', 'nochmal');
      submitForm();
      ctrl.expectNone('/api/auth/login');

      vi.advanceTimersByTime(1000);
      fixture.detectChanges();
      expect(el.textContent).toContain(de['common.retryIn'].replace('{seconds}', '2'));
      expect(button().disabled).toBe(true);

      vi.advanceTimersByTime(2000);
      fixture.detectChanges();
      expect(button().disabled).toBe(false);
      expect(el.textContent).not.toContain(de['common.retryIn'].replace('{seconds}', '0'));
    } finally {
      vi.useRealTimers();
    }
  });

  it('räumt den Countdown beim Zerstören auf', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] });
    try {
      type('login-u', 'alex');
      type('login-p', 'falsch');
      submitForm();
      ctrl.expectOne('/api/auth/login').flush(
        { error: 'rate_limited' },
        { status: 429, statusText: 'Too Many Requests', headers: { 'Retry-After': '60' } },
      );
      await fixture.whenStable();
      expect(vi.getTimerCount()).toBe(1);
      fixture.destroy();
      expect(vi.getTimerCount()).toBe(0);
    } finally {
      vi.useRealTimers();
    }
  });
});
