import {
  Component, ElementRef, Injector, OnInit, afterNextRender, afterRenderEffect, computed, effect, inject, input, output,
  signal, untracked, viewChild, runInInjectionContext,
} from '@angular/core';
import { MatButton } from '@angular/material/button';
import { ComposeJob, Warning } from '../../../../core/api/compose';
import { ComposeService } from '../../../../core/api/compose.service';
import { AuthService } from '../../../../core/auth/auth.service';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { SafeText } from '../../../../shared/safe-text/safe-text';
import { composeErrorText } from '../shared/compose-texts';
import { ComposeWarnings } from '../shared/warnings';
import { ComposeJobPoller } from './job-poller';

const DEPLOY_STEPS = ['folders', 'up', 'verify', 'done'] as const;
type Step = (typeof DEPLOY_STEPS)[number];
/** Gründe, die den gescheiterten Schritt eindeutig benennen. */
const REASON_STEP: Readonly<Record<string, Step>> = {
  folders: 'folders', sandbox: 'up', unit: 'up', up: 'up', timeout: 'up', verify: 'verify',
};
const STEP_MARKS = { done: '✓', current: '●', failed: '✗', open: '○' } as const;

/**
 * Schritt, an dem ein Job ohne Erfolg endete. Ohne eindeutigen Grund (`state`, abgebrochen,
 * unterbrochen) zählt die zuletzt gesehene Phase, sonst ob Compose schon etwas ausgegeben hat.
 */
function stoppedAt(job: ComposeJob, seen: ComposeJob['phase'] | null): Step {
  if (Object.hasOwn(REASON_STEP, job.reason)) return REASON_STEP[job.reason];
  const ran = seen === 'up' || seen === 'verify' || (!seen && job.next > 0);
  // `state` nach dem Start von Compose: erst das Speichern des Stands ist gescheitert.
  if (job.reason === 'state') return ran ? 'done' : 'folders';
  if (seen === 'folders' || seen === 'up' || seen === 'verify') return seen;
  return ran ? 'up' : 'folders';
}

/**
 * Fortschritt und Ergebnis eines Jobs (stack-compose-ui.md §8). Ausgabe ausschließlich als Text.
 * Das Ende wird an `outcome` erkannt.
 */
@Component({
  selector: 'app-compose-job',
  imports: [ComposeWarnings, MatButton, SafeText],
  styleUrl: './job.scss',
  templateUrl: './job.html',
})
export class ComposeJobView implements OnInit {
  protected readonly locale = inject(LocaleService);
  private readonly api = inject(ComposeService);
  private readonly auth = inject(AuthService);
  private readonly injector = inject(Injector);

  readonly jobId = input.required<string>();
  readonly name = input.required<string>();
  /** Warnungen des geprüften Stands, die nicht neu waren (eingeklappt). */
  readonly hints = input<Warning[]>([]);
  /** i18n-Keys, die während und nach dem Lauf stehen bleiben (Aktualisieren, vorheriger Stand). */
  readonly notes = input<string[]>([]);
  /** Es gibt einen bereitgestellten Stand, der angeboten werden darf. */
  readonly canPrevious = input(false);
  /** Der Lauf aktualisiert den bereitgestellten Stand. */
  readonly update = input(false);
  readonly previous = output<void>();
  readonly startAgain = output<void>();
  readonly closed = output<void>();
  /** Einmal, sobald `outcome` bekannt ist. */
  readonly finished = output<void>();

  protected readonly poller = signal<ComposeJobPoller | null>(null);
  protected readonly job = computed(() => this.poller()?.job() ?? null);
  protected readonly state = computed(() => this.poller()?.state() ?? 'polling');
  protected readonly running = computed(() => this.state() !== 'lost' && !this.job()?.outcome);
  protected readonly cancelling = signal(false);
  protected readonly error = signal('');
  protected readonly atEnd = signal(true);
  private readonly log = viewChild<ElementRef<HTMLPreElement>>('log');
  private readonly result = viewChild<ElementRef<HTMLElement>>('result');

