import { provideHttpClient, withInterceptors } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection, signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { MAT_DIALOG_DATA, MatDialogRef } from '@angular/material/dialog';
import de from '../../../../i18n/de.json';
import { parseStackJobStatus } from '../../../core/api/stack';
import { StackJobs } from '../../../core/api/stack-jobs';
import { stackUpdateTargets } from '../../../core/api/stack-update';
import { UpdateList } from '../../../core/api/updates';
import { authInterceptor } from '../../../core/auth/auth.interceptor';
import { AuthService } from '../../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../../core/i18n/locale-messages';
import { LocaleService } from '../../../core/i18n/locale.service';
import { UpdateNotice } from '../../containers/update/update-notice';
import { StackUpdateDialog } from './stack-update-dialog';

const DIGEST = `sha256:${'d'.repeat(64)}`;
const JOB = 'abcdefghijklmnopqrstuv';
const REF = 'docker.io/library/nginx:latest';
const PREVIEW_URL = '/api/docker/stacks/media/update/preview';
const APPLY_URL = '/api/docker/stacks/media/update/apply';

const plan = () => ({
  confirmNonce: JOB, expiresAt: new Date(Date.now() + 120_000).toISOString(), confirmName: 'media', stack: 'media',
  revision: 'r'.repeat(43), order: ['web'], keepBackup: false, estimatedSeconds: 30, budgetSeconds: 600,
  services: [{
    service: 'web', containerName: 'media-web-1', action: 'replace', image: 'nginx',
    impact: { downtime: true, writableLayerBytes: null, writableLayerLost: true },
    warnings: ['rollback_data_compat', 'image_user_root'],
    imageChanges: { user: { old: '1000', new: '' } },
  }],
  warnings: ['shared_tag'], calls: ['POST /v1.44/images/x/tag'],
  updates: [{ ref: REF, tagImageId: DIGEST, newImageId: DIGEST, remoteDigest: DIGEST, sharedTag: { containers: ['solo'], stacks: ['other'] } }],
});

