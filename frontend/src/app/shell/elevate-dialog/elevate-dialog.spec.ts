import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { ApplicationRef, provideZonelessChangeDetection } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { MATERIAL_ANIMATIONS } from '@angular/material/core';
import de from '../../../i18n/de.json';
import { AuthService } from '../../core/auth/auth.service';
import { ELEVATE_DIALOG_LOADER } from '../../core/auth/elevate-dialog-loader';
import { LOCALE_LOADER } from '../../core/i18n/locale-messages';
import { LocaleService } from '../../core/i18n/locale.service';
import { openElevateDialog } from './elevate-dialog';

describe('ElevateDialog (MatDialog)', () => {
  let ctrl: HttpTestingController;
  let auth: AuthService;
  let loader: ReturnType<typeof vi.fn>;
  let result: Promise<boolean>;

  const stable = () => TestBed.inject(ApplicationRef).whenStable();
  const dialog = () => document.querySelector<HTMLElement>('mat-dialog-container');
  const pw = () => dialog()!.querySelector<HTMLInputElement>('input[type=password]')!;
  const type = (value: string) => {
    pw().value = value;
    pw().dispatchEvent(new Event('input'));
  };
  const submitForm = () => dialog()!.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
  const submitButton = () => dialog()!.querySelector<HTMLButtonElement>('button[type=submit]')!;
  /** Wartet, bis der (lazy geladene) Dialog im DOM steht und gerendert ist. */
  const opened = async () => {
    await vi.waitFor(() => expect(dialog()).not.toBeNull());
    await stable();
  };
  /** Öffnet den Dialog; das Ergebnis-Promise wird nicht abgewartet. */
  const open = async () => {
    void auth.requestElevation();
    await opened();
  };

  beforeEach(async () => {
    loader = vi.fn(async () => openElevateDialog);
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(),
        provideHttpClientTesting(),
        { provide: LOCALE_LOADER, useValue: async () => de },
        { provide: ELEVATE_DIALOG_LOADER, useValue: loader },
        { provide: MATERIAL_ANIMATIONS, useValue: { animationsDisabled: true } },
      ],
    });
    await TestBed.inject(LocaleService).init();
    ctrl = TestBed.inject(HttpTestingController);
    auth = TestBed.inject(AuthService);
    result = auth.requestElevation();
    await opened();
  });

  afterEach(() => ctrl.verify());

  it('öffnet lazy einen modalen Dialog mit Titel als Beschriftung und Fokus im Passwortfeld', () => {
    expect(loader).toHaveBeenCalledOnce();
    const c = dialog()!;
    expect(c.getAttribute('role')).toBe('dialog');
    const title = c.querySelector('h2')!;
    expect(title.textContent?.trim()).toBe(de['elevate.title']);
    expect(c.getAttribute('aria-labelledby')).toBe(title.id);
    expect(c.getAttribute('aria-describedby')).toBe('el-desc');
    expect(document.activeElement).toBe(pw());
  });

  it('zweiter Aufruf öffnet keinen zweiten Dialog und teilt das Ergebnis', async () => {
    const second = auth.requestElevation();
    await stable();
    expect(loader).toHaveBeenCalledOnce();
    expect(document.querySelectorAll('mat-dialog-container').length).toBe(1);
    auth.closeDialog(false);
    await expect(result).resolves.toBe(false);
    await expect(second).resolves.toBe(false);
  });

  it('öffnet nach serverseitiger Ablehnung auf ausdrückliche Anforderung trotz lokaler Restlaufzeit', async () => {
    auth.closeDialog(false);
    await expect(result).resolves.toBe(false);
    const refresh = auth.refresh();
    ctrl.expectOne('/api/auth/me').flush({
      user: 'admin', csrfToken: 'test', canElevate: true, elevated: true, elevatedUntil: Date.now() + 60_000,
    });
    await refresh;
    expect(auth.elevated()).toBe(true);
    await expect(auth.requestElevation()).resolves.toBe(true);
    expect(loader).toHaveBeenCalledOnce();

    auth.rejectElevation();
    expect(auth.elevated()).toBe(true);
    const renewed = auth.requestElevation();
    await opened();
    expect(loader).toHaveBeenCalledTimes(2);
    auth.closeDialog(false);
    await expect(renewed).resolves.toBe(false);
  });

  it('überholter Lazy-Load nach expire() öffnet keinen zweiten Dialog', async () => {
    auth.closeDialog(false);
    await expect(result).resolves.toBe(false);
    await stable();
    expect(dialog()).toBeNull();

    let release!: () => void;
    const held = new Promise<void>((r) => (release = r));
    loader.mockImplementation(async () => { await held; return openElevateDialog; });

    const first = auth.requestElevation();
    auth.expire();
    await expect(first).resolves.toBe(false);
    const second = auth.requestElevation();
    release();
    await opened();
    await new Promise((r) => setTimeout(r));
    await stable();
    expect(document.querySelectorAll('mat-dialog-container').length).toBe(1);
    expect(auth.dialogOpen()).toBe(true);

    auth.closeDialog(false);
    await expect(second).resolves.toBe(false);
    await stable();
    expect(document.querySelectorAll('mat-dialog-container').length).toBe(0);
  });

  it('401 invalid_credentials → elevate.invalidPassword, Passwort geleert, Feld markiert', async () => {
    type('falsch');
    submitForm();
    const req = ctrl.expectOne('/api/auth/elevate');
    expect(req.request.body).toEqual({ password: 'falsch' });
    req.flush({ error: 'invalid_credentials' }, { status: 401, statusText: 'Unauthorized' });
    await stable();

    expect(dialog()!.querySelector('#el-err')?.textContent).toBe(de['elevate.invalidPassword']);
    expect(dialog()!.querySelector('#el-err')!.closest('[role=alert]')).not.toBeNull();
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
    await stable();
    expect(dialog()!.querySelector('#el-err')?.textContent).toBe(de['errors.helper_unavailable']);
  });

  it('429 mit Retry-After sperrt den Button, auch nach erneutem Öffnen', async () => {
    type('falsch');
    submitForm();
    ctrl.expectOne('/api/auth/elevate').flush(
      { error: 'rate_limited' },
      { status: 429, statusText: 'Too Many Requests', headers: { 'Retry-After': '8' } },
    );
    await stable();
    expect(submitButton().disabled).toBe(true);
    const hint = de['common.retryIn'].replace('{seconds}', '8');
    expect(dialog()!.textContent).toContain(hint);
    expect([...dialog()!.querySelectorAll('[role=alert], [aria-live=polite], [aria-live=assertive]')]
      .some((n) => n.textContent?.includes(hint))).toBe(false);

    auth.closeDialog(false);
    await stable();
    await open();
    expect(submitButton().disabled).toBe(true);
    auth.elevateLock.stop();
    auth.closeDialog(false);
  });

  it('Erfolg schließt den Dialog und löst die Anfrage mit true auf', async () => {
    type('richtig');
    submitForm();
    ctrl.expectOne('/api/auth/elevate').flush({ user: 'alex', csrfToken: 't', canElevate: true, elevated: true, elevatedUntil: Date.now() + 900_000 });
    await expect(result).resolves.toBe(true);
    await stable();
    expect(dialog()).toBeNull();
    expect(auth.dialogOpen()).toBe(false);
  });

  it('Abbrechen löst mit false auf; neuer Dialog startet mit leerem Passwort', async () => {
    type('halb-getippt');
    dialog()!.querySelector<HTMLButtonElement>('button[type=button]')!.click();
    await expect(result).resolves.toBe(false);
    await stable();
    expect(dialog()).toBeNull();
    await open();
    expect(pw().value).toBe('');
    auth.closeDialog(false);
  });

  it('Escape schließt den Dialog und löst mit false auf', async () => {
    type('x');
    pw().dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', keyCode: 27, bubbles: true }));
    await stable();
    await expect(result).resolves.toBe(false);
    expect(dialog()).toBeNull();
  });
});
