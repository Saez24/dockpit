import { afterNextRender, Component, computed, DestroyRef, ElementRef, inject, Injector, input, output, signal } from '@angular/core';
import { MatButton } from '@angular/material/button';
import { ImagePullService } from '../../../core/api/image-pull.service';
import { MissingImage } from '../../../core/api/stack';
import { LocaleService } from '../../../core/i18n/locale.service';
import { ImagePull, PullSettled } from '../../containers/pull/image-pull';

export type ChainRowState = 'waiting' | 'running' | 'pulled' | 'present' | 'failed' | 'cancelled' | 'rateLimited';

interface ChainRow {
  ref: string;
  services: string[];
}

/**
 * Fehlende Images vor dem Bereitstellen (stack-ui.md §6): **eine** Bestätigung für die ganze Liste
 * (D-7), danach nacheinander über `app-image-pull` ohne Einzelrückfrage. Gleiche Refs mehrerer
 * Dienste werden einmal geladen. Fehlschlag oder Abbruch hält die Kette an; „Erneut versuchen“
 * setzt bei der gescheiterten Zeile an. `rate_limited` wartet und fährt selbst fort.
 */
@Component({
  selector: 'app-stack-pull-chain',
  imports: [ImagePull, MatButton],
  templateUrl: './stack-pull-chain.html',
  styleUrl: './stack-pull-chain.scss',
})
export class StackPullChain {
  protected readonly locale = inject(LocaleService);
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);
  private readonly pull = inject(ImagePullService);
  private readonly injector = inject(Injector);
  private readonly destroyRef = inject(DestroyRef);

  readonly images = input.required<MissingImage[]>();
  /** Alle Images geladen bzw. schon vorhanden. */
  readonly completed = output<void>();
  readonly active = output<boolean>();
  /** Ansage für die Live-Region der Seite (nur Start und Ende je Image). */
  readonly announce = output<string>();

  protected readonly rows = computed<ChainRow[]>(() => {
    const byRef = new Map<string, string[]>();
    for (const m of this.images()) byRef.set(m.ref, [...(byRef.get(m.ref) ?? []), m.service]);
    return [...byRef].map(([ref, services]) => ({ ref, services }));
  });
  protected readonly states = signal<ChainRowState[]>([]);
  protected readonly confirming = signal(false);
  /** Index der laufenden Zeile, sonst -1. */
  protected readonly current = signal(-1);
  /** Erhöht bei jedem Start einer Zeile: neue `app-image-pull`-Instanz (Autostart genau einmal). */
  protected readonly attempt = signal(0);
  protected readonly waitSeconds = signal(0);
  protected readonly stopped = signal(false);
  protected readonly policy = signal<'loading' | 'enabled' | 'disabled'>('loading');
  protected readonly policyText = signal('');
  protected readonly error = signal('');
  protected readonly started = computed(() => this.states().some((s) => s !== 'waiting'));
  private timer: ReturnType<typeof setTimeout> | undefined;
  private countdown: ReturnType<typeof setInterval> | undefined;

  constructor() {
    this.destroyRef.onDestroy(() => this.clearTimers());
    this.focus('#stack-pull-title');
    void this.loadPolicy();
  }

  protected stateOf(i: number): ChainRowState {
    return this.states()[i] ?? 'waiting';
  }

  protected stateText(i: number): string {
    const state = this.stateOf(i);
    return state === 'rateLimited'
      ? this.locale.format('stacks.images.state.rateLimited', { seconds: this.waitSeconds() })
      : this.locale.t(`stacks.images.state.${state}`);
  }

  protected askAll() {
    if (this.policy() !== 'enabled') return;
    this.confirming.set(true);
    this.focus('[data-action="pull-all-confirm"]');
  }

  protected cancelAsk() {
    this.confirming.set(false);
    this.focus('[data-action="pull-all"]');
  }

  /** Bestätigt: ab der ersten nicht geladenen Zeile nacheinander laden. */
  protected startAll() {
    if (this.policy() !== 'enabled' || this.current() !== -1) return;
    this.confirming.set(false);
    this.stopped.set(false);
    this.error.set('');
    this.active.emit(true);
    if (!this.states().length) this.states.set(this.rows().map(() => 'waiting'));
    this.next();
  }

  /** „Erneut versuchen“ ab der gescheiterten Zeile. */
  protected retry() {
    this.states.update((s) => s.map((x) => (x === 'failed' || x === 'cancelled' ? 'waiting' : x)));
    this.startAll();
  }

  protected onSettled(i: number, result: PullSettled) {
    if (i !== this.current()) return;
    const ref = this.rows()[i].ref;
    switch (result.kind) {
      case 'pulled':
      case 'present':
        this.setState(i, result.kind);
        this.announce.emit(`${ref}: ${this.locale.t(`stacks.images.state.${result.kind}`)}`);
        this.current.set(-1);
        this.next();
        return;
      case 'error':
        if (result.retryAfter !== null) {
          this.wait(i, result.retryAfter);
          return;
        }
        this.error.set(result.text);
        this.fail(i, 'failed');
        return;
      case 'cancelled':
        this.fail(i, 'cancelled');
        return;
      case 'disabled':
        this.policy.set('disabled');
        this.policyText.set(this.locale.t('pull.disabled.policy'));
        this.fail(i, 'failed');
        return;
      default:
        this.fail(i, 'failed');
    }
  }

  private next() {
    const i = this.states().findIndex((s) => s === 'waiting');
    if (i === -1) {
      this.current.set(-1);
      this.active.emit(false);
      this.announce.emit(this.locale.t('stacks.images.done'));
      this.completed.emit();
      return;
    }
    this.setState(i, 'running');
    this.current.set(i);
    this.attempt.update((n) => n + 1);
    this.announce.emit(`${this.rows()[i].ref}: ${this.locale.t('stacks.images.state.running')}`);
  }

  private fail(i: number, state: 'failed' | 'cancelled') {
    this.setState(i, state);
    this.current.set(-1);
    this.stopped.set(true);
    this.active.emit(false);
    this.announce.emit(`${this.rows()[i].ref}: ${this.locale.t(`stacks.images.state.${state}`)}`);
    this.focus('[data-action="pull-retry"]');
  }

  /** `rate_limited` (3/min je Benutzer): Zeile wartet und startet danach selbst erneut. */
  private wait(i: number, seconds: number) {
    this.setState(i, 'rateLimited');
    this.waitSeconds.set(seconds);
    this.clearTimers();
    this.countdown = setInterval(() => this.waitSeconds.update((s) => Math.max(0, s - 1)), 1000);
    this.timer = setTimeout(() => {
      this.clearTimers();
      this.setState(i, 'running');
      this.attempt.update((n) => n + 1);
    }, seconds * 1000);
  }

  private setState(i: number, state: ChainRowState) {
    this.states.update((s) => s.map((x, j) => (j === i ? state : x)));
  }

  private clearTimers() {
    if (this.timer !== undefined) clearTimeout(this.timer);
    if (this.countdown !== undefined) clearInterval(this.countdown);
    this.timer = undefined;
    this.countdown = undefined;
  }

  private async loadPolicy() {
    try {
      const config = await this.pull.loadConfig();
      if (this.destroyRef.destroyed) return;
      this.policy.set(config.enabled ? 'enabled' : 'disabled');
      if (!config.enabled) {
        this.policyText.set(this.locale.t(config.reason === 'unavailable'
          ? 'pull.disabled.unavailable' : 'pull.disabled.policy'));
      }
    } catch (error) {
      if (this.destroyRef.destroyed) return;
      this.policy.set('disabled');
      this.policyText.set(this.locale.errorText(error));
    }
  }

  private focus(selector: string) {
    afterNextRender(() => this.host.nativeElement.querySelector<HTMLElement>(selector)?.focus(), { injector: this.injector });
  }
}
