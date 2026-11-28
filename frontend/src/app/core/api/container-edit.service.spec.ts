import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { firstValueFrom } from 'rxjs';
import { ContainerEditService, EDIT_JOB_POLL_MS } from './container-edit.service';
import { EditJobStatus } from './edit-spec';

describe('ContainerEditService', () => {
  let api: ContainerEditService;
  let ctrl: HttpTestingController;

  function status(outcome: EditJobStatus['outcome']): EditJobStatus {
    return { jobId: 'job', containerId: 'c', name: 'web', phase: 'prepared', outcome, newId: null, steps: [], message: '' };
  }

  beforeEach(() => {
    TestBed.configureTestingModule({
      providers: [provideZonelessChangeDetection(), provideHttpClient(), provideHttpClientTesting()],
    });
    api = TestBed.inject(ContainerEditService);
    ctrl = TestBed.inject(HttpTestingController);
  });

  afterEach(() => {
    vi.useRealTimers();
    ctrl.verify();
  });

  it('inspect kodiert die Container-ID im Pfad', async () => {
    const result = firstValueFrom(api.inspect('../a?b#c'));
    const req = ctrl.expectOne('/api/docker/containers/..%2Fa%3Fb%23c/edit');
    expect(req.request.method).toBe('GET');
    req.flush({ id: 'full', editable: false, spec: null, violations: [] });
    await expect(result).resolves.toMatchObject({ id: 'full', editable: false });
  });

  it('preview hängt den Spec-Rohtext unverändert an den Body an', async () => {
    const rawSpec = '{\n  "image": "nginx:2",\n  "image": "dup"\n}';
    const result = firstValueFrom(api.preview('full-id', { revision: 'rev', keepBackup: true, waitSeconds: 45 }, rawSpec));
    const req = ctrl.expectOne({ method: 'POST', url: '/api/docker/containers/full-id/edit/preview' });
    expect(req.request.body).toBe(`{"revision":"rev","keepBackup":true,"waitSeconds":45,"spec":${rawSpec}}`);
    expect(req.request.headers.get('Content-Type')).toBe('application/json');
    req.flush({ confirmName: 'web' });
    await expect(result).resolves.toMatchObject({ confirmName: 'web' });
  });

  it('apply sendet nur Nonce und Namen', async () => {
    const result = firstValueFrom(api.apply('full-id', { confirmNonce: 'n', confirmName: 'web' }));
    const req = ctrl.expectOne({ method: 'POST', url: '/api/docker/containers/full-id/edit/apply' });
    expect(req.request.body).toEqual({ confirmNonce: 'n', confirmName: 'web' });
    req.flush({ jobId: 'job' });
    await expect(result).resolves.toEqual({ jobId: 'job' });
  });

  it('createPreview: start und waitSeconds vorn, Spec als Rohtext, ohne revision/keepBackup', async () => {
    const rawSpec = '{"name":"neu","image":"nginx:1"}';
    const result = firstValueFrom(api.createPreview({ start: false, waitSeconds: 20 }, rawSpec));
    const req = ctrl.expectOne({ method: 'POST', url: '/api/docker/containers/create/preview' });
    expect(req.request.body).toBe(`{"start":false,"waitSeconds":20,"spec":${rawSpec}}`);
    expect(req.request.headers.get('Content-Type')).toBe('application/json');
    req.flush({ confirmName: 'neu' });
    await expect(result).resolves.toMatchObject({ confirmName: 'neu' });
  });

  it('createApply ohne Vorlage: nur Nonce und Name', async () => {
    const result = firstValueFrom(api.createApply({ confirmNonce: 'n', confirmName: 'neu' }));
    const req = ctrl.expectOne({ method: 'POST', url: '/api/docker/containers/create/apply' });
    expect(req.request.body).toEqual({ confirmNonce: 'n', confirmName: 'neu' });
    req.flush({ jobId: 'job' });
    await expect(result).resolves.toEqual({ jobId: 'job' });
  });

  it('createApply beim Duplizieren sendet duplicateOf (volle ID)', () => {
    const id = 'ab'.repeat(32);
    api.createApply({ confirmNonce: 'n', confirmName: 'neu', duplicateOf: id }).subscribe();
    const req = ctrl.expectOne({ method: 'POST', url: '/api/docker/containers/create/apply' });
    expect(req.request.body).toEqual({ confirmNonce: 'n', confirmName: 'neu', duplicateOf: id });
    req.flush({ jobId: 'job' });
  });

  it.each(['web', 'AB'.repeat(32), 'ab'.repeat(31)])('createApply lässt ungültiges duplicateOf (%s) weg', (dup) => {
    api.createApply({ confirmNonce: 'n', confirmName: 'neu', duplicateOf: dup }).subscribe();
    const req = ctrl.expectOne({ method: 'POST', url: '/api/docker/containers/create/apply' });
    expect(req.request.body).toEqual({ confirmNonce: 'n', confirmName: 'neu' });
    req.flush({ jobId: 'job' });
  });

  it('watchJob fragt bis zum Ergebnis ab und endet dann', () => {
    vi.useFakeTimers();
    const seen: EditJobStatus[] = [];
    let done = false;
    api.watchJob('a/b').subscribe({ next: (job) => seen.push(job), complete: () => (done = true) });
    vi.advanceTimersByTime(0);
    ctrl.expectOne({ method: 'GET', url: '/api/docker/edit-jobs/a%2Fb' }).flush(status(null));
    expect(done).toBe(false);
    vi.advanceTimersByTime(EDIT_JOB_POLL_MS);
    ctrl.expectOne('/api/docker/edit-jobs/a%2Fb').flush(status('applied'));
    expect(seen.map((job) => job.outcome)).toEqual([null, 'applied']);
    expect(done).toBe(true);
    vi.advanceTimersByTime(EDIT_JOB_POLL_MS * 3);
    ctrl.expectNone('/api/docker/edit-jobs/a%2Fb');
  });
});
