import { HttpClient, HttpContext, HttpErrorResponse } from '@angular/common/http';
import { computed, DestroyRef, effect, inject, InjectionToken, Service, signal, untracked } from '@angular/core';
import { Router } from '@angular/router';
import { firstValueFrom } from 'rxjs';
import { NO_ELEVATION_PROMPT } from '../auth/auth.interceptor';
import { AuthService } from '../auth/auth.service';
import { isPullConfig, isPullStarted, isPullStatus, parsePullStatus, PULL_JOB_ID, PullConfig, PullStarted, PullStatus } from './image-pull';

const BASE = '/api/docker/images/pull';
const CLOSED = 2;
/** Fehlgeschlagene automatische Neuverbindungen in Folge, danach nur noch per Button. */
export const PULL_MAX_RECONNECTS = 5;

/**
 * Zustand der Fortschrittsverbindung:
 * - `idle`: kein Strom offen (kein Job, Job beendet oder niemand schaut zu)
 * - `live` / `reconnecting`: Strom offen bzw. Browser verbindet neu
 * - `elevation`: Verwaltungszugriff abgelaufen; der Job läuft weiter (Spec §8, F-6)
 * - `lost`: Server kennt den Job nicht mehr (Dienst neu gestartet?)
 * - `unavailable`: Strom abgelehnt oder Helper weg; neuer Versuch nur per Button
 */
export type PullStreamState = 'idle' | 'live' | 'reconnecting' | 'elevation' | 'lost' | 'unavailable';

export interface PullJob {
  jobId: string;
  ref: string;
  pinnedByDigest: boolean;
  /** Letzter Status; `null` bis zum ersten Ereignis. */
  status: PullStatus | null;
}

/** Ausschnitt von `EventSource`, den der Dienst benutzt (austauschbar für Tests). */
export interface PullEventSource {
  readonly readyState: number;
  addEventListener(type: string, listener: (e: Event) => void): void;
  close(): void;
}

/** Nur eigene, relative URLs; same-origin sendet das Session-Cookie ohne `withCredentials`. */
export const PULL_EVENT_SOURCE = new InjectionToken<(url: string) => PullEventSource>('PULL_EVENT_SOURCE', {
  providedIn: 'root',
  factory: () => (url: string) => new EventSource(url),
});

/** Abo-Handle aus `watch()`; `stop()` ist idempotent. */
export interface PullWatch {
  stop(): void;
}

/**
 * Image laden (docs/specs/image-pull.md §8/§9). Hält den laufenden Job der Sitzung als Signal,
 * damit Verlassen und Wiederöffnen des Formulars den Fortschritt wieder aufnimmt.
 * Der SSE-Strom ist nur offen, solange jemand zuschaut (`watch()`) und der Job läuft.
 */
