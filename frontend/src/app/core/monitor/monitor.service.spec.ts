import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { Router } from '@angular/router';
import { AuthService } from '../auth/auth.service';
import { Frame } from '../api/types';
import { EVENT_SOURCE_FACTORY, EventSourceLike, HISTORY_SIZE, MonitorService } from './monitor.service';

/** Fake-EventSource: Tests lösen Frames, `session`-Events und Fehler selbst aus. */
class FakeEventSource implements EventSourceLike {
  static all: FakeEventSource[] = [];
  readyState = 0;
  closed = false;
  onmessage: ((e: MessageEvent<string>) => void) | null = null;
  onerror: ((e: Event) => void) | null = null;
  private session: ((e: MessageEvent<string>) => void)[] = [];

  constructor(readonly url: string) {
    FakeEventSource.all.push(this);
  }
  addEventListener(_type: 'session', l: (e: MessageEvent<string>) => void) {
    this.session.push(l);
  }
  close() {
    this.closed = true;
    this.readyState = 2;
  }
  emitFrame(f: Frame | string) {
    this.readyState = 1;
    this.onmessage?.(new MessageEvent('message', { data: typeof f === 'string' ? f : JSON.stringify(f) }));
  }
  emitSession(data: string) {
    this.session.forEach((l) => l(new MessageEvent('session', { data })));
  }
  fail(readyState: 0 | 2) {
    this.readyState = readyState;
    this.onerror?.(new Event('error'));
  }
}

const open = () => FakeEventSource.all.filter((s) => !s.closed);
const last = () => FakeEventSource.all[FakeEventSource.all.length - 1];

function frame(cpu = 10): Frame {
  return {
    t: 1, dt: 1000, uptime: 3600,
    cpu: { total: cpu, user: 1, system: 1, iowait: 0, steal: 0, threads: [cpu], load: [0, 0, 0] },
    mem: { totalKB: 1000, usedKB: 250, availKB: 750, cachedKB: 0, swapTotalKB: 0, swapUsedKB: 0 },
    net: { rxBps: 100, txBps: 200, ifaces: [] },
    power: { available: false, note: 'VM' },
  };
}

