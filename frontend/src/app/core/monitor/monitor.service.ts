import { HttpClient } from '@angular/common/http';
import { DOCUMENT } from '@angular/common';
import { DestroyRef, InjectionToken, Service, effect, inject, signal, untracked } from '@angular/core';
import { Router } from '@angular/router';
import { firstValueFrom } from 'rxjs';
import { AuthService } from '../auth/auth.service';
import { Frame, StaticInfo } from '../api/types';
import { RingBuffer } from './ring-buffer';

export type MonitorState = 'idle' | 'connecting' | 'live' | 'reconnecting' | 'expired' | 'revoked' | 'unavailable';
export type HistoryKey = 'cpu' | 'rx' | 'tx' | 'power' | 'memPct';

/** Ausschnitt von `EventSource`, den der Dienst benutzt (austauschbar für Tests). */
export interface EventSourceLike {
  readonly readyState: number;
  onmessage: ((e: MessageEvent<string>) => void) | null;
  onerror: ((e: Event) => void) | null;
  addEventListener(type: 'session', listener: (e: MessageEvent<string>) => void): void;
  close(): void;
}

/**
 * Erzeugt die `EventSource`. Nur relative, eigene URLs; **kein** `withCredentials` –
 * same-origin sendet das Session-Cookie ohnehin mit.
 */
export const EVENT_SOURCE_FACTORY = new InjectionToken<(url: string) => EventSourceLike>('EVENT_SOURCE_FACTORY', {
  providedIn: 'root',
  factory: () => (url: string) => new EventSource(url),
});

/** Verlaufslänge: 120 Werte ≈ 2 Min. bei 1 Hz. */
export const HISTORY_SIZE = 120;
const STREAM_URL = '/api/system/stream';
const CONNECTING = 0;
const CLOSED = 2;
const RETRY_MIN_MS = 3000;
const RETRY_MAX_MS = 30000;

/** Abo-Handle aus `start()`; `stop()` ist idempotent. */
export interface MonitorLease {
  stop(): void;
}

/**
 * Besitzt die **einzige** `EventSource` auf `/api/system/stream` (docs/FRONTEND.md §2/§3).
 * - Referenzzählung: Stream nur offen, solange es Abonnenten gibt.
 * - Unsichtbarer Tab → Stream zu, sichtbar → wieder auf.
 * - `session` expired/revoked → Session beenden, zum Login, kein Reconnect.
 * - Netzfehler → `reconnecting` (EventSource verbindet selbst neu).
 * - Aufbau abgelehnt + `me` = 200 → `unavailable` (z. B. `503 too_many_streams`).
 */
