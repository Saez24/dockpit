import { HttpClient, HttpContext, HttpErrorResponse, provideHttpClient, withInterceptors } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection, signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { Router } from '@angular/router';
import { firstValueFrom, Subject } from 'rxjs';
import { authInterceptor, isOwnApi, isPublicApi, NO_ELEVATION_PROMPT } from './auth.interceptor';
import { AuthService } from './auth.service';
import { ELEVATE_DIALOG_LOADER } from './elevate-dialog-loader';

/** Nur die Teile von AuthService, die der Interceptor benutzt. */
class FakeAuth {
  readonly token = signal('tok-123');
  readonly isElevated = signal(false);
  readonly csrf = () => this.token();
  readonly elevated = () => this.isElevated();
  readonly refresh = vi.fn(async () => undefined);
  readonly expire = vi.fn();
  readonly elevationRound = () => 0;
  readonly rejectElevation = vi.fn();
  readonly renewElevation = vi.fn(async () => true);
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
      expect(auth.renewElevation).toHaveBeenCalledOnce();
      await Promise.resolve(); // Promise aus renewElevation auflösen lassen
      const retry = ctrl.expectOne(url);
      expect(retry.request.headers.get('X-CSRF-Token')).toBe('tok-123');
      retry.flush({ ok: true });
      await expect(res).resolves.toEqual({ ok: true });
    });

    it('gibt den Fehler weiter, wenn der Dialog abgebrochen wird', async () => {
      auth.renewElevation.mockResolvedValueOnce(false);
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
      expect(auth.renewElevation).not.toHaveBeenCalled();
      expect(auth.rejectElevation).toHaveBeenCalledOnce();
      ctrl.expectNone(job);
    });

    it('fragt bei anderen 403-Fehlern nicht nach dem Passwort', async () => {
      const res = firstValueFrom(http.post(url, null));
      ctrl.expectOne(url).flush({ error: 'forbidden' }, { status: 403, statusText: 'Forbidden' });
      await expect(res).rejects.toMatchObject({ status: 403 });
      expect(auth.renewElevation).not.toHaveBeenCalled();
    });
  });

  it('frischt den Erhöhungs-Zeitraum nach einer erfolgreichen Aktion auf', () => {
    auth.isElevated.set(true);
    http.post('/api/docker/containers/abc/start', null).subscribe();
    ctrl.expectOne('/api/docker/containers/abc/start').flush(null);
    expect(auth.refresh).toHaveBeenCalledOnce();
  });
});

