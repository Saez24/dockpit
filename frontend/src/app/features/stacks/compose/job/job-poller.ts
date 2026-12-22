import { DOCUMENT } from '@angular/common';
import { HttpErrorResponse } from '@angular/common/http';
import { DestroyRef, inject, signal } from '@angular/core';
import { ComposeJob, JOB_LINES_MAX } from '../../../../core/api/compose';
import { ComposeService } from '../../../../core/api/compose.service';

export const COMPOSE_JOB_POLL_MS = 1000;
export const COMPOSE_JOB_RETRY_MS = 2000;
export const COMPOSE_JOB_MAX_FAILURES = 5;

export interface JobLine {
  n: number;
  text: string;
}

/**
 * - `elevation`: `403`, Polling beendet, der Job läuft weiter
 * - `lost`: `404`, kein Status mehr
 * - `unavailable`: mehrere Fehlversuche in Folge
 * - `done`: `outcome` gesetzt (nicht `phase`)
 */
export type JobPollState = 'polling' | 'elevation' | 'lost' | 'unavailable' | 'done';

/**
 * Polling eines Jobs: nächste Abfrage erst nach der Antwort, `?from=<next>`, Pause bei verborgenem
 * Tab. Im Injection-Kontext erzeugen.
 */
export class ComposeJobPoller {
  private readonly api = inject(ComposeService);
  private readonly document = inject(DOCUMENT);
  private readonly destroyRef = inject(DestroyRef);
  readonly job = signal<ComposeJob | null>(null);
  readonly lines = signal<JobLine[]>([]);
  readonly gap = signal(false);
  readonly state = signal<JobPollState>('polling');
  /** Letzte beobachtete Phase vor `done`; am Ende liefert der Server immer `done`. */
  readonly lastPhase = signal<ComposeJob['phase'] | null>(null);
  private next = 0;
  private failures = 0;
  private timer: ReturnType<typeof setTimeout> | undefined;
  private inFlight = false;
  private waiting = false;
  private stopped = false;

  constructor(private readonly jobId: string) {
    const onVisibility = () => {
      if (this.document.visibilityState !== 'hidden' && this.waiting) {
        this.waiting = false;
        void this.tick();
      }
    };
    this.document.addEventListener('visibilitychange', onVisibility);
    this.destroyRef.onDestroy(() => {
      this.stopped = true;
      clearTimeout(this.timer);
      this.document.removeEventListener('visibilitychange', onVisibility);
    });
    void this.tick();
  }

  resume() {
    if (this.inFlight || this.state() === 'done') return;
    clearTimeout(this.timer);
    this.failures = 0;
    this.state.set('polling');
    void this.tick();
  }

  private schedule(ms: number) {
    this.timer = setTimeout(() => void this.tick(), ms);
  }

  private async tick() {
    if (this.stopped || this.inFlight) return;
    if (this.document.visibilityState === 'hidden') {
      this.waiting = true;
      return;
    }
    this.inFlight = true;
    try {
      const job = await this.api.job(this.jobId, this.next);
      if (this.stopped) return;
      this.failures = 0;
      this.append(job);
      if (job.phase !== 'done') this.lastPhase.set(job.phase);
      this.job.set(job);
      if (job.outcome) this.state.set('done');
      else this.schedule(COMPOSE_JOB_POLL_MS);
    } catch (error) {
      if (this.stopped) return;
      const status = error instanceof HttpErrorResponse ? error.status : 0;
      if (status === 403) this.state.set('elevation');
      else if (status === 404) this.state.set('lost');
      else if (++this.failures >= COMPOSE_JOB_MAX_FAILURES) this.state.set('unavailable');
      else this.schedule(COMPOSE_JOB_RETRY_MS);
    } finally {
      this.inFlight = false;
    }
  }

  private append(job: ComposeJob) {
    if (job.from > this.next) this.gap.set(true);
    this.next = job.next;
    if (!job.lines.length) return;
    const added = job.lines.map((text, i) => ({ n: job.from + i, text }));
    this.lines.update((old) => [...old, ...added].slice(-JOB_LINES_MAX));
  }
}
