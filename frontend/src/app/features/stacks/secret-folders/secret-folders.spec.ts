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
import { SecretFolderDialog } from './secret-folder-dialog';
import { MAT_DIALOG_DATA, MatDialogRef } from '@angular/material/dialog';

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
    expect(submit.getAttribute('aria-disabled')).toBe('true');
    type(overlay.querySelector<HTMLInputElement>('#secret-folder-name')!, name);
    await settle();
    expect(submit.getAttribute('aria-disabled')).not.toBe('true');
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

  it('prüft ohne Änderungsmöglichkeit mit fix none, warnt bei loose_mode und gibt nach Namenseingabe frei', async () => {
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

  const button = (action: string) => el.querySelector<HTMLButtonElement>(`[data-action="${action}"]`)!;

  async function attached(list: object = LIST) {
    await load(list);
    document.body.appendChild(el);
  }

  it('sperrt Buttons nur fokussierbar: der Fokus bleibt bei einem 409 auf „Prüfen“', async () => {
    await attached();
    type(el.querySelector<HTMLInputElement>('#secret-folder-path')!, 'compose/new');
    button('check').focus();
    button('check').click();
    await settle();
    expect(button('check').disabled).toBe(false);
    expect(button('check').getAttribute('aria-disabled')).toBe('true');
    button('check').click(); // gesperrt: keine zweite Anfrage
    ctrl.expectOne(`${URL}/preview`).flush({ error: 'conflict' }, { status: 409, statusText: 'x' });
    await settle();
    expect(document.activeElement).toBe(button('check'));
    el.remove();
  });

  it('gibt den Fokus nach Abbrechen des Dialogs an „Freigeben“ zurück', async () => {
    await attached();
    await check('compose/new');
    ctrl.expectOne(`${URL}/preview`).flush(preview());
    await settle();
    button('release').focus();
    button('release').click();
    await vi.waitFor(() => expect(overlay.querySelector('#secret-folder-name')).not.toBeNull());
    await settle();
    [...overlay.querySelectorAll('button')].find((b) => b.textContent!.trim() === t['common.cancel'])!.click();
    await vi.waitFor(() => {
      TestBed.tick();
      expect(document.activeElement).toBe(button('release'));
    });
    el.remove();
  });

  it('fokussiert nach dem Freischalten die Abschnittsüberschrift', async () => {
    elevated.set(false);
    await create();
    document.body.appendChild(el);
    requestElevation.mockImplementationOnce(async () => {
      elevated.set(true);
      return true;
    });
    button('unlock').click();
    await settle();
    ctrl.expectOne(URL).flush(LIST);
    await settle();
    expect(document.activeElement?.id).toBe('secret-folders-title');
    el.remove();
  });

  it('hält „Erneut versuchen“ außerhalb des alert und fokussiert danach die Überschrift', async () => {
    await create();
    document.body.appendChild(el);
    ctrl.expectOne(URL).flush({ error: 'internal' }, { status: 500, statusText: 'x' });
    await settle();
    expect(el.querySelector('[role="alert"] button')).toBeNull();
    button('retry').click();
    await settle();
    ctrl.expectOne(URL).flush(LIST);
    await settle();
    expect(document.activeElement?.id).toBe('secret-folders-title');
    el.remove();
  });

  it('zeigt die Wartezeit sichtbar und verknüpft sie mit „Prüfen“', async () => {
    await load();
    await check('compose/new');
    ctrl.expectOne(`${URL}/preview`).flush({ error: 'busy' }, { status: 429, statusText: 'x', headers: { 'Retry-After': '5' } });
    await settle();
    expect(button('check').getAttribute('aria-describedby')).toBe('secret-folder-retry');
    expect(el.querySelector('#secret-folder-retry')!.textContent).toContain('5 s');
  });

  it('nennt den Pfad im Namen von „Freigabe entfernen“ hinter dem sichtbaren Text', async () => {
    await load();
    expect(button('revoke').getAttribute('aria-label')).toBe(`${t['secretFolders.revoke.action']}: /home/anna/compose/secrets`);
  });

  it('sagt Warnungen nach der Freigabe in einer dauerhaften Statusregion an', async () => {
    await load();
    const live = el.querySelector('[data-warnings-live]')!;
    expect(live.getAttribute('role')).toBe('status');
    await check('compose/new');
    ctrl.expectOne(`${URL}/preview`).flush(preview());
    await settle();
    button('release').click();
    await confirm('compose/new');
    ctrl.expectOne(`${URL}/apply`).flush({ folder: folder({ path: 'compose/new' }), applied: [], undoCommands: [], warnings: ['loose_mode'] });
    await reloaded();
    expect(el.querySelector('[data-warnings-live]')).toBe(live);
    expect(live.textContent).toContain(t['secretFolders.warning.loose_mode']);
  });

  describe('Anlegen und Korrigieren (P6)', () => {
    const WRITABLE = { ...LIST, changesUnavailable: false, folders: [] };
    const undo = "chmod 0775 -- '/home/anna/compose'";
    const fixable = (over: object = {}) => preview({
      path: 'compose/secrets', changesUnavailable: false,
      findings: [{ code: 'group_or_other_writable', entry: 'compose', mode: '0775' }],
      changes: [{ op: 'chmod', entry: 'compose', from: '0775', to: '0755' }],
      commands: ["chmod 0755 -- '/home/anna/compose'", '# secret-roots.json: /home/anna/compose/secrets'], ...over,
    });
    const applied = (over: object = {}) => ({
      folder: folder({}), applied: [{ op: 'chmod', entry: 'compose', from: '0775', to: '0755' }], undoCommands: [undo],
      warnings: [], create: false, fix: 'minimal', ...over,
    });

    const radio = (value: string) => el.querySelector<HTMLInputElement>(`input[type="radio"][value="${value}"]`)!;

    async function checked(over: object = {}, path = 'compose/secrets') {
      await check(path);
      const request = ctrl.expectOne(`${URL}/preview`);
      request.flush(fixable(over));
      await settle();
      return request;
    }

    async function submitApply() {
      button('release').click();
      await confirm('compose/secrets');
      return ctrl.expectOne(`${URL}/apply`);
    }

    async function reloadedWritable() {
      await vi.waitFor(() => {
        TestBed.tick();
        ctrl.expectOne(URL).flush(WRITABLE);
      });
      await settle();
    }

    it('gibt compose/secrets unter einem compose mit 0775 über „Korrigieren“ (Vorgabe minimal) frei', async () => {
      await load(WRITABLE);
      expect(radio('minimal').checked).toBe(true);
      const request = await checked();
      expect(request.request.body).toEqual({ path: 'compose/secrets', create: false, fix: 'minimal' });
      expect(el.querySelector('.result [data-change]')?.textContent).toContain('/home/anna/compose');
      expect(el.querySelector('.result [data-change]')?.textContent).toContain('0775 → 0755');
      expect(el.querySelector('.result [data-resolved]')).not.toBeNull();
      expect(el.querySelector('[data-not-executable]')).toBeNull();
      expect(el.querySelector('.result')!.textContent).toContain(t['secretFolders.commands.changes']);

      button('release').click();
      await vi.waitFor(() => expect(overlay.querySelector('[data-change]')?.textContent).toContain('0775 → 0755'));
      expect(overlay.textContent).not.toContain(t['secretFolders.release.effect']);
      await confirm('compose/secrets');
      ctrl.expectOne(`${URL}/apply`).flush(applied());
      await reloadedWritable();
      expect(el.querySelector('[data-applied] [data-change]')?.textContent).toContain('0775 → 0755');
      expect(el.querySelector('[data-applied] code')?.textContent).toBe(undo);
      expect(el.querySelector('[data-check]')).toBeNull();
    });

    it('sendet create und die gewählte Korrektur und verwirft die Vorschau bei geänderter Auswahl', async () => {
      await load(WRITABLE);
      el.querySelector<HTMLInputElement>('input[type="checkbox"]')!.click();
      await settle();
      const request = await checked();
      expect(request.request.body).toEqual({ path: 'compose/secrets', create: true, fix: 'minimal' });
      expect(el.querySelector('.result')).not.toBeNull();
      radio('none').click();
      await settle();
      expect(el.querySelector('.result')).toBeNull();
    });

    it('zeigt ohne Änderungsmöglichkeit keine Optionen', async () => {
      await load();
      expect(el.querySelector('mat-radio-group')).toBeNull();
      expect(el.querySelector('mat-checkbox')).toBeNull();
    });

    it('zeigt bei strict den festen Container-Hinweis im Formular, Ergebnis und Dialog ohne Warncode', async () => {
      await load(WRITABLE);
      radio('strict').click();
      await settle();
      expect(el.querySelector('form [data-strict-hint]')?.textContent).toContain(t['secretFolders.strictHint']);
      const request = await checked({ warnings: [], findings: [{ code: 'loose_mode', entry: 'compose/secrets/a.env', mode: '0644' }] });
      expect(request.request.body).toEqual({ path: 'compose/secrets', create: false, fix: 'strict' });
      expect(el.querySelector('.result [data-strict-hint]')).not.toBeNull();
      // strict entzieht die Leserechte: keine Warnung allein wegen des Befunds zum alten Stand.
      expect(el.querySelector('.result [data-warning="loose_mode"]')).toBeNull();
      button('release').click();
      await vi.waitFor(() => expect(overlay.querySelector('[data-strict-hint]')).not.toBeNull());
    });

    it('kennzeichnet changes und commands ohne releasable als nicht ausführbar', async () => {
      await load(WRITABLE);
      await checked({ releasable: false, confirmNonce: undefined, expiresAt: undefined });
      expect(el.querySelector('[data-not-executable]')?.textContent).toContain(t['secretFolders.notExecutable']);
      expect(el.querySelector('.result')!.textContent).toContain(t['secretFolders.changes.info']);
      expect(el.querySelector('.result')!.textContent).toContain(t['secretFolders.commands.info']);
      expect(el.querySelector('[data-resolved]')).toBeNull();
      expect(el.querySelector('[data-action="release"]')).toBeNull();
    });

    it('erklärt das fehlende Anlegen (u+w am Elternordner)', async () => {
      await load(WRITABLE);
      el.querySelector<HTMLInputElement>('input[type="checkbox"]')!.click();
      await settle();
      await checked({
        releasable: false, confirmNonce: undefined, expiresAt: undefined, changes: [], commands: [],
        findings: [{ code: 'missing', entry: 'compose/secrets' }],
      });
      expect(el.querySelector('[data-no-mkdir]')?.textContent).toContain('u+w');
    });

    it('nennt bei interrupted_cleared in der Bestätigung, dass der Eintrag entfällt', async () => {
      await load(WRITABLE);
      await checked({ warnings: ['interrupted_cleared'] });
      expect(el.querySelector('.result [data-warning="interrupted_cleared"]')?.textContent)
        .toContain(t['secretFolders.warning.interrupted_cleared']);
      button('release').click();
      await vi.waitFor(() => expect(overlay.querySelector('[data-warning="interrupted_cleared"]')?.textContent)
        .toContain(t['secretFolders.warning.interrupted_cleared']));
    });

    for (const source of ['preview', 'apply'] as const) {
      it(`leitet die sudo- und mv-Warnung je Befehl aus dem Befehl ab (${source}, ohne warnings)`, async () => {
        await load(WRITABLE);
        const findings = [
          { code: 'foreign_owner', entry: 'compose/a.env', manualCommand: "sudo chown -h anna:anna -- '/home/anna/compose/a.env'" },
          { code: 'foreign_owner', entry: 'compose/x', manualCommand: "mv -n -T -- '/home/anna/compose/x' '/home/anna/compose/x.alt'" },
          { code: 'acl_present', entry: 'compose/y', manualCommand: "setfacl -P -b -- '/home/anna/compose/y'" },
        ];
        if (source === 'preview') {
          await checked({ findings, warnings: [], releasable: false, confirmNonce: undefined, expiresAt: undefined });
        } else {
          await checked();
          (await submitApply()).flush({ error: 'secret_folder_blocked', findings }, { status: 422, statusText: 'x' });
          await reloadedWritable();
          expect(el.querySelector('[data-check]')).toBeNull();
        }
        const items = el.querySelectorAll('[data-finding]');
        expect(items[0].querySelectorAll('[data-warning]')).toHaveLength(1);
        expect(items[0].querySelector('[data-warning="sudo_chown"]')).not.toBeNull();
        expect(items[1].querySelectorAll('[data-warning]')).toHaveLength(1);
        expect(items[1].querySelector('[data-warning="renamed_folder"]')).not.toBeNull();
        expect(items[2].querySelector('[data-warning]')).toBeNull();
      });
    }

    const unsure: [string, object | null, number][] = [
      ['rolledBack false mit []', { error: 'secret_folder_apply_failed', rolledBack: false, undoCommands: [] }, 500],
      ['rolledBack false ohne undoCommands', { error: 'secret_folder_apply_failed', rolledBack: false }, 500],
      ['helper_unavailable', { error: 'helper_unavailable' }, 502],
      ['docker_error', { error: 'docker_error' }, 502],
      ['internal', { error: 'internal' }, 500],
      ['Antwort ohne Code', null, 504],
      ['Netzwerkfehler oder Abbruch', null, 0],
      ['unlesbarer Erfolg', { folder: 1 }, 200],
    ];
    for (const [name, body, status] of unsure) {
      it(`meldet nach apply „Ordner prüfen“: ${name}`, async () => {
        await attached(WRITABLE);
        await checked();
        const request = await submitApply();
        if (status === 0) request.error(new ProgressEvent('abort'));
        else request.flush(body, { status, statusText: 'x' });
        await reloadedWritable();
        const notice = el.querySelector('[data-check]')!;
        expect(notice.textContent).toContain(t['secretFolders.checkFolder.title']);
        expect(notice.textContent).toContain('/home/anna/compose/secrets');
        expect(el.textContent).not.toContain(t['secretFolders.error.rolledBack']);
        expect(document.activeElement).toBe(notice);
        expect(el.querySelector('.result')).toBeNull();
        el.remove();
      });
    }

    it('zeigt bei rolledBack false die undoCommands mit dem Hinweis, sie vorher zu prüfen', async () => {
      await load(WRITABLE);
      await checked();
      (await submitApply()).flush(
        { error: 'secret_folder_apply_failed', rolledBack: false, create: false, fix: 'minimal', undoCommands: [undo] },
        { status: 500, statusText: 'x' });
      await reloadedWritable();
      expect(el.querySelector('[data-check]')!.textContent).toContain(t['secretFolders.checkFolder.notRolledBack']);
      expect(el.querySelector('[data-undo-hint]')!.textContent).toContain('ausgetauscht');
      expect(el.querySelector('app-secret-folder-command code')!.textContent).toBe(undo);
    });

    it('behält den Hinweis samt Befehlen, wenn der Verwaltungszugriff während apply abläuft', async () => {
      await load(WRITABLE);
      await checked();
      const request = await submitApply();
      elevated.set(false);
      await settle();
      request.flush({ error: 'secret_folder_apply_failed', rolledBack: false, undoCommands: [undo] }, { status: 500, statusText: 'x' });
      await vi.waitFor(() => {
        TestBed.tick();
        expect(el.querySelector('[data-check] code')?.textContent).toBe(undo);
      });
      elevated.set(true);
      await settle();
      ctrl.expectOne(URL).flush(WRITABLE);
      await settle();
      expect(el.querySelector('[data-check] code')?.textContent).toBe(undo);
      user.set('bert');
      await settle();
      ctrl.expectOne(URL).flush(WRITABLE);
      user.set('anna');
      await settle();
      ctrl.expectOne(URL).flush(WRITABLE);
      await settle();
      expect(el.querySelector('[data-check]')).toBeNull();
    });

    it('behält den Hinweis auch bei 502 und abgelaufenem Zugriff', async () => {
      await load(WRITABLE);
      await checked();
      const request = await submitApply();
      elevated.set(false);
      await settle();
      request.flush({ error: 'helper_unavailable' }, { status: 502, statusText: 'x' });
      await vi.waitFor(() => {
        TestBed.tick();
        expect(el.querySelector('[data-check]')?.textContent).toContain('/home/anna/compose/secrets');
      });
    });

    it('behält „Ordner prüfen“ über weitere Aktionen, bis „Schließen“ oder ein erfolgreiches apply desselben Pfads', async () => {
      await load(WRITABLE);
      await checked();
      (await submitApply()).flush({ error: 'internal' }, { status: 500, statusText: 'x' });
      await reloadedWritable();
      await checked({ path: 'compose/other' }, 'compose/other');
      expect(el.querySelector('[data-check]')).not.toBeNull();
      await checked();
      (await submitApply()).flush(applied());
      await reloadedWritable();
      expect(el.querySelector('[data-check]')).toBeNull();

      await checked();
      (await submitApply()).flush({ error: 'internal' }, { status: 500, statusText: 'x' });
      await reloadedWritable();
      button('close-check').click();
      await settle();
      expect(el.querySelector('[data-check]')).toBeNull();
    });

    it('beschriftet „Prüfen“ nur beim Prüfen mit „Wird geprüft“ und macht Kopierknöpfe unterscheidbar', async () => {
      await load(WRITABLE);
      await check('compose/secrets');
      expect(button('check').textContent).toContain(t['secretFolders.checking']);
      ctrl.expectOne(`${URL}/preview`).flush(fixable({
        findings: ['a', 'b'].map((n) => ({
          code: 'acl_present', entry: 'compose/x', manualCommand: `setfacl -P -b -- '/home/anna/compose/${n}'`,
        })),
      }));
      await settle();
      const ids = [...el.querySelectorAll('[data-action="copy"]')].map((b) => b.getAttribute('aria-describedby')!);
      expect(new Set(ids).size).toBe(2);
      expect(el.querySelector(`#${ids[1]}`)!.textContent).toContain('/compose/b');
      el.querySelectorAll<HTMLButtonElement>('[data-action="revoke"]')[0]?.click();
      button('release').click();
      await confirm('compose/secrets');
      expect(button('check').textContent).not.toContain(t['secretFolders.checking']);
      ctrl.expectOne(`${URL}/apply`).flush(applied());
      await reloadedWritable();
    });

    for (const code of ['special_bits', 'acl_present', 'tree_too_large']) {
      it(`zeigt den u+w-Hinweis nicht neben ${code}`, async () => {
        await load(WRITABLE);
        el.querySelector<HTMLInputElement>('input[type="checkbox"]')!.click();
        await settle();
        await checked({
          releasable: false, confirmNonce: undefined, expiresAt: undefined, changes: [], commands: [],
          findings: [{ code: 'missing', entry: 'compose/secrets' }, { code, entry: 'compose' }],
        });
        expect(el.querySelector('[data-no-mkdir]')).toBeNull();
      });
    }

    it('meldet bei rolledBack true keinen Prüfbedarf', async () => {
      await load(WRITABLE);
      await checked();
      (await submitApply()).flush({ error: 'secret_folder_apply_failed', rolledBack: true }, { status: 500, statusText: 'x' });
      await reloadedWritable();
      expect(el.querySelector('[data-check]')).toBeNull();
      expect(el.querySelector('[data-failure]')!.textContent).toContain(t['secretFolders.error.rolledBack']);
    });

    it('fragt nach 502 bei list nicht von selbst erneut ab', async () => {
      await create();
      ctrl.expectOne(URL).flush({ error: 'docker_error' }, { status: 502, statusText: 'x' });
      vi.useFakeTimers();
      try {
        TestBed.tick();
        await vi.advanceTimersByTimeAsync(120_000);
        TestBed.tick();
        ctrl.expectNone(URL);
      } finally {
        vi.useRealTimers();
      }
      await settle();
      ctrl.expectNone(URL);
      expect(button('retry')).not.toBeNull();
    });

    it('fragt nach dem Reload eines apply auch bei 502 nur einmal', async () => {
      await load(WRITABLE);
      await checked();
      (await submitApply()).flush(applied());
      await vi.waitFor(() => {
        TestBed.tick();
        ctrl.expectOne(URL).flush({ error: 'helper_unavailable' }, { status: 502, statusText: 'x' });
      });
      await settle();
      await settle();
      ctrl.expectNone(URL);
    });

    it('zeigt abgebrochene Läufe ohne Verwerfen, mit Kürzungshinweis und „Erneut prüfen“', async () => {
      await load({
        ...WRITABLE, interrupted: [{
          path: 'compose/secrets', since: '2026-12-18T10:00:00Z', truncated: true,
          changes: [
            { op: 'chmod', entry: 'compose', from: '0775', to: '0755', command: undo },
            { op: 'mkdir', entry: 'compose/a\\x20b', from: '', to: '0700', command: '' },
          ],
        }],
      });
      const box = el.querySelector('[data-interrupted]')!;
      expect(box.textContent).toContain('/home/anna/compose/secrets');
      expect(box.textContent).toContain('0775 → 0755');
      expect(box.textContent).toContain(t['secretFolders.interrupted.noCommand']);
      expect(box.querySelector('[data-truncated]')).not.toBeNull();
      expect(box.querySelectorAll('[data-action="copy"]')).toHaveLength(1);
      expect([...box.querySelectorAll('button')].map((b) => b.getAttribute('data-action'))).toEqual(['copy', 'recheck']);
      button('recheck').click();
      await settle();
      const request = ctrl.expectOne(`${URL}/preview`);
      expect(request.request.body).toEqual({ path: 'compose/secrets', create: false, fix: 'minimal' });
      request.flush(fixable());
      await settle();
      expect(el.querySelector('.result')).not.toBeNull();
    });

    it('lädt die Liste neu, wenn Änderungen inzwischen nicht verfügbar sind', async () => {
      await load(WRITABLE);
      await check('compose/secrets');
      ctrl.expectOne(`${URL}/preview`).flush(
        { error: 'secret_folders_unavailable', changesUnavailable: true }, { status: 503, statusText: 'x' });
      await settle();
      ctrl.expectOne(URL).flush(LIST);
      await settle();
      expect(el.querySelector('[data-failure]')!.textContent).toContain(t['secretFolders.changesUnavailable']);
      expect(el.querySelector('mat-radio-group')).toBeNull();
    });
  });
});

