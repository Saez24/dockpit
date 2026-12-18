import { OverlayContainer } from '@angular/cdk/overlay';
import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection, signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import de from '../../../../i18n/de.json';
import { NO_ELEVATION_PROMPT } from '../../../core/auth/auth.interceptor';
import { AuthService } from '../../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../../core/i18n/locale-messages';
import { LocaleService } from '../../../core/i18n/locale.service';
import { SecretFolders } from './secret-folders';

const t = de as Record<string, string>;
const URL = '/api/docker/stack-folders';
const NONCE = 'abcdefghijklmnopqrstuv';
const folder = (over: object) => ({
  id: '0123456789abcdef', owner: 'anna', ownerUid: 1000, own: true, path: 'compose/secrets', source: 'ui', state: 'active', codes: [], ...over,
});
const LIST = {
  enabled: true, changesUnavailable: true, home: '/home/anna', interrupted: [],
  folders: [
    folder({}),
    folder({ id: 'fedcba9876543210', owner: 'bert', ownerUid: 1001, own: false, state: 'blocked', codes: ['uid_changed'] }),
    folder({ id: '', owner: '', ownerUid: 0, own: false, path: 'shared', source: 'policy' }),
  ],
};
const preview = (over: object = {}) => ({
  path: 'compose/new', changesUnavailable: true, findings: [], changes: [], commands: ['# secret-roots.json: /home/anna/compose/new'],
  warnings: [], releasable: true, confirmNonce: NONCE, expiresAt: new Date(Date.now() + 110_000).toISOString(), ...over,
});

