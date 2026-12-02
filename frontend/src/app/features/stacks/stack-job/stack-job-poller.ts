import { HttpErrorResponse } from '@angular/common/http';
import { DOCUMENT } from '@angular/common';
import { DestroyRef, inject, signal } from '@angular/core';
import { StackJobStatus } from '../../../core/api/stack';
import { StackService } from '../../../core/api/stack.service';

/** Abstand nach jeder Antwort (stack-ui.md §8.1: nie zwei Anfragen gleichzeitig). */
export const STACK_JOB_POLL_MS = 1000;
/** Abstand nach einem Fehlversuch und Höchstzahl in Folge (§8.2). */
export const STACK_JOB_RETRY_MS = 2000;
export const STACK_JOB_MAX_FAILURES = 5;

/**
 * - `polling`: fragt ab (bzw. wartet bei verborgenem Tab)
 * - `elevation`: `403` – Polling beendet, Job läuft weiter (D4-3)
 * - `lost`: `404 not_found` – Status nicht mehr verfügbar
 * - `unavailable`: fünf Fehlversuche in Folge
 * - `done`: `outcome` gesetzt
 */
export type StackJobPollState = 'polling' | 'elevation' | 'lost' | 'unavailable' | 'done';

/**
 * Polling eines Stack-Jobs (`GET /api/docker/stack-jobs/{jobId}`, ohne Erhöhungsdialog über
 * `NO_ELEVATION_PROMPT`). Die nächste Abfrage startet erst nach der Antwort; bei verborgenem Tab
 * pausiert sie und läuft bei Rückkehr sofort. Aufräumen über `DestroyRef`. Im Injection-Kontext erzeugen.
 */
export class StackJobPoller {
  private readonly api = inject(StackService);
  private readonly destroyRef = inject(DestroyRef);
  private readonly document = inject(DOCUMENT);
  readonly status = signal<StackJobStatus | null>(null);
  readonly state = signal<StackJobPollState>('polling');
  /** Zeit der letzten erfolgreichen Antwort (Kennzeichnung „Stand hh:mm:ss“ nach Abbruch). */
  readonly updatedAt = signal<number | null>(null);
  private timer: ReturnType<typeof setTimeout> | undefined;
  private waitingForVisible = false;
  private inFlight = false;
  private failures = 0;
  private stopped = false;

  constructor(readonly jobId: string) {
    const onVisibility = () => {
      if (this.stopped) return;
      if (this.document.visibilityState === 'hidden') {
        this.clear();
        this.waitingForVisible = true;
      } else if (this.waitingForVisible) {
        this.waitingForVisible = false;
        void this.tick();
      }
    };
    this.document.addEventListener('visibilitychange', onVisibility);
    this.destroyRef.onDestroy(() => {
      this.stop();
      this.document.removeEventListener('visibilitychange', onVisibility);
    });
    void this.tick();
  }

  /** Läuft der Job laut letztem Stand noch (kein Ergebnis bekannt)? */
  running(): boolean {
    return !this.status()?.outcome && this.state() !== 'lost';
  }

  /** Sofort erneut abfragen und das Polling fortsetzen (nach erneuter Erhöhung bzw. „Status erneut abrufen“). */
  resume(): void {
    if (this.destroyRef.destroyed || this.state() === 'done' || this.inFlight) return;
    this.clear();
    this.stopped = false;
    this.failures = 0;
    this.state.set('polling');
    void this.tick();
  }

  stop(): void {
    this.stopped = true;
    this.clear();
  }

  private clear() {
    if (this.timer !== undefined) clearTimeout(this.timer);
    this.timer = undefined;
    this.waitingForVisible = false;
  }

  private schedule(ms: number) {
    if (this.stopped) return;
    if (this.document.visibilityState === 'hidden') {
      this.waitingForVisible = true;
      return;
    }
    this.timer = setTimeout(() => {
      this.timer = undefined;
      void this.tick();
    }, ms);
  }

  private async tick(): Promise<void> {
    if (this.destroyRef.destroyed || this.stopped || this.inFlight) return;
    if (this.document.visibilityState === 'hidden') {
      this.waitingForVisible = true;
      return;
    }
    this.inFlight = true;
    try {
      const status = await this.api.job(this.jobId);
      if (this.stopped) return;
      this.failures = 0;
      this.status.set(status);
      this.updatedAt.set(Date.now());
      if (status.outcome) {
        this.state.set('done');
        this.stop();
        return;
      }
      this.schedule(STACK_JOB_POLL_MS);
    } catch (error) {
      if (this.stopped) return;
      const code = error instanceof HttpErrorResponse ? (error.error as { error?: unknown } | null)?.error : undefined;
      if (error instanceof HttpErrorResponse && error.status === 403) {
        this.state.set(code === 'elevation_required' ? 'elevation' : 'unavailable');
        this.stop();
      } else if (error instanceof HttpErrorResponse && error.status === 404) {
        this.state.set('lost');
        this.stop();
      } else if (++this.failures >= STACK_JOB_MAX_FAILURES) {
        this.state.set('unavailable');
        this.stop();
      } else {
        this.schedule(STACK_JOB_RETRY_MS);
      }
    } finally {
      this.inFlight = false;
    }
  }
}
