import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection, signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { NO_ELEVATION_PROMPT } from '../auth/auth.interceptor';
import { AuthService } from '../auth/auth.service';
import { FakePullSource, JOB, pullStatus } from './image-pull.fixtures';
import { ImagePullService, PULL_EVENT_SOURCE, PULL_MAX_RECONNECTS } from './image-pull.service';

describe('ImagePullService', () => {
  let service: ImagePullService;
  let ctrl: HttpTestingController;
  let sources: FakePullSource[];
  const user = signal<string | null>('admin');
  const elevated = signal(true);
  const expire = vi.fn();
  const rejectElevation = vi.fn();
  const last = () => sources[sources.length - 1];

  beforeEach(() => {
    sources = [];
    user.set('admin');
    elevated.set(true);
    expire.mockReset();
    rejectElevation.mockReset();
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(), provideHttpClient(), provideHttpClientTesting(), provideRouter([]),
        { provide: AuthService, useValue: { user, elevated, expire, rejectElevation } },
        { provide: PULL_EVENT_SOURCE, useValue: (url: string) => { const s = new FakePullSource(url); sources.push(s); return s; } },
      ],
    });
    service = TestBed.inject(ImagePullService);
    ctrl = TestBed.inject(HttpTestingController);
    TestBed.tick();
  });

  afterEach(() => ctrl.verify());

  async function startJob(watch = true) {
    const handle = watch ? service.watch() : null;
    const started = service.start('nginx:1.27');
    const req = ctrl.expectOne({ method: 'POST', url: '/api/docker/images/pull' });
    expect(req.request.body).toEqual({ ref: 'nginx:1.27' });
    req.flush({ jobId: JOB, ref: 'docker.io/library/nginx:1.27', pinnedByDigest: false }, { status: 202, statusText: 'Accepted' });
    await started;
    return handle;
  }

  it('lädt die Konfiguration einmal, prüft die Form und merkt sich Fehler nicht', async () => {
    const first = service.loadConfig();
    ctrl.expectOne('/api/docker/images/pull/config').flush({ enabled: 'ja', registries: [] });
    await expect(first).rejects.toThrow();
    const second = service.loadConfig();
    ctrl.expectOne('/api/docker/images/pull/config').flush({ enabled: true, registries: ['docker.io'] });
    await expect(second).resolves.toEqual({ enabled: true, registries: ['docker.io'] });
    await expect(service.loadConfig()).resolves.toEqual({ enabled: true, registries: ['docker.io'] });
    ctrl.expectNone('/api/docker/images/pull/config');
  });

  it('start öffnet den Strom für den Job und übernimmt Status und Ergebnis', async () => {
    await startJob();
    expect(service.job()).toMatchObject({ jobId: JOB, ref: 'docker.io/library/nginx:1.27', status: null });
    expect(last().url).toBe(`/api/docker/images/pull/${JOB}/stream`);
    expect(service.running()).toBe(true);

    last().emit('status', pullStatus());
    expect(service.job()?.status?.bytes.current).toBe(1048576);
    expect(service.stream()).toBe('live');

    last().emit('status', { ...pullStatus(), phase: 'kaputt' });
    expect(service.job()?.status?.phase).toBe('downloading');
    last().emit('status', pullStatus({ jobId: 'Zzzzzzzzzzzzzzzzzzzzzz', phase: 'extracting' }));
    expect(service.job()?.status?.phase).toBe('downloading');

    last().emit('done', pullStatus({ phase: 'done', outcome: 'pulled' }));
    expect(service.job()?.status?.outcome).toBe('pulled');
    expect(last().closed).toBe(true);
    expect(service.running()).toBe(false);
    expect(service.stream()).toBe('idle');
  });

  it('ohne Beobachter kein Strom; watch öffnet, letztes stop schließt', async () => {
    await startJob(false);
    expect(sources).toHaveLength(0);
    const a = service.watch();
    const b = service.watch();
    expect(sources).toHaveLength(1);
    a.stop();
    a.stop();
    expect(last().closed).toBe(false);
    b.stop();
    expect(last().closed).toBe(true);
    expect(service.stream()).toBe('idle');
    // Wiederöffnen des Formulars nimmt den Strom wieder auf.
    service.watch();
    expect(sources).toHaveLength(2);
  });

  it('Server-Fehlerereignisse schließen den Strom: elevation_required, not_found, helper_unavailable', async () => {
    await startJob();
    last().emit('error', { error: 'elevation_required' });
    expect(last().closed).toBe(true);
    expect(rejectElevation).toHaveBeenCalledOnce(); // EventSource läuft nicht über den Interceptor
    expect(service.stream()).toBe('elevation');
    expect(service.running()).toBe(true);

    // Nach erneuter Erhöhung: Stand holen, dann neu verbinden.
    const resumed = service.resume();
    const status = ctrl.expectOne(`/api/docker/images/pull/${JOB}`);
    expect(status.request.context.get(NO_ELEVATION_PROMPT)).toBe(true);
    status.flush(pullStatus({ phase: 'extracting' }));
    await resumed;
    expect(sources).toHaveLength(2);
    expect(service.job()?.status?.phase).toBe('extracting');

    last().emit('error', { error: 'not_found' });
    expect(service.stream()).toBe('lost');
    expect(service.running()).toBe(false);
  });

  it('helper_unavailable → unavailable; resume mit 404 → lost', async () => {
    await startJob();
    last().emit('error', { error: 'helper_unavailable' });
    expect(service.stream()).toBe('unavailable');
    const resumed = service.resume();
    ctrl.expectOne(`/api/docker/images/pull/${JOB}`).flush({ error: 'not_found' }, { status: 404, statusText: 'Not Found' });
    await resumed;
    expect(service.stream()).toBe('lost');
    service.dismiss();
    expect(service.job()).toBeNull();
  });

  it('Netzfehler: Browser verbindet neu, nach zu vielen Versuchen Schluss', async () => {
    await startJob();
    const es = last();
    for (let i = 1; i < PULL_MAX_RECONNECTS; i++) {
      es.fail(0);
      expect(service.stream()).toBe('reconnecting');
    }
    es.emit('status', pullStatus());
    expect(service.stream()).toBe('live');
    for (let i = 0; i < PULL_MAX_RECONNECTS; i++) es.fail(0);
    expect(es.closed).toBe(true);
    expect(service.stream()).toBe('unavailable');
  });

  it('Aufbau abgelehnt: einmal Status per GET, kein automatischer Neuaufbau', async () => {
    await startJob();
    last().fail(2);
    ctrl.expectOne(`/api/docker/images/pull/${JOB}`).flush(pullStatus({ phase: 'verifying' }));
    await vi.waitFor(() => expect(service.stream()).toBe('unavailable'));
    expect(service.job()?.status?.phase).toBe('verifying');
    expect(sources).toHaveLength(1);
  });

  it('Aufbau abgelehnt, Job inzwischen fertig → idle mit Ergebnis', async () => {
    await startJob();
    last().fail(2);
    ctrl.expectOne(`/api/docker/images/pull/${JOB}`).flush(pullStatus({ phase: 'done', outcome: 'failed', code: 'timeout' }));
    await vi.waitFor(() => expect(service.stream()).toBe('idle'));
    expect(service.job()?.status?.code).toBe('timeout');
  });

  it('Erhöhung läuft ab: Strom zu, Hinweis statt Neuverbindung', async () => {
    await startJob();
    elevated.set(false);
    TestBed.tick();
    expect(last().closed).toBe(true);
    expect(service.stream()).toBe('elevation');
  });

  it('session-Ereignis beendet die Sitzung und führt zum Login', async () => {
    const navigate = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
    await startJob();
    last().emit('session', 'revoked');
    expect(last().closed).toBe(true);
    expect(expire).toHaveBeenCalled();
    expect(navigate).toHaveBeenCalledWith(['/login']);
  });

  it('Benutzerwechsel verwirft Job und Konfiguration', async () => {
    await startJob();
    user.set('other');
    TestBed.tick();
    expect(service.job()).toBeNull();
    expect(last().closed).toBe(true);
  });

  it('cancel sendet einen leeren Body an die Job-URL', async () => {
    await startJob();
    const done = service.cancel();
    const req = ctrl.expectOne({ method: 'POST', url: `/api/docker/images/pull/${JOB}/cancel` });
    expect(req.request.body).toBeNull();
    req.flush({}, { status: 202, statusText: 'Accepted' });
    await done;
  });

  it('200 für einen laufenden Pull desselben Nutzers behält den bekannten Stand', async () => {
    await startJob();
    last().emit('status', pullStatus({ phase: 'extracting' }));
    const again = service.start('nginx:1.27');
    ctrl.expectOne({ method: 'POST', url: '/api/docker/images/pull' })
      .flush({ jobId: JOB, ref: 'docker.io/library/nginx:1.27', pinnedByDigest: false });
    await again;
    expect(service.job()?.status?.phase).toBe('extracting');
    expect(sources).toHaveLength(2);
    expect(sources[0].closed).toBe(true);
  });

  it('ungültige Startantwort wird abgelehnt', async () => {
    const started = service.start('nginx:1');
    ctrl.expectOne('/api/docker/images/pull').flush({ jobId: '../../x', ref: 'x', pinnedByDigest: false });
    await expect(started).rejects.toThrow();
    expect(service.job()).toBeNull();
  });
});
