import { HttpErrorResponse, provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { NO_ELEVATION_PROMPT } from '../auth/auth.interceptor';
import { StackInputError, StackResponseError } from './stack';
import { JOB_ID, LIST, MEDIA_DETAIL, REV_A } from './stack.fixtures';
import { StackService } from './stack.service';

describe('StackService', () => {
  let api: StackService;
  let ctrl: HttpTestingController;
  const flushTick = () => new Promise((r) => setTimeout(r));

  beforeEach(() => {
    TestBed.configureTestingModule({
      providers: [provideZonelessChangeDetection(), provideHttpClient(), provideHttpClientTesting()],
    });
    api = TestBed.inject(StackService);
    ctrl = TestBed.inject(HttpTestingController);
  });

  afterEach(() => ctrl.verify());

  it('list und status: GET mit geprüfter Antwort', async () => {
    const list = api.list();
    ctrl.expectOne({ method: 'GET', url: '/api/docker/stacks' }).flush(LIST);
    await expect(list).resolves.toMatchObject({ unmanagedProjects: ['nextcloud', 'immich'] });

    const status = api.status('media');
    ctrl.expectOne({ method: 'GET', url: '/api/docker/stacks/media/status' }).flush(LIST.stacks[0]);
    await expect(status).resolves.toMatchObject({ name: 'media' });
  });

  it('get: Entwurf; falsche Form → StackResponseError', async () => {
    const ok = api.get('media');
    ctrl.expectOne({ method: 'GET', url: '/api/docker/stacks/media' }).flush(MEDIA_DETAIL);
    await expect(ok).resolves.toMatchObject({ draft: { revision: REV_A } });

    const bad = api.get('media');
    ctrl.expectOne('/api/docker/stacks/media').flush({ name: 'media', state: 'weird' });
    await expect(bad).rejects.toBeInstanceOf(StackResponseError);
  });

  it('save: PUT mit yaml und baseRevision, sonst nichts', async () => {
    const result = api.save('media', 'services: {}\n', REV_A);
    const req = ctrl.expectOne({ method: 'PUT', url: '/api/docker/stacks/media' });
    expect(req.request.body).toEqual({ yaml: 'services: {}\n', baseRevision: REV_A });
    req.flush({ revision: REV_A, findings: [{ code: 'version_obsolete', path: 'version', line: 1, column: 1 }] });
    await expect(result).resolves.toMatchObject({ findings: [{ code: 'version_obsolete' }] });
  });

  it('validate: POST nur mit yaml', async () => {
    const result = api.validate('media', 'x: 1\n');
    const req = ctrl.expectOne({ method: 'POST', url: '/api/docker/stacks/media/validate' });
    expect(req.request.body).toEqual({ yaml: 'x: 1\n' });
    req.flush({ valid: true, findings: [], missingImages: [] });
    await expect(result).resolves.toEqual({ valid: true, findings: [], missingImages: [] });
  });

  it('preview, apply, discard: nur die vertraglichen Felder im Body', async () => {
    const extra = { revision: REV_A, waitSeconds: 30, keepBackup: false, yaml: 'nie' } as never;
    void api.preview('media', extra).catch(() => undefined);
    const preview = ctrl.expectOne({ method: 'POST', url: '/api/docker/stacks/media/preview' });
    expect(preview.request.body).toEqual({ revision: REV_A, waitSeconds: 30, keepBackup: false });
    preview.flush({});

    const apply = api.apply('media', { confirmNonce: 'n'.repeat(22), confirmName: 'media', force: 1 } as never);
    const applyReq = ctrl.expectOne({ method: 'POST', url: '/api/docker/stacks/media/apply' });
    expect(applyReq.request.body).toEqual({ confirmNonce: 'n'.repeat(22), confirmName: 'media' });
    applyReq.flush({ jobId: JOB_ID }, { status: 202, statusText: 'Accepted' });
    await expect(apply).resolves.toEqual({ jobId: JOB_ID });

    void api.discardPreview('media').catch(() => undefined);
    const dp = ctrl.expectOne({ method: 'POST', url: '/api/docker/stacks/media/discard/preview' });
    expect(dp.request.body).toBeNull();
    dp.flush({});

    const discard = api.discard('media', { confirmNonce: 'n'.repeat(22), confirmName: 'media' });
    ctrl.expectOne({ method: 'POST', url: '/api/docker/stacks/media/discard' }).flush(null, { status: 204, statusText: 'No Content' });
    await expect(discard).resolves.toBeUndefined();
  });

  it('job: GET ohne Erhöhungsdialog (HttpContext-Flag)', async () => {
    const job = api.job(JOB_ID);
    const req = ctrl.expectOne({ method: 'GET', url: `/api/docker/stack-jobs/${JOB_ID}` });
    expect(req.request.context.get(NO_ELEVATION_PROMPT)).toBe(true);
    req.flush({ jobId: JOB_ID, kind: 'stack', stack: 'media', phase: 'prepared', outcome: null, services: [], code: '', step: '', notes: [] });
    await expect(job).resolves.toMatchObject({ phase: 'prepared' });
  });

  it.each(['new/../x', 'Media', '', 'a-dockpit-bak-1', 'a?b'])('ungültiger Name %j: keine Anfrage', async (name) => {
    await expect(api.get(name)).rejects.toBeInstanceOf(StackInputError);
    await expect(api.save(name, '', '')).rejects.toBeInstanceOf(StackInputError);
    await flushTick();
    ctrl.expectNone(() => true);
  });

  it('ungültige Job-ID: keine Anfrage', async () => {
    await expect(api.job('../x')).rejects.toBeInstanceOf(StackInputError);
    ctrl.expectNone(() => true);
  });

  it('Fehler kommen als HttpErrorResponse mit Körper', async () => {
    const result = api.save('media', 'x', REV_A);
    ctrl.expectOne('/api/docker/stacks/media').flush({ error: 'stack_revision_conflict' }, { status: 409, statusText: 'Conflict' });
    const err = await result.catch((e: unknown) => e);
    expect(err).toBeInstanceOf(HttpErrorResponse);
    expect((err as HttpErrorResponse).error).toEqual({ error: 'stack_revision_conflict' });
  });
});