describe('SecretFolderDialog: Ansage der Gültigkeit', () => {
  afterEach(() => vi.useRealTimers());

  it('sagt nur „läuft gleich ab“ und den Ablauf an, nicht jede Sekunde', async () => {
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        { provide: MAT_DIALOG_DATA, useValue: {
          mode: 'release', path: 'a', fullPath: '/home/anna/a', expiresAt: new Date(Date.now() + 60_000).toISOString(),
          loose: [], looseWarning: false, submit: async () => undefined,
        } },
        { provide: MatDialogRef, useValue: { close: vi.fn() } },
        { provide: LOCALE_LOADER, useValue: async () => de },
      ],
    });
    await TestBed.inject(LocaleService).init();
    vi.useFakeTimers();
    const fixture = TestBed.createComponent(SecretFolderDialog);
    const element = fixture.nativeElement as HTMLElement;
    const live = () => element.querySelector('[role="status"]')!.textContent!.trim();
    const advance = (ms: number) => {
      vi.advanceTimersByTime(ms);
      fixture.detectChanges();
    };
    advance(1000);
    expect(element.querySelector('[data-countdown]')!.hasAttribute('role')).toBe(false);
    expect(live()).toBe('');
    advance(40_000);
    expect(live()).toBe(t['stacks.preview.expiresSoon']);
    advance(20_000);
    expect(live()).toBe(t['secretFolders.confirm.expired']);
    fixture.destroy();
  });
});
