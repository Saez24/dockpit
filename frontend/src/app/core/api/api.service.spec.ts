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

  it('kodiert die Container-ID in Aktions-URLs', () => {
    api.containerAction('../a/b?c#d', 'stop').subscribe();
    ctrl.expectOne('/api/docker/containers/..%2Fa%2Fb%3Fc%23d/stop').flush(null);
  });

  it('kodiert die Container-ID in Stats-URLs', () => {
    api.containerStats('a/b').subscribe();
    ctrl.expectOne('/api/docker/containers/a%2Fb/stats').flush({});
  });
});
