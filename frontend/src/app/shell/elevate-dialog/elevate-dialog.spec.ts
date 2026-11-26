import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import de from '../../../i18n/de.json';
import { AuthService } from '../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../core/i18n/locale-messages';
import { LocaleService } from '../../core/i18n/locale.service';
import { ElevateDialog } from './elevate-dialog';

describe('ElevateDialog', () => {
  let fixture: ComponentFixture<ElevateDialog>;
  let ctrl: HttpTestingController;
  let auth: AuthService;
  let el: HTMLElement;
  let result: Promise<boolean>;

  const pw = () => el.querySelector<HTMLInputElement>('input[type=password]')!;
  const type = (value: string) => {
    pw().value = value;
    pw().dispatchEvent(new Event('input'));
  };
  const submitForm = () => el.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
  const submitButton = () => el.querySelector<HTMLButtonElement>('button[type=submit]')!;

  beforeEach(async () => {
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(),
        provideHttpClientTesting(),
        { provide: LOCALE_LOADER, useValue: async () => de },
      ],
    });
    await TestBed.inject(LocaleService).init();
    ctrl = TestBed.inject(HttpTestingController);
    auth = TestBed.inject(AuthService);

    fixture = TestBed.createComponent(ElevateDialog);
    el = fixture.nativeElement;
    result = auth.requestElevation();
    fixture.detectChanges();
    await fixture.whenStable();
  });

  afterEach(() => ctrl.verify());

  it('401 invalid_credentials → elevate.invalidPassword, Passwort geleert, Feld markiert', async () => {
    type('falsch');
    submitForm();
    const req = ctrl.expectOne('/api/auth/elevate');
    expect(req.request.body).toEqual({ password: 'falsch' });
    req.flush({ error: 'invalid_credentials' }, { status: 401, statusText: 'Unauthorized' });
    await fixture.whenStable();

    expect(el.querySelector('#el-err')?.textContent).toBe(de['elevate.invalidPassword']);
    expect(pw().value).toBe('');
    expect(pw().getAttribute('aria-invalid')).toBe('true');
    expect(pw().getAttribute('aria-describedby')).toBe('el-err');
    expect(auth.dialogOpen()).toBe(true);
    expect(submitButton().disabled).toBe(false);
  });

  it('andere Fehler laufen über locale.errorText', async () => {
    type('geheim');
    submitForm();
    ctrl.expectOne('/api/auth/elevate').flush({ error: 'helper_unavailable' }, { status: 502, statusText: 'Bad Gateway' });
    await fixture.whenStable();
    expect(el.querySelector('#el-err')?.textContent).toBe(de['errors.helper_unavailable']);
  });

  it('429 mit Retry-After deaktiviert den Button', async () => {
    type('falsch');
    submitForm();
    ctrl.expectOne('/api/auth/elevate').flush(
      { error: 'rate_limited' },
      { status: 429, statusText: 'Too Many Requests', headers: { 'Retry-After': '8' } },
    );
    await fixture.whenStable();
    expect(submitButton().disabled).toBe(true);
    expect(el.textContent).toContain(de['common.retryIn'].replace('{seconds}', '8'));
    fixture.destroy();
  });

  it('Erfolg schließt den Dialog und löst die Anfrage mit true auf', async () => {
    type('richtig');
    submitForm();
    ctrl.expectOne('/api/auth/elevate').flush({ user: 'alex', csrfToken: 't', canElevate: true, elevated: true, elevatedUntil: Date.now() + 900_000 });
    await expect(result).resolves.toBe(true);
    fixture.detectChanges();
    expect(el.querySelector('form')).toBeNull();
  });

  it('Abbrechen leert das Passwort und löst mit false auf', async () => {
    type('halb-getippt');
    el.querySelector<HTMLButtonElement>('button[type=button]')!.click();
    await expect(result).resolves.toBe(false);
    void auth.requestElevation();
    fixture.detectChanges();
    await fixture.whenStable();
    expect(pw().value).toBe('');
  });
});
