import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { ApiService } from './api.service';

describe('ApiService', () => {
  let api: ApiService;
  let ctrl: HttpTestingController;

  beforeEach(() => {
    TestBed.configureTestingModule({
      providers: [provideZonelessChangeDetection(), provideHttpClient(), provideHttpClientTesting()],
    });
    api = TestBed.inject(ApiService);
    ctrl = TestBed.inject(HttpTestingController);
  });

  afterEach(() => ctrl.verify());

  it('kodiert die Container-ID in Aktions-URLs', async () => {
    const done = api.containerAction('../a/b?c#d', 'stop');
    ctrl.expectOne('/api/docker/containers/..%2Fa%2Fb%3Fc%23d/stop').flush(null);
    await expect(done).resolves.toBeUndefined();
  });

  it('containerStatsFor lässt fehlgeschlagene Container aus', async () => {
    const all = api.containerStatsFor(['a', 'b']);
    ctrl.expectOne('/api/docker/containers/a/stats').flush({ cpuPercent: 1, memUsageBytes: 2, memLimitBytes: 3 });
    ctrl.expectOne('/api/docker/containers/b/stats').flush({ error: 'not_found' }, { status: 404, statusText: 'Not Found' });
    await expect(all).resolves.toEqual({ a: { cpuPercent: 1, memUsageBytes: 2, memLimitBytes: 3 } });
  });

  it('kodiert die Container-ID in Stats-URLs', () => {
    api.containerStats('a/b').subscribe();
    ctrl.expectOne('/api/docker/containers/a%2Fb/stats').flush({});
  });
});
