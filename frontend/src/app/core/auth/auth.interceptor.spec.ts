import { HttpClient, HttpContext, HttpErrorResponse, provideHttpClient, withInterceptors } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection, signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { Router } from '@angular/router';
import { firstValueFrom } from 'rxjs';
import { authInterceptor, isOwnApi, isPublicApi, NO_ELEVATION_PROMPT } from './auth.interceptor';
import { AuthService } from './auth.service';

/** Nur die Teile von AuthService, die der Interceptor benutzt. */
class FakeAuth {
  readonly token = signal('tok-123');
  readonly isElevated = signal(false);
  readonly csrf = () => this.token();
  readonly elevated = () => this.isElevated();
  readonly refresh = vi.fn(async () => undefined);
  readonly expire = vi.fn();
  readonly requestElevation = vi.fn(async () => true);
}

describe('authInterceptor', () => {
  let http: HttpClient;
  let ctrl: HttpTestingController;
  let auth: FakeAuth;
  let router: { navigate: ReturnType<typeof vi.fn> };

  beforeEach(() => {
    auth = new FakeAuth();
    router = { navigate: vi.fn() };
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(withInterceptors([authInterceptor])),
        provideHttpClientTesting(),
        { provide: AuthService, useValue: auth },
        { provide: Router, useValue: router },
      ],
    });
    http = TestBed.inject(HttpClient);
    ctrl = TestBed.inject(HttpTestingController);
  });

  afterEach(() => ctrl.verify());

  describe('CSRF-Header', () => {
    it('hängt das Token an schreibende Requests an die eigene API', () => {
      http.post('/api/docker/containers/abc/stop', null).subscribe();
      const req = ctrl.expectOne('/api/docker/containers/abc/stop');
      expect(req.request.headers.get('X-CSRF-Token')).toBe('tok-123');
      req.flush(null);
    });

    it.each(['PUT', 'PATCH', 'DELETE'])('setzt das Token auch bei %s', (method) => {
      http.request(method, '/api/x', { body: {} }).subscribe();
      const req = ctrl.expectOne('/api/x');
      expect(req.request.headers.get('X-CSRF-Token')).toBe('tok-123');
      req.flush(null);
    });

    it('setzt kein Token bei GET', () => {
      http.get('/api/system/static').subscribe();
      const req = ctrl.expectOne('/api/system/static');
      expect(req.request.headers.has('X-CSRF-Token')).toBe(false);
      req.flush({});
    });

    it.each([
      'https://evil.example/api/docker/containers/abc/stop',
      'http://127.0.0.1:8080/api/auth/logout',
      '//evil.example/api/auth/logout',
      '/\\evil.example/api/auth/logout',
      '/assets/upload',
      'api/auth/logout',
      '/apix/auth/logout',
    ])('setzt kein Token an fremde oder nicht-API-URL %s', (url) => {
      http.post(url, null).subscribe();
      const req = ctrl.expectOne(url);
      expect(req.request.headers.has('X-CSRF-Token')).toBe(false);
      req.flush(null);
    });

    it('setzt keinen leeren Header, solange kein Token bekannt ist', () => {
      auth.token.set('');
      http.post('/api/auth/login', {}).subscribe();
      const req = ctrl.expectOne('/api/auth/login');
      expect(req.request.headers.has('X-CSRF-Token')).toBe(false);
      req.flush({});
    });
  });

  describe('401 Session abgelaufen', () => {
    it('beendet die Session und leitet zum Login', async () => {
      const res = firstValueFrom(http.get('/api/docker/containers'));
      ctrl.expectOne('/api/docker/containers').flush({ error: 'unauthorized' }, { status: 401, statusText: 'Unauthorized' });
      await expect(res).rejects.toBeInstanceOf(HttpErrorResponse);
      expect(auth.expire).toHaveBeenCalledOnce();
      expect(router.navigate).toHaveBeenCalledWith(['/login']);
    });

    it('lässt öffentliche Auth-Endpunkte (falsches Passwort) unberührt', async () => {
      const res = firstValueFrom(http.post('/api/auth/login', {}));
      ctrl.expectOne('/api/auth/login').flush({ error: 'unauthorized' }, { status: 401, statusText: 'Unauthorized' });
      await expect(res).rejects.toBeInstanceOf(HttpErrorResponse);
      expect(auth.expire).not.toHaveBeenCalled();
      expect(router.navigate).not.toHaveBeenCalled();
    });

    it.each(['/api/docker/containers/setup/stop', '/api/docker/containers/auth/me/x'])(
      'beendet die Session auch, wenn ein öffentlicher Pfad nur als Teilstring vorkommt: %s', async (url) => {
        const res = firstValueFrom(http.post(url, null));
        ctrl.expectOne(url).flush({ error: 'unauthorized' }, { status: 401, statusText: 'Unauthorized' });
        await expect(res).rejects.toBeInstanceOf(HttpErrorResponse);
        expect(auth.expire).toHaveBeenCalledOnce();
        expect(router.navigate).toHaveBeenCalledWith(['/login']);
      });

    it('reagiert nicht auf 401 fremder Hosts', async () => {
      const url = 'https://other.example/api/x';
      const res = firstValueFrom(http.get(url));
      ctrl.expectOne(url).flush(null, { status: 401, statusText: 'Unauthorized' });
      await expect(res).rejects.toBeInstanceOf(HttpErrorResponse);
      expect(auth.expire).not.toHaveBeenCalled();
    });
  });

  describe('403 elevation_required', () => {
    const url = '/api/docker/containers/abc/restart';

    it('fordert Verwaltungszugriff an und wiederholt die Anfrage mit Token', async () => {
      const res = firstValueFrom(http.post<{ ok: boolean }>(url, null));
      ctrl.expectOne(url).flush({ error: 'elevation_required' }, { status: 403, statusText: 'Forbidden' });
      expect(auth.requestElevation).toHaveBeenCalledOnce();
      await Promise.resolve(); // Promise aus requestElevation auflösen lassen
      const retry = ctrl.expectOne(url);
      expect(retry.request.headers.get('X-CSRF-Token')).toBe('tok-123');
      retry.flush({ ok: true });
      await expect(res).resolves.toEqual({ ok: true });
    });

    it('gibt den Fehler weiter, wenn der Dialog abgebrochen wird', async () => {
      auth.requestElevation.mockResolvedValueOnce(false);
      const res = firstValueFrom(http.post(url, null));
      ctrl.expectOne(url).flush({ error: 'elevation_required' }, { status: 403, statusText: 'Forbidden' });
      await expect(res).rejects.toMatchObject({ status: 403 });
      ctrl.expectNone(url);
    });

    it('öffnet mit NO_ELEVATION_PROMPT keinen Dialog und reicht den Fehler durch (D4-3)', async () => {
      const job = '/api/docker/stack-jobs/abcdefghijklmnopqrstuv';
      const res = firstValueFrom(http.get(job, { context: new HttpContext().set(NO_ELEVATION_PROMPT, true) }));
      ctrl.expectOne(job).flush({ error: 'elevation_required' }, { status: 403, statusText: 'Forbidden' });
      await expect(res).rejects.toMatchObject({ status: 403, error: { error: 'elevation_required' } });
      expect(auth.requestElevation).not.toHaveBeenCalled();
      ctrl.expectNone(job);
    });

    it('fragt bei anderen 403-Fehlern nicht nach dem Passwort', async () => {
      const res = firstValueFrom(http.post(url, null));
      ctrl.expectOne(url).flush({ error: 'forbidden' }, { status: 403, statusText: 'Forbidden' });
      await expect(res).rejects.toMatchObject({ status: 403 });
      expect(auth.requestElevation).not.toHaveBeenCalled();
    });
  });

  it('frischt den Erhöhungs-Zeitraum nach einer erfolgreichen Aktion auf', () => {
    auth.isElevated.set(true);
    http.post('/api/docker/containers/abc/start', null).subscribe();
    ctrl.expectOne('/api/docker/containers/abc/start').flush(null);
    expect(auth.refresh).toHaveBeenCalledOnce();
  });
});

describe('isOwnApi', () => {
  it.each([
    ['/api/auth/me', true],
    ['/api/', true],
    ['/api', false],
    ['//evil.example/api/x', false],
    ['https://evil.example/api/x', false],
    ['/\\evil.example/api/x', false],
  ])('%s -> %s', (url, expected) => {
    expect(isOwnApi(url)).toBe(expected);
  });
});

describe('isPublicApi', () => {
  it.each([
    ['/api/auth/login', true],
    ['/api/auth/me', true],
    ['/api/auth/me?x=1', true],
    ['/api/auth/elevate', true],
    ['/api/setup', true],
    ['/api/setup/status', true],
    ['/api/setup#frag', true],
    ['/api/setupx', false],
    ['/api/auth/logout', false],
    ['/api/auth/me-too', false],
    ['/api/docker/containers/setup/stop', false],
    ['/api/docker/containers/abc/stop?next=/api/setup', false],
  ])('%s -> %s', (url, expected) => {
    expect(isPublicApi(url)).toBe(expected);
  });
});
