import { HttpErrorResponse, provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { firstValueFrom } from 'rxjs';
import { ContainerRemoveService } from './container-remove.service';

describe('ContainerRemoveService', () => {
  let api: ContainerRemoveService;
  let ctrl: HttpTestingController;

  beforeEach(() => {
    TestBed.configureTestingModule({
      providers: [provideZonelessChangeDetection(), provideHttpClient(), provideHttpClientTesting()],
    });
    api = TestBed.inject(ContainerRemoveService);
    ctrl = TestBed.inject(HttpTestingController);
  });

  afterEach(() => ctrl.verify());

  it('preview: POST ohne Body, ID im Pfad kodiert', async () => {
    const result = firstValueFrom(api.preview('../a?b#c'));
    const req = ctrl.expectOne({ method: 'POST', url: '/api/docker/containers/..%2Fa%3Fb%23c/remove/preview' });
    expect(req.request.body).toBeNull();
    req.flush({ confirmName: 'web' });
    await expect(result).resolves.toMatchObject({ confirmName: 'web' });
  });

  it('remove: nur Nonce und Name im Body, 204 ohne Body', async () => {
    const extra = { confirmNonce: 'n', confirmName: 'web', force: true } as unknown as { confirmNonce: string; confirmName: string };
    const result = firstValueFrom(api.remove('abc', extra));
    const req = ctrl.expectOne({ method: 'POST', url: '/api/docker/containers/abc/remove' });
    expect(req.request.body).toEqual({ confirmNonce: 'n', confirmName: 'web' });
    req.flush(null, { status: 204, statusText: 'No Content' });
    await expect(result).resolves.toBeUndefined();
  });

  it('remove: Fehler kommen als HttpErrorResponse mit JSON-Körper', async () => {
    const result = firstValueFrom(api.remove('abc', { confirmNonce: 'n', confirmName: 'web' }));
    ctrl.expectOne('/api/docker/containers/abc/remove')
      .flush({ error: 'busy' }, { status: 409, statusText: 'Conflict', headers: { 'Retry-After': '2' } });
    const err = await result.catch((e: unknown) => e);
    expect(err).toBeInstanceOf(HttpErrorResponse);
    expect((err as HttpErrorResponse).error).toEqual({ error: 'busy' });
    expect((err as HttpErrorResponse).headers.get('Retry-After')).toBe('2');
  });
});
