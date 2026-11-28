import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { firstValueFrom, map, toArray } from 'rxjs';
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
    await expect(done).resolves.toBeNull();
  });

  it('meldet einen ungeprüften Start (200 {"result":"unverified"}), sonst null', async () => {
    const unverified = api.containerAction('abc', 'start');
    ctrl.expectOne('/api/docker/containers/abc/start').flush({ result: 'unverified' });
    await expect(unverified).resolves.toBe('unverified');
    const other = api.containerAction('abc', 'restart');
    ctrl.expectOne('/api/docker/containers/abc/restart').flush({ result: 'something' });
    await expect(other).resolves.toBeNull();
  });

  it('containerStatsFor lässt fehlgeschlagene Container aus', async () => {
    const all = firstValueFrom(api.containerStatsFor(['a', 'b']).pipe(toArray(), map(Object.fromEntries)));
    ctrl.expectOne('/api/docker/containers/a/stats').flush({ cpuPercent: 1, memUsageBytes: 2, memLimitBytes: 3 });
    ctrl.expectOne('/api/docker/containers/b/stats').flush({ error: 'not_found' }, { status: 404, statusText: 'Not Found' });
    await expect(all).resolves.toEqual({ a: { cpuPercent: 1, memUsageBytes: 2, memLimitBytes: 3 } });
  });

  it('begrenzt parallele Statistik-Abfragen und lädt danach weitere Container', async () => {
    const all = firstValueFrom(api.containerStatsFor(['a', 'b', 'c', 'd', 'e']).pipe(toArray(), map(Object.fromEntries)));
    const url = (id: string) => `/api/docker/containers/${id}/stats`;
    const stats = { cpuPercent: 1, memUsageBytes: 2, memLimitBytes: 3 };
    ctrl.expectNone(url('e'));

    const first = ['a', 'b', 'c', 'd'].map((id) => ctrl.expectOne(url(id)));
    first[0].flush(stats);
    ctrl.expectOne(url('e')).flush(stats);
    first.slice(1).forEach((request) => request.flush(stats));

    await expect(all).resolves.toEqual({ a: stats, b: stats, c: stats, d: stats, e: stats });
  });

  it('kodiert die Container-ID in Stats-URLs', () => {
    api.containerStats('a/b').subscribe();
    ctrl.expectOne('/api/docker/containers/a%2Fb/stats').flush({});
  });
});
