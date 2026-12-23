import { provideHttpClient, withInterceptors } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection, signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { MAT_DIALOG_DATA, MatDialogRef } from '@angular/material/dialog';
import { provideRouter } from '@angular/router';
import de from '../../../../i18n/de.json';
import { UpdatePreview } from '../../../core/api/container-update';
import { authInterceptor } from '../../../core/auth/auth.interceptor';
import { AuthService } from '../../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../../core/i18n/locale-messages';
import { LocaleService } from '../../../core/i18n/locale.service';
import { UpdateDialog } from './update-dialog';
import { UpdateNotice } from './update-notice';
import { UpdateStatusView } from './update-status';

const ID = 'a'.repeat(64);
const DIGEST = `sha256:${'d'.repeat(64)}`;
const JOB = 'abcdefghijklmnopqrstuv';
const PREVIEW_URL = `/api/docker/containers/${ID}/update/preview`;
const APPLY_URL = `/api/docker/containers/${ID}/update/apply`;

const plan = (patch: Partial<UpdatePreview> = {}): UpdatePreview => ({
  confirmNonce: 'n', expiresAt: new Date(Date.now() + 120_000).toISOString(), confirmName: 'web', changes: [], adjustments: [],
  impact: {
    downtime: true, willStart: true, writableLayerBytes: 10, writableLayerLost: true,
    anonymousVolumesKept: [{ name: 'vol1', target: '/data' }], anonymousVolumesDetached: null, namedVolumesCreated: [],
    backupName: 'web-dockpit-bak-1', imageVolumesCreated: [],
  },
  warnings: ['rollback_data_compat', 'shared_tag'],
  calls: ['POST /v1.44/images/x/tag'], createBody: {},
  update: {
    ref: 'docker.io/library/nginx:latest', oldImageId: DIGEST, tagImageId: DIGEST, newImageId: DIGEST, remoteDigest: DIGEST,
    sharedTag: { containers: ['web-test'], stacks: ['media'] },
    imageChanges: { user: { old: '1000', new: '' }, envNames: { added: [], changed: ['PATH'], removed: [] } },
  },
  ...patch,
});