describe('SecretFolders', () => {
  let fixture: ComponentFixture<SecretFolders>;
  let ctrl: HttpTestingController;
  let el: HTMLElement;
  let overlay: HTMLElement;
  const elevated = signal(true);
  const user = signal('anna');
  const requestElevation = vi.fn(async () => true);

  async function settle() {
    for (let i = 0; i < 4; i++) {
      TestBed.tick();
      await new Promise((r) => setTimeout(r, 0));
    }
    fixture.detectChanges();
  }

  async function create() {
    fixture = TestBed.createComponent(SecretFolders);
    el = fixture.nativeElement;
    await settle();
  }

  async function load(list: object = LIST) {
    await create();
    ctrl.expectOne(URL).flush(list);
    await settle();
  }

  function type(input: HTMLInputElement, value: string) {
    input.value = value;
    input.dispatchEvent(new Event('input'));
  }

  async function check(path: string) {
    type(el.querySelector<HTMLInputElement>('#secret-folder-path')!, path);
    el.querySelector<HTMLButtonElement>('[data-action="check"]')!.click();
    await settle();
  }

  /** Der Dialog schließt erst nach seiner Animation; danach lädt die Liste neu. */
  async function reloaded() {
    await vi.waitFor(() => {
      TestBed.tick();
      ctrl.expectOne(URL).flush(LIST);
    });
    await settle();
  }

  async function confirm(name: string) {
    await vi.waitFor(() => expect(overlay.querySelector('#secret-folder-name')).not.toBeNull());
    await settle();
    const submit = overlay.querySelector<HTMLButtonElement>('[type="submit"]')!;
    expect(submit.disabled).toBe(true);
    type(overlay.querySelector<HTMLInputElement>('#secret-folder-name')!, name);
    await settle();
    expect(submit.disabled).toBe(false);
    submit.click();
    await settle();
  }

  beforeEach(async () => {
    elevated.set(true);
    user.set('anna');
    requestElevation.mockClear();
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(),
        provideHttpClientTesting(),
        { provide: AuthService, useValue: { canElevate: signal(true), elevated, user, requestElevation } },
        { provide: LOCALE_LOADER, useValue: async () => de },
      ],
    });
    await TestBed.inject(LocaleService).init();
    ctrl = TestBed.inject(HttpTestingController);
    overlay = TestBed.inject(OverlayContainer).getContainerElement();
  });

  afterEach(() => {
    fixture.destroy();
    ctrl.verify();
  });

  it('lädt ohne Verwaltungszugriff nichts und fragt erst auf Klick', async () => {
    elevated.set(false);
    await create();
    ctrl.expectNone(URL);
    el.querySelector<HTMLButtonElement>('[data-action="unlock"]')!.click();
    expect(requestElevation).toHaveBeenCalled();
  });

  it('lädt die Liste ohne Passwort-Dialog und kennzeichnet fremde und Policy-Einträge', async () => {
    await create();
    const request = ctrl.expectOne(URL);
    expect(request.request.context.get(NO_ELEVATION_PROMPT)).toBe(true);
    request.flush(LIST);
    await settle();
    const rows = el.querySelectorAll('.folders li');
    expect(rows).toHaveLength(3);
    expect(rows[1].textContent).toContain('/home/bert/compose/secrets');
    expect(rows[1].querySelector('[data-foreign]')?.textContent).toContain('bert (UID 1001)');
    expect(rows[1].textContent).toContain(t['secretFolders.code.uid_changed']);
    expect(rows[1].querySelector('[data-action="revoke"]')).not.toBeNull();
    expect(rows[2].textContent).toContain(t['secretFolders.fromPolicy']);
    expect(rows[2].querySelector('[data-action="revoke"]')).toBeNull();
    const help = el.querySelector('#secret-folder-help')!.textContent;
    expect(help).toContain(t['secretFolders.path.help']);
    expect(help).toContain(t['secretFolders.changesUnavailable']);
  });

  it('zeigt bei ausgeschaltetem Feature den Grund, ohne Formular, Einträge bleiben widerrufbar', async () => {
    await load({ ...LIST, enabled: false });
    expect(el.querySelector('[data-disabled]')?.textContent).toContain('allowUiSecretRoots');
    expect(el.querySelector('#secret-folder-path')).toBeNull();
    expect(el.querySelectorAll('[data-action="revoke"]')).toHaveLength(2);
  });

  it('prüft ungültige Pfade ohne Anfrage', async () => {
    await load();
    await check('../etc');
    expect(el.querySelector('#secret-folder-error')?.textContent).toContain(t['secretFolders.path.invalid']);
  });

  it('prüft mit fix none, warnt bei loose_mode und gibt nach Namenseingabe frei', async () => {
    await load();
    await check('compose/new');
    const request = ctrl.expectOne(`${URL}/preview`);
    expect(request.request.body).toEqual({ path: 'compose/new', create: false, fix: 'none' });
    request.flush(preview({ findings: [{ code: 'loose_mode', entry: 'compose/new/a.env', mode: '0644' }], warnings: ['loose_mode'] }));
    await settle();
    expect(el.querySelector('.result [data-warning="loose_mode"]')?.textContent).toContain('/home/anna/compose/new/a.env');
    expect(el.querySelector('[data-action="copy"]')).toBeNull();

    el.querySelector<HTMLButtonElement>('[data-action="release"]')!.click();
    await confirm('compose/new');
    const apply = ctrl.expectOne(`${URL}/apply`);
    expect(apply.request.body).toEqual({ confirmNonce: NONCE, confirmName: 'compose/new' });
    apply.flush({ folder: folder({ path: 'compose/new' }), applied: [], undoCommands: [], warnings: ['loose_mode'] });
    await reloaded();
    expect(el.textContent).toContain('/home/anna/compose/new');
    expect(el.querySelector('[data-warning="loose_mode"]')?.textContent).toContain('a.env');
    expect(el.querySelector('.result')).toBeNull();
  });

  it('bietet Befehle nur an, wenn geliefert, und warnt bei sudo', async () => {
    const writeText = vi.fn(async () => undefined);
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } });
    await load();
    await check('compose/new');
    const command = "sudo chown -h anna:anna -- '/home/anna/compose/new/a.env'";
    ctrl.expectOne(`${URL}/preview`).flush(preview({
      releasable: false, confirmNonce: undefined, expiresAt: undefined, warnings: ['sudo_chown'],
      findings: [{ code: 'foreign_owner', entry: 'compose/new/a.env', mode: '0600', manualCommand: command }],
    }));
    await settle();
    expect(el.querySelector('[data-action="release"]')).toBeNull();
    expect(el.querySelectorAll('[data-warning="sudo_chown"]')).toHaveLength(1);
    el.querySelector<HTMLButtonElement>('[data-action="copy"]')!.click();
    await settle();
    expect(writeText).toHaveBeenCalledWith(command);
    expect(el.textContent).toContain(t['secretFolders.command.copied']);
  });

  it('nennt den Grund bei secret_folder_account', async () => {
    await load();
    await check('compose/new');
    ctrl.expectOne(`${URL}/preview`).flush({ error: 'secret_folder_account', reason: 'home' }, { status: 403, statusText: 'x' });
    await settle();
    expect(el.querySelector('[data-failure]')?.textContent).toContain(t['secretFolders.reason.home']);
  });

  it('zeigt die Befunde bei secret_folder_blocked aus apply und verwirft die Vorschau', async () => {
    await load();
    await check('compose/new');
    ctrl.expectOne(`${URL}/preview`).flush(preview());
    await settle();
    el.querySelector<HTMLButtonElement>('[data-action="release"]')!.click();
    await confirm('compose/new');
    ctrl.expectOne(`${URL}/apply`).flush(
      { error: 'secret_folder_blocked', findings: [{ code: 'symlink', entry: 'compose/new' }] }, { status: 422, statusText: 'x' });
    await reloaded();
    expect(el.querySelector('[data-finding="symlink"]')).not.toBeNull();
    expect(el.querySelector('.result')).toBeNull();
  });

  it('widerruft einen fremden Eintrag mit Hinweis auf übernommene Werte', async () => {
    await load();
    el.querySelectorAll<HTMLButtonElement>('[data-action="revoke"]')[1].click();
    await settle();
    const request = ctrl.expectOne(`${URL}/fedcba9876543210/revoke/preview`);
    expect(request.request.body).toBeNull();
    request.flush({
      id: 'fedcba9876543210', owner: 'bert', ownerUid: 1001, own: false, path: 'compose/secrets', createdAt: '2026-12-18T10:00:00Z',
      confirmName: 'compose/secrets', confirmNonce: NONCE, expiresAt: new Date(Date.now() + 110_000).toISOString(),
    });
    await vi.waitFor(() => expect(overlay.querySelector('[data-values-remain]')).not.toBeNull());
    await confirm('compose/secrets');
    const revoke = ctrl.expectOne(`${URL}/fedcba9876543210/revoke`);
    expect(revoke.request.body).toEqual({ confirmNonce: NONCE, confirmName: 'compose/secrets' });
    revoke.flush(null, { status: 204, statusText: 'No Content' });
    await reloaded();
    expect(el.textContent).toContain('/home/bert/compose/secrets');
  });

  it('warnt bei loose_mode auch ohne Befund, in Vorschau und Dialog', async () => {
    await load();
    await check('compose/new');
    ctrl.expectOne(`${URL}/preview`).flush(preview({ warnings: ['loose_mode'] }));
    await settle();
    expect(el.querySelector('.result [data-warning="loose_mode"]')?.textContent).toContain(t['secretFolders.warning.loose_mode']);
    el.querySelector<HTMLButtonElement>('[data-action="release"]')!.click();
    await vi.waitFor(() => expect(overlay.querySelector('[data-warning="loose_mode"]')).not.toBeNull());
  });

  it('weist auf eine womöglich unvollständige Befundliste hin', async () => {
    await load();
    await check('compose/new');
    ctrl.expectOne(`${URL}/preview`).flush(preview({
      findings: Array.from({ length: 200 }, (_, i) => ({ code: 'symlink_entry', entry: `compose/new/${i}` })),
    }));
    await settle();
    expect(el.querySelector('[data-truncated]')).not.toBeNull();
  });

  it('verwirft Liste, Eingabe und Meldungen beim Ablauf der Erhöhung', async () => {
    await load();
    await check('compose/new');
    ctrl.expectOne(`${URL}/preview`).flush(preview());
    await settle();
    elevated.set(false);
    await settle();
    expect(el.querySelector('.folders')).toBeNull();
    elevated.set(true);
    await settle();
    const request = ctrl.expectOne(URL);
    expect(el.querySelector('.folders')).toBeNull();
    request.flush(LIST);
    await settle();
    expect(el.querySelector<HTMLInputElement>('#secret-folder-path')!.value).toBe('');
    expect(el.querySelector('.result')).toBeNull();
  });

  it('zeigt nach einem Benutzerwechsel nichts vom Vorgänger und verwirft späte Antworten', async () => {
    await load();
    await check('compose/new');
    const late = ctrl.expectOne(`${URL}/preview`);
    user.set('bert');
    await settle();
    const request = ctrl.expectOne(URL);
    expect(el.querySelector('.folders')).toBeNull();
    request.flush({ ...LIST, home: '/home/bert', folders: [] });
    await settle();
    late.flush(preview());
    await settle();
    expect(el.textContent).not.toContain('/home/anna/compose');
    expect(el.querySelector('.result')).toBeNull();
    type(el.querySelector<HTMLInputElement>('#secret-folder-path')!, 'compose/new');
    await settle();
    expect(el.querySelector('.result')).toBeNull();
  });
});