/** Zusammenspiel mit dem echten AuthService; nur der Passwort-Dialog ist nachgestellt. */
describe('authInterceptor mit AuthService: abgelehnte Erhöhung', () => {
  let http: HttpClient;
  let ctrl: HttpTestingController;
  let auth: AuthService;
  let router: { navigate: ReturnType<typeof vi.fn> };
  let dialogs: Subject<boolean | undefined>[];

  const url = '/api/docker/containers/abc/edit/preview';
  const denied = { status: 403, statusText: 'Forbidden' };
  const me = () => ({ user: 'admin', csrfToken: 'tok', canElevate: true, elevated: true, elevatedUntil: Date.now() + 600_000 });
  const tick = () => new Promise<void>((r) => setTimeout(r));
  const reject = (request = ctrl.expectOne(url)) => request.flush({ error: 'elevation_required' }, denied);
  const post = () => {
    const result = firstValueFrom(http.post(url, { n: 1 }));
    result.catch(() => undefined);
    return result;
  };
  const enterPassword = async () => {
    const done = auth.elevate('geheim');
    ctrl.expectOne('/api/auth/elevate').flush(me());
    await done;
    ctrl.match('/api/auth/me').forEach((r) => r.flush(me())); // Refresh nach dem POST
    await tick();
  };

  beforeEach(async () => {
    dialogs = [];
    router = { navigate: vi.fn() };
    const open = () => {
      const closed = new Subject<boolean | undefined>();
      dialogs.push(closed);
      return { close: () => undefined, afterClosed: () => closed };
    };
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(withInterceptors([authInterceptor])),
        provideHttpClientTesting(),
        { provide: Router, useValue: router },
        { provide: ELEVATE_DIALOG_LOADER, useValue: async () => open },
      ],
    });
    http = TestBed.inject(HttpClient);
    ctrl = TestBed.inject(HttpTestingController);
    auth = TestBed.inject(AuthService);
    // Client hält die Erhöhung für gültig.
    const login = auth.login('admin', 'geheim');
    ctrl.expectOne('/api/auth/login').flush(me());
    await login;
  });

  afterEach(() => ctrl.verify());

  it('fragt trotz lokaler Restlaufzeit nach dem Passwort und wiederholt danach', async () => {
    const result = post();
    reject();
    await tick();
    expect(dialogs).toHaveLength(1);
    ctrl.expectNone(url);
    expect(auth.elevated()).toBe(true); // Entwurf bleibt, solange der Dialog offen ist
    await enterPassword();
    const retry = ctrl.expectOne(url);
    expect(retry.request.body).toEqual({ n: 1 });
    retry.flush({ ok: true });
    ctrl.expectOne('/api/auth/me').flush(me()); // Refresh nach erfolgreicher Aktion
    await expect(result).resolves.toEqual({ ok: true });
  });

  it('verwirft die Erhöhung bei Abbruch und wiederholt nicht', async () => {
    const result = post();
    reject();
    await tick();
    dialogs[0].next(false);
    await expect(result).rejects.toMatchObject({ status: 403 });
    expect(auth.elevated()).toBe(false);
    ctrl.expectNone(url);
  });

  it('wiederholt höchstens einmal', async () => {
    const result = post();
    reject();
    await tick();
    await enterPassword();
    reject();
    await expect(result).rejects.toMatchObject({ status: 403 });
    await tick();
    expect(dialogs).toHaveLength(1);
    ctrl.expectNone(url);
    // Die nächste Anforderung fragt trotz Restlaufzeit erneut.
    void auth.requestElevation();
    await tick();
    expect(dialogs).toHaveLength(2);
    dialogs[1].next(false);
  });

  it('leitet bei 401 der Wiederholung zum Login', async () => {
    const result = post();
    reject();
    await tick();
    await enterPassword();
    ctrl.expectOne(url).flush({ error: 'unauthorized' }, { status: 401, statusText: 'Unauthorized' });
    await expect(result).rejects.toMatchObject({ status: 401 });
    expect(router.navigate).toHaveBeenCalledWith(['/login']);
    expect(auth.user()).toBeNull();
  });

  it('öffnet für parallele Anfragen nur einen Dialog', async () => {
    const results = [post(), post()];
    const [first, second] = ctrl.match(url);
    reject(first);
    reject(second);
    await tick();
    expect(dialogs).toHaveLength(1);
    await enterPassword();
    const retries = ctrl.match(url);
    expect(retries).toHaveLength(2);
    retries.forEach((r) => r.flush({}));
    ctrl.match('/api/auth/me').forEach((r) => r.flush(me()));
    await Promise.all(results);
  });

  it.each([true, false])('späte Antwort nach entschiedenem Dialog (bestätigt: %s) öffnet keinen zweiten', async (ok) => {
    const early = post();
    const late = post();
    const [first, second] = ctrl.match(url);
    reject(first);
    await tick();
    if (ok) {
      await enterPassword();
      ctrl.expectOne(url).flush({});
      ctrl.expectOne('/api/auth/me').flush(me());
      await early;
    } else {
      dialogs[0].next(false);
      await expect(early).rejects.toMatchObject({ status: 403 });
    }
    reject(second);
    await tick();
    expect(dialogs).toHaveLength(1);
    if (ok) {
      ctrl.expectOne(url).flush({ done: true });
      ctrl.expectOne('/api/auth/me').flush(me());
      await expect(late).resolves.toEqual({ done: true });
    } else {
      await expect(late).rejects.toMatchObject({ status: 403 });
    }
  });

  it('NO_ELEVATION_PROMPT: kein Dialog, Seite bleibt erhöht, die nächste Anforderung fragt', async () => {
    const job = '/api/docker/edit-jobs/abc';
    const result = firstValueFrom(http.get(job, { context: new HttpContext().set(NO_ELEVATION_PROMPT, true) }));
    ctrl.expectOne(job).flush({ error: 'elevation_required' }, denied);
    await expect(result).rejects.toMatchObject({ status: 403 });
    expect(dialogs).toHaveLength(0);
    expect(auth.elevated()).toBe(true);
    const asked = auth.requestElevation();
    await tick();
    expect(dialogs).toHaveLength(1);
    dialogs[0].next(false);
    await expect(asked).resolves.toBe(false);
    expect(auth.elevated()).toBe(true); // Abbruch eines eigenen Knopfdrucks verwirft nichts
  });

  it.each(['forbidden', 'denied', 'secret_folder_account'])('403 %s: kein Dialog, keine Wiederholung', async (error) => {
    const result = post();
    ctrl.expectOne(url).flush({ error }, denied);
    await expect(result).rejects.toMatchObject({ status: 403 });
    await tick();
    expect(dialogs).toHaveLength(0);
    expect(auth.elevated()).toBe(true);
    await expect(auth.requestElevation()).resolves.toBe(true);
    ctrl.expectNone(url);
  });

  const logout = async (status = 204) => {
    const done = auth.logout();
    done.catch(() => undefined);
    ctrl.expectOne('/api/auth/logout').flush(null, { status, statusText: String(status) });
    await done.catch(() => undefined);
    // Refresh nach dem Logout-POST: seine Antwort mit dem alten Stand kommt zu spät.
    ctrl.match('/api/auth/me').forEach((r) => r.flush(me()));
    await tick();
  };
  const login = async () => {
    const done = auth.login('admin', 'geheim');
    ctrl.expectOne('/api/auth/login').flush(me());
    await done;
    ctrl.match('/api/auth/me').forEach((r) => r.flush(me()));
  };

  it.each([204, 500])('Abmelden (Status %i) schließt den Dialog und löst Wartende ab', async (status) => {
    const result = post();
    reject();
    await tick();
    expect(auth.dialogOpen()).toBe(true);
    await logout(status);
    expect(auth.dialogOpen()).toBe(false);
    expect(auth.user()).toBeNull();
    await expect(result).rejects.toMatchObject({ status: 403 });
    ctrl.expectNone(url);
  });

  it.each([204, 500])('Abmelden (Status %i) vergisst die Ablehnung', async (status) => {
    auth.rejectElevation();
    await logout(status);
    // Sitzung ohne neues Login wieder da (z. B. Abmelden serverseitig gescheitert).
    const probed = auth.probe();
    ctrl.expectOne('/api/auth/me').flush(me());
    await probed;
    await expect(auth.requestElevation()).resolves.toBe(true);
    expect(dialogs).toHaveLength(0);
  });

  it.each(['logout', 'expire', 'nur Login'])(
    'späte Ablehnung aus früherer Sitzung (%s): keine Wiederholung, kein Dialog', async (end) => {
      const result = post();
      const request = ctrl.expectOne(url);
      if (end === 'logout') await logout();
      if (end === 'expire') auth.expire();
      await login();
      reject(request);
      await tick();
      ctrl.expectNone(url);
      expect(dialogs).toHaveLength(0);
      await expect(result).rejects.toMatchObject({ status: 403 });
      await expect(auth.requestElevation()).resolves.toBe(true);
    });

  it.each([
    ['refresh', '/api/auth/me', () => auth.refresh()],
    ['probe', '/api/auth/me', () => auth.probe()],
    ['elevate', '/api/auth/elevate', () => auth.elevate('geheim')],
    ['dropElevation', '/api/auth/drop-elevation', () => auth.dropElevation()],
  ] as const)('späte Antwort von %s überschreibt die neue Sitzung nicht', async (_name, path, call) => {
    const pending = call();
    const request = ctrl.expectOne(path);
    await logout();
    await login();
    request.flush({ ...me(), user: 'alt' });
    await pending;
    expect(auth.user()).toBe('admin'); // vor dem Refresh prüfen, der den Fehler überdecken würde
    ctrl.match('/api/auth/me').forEach((r) => r.flush(me())); // Refresh nach dem POST
    await tick();
  });

  it('späte Antwort von elevate bestätigt den Dialog der neuen Sitzung nicht', async () => {
    const pending = auth.elevate('geheim');
    const request = ctrl.expectOne('/api/auth/elevate');
    auth.expire();
    await login();
    const result = post();
    reject();
    await tick();
    request.flush(me());
    await pending;
    ctrl.match('/api/auth/me').forEach((r) => r.flush(me())); // Refresh nach dem POST
    await tick();
    expect(auth.dialogOpen()).toBe(true);
    ctrl.expectNone(url);
    dialogs[0].next(false);
    await expect(result).rejects.toMatchObject({ status: 403 });
  });

  it('späte 401 von probe aus früherer Sitzung meldet nicht „unauthorized“', async () => {
    const pending = auth.probe();
    const request = ctrl.expectOne('/api/auth/me');
    auth.expire();
    await login();
    request.flush({ error: 'unauthorized' }, { status: 401, statusText: 'Unauthorized' });
    await expect(pending).resolves.toBe('unreachable');
  });

  it('späte Antwort wiederholt nicht, während ein neuer Dialog offen ist', async () => {
    const early = post();
    const late = post();
    const [first, second] = ctrl.match(url);
    reject(first);
    await tick();
    await enterPassword();
    ctrl.expectOne(url).flush({});
    ctrl.expectOne('/api/auth/me').flush(me());
    await early;
    auth.rejectElevation(); // Server hat die Erhöhung erneut verworfen
    const asked = auth.requestElevation();
    await tick();
    expect(dialogs).toHaveLength(2);
    reject(second);
    await tick();
    ctrl.expectNone(url);
    await expect(late).rejects.toMatchObject({ status: 403 });
    expect(auth.dialogOpen()).toBe(true);
    dialogs[1].next(false);
    await expect(asked).resolves.toBe(false);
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