describe('Update-Dialog', () => {
  let ctrl: HttpTestingController;
  let close: ReturnType<typeof vi.fn>;
  const auth = { user: signal('admin'), csrf: () => 't', elevated: () => true, canElevate: signal(true),
    refresh: async () => undefined, expire: () => undefined, requestElevation: vi.fn(async () => true),
    elevationRound: () => 0, rejectElevation: () => undefined, renewElevation: (): Promise<boolean> => auth.requestElevation() };

  beforeEach(async () => {
    close = vi.fn();
    auth.requestElevation.mockClear();
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(withInterceptors([authInterceptor])),
        provideHttpClientTesting(),
        provideRouter([{ path: 'settings', children: [] }]),
        { provide: AuthService, useValue: auth },
        { provide: MAT_DIALOG_DATA, useValue: { id: ID, name: 'web', remoteDigest: DIGEST } },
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
  const q = <T extends Element = HTMLButtonElement>(f: ComponentFixture<unknown>, selector: string) =>
    el(f).querySelector<T & HTMLElement>(selector);
  const settle = async (f: ComponentFixture<unknown>) => {
    await new Promise((r) => setTimeout(r, 0));
    f.detectChanges();
  };

  async function open(response: UpdatePreview = plan()) {
    const f = TestBed.createComponent(UpdateDialog);
    f.detectChanges();
    const req = ctrl.expectOne(PREVIEW_URL);
    expect(req.request.body).toEqual({ remoteDigest: DIGEST, waitSeconds: 30, keepBackup: false });
    req.flush(response);
    await settle(f);
    return f;
  }

  async function confirm(f: ComponentFixture<unknown>) {
    q(f, '[data-action="apply"]')!.click();
    await settle(f);
    return ctrl.expectOne(APPLY_URL);
  }

  it('zeigt Auswirkungen, Warnungen und Image-Änderungen; keepBackup ist aus', async () => {
    const f = await open();
    expect(text(f)).toContain('Ausfall');
    expect(text(f)).toContain('/data · vol1');
    expect(text(f)).toContain('web-test, Stack media');
    expect(text(f)).toContain('1000 → (leer)');
    expect(text(f)).toContain('Geändert: PATH');
    expect(text(f)).toContain('kein Datenbackup');
    expect(q<HTMLInputElement>(f, '[data-keep-backup]')!.checked).toBe(false);
    expect(q(f, '#ud-name')).toBeNull();
    expect(q(f, '[data-action="apply"]')!.textContent).toContain(de['update.submitAnyway']);
    ctrl.expectNone(APPLY_URL);
  });

  it('ohne Warnung wird nach der Vorschau sofort angewendet, ohne Sicherung', async () => {
    await open(plan({ warnings: [] }));
    const req = ctrl.expectOne(APPLY_URL);
    expect(req.request.body).toEqual({ confirmNonce: 'n', acknowledged: [] });
  });

  it('bestätigt jeden Warncode, auch unbekannte', async () => {
    const f = await open(plan({ warnings: ['shared_tag', 'writable_layer', 'neu_unbekannt'] }));
    expect((await confirm(f)).request.body).toEqual(
      { confirmNonce: 'n', acknowledged: ['shared_tag', 'writable_layer', 'neu_unbekannt'] });
  });

  it('„Vorschau neu erstellen“ wendet auch ohne Warnung erst per Klick an', async () => {
    const f = TestBed.createComponent(UpdateDialog);
    f.detectChanges();
    ctrl.expectOne(PREVIEW_URL).flush({ error: 'busy' }, { status: 409, statusText: 'Conflict' });
    await settle(f);
    q(f, '[data-action="reload"]')!.click();
    ctrl.expectOne(PREVIEW_URL).flush(plan({ warnings: [] }));
    await settle(f);
    ctrl.expectNone(APPLY_URL);
    expect((await confirm(f)).request.body.acknowledged).toEqual([]);
  });

  it.each([[[]], [['shared_tag']]])(
    '„Vorschau neu erstellen“ nach geänderter Option (erst %j) wendet nie ohne Klick an', async (first) => {
      const f = await open(plan({ warnings: first.length ? first : ['shared_tag'] }));
      q(f, '[data-keep-backup]')!.click();
      await settle(f);
      q(f, '[data-action="reload"]')!.click();
      ctrl.expectOne(PREVIEW_URL).flush(plan({ warnings: [] }));
      await settle(f);
      ctrl.expectNone(APPLY_URL);
      expect(q(f, '[data-action="apply"]')!.textContent).toContain(de['update.submit']);
      expect((await confirm(f)).request.body).toEqual({ confirmNonce: 'n', acknowledged: [] });
    });

  it.each([
    [{ paths: 'x', total: 1, complete: true }],
    [{ paths: [1], total: 1, complete: true }],
    [{ paths: Array(51).fill('a'), total: 51, complete: true }],
    [{ paths: [], total: '1', complete: true }],
    [null],
  ])('impact.changes in falscher Form: keine Vorschau, nichts wird angewendet (%#)', async (changes) => {
    const base = plan({ warnings: [] });
    const f = await open({ ...base, impact: { ...base.impact, changes: changes as never } });
    ctrl.expectNone(APPLY_URL);
    expect(q(f, '[data-action="apply"]')).toBeNull();
    expect(q(f, '[data-error]')!.textContent).toContain(de['errors.unknown']);
    expect(q(f, '[data-action="reload"]')).not.toBeNull();
  });

  it.each([['registry_auth_failed', true], ['registry_unreachable', false]])(
    'check_stale mit %s: Link zu den Einstellungen %s, er schließt den Dialog', async (code, linked) => {
      const f = TestBed.createComponent(UpdateDialog);
      f.detectChanges();
      ctrl.expectOne(PREVIEW_URL).flush({ error: 'check_stale', code }, { status: 409, statusText: 'Conflict' });
      await settle(f);
      const link = q<HTMLAnchorElement>(f, 'a[href="/settings"]');
      expect(!!link).toBe(linked);
      link?.click();
      expect(close).toHaveBeenCalledTimes(linked ? 1 : 0);
    });

  it('rollback_data_compat steht zuerst, origin_unverified direkt dahinter', async () => {
    const f = await open(plan({ warnings: ['shared_tag', 'origin_unverified', 'rollback_data_compat'] }));
    const items = [...el(f).querySelectorAll('[data-warnings] > li')].map((li) => li.textContent!.trim());
    expect(items[0]).toBe(de['update.warning.rollback_data_compat']);
    expect(items[1]).toBe(de['update.warning.origin_unverified']);
  });

  it.each([[[]], [['shared_tag']]])('ack_required: neue Vorschau mit %j, angewendet erst per Klick', async (warnings) => {
    const f = await open();
    (await confirm(f)).flush({ error: 'ack_required' }, { status: 409, statusText: 'Conflict' });
    await settle(f);
    ctrl.expectOne(PREVIEW_URL).flush(plan({ warnings, confirmNonce: 'm' }));
    await settle(f);
    ctrl.expectNone(APPLY_URL);
    expect(q(f, '[data-ack]')!.textContent).toContain(de['errors.ack_required']);
    expect(q(f, '[data-action="apply"]')!.textContent).toContain(
      de[warnings.length ? 'update.submitAnyway' : 'update.submit']);
    expect((await confirm(f)).request.body).toEqual({ confirmNonce: 'm', acknowledged: warnings });
  });

  it.each([
    [{ paths: ['/etc/<img src=x>'], total: 3, complete: true }, 'Betroffene Einträge: 3'],
    [{ paths: [], total: 0, complete: false }, de['update.layer.incomplete']],
    // Pfadgrenze des Plans erschöpft: leere Liste, Anzahl gilt.
    [{ paths: [], total: 7, complete: true }, de['update.layer.total'].replace('{total}', '7')],
  ])('writable_layer: Dateiliste nur als Text (%j)', async (changes, summary) => {
    const base = plan({ warnings: ['writable_layer'] });
    const f = await open({ ...base, impact: { ...base.impact, changes } });
    expect(q(f, '[data-layer-summary]')!.textContent!.trim()).toBe(summary);
    expect(q(f, 'img')).toBeNull();
    expect(q(f, '[data-layer-paths]')?.textContent?.trim()).toBe(changes.paths[0]);
    expect(!!q(f, '[data-layer-shown]')).toBe(changes.complete);
  });

  it('origin_unverified steht als Text unter den Hinweisen', async () => {
    const f = await open({ ...plan(), warnings: ['origin_unverified'] });
    expect(q(f, '[data-warnings]')!.textContent).toContain(de['update.warning.origin_unverified']);
  });

  it('verlangt nach geänderter Option eine neue Vorschau', async () => {
    const f = await open();
    q(f, '[data-keep-backup]')!.click();
    await settle(f);
    expect(q(f, '[data-action="apply"]')!.disabled).toBe(true);
    q(f, '[data-action="reload"]')!.click();
    const req = ctrl.expectOne(PREVIEW_URL);
    expect(req.request.body.keepBackup).toBe(true);
    req.flush(plan());
  });

  it('wendet nach „Trotzdem aktualisieren“ an und zeigt Ergebnis samt Hinweis', async () => {
    const f = await open();
    (await confirm(f)).flush({ jobId: JOB }, { status: 202, statusText: 'Accepted' });
    await new Promise((r) => setTimeout(r, 10));
    ctrl.expectOne(`/api/docker/edit-jobs/${JOB}`).flush({
      jobId: JOB, outcome: 'rolled_back', message: 'Der alte Container läuft wieder.', hints: ['tag_restore_failed'], steps: [],
    });
    await settle(f);
    expect(text(f)).toContain('Dockpit hat den alten Container wiederhergestellt.');
    expect(text(f)).toContain('Der Tag zeigt noch auf das neue Image');
    expect(notices()).toContain('web:');
  });

  it('meldet 502 nach apply als unklar und wiederholt nicht', async () => {
    const f = await open();
    (await confirm(f)).flush({ error: 'docker_error' }, { status: 502, statusText: 'Bad Gateway' });
    await settle(f);
    expect(text(f)).toContain('ist unklar');
    expect(q(f, '[data-action="reload"]')).toBeNull();
    expect(q(f, '[data-action="apply"]')).toBeNull();
    expect(notices()).toContain('unklar');
  });

  it('meldet image_missing bei apply und bietet nur eine neue Vorschau an', async () => {
    const f = await open();
    (await confirm(f)).flush({ error: 'image_missing', pullRef: `docker.io/library/nginx@${DIGEST}` },
      { status: 422, statusText: 'Unprocessable' });
    await settle(f);
    expect(q(f, '[data-error]')!.textContent).toContain(de['errors.image_missing']);
    expect(q(f, '[data-action="reload"]')!.textContent).toContain('Vorschau neu erstellen');
    expect(q(f, '[data-action="apply"]')).toBeNull();
    ctrl.expectNone(APPLY_URL);
  });

  it('lädt kein Image mit fremdem Digest', async () => {
    const f = TestBed.createComponent(UpdateDialog);
    f.detectChanges();
    ctrl.expectOne(PREVIEW_URL).flush({ error: 'image_missing', pullRef: `docker.io/library/nginx@sha256:${'f'.repeat(64)}` },
      { status: 422, statusText: 'Unprocessable' });
    await settle(f);
    expect(q(f, 'app-image-pull')).toBeNull();
    expect(q(f, '[data-action="reload"]')).not.toBeNull();
  });

  it('behält den Hinweis zu einem anderen Container', async () => {
    TestBed.inject(UpdateNotice).set('b'.repeat(64), 'A ist unklar');
    const f = await open();
    (await confirm(f)).flush({ jobId: JOB }, { status: 202, statusText: 'Accepted' });
    await new Promise((r) => setTimeout(r, 10));
    ctrl.expectOne(`/api/docker/edit-jobs/${JOB}`).flush({ jobId: JOB, outcome: 'applied', message: '', steps: [] });
    await settle(f);
    expect(notices()).toBe('A ist unklar');
  });

  it('öffnet bei 403 auf apply keinen Dialog und wiederholt nicht', async () => {
    const f = await open();
    (await confirm(f)).flush({ error: 'elevation_required' }, { status: 403, statusText: 'Forbidden' });
    await settle(f);
    ctrl.expectNone(APPLY_URL);
    expect(auth.requestElevation).not.toHaveBeenCalled();
    expect(q(f, '[data-action="reload"]')).not.toBeNull();
  });

  it('bietet bei 403 beim Polling den Verwaltungszugriff an', async () => {
    const f = await open();
    (await confirm(f)).flush({ jobId: JOB }, { status: 202, statusText: 'Accepted' });
    await new Promise((r) => setTimeout(r, 10));
    ctrl.expectOne(`/api/docker/edit-jobs/${JOB}`).flush({ error: 'elevation_required' }, { status: 403, statusText: 'Forbidden' });
    await settle(f);
    expect(auth.requestElevation).not.toHaveBeenCalled();
    q(f, '[data-action="elevate"]')!.click();
    await new Promise((r) => setTimeout(r, 10));
    expect(auth.requestElevation).toHaveBeenCalledOnce();
    ctrl.expectOne(`/api/docker/edit-jobs/${JOB}`).flush({ jobId: JOB, outcome: 'applied', message: '', steps: [] });
    await settle(f);
    expect(text(f)).toContain('Dockpit hat den Container aktualisiert.');
    expect(notices()).toBe('');
  });

  it('lädt bei image_missing mit pullRef zuerst das Image; image_present zählt als Erfolg', async () => {
    const f = TestBed.createComponent(UpdateDialog);
    f.detectChanges();
    const pullRef = `docker.io/library/nginx@${DIGEST}`;
    ctrl.expectOne(PREVIEW_URL).flush({ error: 'image_missing', pullRef }, { status: 422, statusText: 'Unprocessable' });
    await settle(f);
    await settle(f);
    ctrl.expectOne('/api/docker/images/pull/config').flush({ enabled: true, registries: ['docker.io'] });
    await settle(f);
    const pull = ctrl.expectOne('/api/docker/images/pull');
    expect(pull.request.body).toEqual({ ref: pullRef });
    pull.flush({ error: 'image_present' }, { status: 409, statusText: 'Conflict' });
    await settle(f);
    ctrl.expectOne(PREVIEW_URL).flush({ error: 'no_update' }, { status: 422, statusText: 'Unprocessable' });
    await settle(f);
    expect(text(f)).toContain('bereits aktuell');
  });

  it('liest nach einem Konflikt den Digest neu', async () => {
    const f = TestBed.createComponent(UpdateDialog);
    f.detectChanges();
    ctrl.expectOne(PREVIEW_URL).flush({ error: 'conflict' }, { status: 409, statusText: 'Conflict' });
    await settle(f);
    q(f, '[data-action="reload"]')!.click();
    const next = `sha256:${'e'.repeat(64)}`;
    ctrl.expectOne('/api/docker/updates').flush({ enabled: true, reason: '', running: false, containers: [{
      id: ID, name: 'web', stack: '', service: '', ref: 'x', status: 'update_available', code: '', managed: true, hints: [], remoteDigest: next,
    }] });
    await settle(f);
    expect(ctrl.expectOne(PREVIEW_URL).request.body.remoteDigest).toBe(next);
  });

  it('nennt Label-Befunde des neuen Images', async () => {
    const f = TestBed.createComponent(UpdateDialog);
    f.detectChanges();
    ctrl.expectOne(PREVIEW_URL).flush({ error: 'policy_violation', violations: [{ code: 'label_privileged', path: 'labels.traefik.enable' }] },
      { status: 422, statusText: 'Unprocessable' });
    await settle(f);
    expect(text(f)).toContain('traefik.enable');
    expect(q(f, '[data-action="reload"]')).toBeNull();
  });

  it('bietet „Aktualisieren“ nur bei verfügbarem Update ohne Stack', () => {
    const f = TestBed.createComponent(UpdateStatusView);
    const entry = { id: ID, name: 'web', stack: '', service: '', ref: 'x', status: 'update_available' as const, code: '', managed: true, hints: [], remoteDigest: DIGEST };
    f.componentRef.setInput('canUpdate', true);
    for (const [patch, shown] of [[{}, true], [{ status: 'current' as const }, false], [{ stack: 'media' }, false], [{ managed: false }, false]] as const) {
      f.componentRef.setInput('update', { ...entry, ...patch });
      f.detectChanges();
      expect(!!q(f, '[data-action="update"]')).toBe(shown);
    }
  });
});
