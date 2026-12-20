import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { ApplicationRef, Injector } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { MATERIAL_ANIMATIONS } from '@angular/material/core';
import { MatDialog } from '@angular/material/dialog';
import de from '../../../../i18n/de.json';
import { StackPreview } from '../../../core/api/stack';
import { JOB_ID, REV_A } from '../../../core/api/stack.fixtures';
import { LOCALE_LOADER } from '../../../core/i18n/locale-messages';
import { LocaleService } from '../../../core/i18n/locale.service';
import { openStackPreview, StackPreviewOutcome } from './stack-preview-dialog';

const NAME = 'media';
const URL = '/api/docker/stacks/media';
const FIRST_NONCE = 'A'.repeat(22);
const NEXT_NONCE = 'B'.repeat(22);
const SECRET = '<img src=x onerror=alert(1)>';
const SECRET_ADJUSTMENT = 'private-adjustment';

function preview(overrides: Partial<StackPreview> = {}): StackPreview {
  return {
    stack: NAME, revision: REV_A, confirmName: NAME, confirmNonce: FIRST_NONCE,
    expiresAt: new Date(Date.now() + 120_000).toISOString(),
    order: ['db'], keepBackup: false, estimatedSeconds: 63, budgetSeconds: 2700,
    networksCreated: [], volumesCreated: [], orphanedServices: [], warnings: [],
    calls: ['POST /v1.44/containers/create'],
    services: [
      {
        service: 'db', containerName: 'media-db-1', action: 'replace', image: 'postgres:16',
        warnings: ['writable_home_bind', 'rollback_data_compat'],
        changes: [{ path: 'env.PASSWORD', new: SECRET, sensitive: true }],
        adjustments: [{ path: 'env.ADJUSTMENT', new: SECRET_ADJUSTMENT }],
      },
    ],
    ...overrides,
  };
}