@Service()
export class ImagePullService {
  private readonly http = inject(HttpClient);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);
  private readonly createSource = inject(PULL_EVENT_SOURCE);

  readonly job = signal<PullJob | null>(null);
  readonly stream = signal<PullStreamState>('idle');
  /** Job läuft laut letztem Stand (kein Ergebnis, nicht verloren). */
  readonly running = computed(() => {
    const job = this.job();
    return !!job && !job.status?.outcome && this.stream() !== 'lost';
  });

  private config: Promise<PullConfig> | null = null;
  private source: PullEventSource | null = null;
  /** Erhöht bei jedem Öffnen/Schließen: späte Ereignisse alter Verbindungen verwerfen. */
  private generation = 0;
  private readonly watches = new Set<PullWatch>();
  private reconnects = 0;

  constructor() {
    let prevUser: string | null | undefined;
    effect(() => {
      const user = this.auth.user();
      if (prevUser !== undefined && user !== prevUser) untracked(() => this.reset());
      prevUser = user;
    });
    // Erhöhung abgelaufen: Server beendet den Strom ohnehin; nicht neu verbinden (IP-1, F-6).
    effect(() => {
      if (!this.auth.elevated() && untracked(() => !!this.source)) {
        untracked(() => {
          this.close();
          this.stream.set('elevation');
        });
      }
    });
    inject(DestroyRef).onDestroy(() => this.close());
  }

  /** `GET …/pull/config`, einmal je Sitzung; ein Fehler wird nicht gemerkt. */
  loadConfig(): Promise<PullConfig> {
    this.config ??= firstValueFrom(this.http.get<unknown>(`${BASE}/config`)).then((value) => {
      if (!isPullConfig(value)) throw new Error('invalid pull config');
      return value;
    });
    this.config.catch(() => { this.config = null; });
    return this.config;
  }

  /** `POST …/pull`; Fehler kommen als HttpErrorResponse (Erhöhung erledigt der Interceptor). */
  async start(ref: string): Promise<PullStarted> {
    const value = await firstValueFrom(this.http.post<unknown>(BASE, { ref }));
    if (!isPullStarted(value)) throw new Error('invalid pull response');
    const current = this.job();
    // 200 = laufender Pull desselben Nutzers: bekannten Stand behalten.
    const status = current?.jobId === value.jobId ? current.status : null;
    this.close();
    this.job.set({ jobId: value.jobId, ref: value.ref, pinnedByDigest: value.pinnedByDigest, status });
    this.stream.set('idle');
    this.reconnects = 0;
    if (this.watches.size) this.open();
    return value;
  }

  /** `POST …/pull/{jobId}/cancel` mit leerem Body; das Ergebnis kommt über den Strom. */
  async cancel(): Promise<void> {
    const job = this.job();
    if (!job) return;
    await firstValueFrom(this.http.post<unknown>(`${BASE}/${encodeURIComponent(job.jobId)}/cancel`, null));
  }

  /** Fortschritt beobachten; der Strom bleibt offen, bis der letzte Beobachter `stop()` ruft. */
  watch(): PullWatch {
    const handle: PullWatch = {
      stop: () => {
        if (!this.watches.delete(handle) || this.watches.size) return;
        this.close();
        if (this.stream() === 'live' || this.stream() === 'reconnecting') this.stream.set('idle');
      },
    };
    this.watches.add(handle);
    if (!this.source && this.running() && this.stream() === 'idle') this.open();
    return handle;
  }

  /**
   * Stand neu holen und, falls der Job noch läuft, wieder verbinden („Erneut verbinden“,
   * nach erneuter Erhöhung). Ein `403` setzt nur `elevation`; den Passwort-Dialog öffnet der Aufrufer.
   */
  async resume(): Promise<void> {
    const job = this.job();
    if (!job || this.source) return;
    this.reconnects = 0;
    await this.refresh(job.jobId, true);
  }

  /** Beendeten oder verlorenen Job aus der Anzeige nehmen. */
  dismiss(): void {
    if (this.running()) return;
    this.close();
    this.job.set(null);
    this.stream.set('idle');
  }

  private reset(): void {
    this.close();
    this.config = null;
    this.job.set(null);
    this.stream.set('idle');
  }

  private open(): void {
    const job = this.job();
    if (!job || !PULL_JOB_ID.test(job.jobId)) return;
    this.close();
    const gen = ++this.generation;
    const es = this.createSource(`${BASE}/${encodeURIComponent(job.jobId)}/stream`);
    this.source = es;
    this.stream.set('live');
    const current = (fn: (e: Event) => void) => (e: Event) => { if (gen === this.generation) fn(e); };
    es.addEventListener('status', current((e) => this.onStatus(job.jobId, e, false)));
    es.addEventListener('done', current((e) => this.onStatus(job.jobId, e, true)));
    es.addEventListener('session', current(() => this.endSession()));
    // Ein Listener für beides: Server-Ereignis `error` (MessageEvent mit Daten) und Verbindungsfehler.
    es.addEventListener('error', current((e) => {
      const data = (e as MessageEvent<unknown>).data;
      if (typeof data === 'string') this.onServerError(data);
      else void this.onConnectionError(job.jobId, es);
    }));
  }

  private close(): void {
    this.generation++;
    const es = this.source;
    this.source = null;
    es?.close();
  }

  private onStatus(jobId: string, e: Event, done: boolean): void {
    const status = parsePullStatus((e as MessageEvent<unknown>).data);
    if (status && status.jobId === jobId) this.setStatus(status);
    this.reconnects = 0;
    if (this.stream() !== 'live') this.stream.set('live');
    if (done || status?.outcome) {
      // Server schließt nach `done`; ohne `close()` verbände EventSource sich neu.
      this.close();
      this.stream.set('idle');
    }
  }

  private onServerError(data: string): void {
    this.close();
    let code = '';
    try {
      const value: unknown = JSON.parse(data);
      if (typeof value === 'object' && value !== null) code = String((value as Record<string, unknown>)['error'] ?? '');
    } catch { /* unbekannt */ }
    // Kommt nicht über den Interceptor: Ablehnung selbst melden.
    if (code === 'elevation_required') this.auth.rejectElevation();
    this.stream.set(code === 'elevation_required' ? 'elevation' : code === 'not_found' ? 'lost' : 'unavailable');
  }

  private async onConnectionError(jobId: string, es: PullEventSource): Promise<void> {
    if (es.readyState !== CLOSED) {
      // Netz weg: EventSource verbindet selbst neu (Server schlägt 3 s vor), aber nicht endlos.
      if (++this.reconnects < PULL_MAX_RECONNECTS) {
        this.stream.set('reconnecting');
        return;
      }
      this.close();
      this.stream.set('unavailable');
      return;
    }
    // Aufbau abgelehnt (EventSource liefert keinen Status): Stand einmal per GET klären.
    this.close();
    if (!this.auth.elevated()) {
      this.stream.set('elevation');
      return;
    }
    await this.refresh(jobId, false);
  }

  /** GET Status; `reopen` = bei laufendem Job wieder verbinden (sonst nur `unavailable`). */
  private async refresh(jobId: string, reopen: boolean): Promise<void> {
    const gen = this.generation;
    try {
      const value = await firstValueFrom(this.http.get<unknown>(`${BASE}/${encodeURIComponent(jobId)}`,
        { context: new HttpContext().set(NO_ELEVATION_PROMPT, true) }));
      if (gen !== this.generation || this.job()?.jobId !== jobId) return;
      if (!isPullStatus(value) || value.jobId !== jobId) {
        this.stream.set('unavailable');
        return;
      }
      this.setStatus({ ...value, imageId: value.imageId ?? null });
      if (value.outcome) this.stream.set('idle');
      else if (reopen && this.watches.size) this.open();
      else this.stream.set(reopen ? 'idle' : 'unavailable');
    } catch (error) {
      if (gen !== this.generation || this.job()?.jobId !== jobId) return;
      const status = error instanceof HttpErrorResponse ? error.status : 0;
      this.stream.set(status === 404 ? 'lost' : status === 403 ? 'elevation' : 'unavailable');
    }
  }

  private setStatus(status: PullStatus): void {
    this.job.update((job) => (job && job.jobId === status.jobId
      ? { ...job, ref: status.ref, pinnedByDigest: status.pinnedByDigest, status }
      : job));
  }

  private endSession(): void {
    this.close();
    this.stream.set('idle');
    this.auth.expire();
    void this.router.navigate(['/login']);
  }
}