@Service()
export class MonitorService {
  private readonly http = inject(HttpClient);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);
  private readonly doc = inject(DOCUMENT);
  private readonly createSource = inject(EVENT_SOURCE_FACTORY);

  /** Letzter Frame. */
  readonly frame = signal<Frame | null>(null);
  readonly state = signal<MonitorState>('idle');
  /** `GET /api/system/static`, einmal geladen. */
  readonly staticInfo = signal<StaticInfo | null>(null);
  /** Ringpuffer werden in-place beschrieben; Leser hängen sich an `historyVersion()`. */
  readonly history: Readonly<Record<HistoryKey, RingBuffer>> = {
    cpu: new RingBuffer(HISTORY_SIZE),
    rx: new RingBuffer(HISTORY_SIZE),
    tx: new RingBuffer(HISTORY_SIZE),
    power: new RingBuffer(HISTORY_SIZE),
    memPct: new RingBuffer(HISTORY_SIZE),
  };
  readonly historyVersion = signal(0);

  private source: EventSourceLike | null = null;
  /** Aktive Abos mit ihrem gewünschten `every`. */
  private readonly leases = new Map<MonitorLease, number>();
  private every = 1;
  /** Erhöht bei jedem Öffnen/Schließen: späte Rückmeldungen alter Verbindungen verwerfen. */
  private generation = 0;
  private retryTimer?: ReturnType<typeof setTimeout>;
  private retryDelay = RETRY_MIN_MS;
  private staticLoading = false;
  /** Erhöht von `clearData()`: Antworten einer verworfenen Sitzung nicht übernehmen. */
  private dataSeq = 0;
  private readonly onVisibility = () => {
    if (this.leases.size === 0) return;
    if (this.doc.visibilityState === 'hidden') {
      this.close();
      if (!this.terminal()) this.state.set('idle');
    } else if (!this.source && !this.isSessionEnd()) {
      this.open(); // auch nach `unavailable`: ein neuer Versuch, keine Schleife
    }
  };

  constructor() {
    // Abmelden/Benutzerwechsel: keine Werte der alten Sitzung behalten. Nur auf den Wechsel
    // reagieren (nicht auf den Startwert), damit ein frischer Dienst nichts verwirft.
    let prevUser: string | null | undefined;
    effect(() => {
      const user = this.auth.user();
      if (prevUser !== undefined && prevUser !== null && user !== prevUser) untracked(() => this.reset());
      prevUser = user;
    });
    // Root-Injector zerstört (App-Ende, TestBed-Reset): nichts offen lassen.
    inject(DestroyRef).onDestroy(() => {
      this.leases.clear();
      this.doc.removeEventListener('visibilitychange', this.onVisibility);
      this.close();
    });
  }

  /**
   * Schließt alles und verwirft alle Daten (Frame, Verlauf, static, Abos). Ein
   * Sitzungsende-State (`expired`/`revoked`) bleibt für den Login-Hinweis erhalten.
   */
  reset(): void {
    this.leases.clear();
    this.doc.removeEventListener('visibilitychange', this.onVisibility);
    this.close();
    this.clearData();
    this.retryDelay = RETRY_MIN_MS;
    this.every = 1;
    if (!this.isSessionEnd()) this.state.set('idle');
  }

  /**
   * Abonniert den Stream. `every` (1–60) wählt nur jedes N-te Bild; bei mehreren Abos gilt
   * das kleinste. Rückgabe mit `stop()` – etwa in `DestroyRef.onDestroy` aufrufen.
   */
  start(opts?: { every?: number }): MonitorLease {
    const every = opts?.every;
    const lease: MonitorLease = { stop: () => this.release(lease) };
    this.leases.set(lease, Number.isInteger(every) && every! >= 1 && every! <= 60 ? every! : 1);
    if (this.leases.size === 1) {
      this.doc.addEventListener('visibilitychange', this.onVisibility);
      this.loadStatic();
    }
    const wanted = this.wantedEvery();
    if (wanted !== this.every || this.leases.size === 1 || this.terminal()) {
      this.every = wanted;
      this.close();
      if (this.doc.visibilityState !== 'hidden') this.open();
      else this.state.set('idle');
    }
    return lease;
  }

  private release(lease: MonitorLease): void {
    if (!this.leases.delete(lease)) return;
    if (this.leases.size === 0) {
      this.doc.removeEventListener('visibilitychange', this.onVisibility);
      this.close();
      // Sitzungsende bleibt sichtbar (Login kann es anzeigen), sonst zurück auf idle.
      if (!this.isSessionEnd()) this.state.set('idle');
      return;
    }
    const wanted = this.wantedEvery();
    if (wanted !== this.every) {
      this.every = wanted;
      this.close();
      if (this.doc.visibilityState !== 'hidden') this.open();
    }
  }

  private wantedEvery(): number {
    return Math.min(...this.leases.values());
  }

  private open(): void {
    const gen = ++this.generation;
    this.state.set(this.frame() ? 'reconnecting' : 'connecting');
    const url = this.every > 1 ? `${STREAM_URL}?every=${this.every}` : STREAM_URL;
    const es = this.createSource(url);
    this.source = es;
    es.onmessage = (e) => {
      if (gen !== this.generation) return;
      this.onFrame(e.data);
    };
    es.addEventListener('session', (e) => {
      if (gen !== this.generation) return;
      if (e.data === 'expired' || e.data === 'revoked') this.endSession(e.data);
    });
    es.onerror = () => {
      if (gen !== this.generation) return;
      void this.onError(es);
    };
  }

  private close(): void {
    this.generation++;
    clearTimeout(this.retryTimer);
    this.retryTimer = undefined;
    const es = this.source;
    this.source = null;
    if (es) {
      es.onmessage = null;
      es.onerror = null;
      es.close();
    }
  }

  private onFrame(data: string): void {
    let f: Frame;
    try {
      f = JSON.parse(data) as Frame;
    } catch {
      return; // kaputtes Bild ignorieren, nächstes kommt in 1 s
    }
    if (!isFrame(f)) return;
    this.retryDelay = RETRY_MIN_MS;
    const h = this.history;
    h.cpu.push(num(f.cpu.total));
    h.rx.push(num(f.net.rxBps));
    h.tx.push(num(f.net.txBps));
    h.power.push(f.power.available ? num(f.power.totalW) : NaN);
    h.memPct.push(f.mem.totalKB > 0 ? (num(f.mem.usedKB) / f.mem.totalKB) * 100 : NaN);
    this.historyVersion.update((v) => v + 1);
    this.frame.set(f);
    if (this.state() !== 'live') this.state.set('live');
  }

  private async onError(es: EventSourceLike): Promise<void> {
    if (es.readyState === CONNECTING) {
      // Verbindung weg – EventSource verbindet selbst neu (Server schlägt 3 s vor).
      this.state.set('reconnecting');
      return;
    }
    if (es.readyState !== CLOSED) return;
    // Aufbau abgelehnt (HTTP-Status ≠ 200): EventSource gibt auf. Grund über `me` klären.
    this.close();
    const closedGen = this.generation;
    const result = await this.auth.probe();
    if (closedGen !== this.generation || this.leases.size === 0) return; // inzwischen neu geöffnet/beendet
    if (result === 'unauthorized') {
      this.endSession('expired');
    } else if (result === 'ok') {
      this.state.set('unavailable'); // z. B. 503 too_many_streams – kein Dauer-Reconnect
    } else {
      // Dienst nicht erreichbar (Neustart, Proxy 502): selbst erneut versuchen, mit Backoff.
      this.state.set('reconnecting');
      const delay = this.retryDelay;
      this.retryDelay = Math.min(this.retryDelay * 2, RETRY_MAX_MS);
      this.retryTimer = setTimeout(() => {
        this.retryTimer = undefined;
        if (this.leases.size > 0 && !this.source && this.doc.visibilityState !== 'hidden') this.open();
      }, delay);
    }
  }

  private endSession(kind: 'expired' | 'revoked'): void {
    this.close();
    this.state.set(kind);
    this.clearData(); // Messwerte der beendeten Sitzung nicht weiter anzeigen
    this.auth.expire();
    void this.router.navigate(['/login']);
  }

  private clearData(): void {
    this.dataSeq++;
    this.staticLoading = false;
    this.frame.set(null);
    this.staticInfo.set(null);
    Object.values(this.history).forEach((b) => b.clear());
    this.historyVersion.update((v) => v + 1);
  }

  private loadStatic(): void {
    if (this.staticInfo() || this.staticLoading) return;
    this.staticLoading = true;
    const seq = this.dataSeq;
    firstValueFrom(this.http.get<StaticInfo>('/api/system/static'))
      .then((s) => { if (seq === this.dataSeq) this.staticInfo.set(s); }) // nicht nach reset()
      .catch(() => { /* nächster Start versucht es erneut; 401 behandelt der Interceptor */ })
      .finally(() => { if (seq === this.dataSeq) this.staticLoading = false; });
  }

  private isSessionEnd(): boolean {
    const s = this.state();
    return s === 'expired' || s === 'revoked';
  }

  private terminal(): boolean {
    return this.isSessionEnd() || this.state() === 'unavailable';
  }
}

const isNum = (v: unknown): v is number => typeof v === 'number' && Number.isFinite(v);
const isObj = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null;

/** Prüft die Felder, die Dienst und Templates benutzen; sonst wird das Bild verworfen. */
function isFrame(f: unknown): f is Frame {
  if (!isObj(f) || !isNum(f['uptime'])) return false;
  const { cpu, mem, net, power } = f;
  return isObj(cpu) && isNum(cpu['total']) && Array.isArray(cpu['threads'])
    && Array.isArray(cpu['load']) && cpu['load'].length === 3 && cpu['load'].every(isNum)
    && isObj(mem) && isNum(mem['totalKB']) && isNum(mem['usedKB'])
    && isObj(net) && isNum(net['rxBps']) && isNum(net['txBps']) && Array.isArray(net['ifaces'])
    && isObj(power) && typeof power['available'] === 'boolean'
    && (power['totalW'] === undefined || isNum(power['totalW']));
}

const num = (v: unknown): number => (typeof v === 'number' && Number.isFinite(v) ? v : NaN);