describe('Stack-Update', () => {
  let ctrl: HttpTestingController;
  let close: ReturnType<typeof vi.fn>;
  let data: { name: string; draftDiffers: boolean; targets: { ref: string; remoteDigest: string; services: string[] }[] };
  const auth = { user: signal('admin'), csrf: () => 't', elevated: () => true, canElevate: signal(true),
    refresh: async () => undefined, expire: () => undefined, requestElevation: vi.fn(async () => true),
    elevationRound: () => 0, rejectElevation: () => undefined, renewElevation: (): Promise<boolean> => auth.requestElevation() };

  beforeEach(async () => {
    close = vi.fn();
    auth.requestElevation.mockClear();
    data = { name: 'media', draftDiffers: true, targets: [{ ref: REF, remoteDigest: DIGEST, services: ['web'] }] };
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(withInterceptors([authInterceptor])),
        provideHttpClientTesting(),
        { provide: AuthService, useValue: auth },
        { provide: MAT_DIALOG_DATA, useFactory: () => data },
        { provide: MatDialogRef, useValue: { close, disableClose: false } },
        { provide: LOCALE_LOADER, useValue: async () => de },
      ],
    });
    await TestBed.inject(LocaleService).init();
    ctrl = TestBed.inject(HttpTestingController);
  });

  const notices = () => TestBed.inject(UpdateNotice).entries().map((e) => e.text).join(' ');
  const el = (f: ComponentFixture<unknown>) => f.nativeElement as HTMLElement;
  const text = (f: ComponentFixture<unknown>) => el(f).textContent!.replace(/\s+/g, ' ');
  const q = <T extends HTMLElement = HTMLButtonElement>(f: ComponentFixture<unknown>, selector: string) => el(f).querySelector<T>(selector);
  const settle = async (f: ComponentFixture<unknown>) => {
    for (let i = 0; i < 2; i++) {
      await new Promise((r) => setTimeout(r, 0));
      f.detectChanges();
    }
  };

  async function open(flush = true) {
    const f = TestBed.createComponent(StackUpdateDialog);
    f.detectChanges();
    if (flush) {
      const request = ctrl.expectOne(PREVIEW_URL);
      expect(request.request.body).toEqual({ updates: [{ ref: REF, remoteDigest: DIGEST }], waitSeconds: 30, keepBackup: false });
      request.flush(plan());
      await settle(f);
    }
    return f;
  }

  async function confirm(f: ComponentFixture<unknown>) {
    q(f, '[data-action="apply"]')!.click();
    await settle(f);
    return ctrl.expectOne(APPLY_URL);
  }

  it('Ziele: je Referenz einmal, nur update_available des Stacks', () => {
    const entry = { id: 'a', name: 'x', stack: 'media', service: 'web', ref: REF, status: 'update_available' as const,
      code: '', managed: true, hints: [], remoteDigest: DIGEST };
    const list: UpdateList = { enabled: true, reason: '', running: false, containers: [
      entry, { ...entry, service: 'api' }, { ...entry, stack: 'other' }, { ...entry, status: 'current', ref: 'x' },
    ] };
    expect(stackUpdateTargets(list, 'media')).toEqual([{ ref: REF, remoteDigest: DIGEST, services: ['web', 'api'] }]);
    expect(stackUpdateTargets({ ...list, enabled: false }, 'media')).toEqual([]);
  });

  it('zeigt Vorschau und schließt nach apply mit der Job-ID; keepBackup ist aus', async () => {
    const f = await open();
    expect(text(f)).toContain('Entwurf weicht');
    expect(text(f)).toContain('solo, Stack other');
    expect(text(f)).toContain('1000 → (leer)');
    expect(text(f)).toContain('kein Datenbackup');
    expect(q<HTMLInputElement>(f, '[data-keep-backup]')!.checked).toBe(false);
    expect(q(f, '#su-name')).toBeNull();
    expect(q(f, '[data-action="apply"]')!.textContent).toContain(de['update.submitAnyway']);
    ctrl.expectNone(APPLY_URL);
    (await confirm(f)).flush({ jobId: JOB }, { status: 202, statusText: 'Accepted' });
    await settle(f);
    expect(close).toHaveBeenCalledWith(expect.objectContaining({ jobId: JOB, plan: expect.objectContaining({ update: true }) }));
    expect(TestBed.inject(StackJobs).kind(JOB)).toBe('update');
    expect(notices()).toContain('noch offen');
  });

  const quiet = () => ({ ...plan(), warnings: [] as string[], services: [{ ...plan().services[0], warnings: [] as string[] }] });

  it('ohne Warnung, ein Image, Entwurf gleich: sofort angewendet', async () => {
    data.draftDiffers = false;
    const f = await open(false);
    ctrl.expectOne(PREVIEW_URL).flush(quiet());
    await settle(f);
    const req = ctrl.expectOne(APPLY_URL);
    expect(req.request.body).toEqual({ confirmNonce: JOB, acknowledged: [] });
    req.flush({ jobId: JOB }, { status: 202, statusText: 'Accepted' });
    await settle(f);
    expect(close).toHaveBeenCalledWith(expect.objectContaining({ jobId: JOB }));
  });

  it.each([
    ['mehrere Images', false, ['nginx:latest', 'redis:latest']],
    ['abweichender Entwurf', true, ['nginx:latest']],
  ])('ohne Warnung, aber %s: Dialog mit „Aktualisieren“', async (_, draftDiffers, refs) => {
    data.draftDiffers = draftDiffers;
    data.targets = refs.map((ref) => ({ ref, remoteDigest: DIGEST, services: ['web'] }));
    const f = await open(false);
    ctrl.expectOne(PREVIEW_URL).flush(quiet());
    await settle(f);
    ctrl.expectNone(APPLY_URL);
    expect(q(f, '[data-action="apply"]')!.textContent!.trim()).toBe(de['update.stack.submit']);
    expect(q(f, '[data-keep-backup]')).not.toBeNull();
    expect(q(f, '#su-wait')).not.toBeNull();
    expect(el(f).querySelectorAll('[data-ref]').length).toBe(refs.length > 1 ? refs.length : 0);
    expect(!!q(f, '[data-draft]')).toBe(draftDiffers);
    expect((await confirm(f)).request.body.acknowledged).toEqual([]);
  });

  it('nur diff_unavailable: Text sichtbar, kein apply ohne Klick, Code erst mit dem Klick bestätigt', async () => {
    data.draftDiffers = false;
    const f = await open(false);
    const body = quiet();
    ctrl.expectOne(PREVIEW_URL).flush({ ...body, services: [{ ...body.services[0], warnings: ['diff_unavailable'] }] });
    await settle(f);
    ctrl.expectNone(APPLY_URL);
    expect(q(f, '[data-warnings]')!.textContent).toContain(de['stacks.warning.diff_unavailable']);
    expect((await confirm(f)).request.body.acknowledged).toEqual(['diff_unavailable']);
  });

  it('„Vorschau neu erstellen“ wendet auch ohne Warnung erst per Klick an', async () => {
    data.draftDiffers = false;
    const f = await open(false);
    ctrl.expectOne(PREVIEW_URL).flush({ error: 'busy' }, { status: 409, statusText: 'Conflict' });
    await settle(f);
    q(f, '[data-action="reload"]')!.click();
    await settle(f);
    ctrl.expectOne(PREVIEW_URL).flush(quiet());
    await settle(f);
    ctrl.expectNone(APPLY_URL);
    expect(q(f, '[data-action="apply"]')!.disabled).toBe(false);
  });

  it('bestätigt die Vereinigung aus Stack- und Dienst-Warnungen', async () => {
    const f = await open(false);
    const body = plan();
    ctrl.expectOne(PREVIEW_URL).flush({
      ...body,
      services: [{ ...body.services[0], warnings: ['rollback_data_compat', 'diff_unavailable', 'shared_tag'] }],
    });
    await settle(f);
    expect((await confirm(f)).request.body.acknowledged).toEqual(['rollback_data_compat', 'diff_unavailable', 'shared_tag']);
  });

  it('writable_layer eines Diensts zeigt die Dateiliste', async () => {
    const f = await open(false);
    const body = plan();
    ctrl.expectOne(PREVIEW_URL).flush({
      ...body,
      services: [{ ...body.services[0], warnings: ['writable_layer'],
        impact: { ...body.services[0].impact, changes: { paths: ['/etc/app.conf'], total: 1, complete: true } } }],
    });
    await settle(f);
    expect(q(f, '[data-warnings]')!.textContent).toContain(de['update.warning.writable_layer']);
    expect(q(f, '[data-layer-paths]')!.textContent).toContain('/etc/app.conf');
  });

  it('ack_required: neue Vorschau, auch ohne Warnung erst per Klick angewendet', async () => {
    data.draftDiffers = false;
    const f = await open();
    (await confirm(f)).flush({ error: 'ack_required' }, { status: 409, statusText: 'Conflict' });
    await settle(f);
    ctrl.expectOne(PREVIEW_URL).flush(quiet());
    await settle(f);
    ctrl.expectNone(APPLY_URL);
    expect(q(f, '[data-ack]')).not.toBeNull();
    expect(notices()).toBe('');
    (await confirm(f)).flush({ error: 'ack_required' }, { status: 409, statusText: 'Conflict' });
    await settle(f);
    ctrl.expectOne(PREVIEW_URL).flush(quiet());
    await settle(f);
    ctrl.expectNone(APPLY_URL);
  });

  it('origin_unverified eines Diensts steht als Text unter den Hinweisen', async () => {
    const f = await open(false);
    const body = plan();
    ctrl.expectOne(PREVIEW_URL).flush({ ...body, services: [{ ...body.services[0], warnings: ['origin_unverified'] }] });
    await settle(f);
    expect(f.nativeElement.querySelector('[data-warnings]').textContent).toContain(de['update.warning.origin_unverified']);
  });

  it('unklarer Ausgang: kein zweites apply, Hinweis bleibt', async () => {
    const f = await open();
    (await confirm(f)).flush({ error: 'helper_unavailable' }, { status: 502, statusText: 'Bad Gateway' });
    await settle(f);
    expect(text(f)).toContain('Prüfe den Stack');
    expect(q(f, '[data-action="apply"]')).toBeNull();
    expect(q(f, '[data-action="reload"]')).toBeNull();
    expect(notices()).toContain('unklar');
  });

  it('403 bei apply: kein Passwort-Dialog, kein Hinweis', async () => {
    const f = await open();
    (await confirm(f)).flush({ error: 'elevation_required' }, { status: 403, statusText: 'Forbidden' });
    await settle(f);
    expect(auth.requestElevation).not.toHaveBeenCalled();
    expect(notices()).toBe('');
    expect(q(f, '[data-action="reload"]')).not.toBeNull();
  });

  it.each([
    [`docker.io/library/nginx@${DIGEST}`, true],
    [`docker.io/library/nginx@sha256:${'e'.repeat(64)}`, false],
    [REF, false],
  ])('image_missing %s: laden nur mit erwartetem Digest', async (ref, loads) => {
    const f = await open(false);
    ctrl.expectOne(PREVIEW_URL).flush({ error: 'image_missing', missingImages: [{ service: 'web', ref }] },
      { status: 422, statusText: 'Unprocessable Entity' });
    await settle(f);
    expect(q(f, 'app-stack-pull-chain') !== null).toBe(loads);
    ctrl.match('/api/docker/images/pull/config');
  });

  it.each([
    ['stack_invalid', 422, 'update.stack.error.stack_invalid'],
    ['stack_storage_invalid', 409, 'update.stack.error.stack_storage_invalid'],
    ['stack_budget_exceeded', 422, 'update.stack.error.stack_budget_exceeded'],
    ['image_missing', 422, 'update.stack.error.image_missing'],
    ['update_unsupported', 422, 'update.stack.error.update_unsupported'],
    ['edit_in_progress', 409, 'update.stack.error.edit_in_progress'],
  ] as const)('%s: eigener Stack-Text', async (code, status, key) => {
    const f = await open(false);
    ctrl.expectOne(PREVIEW_URL).flush({ error: code }, { status, statusText: 'x' });
    await settle(f);
    expect(q(f, '[data-error]')!.textContent).toContain(de[key]);
  });

  it('Vorschau zeigt Env-Dateien, Bind-Pfade und Env-Änderungen ohne Werte', async () => {
    const f = await open(false);
    const body = plan();
    ctrl.expectOne(PREVIEW_URL).flush({
      ...body,
      envFiles: [{ service: 'web', image: 'nginx', path: '/home/ops/secrets/web.env', source: 'policy' }],
      relativeBinds: [{ service: 'web', target: '/data', path: '/home/ops/volumes/web' }],
      services: [{ ...body.services[0], changes: [{ path: 'env.TOKEN', old: '', new: '', sensitive: true, kind: 'changed' }] }],
    });
    await settle(f);
    expect(q(f, '[data-env-files]')!.textContent).toContain('/home/ops/secrets/web.env');
    expect(q(f, '[data-binds]')!.textContent).toContain('/home/ops/volumes/web');
    expect(q(f, '[data-env-visible]')).not.toBeNull();
    expect(q(f, '[data-env-changes]')!.textContent).toContain(de['stacks.preview.changeKind.changed']);
  });

  it('409 conflict: neue Vorschau liest den Prüfstand neu', async () => {
    const f = await open(false);
    ctrl.expectOne(PREVIEW_URL).flush({ error: 'conflict' }, { status: 409, statusText: 'Conflict' });
    await settle(f);
    q(f, '[data-action="reload"]')!.click();
    await settle(f);
    ctrl.expectOne('/api/docker/updates').flush({ enabled: true, reason: '', running: false, containers: [] });
    await settle(f);
    expect(text(f)).toContain('bereits aktuell');
  });

  it('Jobstatus: retag, hints und Rückroll-Meldung des Updates', () => {
    const status = parseStackJobStatus({
      jobId: JOB, kind: 'stack_update', stack: 'media', phase: 'retag', outcome: 'rolled_back', services: [],
      hints: ['tag_restore_failed'], notes: [],
      message: 'Stack wurde nicht aktualisiert, alle Dienste wurden zurückgesetzt. Neue Dienstversionen können Daten in Volumes bereits migriert haben. Prüfe die betroffenen Dienste.',
    }, JOB);
    expect(status.hints).toEqual(['tag_restore_failed']);
    expect(status.dataMayBeMigrated).toBe(true);
  });
});