describe('MonitorService', () => {
  let svc: MonitorService;
  let ctrl: HttpTestingController;
  let navigate: ReturnType<typeof vi.fn>;
  let visibility: DocumentVisibilityState;

  const setVisibility = (v: DocumentVisibilityState) => {
    visibility = v;
    document.dispatchEvent(new Event('visibilitychange'));
  };
  const flushStatic = () =>
    ctrl.expectOne('/api/system/static').flush({ hostname: 'nas', osPrettyName: 'Debian', kernel: '6', cpuModel: '', threads: 1, cores: 1, packages: 1, memTotalKB: 1000, topology: [] });

  beforeEach(() => {
    FakeEventSource.all = [];
    visibility = 'visible';
    vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => visibility);
    navigate = vi.fn(async () => true);
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(),
        provideHttpClientTesting(),
        { provide: EVENT_SOURCE_FACTORY, useValue: (url: string) => new FakeEventSource(url) },
        { provide: Router, useValue: { navigate } },
      ],
    });
    svc = TestBed.inject(MonitorService);
    ctrl = TestBed.inject(HttpTestingController);
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
    ctrl.verify();
  });

  it('öffnet genau eine EventSource und lädt static einmal', async () => {
    const a = svc.start();
    const b = svc.start();
    flushStatic();
    expect(FakeEventSource.all.length).toBe(1);
    expect(last().url).toBe('/api/system/stream');
    expect(svc.state()).toBe('connecting');
    await vi.waitFor(() => expect(svc.staticInfo()?.hostname).toBe('nas'));
    a.stop(); b.stop();
  });

  it('Frames setzen frame, state live, Ringpuffer und historyVersion', () => {
    const lease = svc.start();
    flushStatic();
    last().emitFrame(frame(42));
    expect(svc.state()).toBe('live');
    expect(svc.frame()?.cpu.total).toBe(42);
    expect(svc.historyVersion()).toBe(1);
    expect(svc.history.cpu.at(0)).toBe(42);
    expect(svc.history.memPct.at(0)).toBe(25);
    expect(svc.history.power.at(0)).toBeNaN(); // keine Sensoren → Lücke
    lease.stop();
  });

  it('ignoriert kaputte Frames', () => {
    const lease = svc.start();
    flushStatic();
    last().emitFrame('{kaputt');
    last().emitFrame('{"t":1}');
    last().emitFrame('null');
    const bad = (patch: (f: Record<string, any>) => void) => {
      const f = frame() as unknown as Record<string, any>;
      patch(f);
      last().emitFrame(JSON.stringify(f));
    };
    bad((f) => (f['cpu'].total = '12'));
    bad((f) => (f['cpu'].load = 'x'));
    bad((f) => (f['cpu'].load = [1, 2]));
    bad((f) => delete f['cpu'].threads);
    bad((f) => (f['mem'].usedKB = null));
    bad((f) => (f['net'].rxBps = '1'));
    bad((f) => (f['power'].available = 'yes'));
    bad((f) => (f['power'].totalW = 'viel'));
    bad((f) => delete f['uptime']);
    expect(svc.frame()).toBeNull();
    expect(svc.historyVersion()).toBe(0);
    lease.stop();
  });

  it('Ringpuffer-Überlauf: Länge bleibt 120, älteste Werte fallen raus, Version zählt weiter', () => {
    const lease = svc.start();
    flushStatic();
    for (let i = 0; i < HISTORY_SIZE + 5; i++) last().emitFrame(frame(i));
    expect(svc.history.cpu.length).toBe(HISTORY_SIZE);
    expect(svc.history.cpu.at(0)).toBe(5);
    expect(svc.history.cpu.at(HISTORY_SIZE - 1)).toBe(HISTORY_SIZE + 4);
    expect(svc.historyVersion()).toBe(HISTORY_SIZE + 5);
    lease.stop();
  });

  it('Referenzzählung: Stream schließt erst mit dem letzten Abo, stop() ist idempotent', () => {
    const a = svc.start();
    const b = svc.start();
    flushStatic();
    a.stop();
    a.stop();
    expect(open().length).toBe(1);
    b.stop();
    expect(open().length).toBe(0);
    expect(svc.state()).toBe('idle');
  });

  it('every: kleinster Wunsch gilt, ungültige Werte fallen auf 1 zurück', () => {
    const slow = svc.start({ every: 5 });
    flushStatic();
    expect(last().url).toBe('/api/system/stream?every=5');
    const fast = svc.start({ every: 99 });
    expect(last().url).toBe('/api/system/stream');
    expect(open().length).toBe(1);
    fast.stop();
    expect(last().url).toBe('/api/system/stream?every=5');
    expect(open().length).toBe(1);
    slow.stop();
  });

  it('session expired: schließt, State expired, Login, kein Reconnect', () => {
    const auth = TestBed.inject(AuthService);
    const expire = vi.spyOn(auth, 'expire');
    const lease = svc.start();
    flushStatic();
    last().emitFrame(frame());
    last().emitSession('expired');
    expect(svc.state()).toBe('expired');
    expect(open().length).toBe(0);
    expect(expire).toHaveBeenCalled();
    expect(navigate).toHaveBeenCalledWith(['/login']);
    expect(svc.frame()).toBeNull();
    expect(svc.history.cpu.length).toBe(0);
    setVisibility('hidden');
    setVisibility('visible');
    expect(FakeEventSource.all.length).toBe(1); // auch Sichtbarkeit öffnet nicht neu
    lease.stop();
    expect(svc.state()).toBe('expired'); // Login kann den Grund noch anzeigen
  });

  it('session revoked: sofort zum Login, kein Reconnect', () => {
    const lease = svc.start();
    flushStatic();
    last().emitSession('revoked');
    expect(svc.state()).toBe('revoked');
    expect(open().length).toBe(0);
    expect(navigate).toHaveBeenCalledWith(['/login']);
    lease.stop();
  });

  it('unbekannte session-Daten werden ignoriert', () => {
    const lease = svc.start();
    flushStatic();
    last().emitSession('<b>x</b>');
    expect(svc.state()).toBe('connecting');
    expect(open().length).toBe(1);
    lease.stop();
  });

  it('Verbindungsabbruch (CONNECTING) → reconnecting, Browser verbindet selbst', () => {
    const lease = svc.start();
    flushStatic();
    last().emitFrame(frame());
    last().fail(0);
    expect(svc.state()).toBe('reconnecting');
    expect(svc.frame()).not.toBeNull(); // letzte Werte bleiben (ausgegraut)
    expect(open().length).toBe(1);
    ctrl.expectNone('/api/auth/me');
    last().emitFrame(frame());
    expect(svc.state()).toBe('live');
    lease.stop();
  });

  it('Aufbau abgelehnt + me 200 → unavailable (too_many_streams), kein Reconnect', async () => {
    const lease = svc.start();
    flushStatic();
    last().fail(2);
    expect(open().length).toBe(0);
    ctrl.expectOne('/api/auth/me').flush({ user: 'a', csrfToken: 'x', canElevate: false, elevated: false, elevatedUntil: 0 });
    await vi.waitFor(() => expect(svc.state()).toBe('unavailable'));
    expect(FakeEventSource.all.length).toBe(1);
    // Rückkehr in den Tab: ein neuer Versuch
    setVisibility('hidden');
    setVisibility('visible');
    expect(FakeEventSource.all.length).toBe(2);
    lease.stop();
  });

  it('Aufbau abgelehnt + me 401 → expired und Login', async () => {
    const lease = svc.start();
    flushStatic();
    last().fail(2);
    ctrl.expectOne('/api/auth/me').flush({ error: 'unauthorized' }, { status: 401, statusText: 'Unauthorized' });
    await vi.waitFor(() => expect(svc.state()).toBe('expired'));
    expect(navigate).toHaveBeenCalledWith(['/login']);
    lease.stop();
  });

  it('Aufbau abgelehnt + Dienst nicht erreichbar → reconnecting mit eigenem Neuversuch', async () => {
    const lease = svc.start();
    flushStatic();
    vi.useFakeTimers();
    last().fail(2);
    ctrl.expectOne('/api/auth/me').flush(null, { status: 502, statusText: 'Bad Gateway' });
    await vi.waitFor(() => expect(svc.state()).toBe('reconnecting'));
    expect(FakeEventSource.all.length).toBe(1);
    vi.advanceTimersByTime(3000);
    expect(FakeEventSource.all.length).toBe(2);
    expect(open().length).toBe(1);
    lease.stop();
  });

  it('stop() während der me-Prüfung: keine späte Zustandsänderung', async () => {
    const lease = svc.start();
    flushStatic();
    last().fail(2);
    lease.stop();
    ctrl.expectOne('/api/auth/me').flush({ error: 'unauthorized' }, { status: 401, statusText: 'Unauthorized' });
    await Promise.resolve(); await Promise.resolve();
    expect(svc.state()).toBe('idle');
    expect(navigate).not.toHaveBeenCalled();
  });

  it('Logout → Login: keine alten Werte, Neustart als connecting', async () => {
    const auth = TestBed.inject(AuthService);
    const me = { user: 'admin', csrfToken: 'x', canElevate: false, elevated: false, elevatedUntil: 0 };
    const login = auth.login('admin', 'pw');
    ctrl.expectOne('/api/auth/login').flush(me);
    await login;
    TestBed.tick();
    const lease = svc.start();
    flushStatic();
    await vi.waitFor(() => expect(svc.staticInfo()).not.toBeNull());
    last().emitFrame(frame());
    const version = svc.historyVersion();

    const logout = auth.logout();
    ctrl.expectOne('/api/auth/logout').flush(null);
    await logout;
    TestBed.tick();
    expect(svc.frame()).toBeNull();
    expect(svc.staticInfo()).toBeNull();
    expect(svc.history.cpu.length).toBe(0);
    expect(svc.historyVersion()).toBeGreaterThan(version);
    expect(open().length).toBe(0);
    expect(svc.state()).toBe('idle');
    lease.stop(); // spätes stop() der alten Seite bleibt folgenlos

    const again = auth.login('admin', 'pw');
    ctrl.expectOne('/api/auth/login').flush(me);
    await again;
    TestBed.tick();
    const next = svc.start();
    expect(svc.state()).toBe('connecting');
    expect(svc.frame()).toBeNull();
    flushStatic();
    next.stop();
  });

  it('reset() nach session expired behält den State für den Login-Hinweis', () => {
    const lease = svc.start();
    flushStatic();
    last().emitSession('expired');
    svc.reset();
    expect(svc.state()).toBe('expired');
    expect(svc.staticInfo()).toBeNull();
    lease.stop();
  });

  it('visibilitychange: versteckt schließt, sichtbar öffnet wieder', () => {
    const lease = svc.start();
    flushStatic();
    last().emitFrame(frame());
    setVisibility('hidden');
    expect(open().length).toBe(0);
    expect(svc.state()).toBe('idle');
    setVisibility('visible');
    expect(open().length).toBe(1);
    expect(FakeEventSource.all.length).toBe(2);
    expect(svc.state()).toBe('reconnecting'); // alte Werte bis zum ersten neuen Frame
    last().emitFrame(frame());
    expect(svc.state()).toBe('live');
    lease.stop();
    setVisibility('hidden');
    setVisibility('visible');
    expect(open().length).toBe(0); // ohne Abo kein Stream
  });

  it('start() bei verstecktem Tab öffnet erst beim Sichtbarwerden', () => {
    visibility = 'hidden';
    const lease = svc.start();
    flushStatic();
    expect(FakeEventSource.all.length).toBe(0);
    setVisibility('visible');
    expect(open().length).toBe(1);
    lease.stop();
  });

  it('späte Ereignisse einer geschlossenen Verbindung werden ignoriert', () => {
    const lease = svc.start();
    flushStatic();
    const old = last();
    const onmessage = old.onmessage!;
    setVisibility('hidden');
    onmessage(new MessageEvent('message', { data: JSON.stringify(frame()) }));
    old.emitSession('revoked');
    expect(svc.frame()).toBeNull();
    expect(svc.state()).toBe('idle');
    lease.stop();
  });
});