  protected readonly offerPrevious = computed(() => {
    const job = this.job();
    return this.canPrevious() && job?.kind === 'deploy'
      && (job.outcome === 'failed' || job.outcome === 'cancelled' || job.outcome === 'interrupted');
  });
  protected readonly startFailed = computed(() => {
    const job = this.job();
    return job?.kind === 'start' && job.outcome === 'failed' && job.reason === 'start';
  });
  private readonly action = computed(() => {
    const kind = this.job()?.kind ?? 'deploy';
    return kind === 'deploy' && this.update() ? 'update' : kind;
  });
  protected readonly title = computed(() => {
    const running = `compose.job.title.${this.action()}`;
    const ended = `${running}.${this.job()?.outcome}`;
    return this.locale.format(this.locale.has(ended) ? ended : running, { name: this.name() });
  });
  protected readonly steps = computed(() => {
    const job = this.job();
    if (job && job.kind !== 'deploy') return [];
    const failed = !!job?.outcome && job.outcome !== 'applied';
    const phase = job?.phase ?? 'folders';
    const at = DEPLOY_STEPS.indexOf(failed ? stoppedAt(job, this.poller()!.lastPhase()) : (phase as Step));
    return DEPLOY_STEPS.map((step, i) => {
      const state: keyof typeof STEP_MARKS = job?.outcome === 'applied' || i < at ? 'done'
        : i > at ? 'open' : failed ? 'failed' : 'current';
      return { step, state, mark: STEP_MARKS[state], outcome: state === 'failed' ? job!.outcome : '' };
    });
  });
  /** Text für die Status-Region: Phase während des Laufs, sonst Ergebnis. */
  protected readonly statusText = computed(() => {
    const job = this.job();
    if (!job) return this.locale.t('common.loading');
    if (!job.outcome) return this.locale.t(`compose.job.phase.${job.phase}`);
    if (job.outcome === 'removed') return this.locale.format('compose.remove.done', { name: this.name() });
    if (job.outcome === 'remove_partial') return this.locale.t('compose.remove.partial');
    if (job.kind === 'deploy') {
      const update = `compose.job.update.${job.outcome}`;
      return this.locale.t(this.update() && this.locale.has(update) ? update : `compose.job.outcome.${job.outcome}`);
    }
    if (job.outcome === 'applied') {
      return this.locale.format(job.kind === 'stop' ? 'compose.action.done' : 'compose.action.startedDone', { name: this.name() });
    }
    if (job.outcome === 'failed') return this.locale.t(job.kind === 'stop' ? 'compose.job.stopFailed' : 'compose.job.startFailed');
    return this.locale.t(`compose.outcome.${job.outcome}`);
  });
  protected readonly reasonText = computed(() => {
    const reason = this.job()?.reason;
    const key = `compose.job.reason.${reason}`;
    return reason && this.locale.has(key) ? this.locale.t(key) : '';
  });

  constructor() {
    afterRenderEffect(() => {
      this.poller()?.lines();
      const log = this.log()?.nativeElement;
      if (log && untracked(this.atEnd)) log.scrollTop = log.scrollHeight;
    });
    effect(() => {
      if (this.state() !== 'done') return;
      untracked(() => {
        this.finished.emit();
        afterNextRender(() => this.result()?.nativeElement.focus(), { injector: this.injector });
      });
    });
  }

  ngOnInit() {
    this.poller.set(runInInjectionContext(this.injector, () => new ComposeJobPoller(this.jobId())));
  }

  protected onScroll() {
    const log = this.log()!.nativeElement;
    this.atEnd.set(log.scrollHeight - log.scrollTop - log.clientHeight < 8);
  }

  protected toEnd() {
    const log = this.log()!.nativeElement;
    log.scrollTop = log.scrollHeight;
    this.atEnd.set(true);
  }

  protected async elevate() {
    if (await this.auth.requestElevation()) this.poller()?.resume();
  }

  protected async cancel() {
    this.cancelling.set(true);
    this.error.set('');
    try {
      await this.api.cancel(this.jobId());
    } catch (error) {
      this.error.set(`${this.locale.t('compose.job.cancelFailed')} ${composeErrorText(this.locale, error)}`);
      this.cancelling.set(false);
    }
  }
}