describe('StackPreviewDialog', () => {
  let http: HttpTestingController;
  let outcome: Promise<StackPreviewOutcome>;

  async function stable() {
    await new Promise((resolve) => setTimeout(resolve, 0));
    await TestBed.inject(ApplicationRef).whenStable();
  }
  const dialog = () => document.querySelector<HTMLElement>('mat-dialog-container')!;
  const button = (action: string) => dialog().querySelector<HTMLButtonElement>(`[data-action="${action}"]`)!;
  const checkbox = () => dialog().querySelector<HTMLInputElement>('[data-option="keep-backup"] input')!;
  const text = () => dialog().textContent ?? '';

  async function open(plan = preview()) {
    outcome = openStackPreview(TestBed.inject(Injector), { name: NAME, revision: REV_A, waitSeconds: 30, preview: plan });
    await stable();
  }

  async function type(value: string) {
    const input = dialog().querySelector<HTMLInputElement>('#sp-name')!;
    input.value = value;
    input.dispatchEvent(new Event('input'));
    await stable();
  }

  beforeEach(async () => {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(), provideHttpClientTesting(),
        { provide: LOCALE_LOADER, useValue: async () => de },
        { provide: MATERIAL_ANIMATIONS, useValue: { animationsDisabled: true } },
      ],
    });
    await TestBed.inject(LocaleService).init();
    http = TestBed.inject(HttpTestingController);
  });

  afterEach(() => {
    vi.useRealTimers();
    http.verify();
  });

  it('prioritisiert die sichtbare Rollback-Warnung und legt jeden sensiblen Wert erst einzeln als Text offen', async () => {
    await open();
    expect(dialog().getAttribute('aria-describedby')).toBe('stack-preview-summary stack-preview-important');
    expect(dialog().querySelector('[data-important="compat"]')?.textContent).toContain('db');
    const warnings = Array.from(dialog().querySelectorAll('[data-service="db"] [data-warning]'));
    expect(warnings.map((warning) => warning.getAttribute('data-warning'))).toEqual(['rollback_data_compat', 'writable_home_bind']);
    expect(warnings[0].closest('details')).toBeNull();

    expect(Array.from(dialog().querySelectorAll('[data-mask]'), (entry) => entry.textContent)).toEqual(['••••••••', '••••••••']);
    expect(text()).not.toContain(SECRET);
    expect(text()).not.toContain(SECRET_ADJUSTMENT);
    expect(text()).not.toContain('POST /v1.44/containers/create');

    button('reveal').click();
    await stable();
    expect(button('reveal').getAttribute('aria-pressed')).toBe('true');
    expect(dialog().querySelector('[data-revealed]')?.textContent).toContain(SECRET);
    expect(dialog().querySelector('[data-revealed] img')).toBeNull();
    expect(text()).not.toContain(SECRET_ADJUSTMENT);

    button('reveal').click();
    await stable();
    expect(text()).not.toContain(SECRET);
  });

  it('erklärt nur beim neu angelegten externen Netzwerk, was es bedeutet', async () => {
    await open(preview({ networksCreated: [
      { name: 'media_default', subnets: ['10.50.1.0/24'], external: false },
      { name: 'proxy', subnets: [], external: true },
    ] }));
    const hints = Array.from(dialog().querySelectorAll('[data-external-network]'));
    expect(hints.map((hint) => hint.textContent)).toEqual([de['stacks.preview.networkExternal']]);
    expect(hints[0].closest('li')?.textContent).toContain('proxy');
  });

  it('holt für Sicherungen eine neue Nonce, maskiert erneut und übernimmt nur den exakten Namen', async () => {
    await open();
    await type('media ');
    expect(button('apply').disabled).toBe(true);
    await type(NAME);
    expect(button('apply').disabled).toBe(false);

    button('reveal').click();
    await stable();
    checkbox().focus();
    checkbox().click();
    await stable();
    const refresh = http.expectOne({ method: 'POST', url: `${URL}/preview` });
    expect(refresh.request.body).toEqual({ revision: REV_A, waitSeconds: 30, keepBackup: true });
    expect(dialog().querySelector('mat-dialog-content')?.getAttribute('aria-busy')).toBe('true');
    expect(button('apply').disabled).toBe(true);
    expect(button('reveal').disabled).toBe(true);
    button('reveal').dispatchEvent(new MouseEvent('click', { bubbles: true }));
    expect(text()).not.toContain(SECRET);

    const next = preview({ keepBackup: true, confirmNonce: NEXT_NONCE });
    const newSecret = 'secret-from-the-refreshed-preview';
    next.services[0].changes = [{ path: 'env.PASSWORD', new: newSecret, sensitive: true }];
    refresh.flush(next);
    await stable();
    expect(document.activeElement).toBe(checkbox());
    expect(dialog().querySelector('[data-live]')?.textContent).toContain(de['stacks.preview.refreshed']);
    expect(text()).not.toContain(SECRET);
    expect(text()).not.toContain(newSecret);
    expect(button('reveal').getAttribute('aria-pressed')).toBe('false');
    button('reveal').click();
    await stable();
    expect(text()).toContain(newSecret);
    expect(button('apply').disabled).toBe(false);

    button('apply').click();
    const apply = http.expectOne({ method: 'POST', url: `${URL}/apply` });
    expect(apply.request.body).toEqual({ confirmName: NAME, confirmNonce: NEXT_NONCE });
    apply.flush({ jobId: JOB_ID }, { status: 202, statusText: 'Accepted' });
    expect(await outcome).toEqual({ kind: 'started', jobId: JOB_ID, plan: { order: ['db'], actions: { db: 'replace' }, compat: ['db'] } });
  });

  it('stellt die Checkbox nach einer fehlgeschlagenen Vorschau zurück und sperrt die alte Nonce', async () => {
    await open();
    await type(NAME);
    checkbox().click();
    await stable();
    http.expectOne(`${URL}/preview`).flush({ error: 'busy' }, { status: 409, statusText: 'Conflict', headers: { 'Retry-After': '4' } });
    await stable();
    expect(checkbox().checked).toBe(false);
    expect(button('apply').disabled).toBe(true);
    expect(button('reload').disabled).toBe(true);
  });

  it('sperrt nach Ablauf und behält die Eingabe beim erneuten Laden', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] });
    await open(preview({ expiresAt: new Date(Date.now() + 21_000).toISOString() }));
    await type(NAME);
    expect(button('apply').disabled).toBe(false);
    vi.advanceTimersByTime(2000);
    await stable();
    expect(dialog().querySelector('[data-live]')?.textContent).toContain(de['stacks.preview.expiresSoon']);
    vi.advanceTimersByTime(20_000);
    await stable();
    expect(button('apply').disabled).toBe(true);
    expect(text()).toContain(de['stacks.preview.expired']);

    button('reload').click();
    http.expectOne(`${URL}/preview`).flush(preview({ confirmNonce: NEXT_NONCE }));
    await stable();
    expect(button('apply').disabled).toBe(false);
  });

  it('verlangt bei fremdem Autor eine eigene Bestätigung; jede neue Vorschau setzt sie zurück', async () => {
    const foreign = { warnings: ['draft_foreign_author'], draftSavedBy: 'mallory', draftSavedAt: '2026-12-19T10:00:00Z' };
    await open(preview(foreign));
    const box = () => dialog().querySelector<HTMLInputElement>('[data-option="foreign-author"] input')!;
    expect(dialog().querySelector('[data-important="foreign"]')!.textContent).toContain('mallory');
    expect(dialog().querySelector('[data-option="foreign-author"]')!.textContent).toContain('mallory');
    await type(NAME);
    expect(button('apply').disabled).toBe(true);
    dialog().querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
    http.expectNone(`${URL}/apply`);
    box().click();
    await stable();
    expect(button('apply').disabled).toBe(false);

    checkbox().click();
    await stable();
    http.expectOne(`${URL}/preview`).flush(preview({ ...foreign, keepBackup: true, confirmNonce: NEXT_NONCE }));
    await stable();
    expect(box().checked).toBe(false);
    expect(button('apply').disabled).toBe(true);
    TestBed.inject(MatDialog).closeAll();
    await outcome;
  });

  it('zeigt neue Ordner mit Befehl und Kontowarnung und reicht sie an den Job weiter', async () => {
    const folder = {
      path: '/home/ops/volumes/db', owner: 'ops', mode: '0700', services: ['db'],
      chownCommand: "sudo chown -h 999:999 -- '/home/ops/volumes/db'", chownAccount: 'postgres',
    };
    await open(preview({ foldersCreated: [folder], warnings: ['bind_owner_manual'] }));
    const list = dialog().querySelector('[data-folders]')!.textContent!;
    for (const part of [folder.path, folder.chownCommand, 'postgres', '0700']) expect(list).toContain(part);
    expect(dialog().querySelector('[data-chown-group]')).toBeNull();
    expect(text()).toContain(de['stacks.warning.bind_owner_manual']);
    await type(NAME);
    button('apply').click();
    http.expectOne(`${URL}/apply`).flush({ jobId: JOB_ID });
    expect(await outcome).toMatchObject({ kind: 'started', plan: { chownFolders: [folder] } });
  });

  it('zeigt Env-Dateien, aufgelöste Binds und zurückgehaltene Änderungen ohne Werte', async () => {
    await open(preview({
      projectDirectory: '/home/ops/compose/media',
      envFiles: [{ service: 'db', image: 'postgres:16', path: '/home/ops/compose/secrets/db.env', source: 'ui' }],
      relativeBinds: [{ service: 'db', target: '/data', path: '/home/ops/volumes/db' }],
      services: [{
        service: 'db', containerName: 'media-db-1', action: 'replace', image: 'postgres:16',
        changes: [{ path: 'env.TOKEN', old: '', new: '', sensitive: true, kind: 'removed' }],
        adjustments: [{ path: 'env.LANG', old: '', new: '', sensitive: true }],
      }],
    }));
    const files = dialog().querySelector('[data-env-files]')!.textContent!;
    for (const part of ['db', 'postgres:16', '/home/ops/compose/secrets/db.env', de['stacks.preview.envSource.ui']]) {
      expect(files).toContain(part);
    }
    expect(dialog().querySelector('[data-binds]')!.textContent).toContain('/home/ops/volumes/db');
    expect(dialog().querySelector('[data-env-visible]')).not.toBeNull();
    expect(dialog().querySelector('[data-kind]')!.textContent).toBe(de['stacks.preview.changeKind.removed']);
    expect(dialog().querySelector('[data-withheld]')).not.toBeNull();
    expect(button('reveal')).toBeNull();
    TestBed.inject(MatDialog).closeAll();
    await outcome;
  });
});
