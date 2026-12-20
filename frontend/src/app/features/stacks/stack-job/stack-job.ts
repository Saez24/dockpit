import { DatePipe } from '@angular/common';
import { afterNextRender, Component, computed, DestroyRef, effect, ElementRef, inject, Injector, input, output, untracked } from '@angular/core';
import { MatButton } from '@angular/material/button';
import { RouterLink } from '@angular/router';
import { StackAction, StackJobObject, StackJobStatus } from '../../../core/api/stack';
import { AuthService } from '../../../core/auth/auth.service';
import { LocaleService } from '../../../core/i18n/locale.service';
import { stackNoticeId, UpdateNotice } from '../../containers/update/update-notice';
import { StackChownCommand } from '../shared/stack-chown-command';
import type { StackJobPlan } from '../shared/stack-job-plan';
import { StackJobPoller } from './stack-job-poller';

/** Dienstphasen, ab denen die neue Version gestartet war (für den Zusatz `rolledBackData`, E8). */
const STARTED_PHASES: ReadonlySet<string> = new Set(['new_started', 'verified', 'rolling_back', 'rolled_back']);
const DONE_PHASES: ReadonlySet<string> = new Set(['verified']);
const BACK_PHASES: ReadonlySet<string> = new Set(['rolling_back', 'rolled_back']);
const OBJECT_GROUPS = [
  { kind: 'container', label: 'stacks.remove.containers' },
  { kind: 'network', label: 'remove.networks' },
  { kind: 'volume', label: 'stacks.remove.volumes' },
] as const;

interface Row {
  service: string;
  action: StackAction | null;
  phase: string;
  current: boolean;
  glyph: 'wait' | 'run' | 'done' | 'back';
}

/**
 * Fortschritt und Ergebnis eines Stack-Jobs (Bereitstellen, Aktualisieren, Entfernen; stack-ui.md §8).
 * Texte nur aus `outcome`, `code`, `step`, Phasen und `notes` – `message` des Servers nie.
 * Polling über {@link StackJobPoller}; bei `403` endet es (D4-3), „Verwaltungszugriff anfordern“
 * fragt danach einmal sofort ab und setzt fort.
 */
@Component({
  selector: 'app-stack-job',
  imports: [DatePipe, MatButton, RouterLink, StackChownCommand],
  templateUrl: './stack-job.html',
  styleUrl: './stack-job.scss',
})
export class StackJob {
  protected readonly locale = inject(LocaleService);
  private readonly auth = inject(AuthService);
  private readonly destroyRef = inject(DestroyRef);
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);
  private readonly injector = inject(Injector);

  readonly poller = input.required<StackJobPoller>();
  readonly name = input.required<string>();
  readonly plan = input<StackJobPlan | null>(null);
  /** „Schließen“ nach dem Ergebnis: zurück zum Editor. */
  readonly closed = output<void>();

  protected readonly status = computed(() => this.poller().status());
  protected readonly state = computed(() => this.poller().state());
  protected readonly outcome = computed(() => this.status()?.outcome ?? null);
  private readonly notice = inject(UpdateNotice);
  /** Art des Jobs: vor der ersten Antwort aus dem Plan, danach aus `kind`. */
  protected readonly kind = computed<'apply' | 'update' | 'remove'>(() => {
    const kind = this.status()?.kind;
    if (kind) return kind === 'stack_update' ? 'update' : kind === 'stack_remove' ? 'remove' : 'apply';
    return this.plan()?.remove ? 'remove' : this.plan()?.update ? 'update' : 'apply';
  });
  /** Stack-Update (container-update.md §9) statt Bereitstellung. */
  protected readonly update = computed(() => this.kind() === 'update');
  /** Ergebnis je Objekt (nur Entfernen), nach Art gruppiert. */
  protected readonly objectGroups = computed(() => {
    const objects = this.status()?.objects ?? [];
    return OBJECT_GROUPS.map((g) => ({ ...g, items: objects.filter((o) => o.kind === g.kind) })).filter((g) => g.items.length);
  });
  protected readonly hintKeys = computed(() =>
    (this.status()?.hints ?? []).map((h) => `update.hint.${h}`).filter((k) => this.locale.has(k)));

  /** Ansage nur bei Wechsel von Phase oder aktuellem Dienst (gleicher Text → keine neue Ansage). */
  protected readonly phaseText = computed(() => {
    const s = this.status();
    if (!s) return '';
    if (s.outcome) return '';
    const own = this.textKey(`phase.${s.phase}`);
    const phase = this.key(this.locale.has(own) ? own : `stacks.job.phase.${s.phase}`, '');
    return s.currentService && s.phase === 'services'
      ? `${phase} ${this.locale.format('stacks.job.current', { service: s.currentService })}` : phase;
  });

  protected readonly rows = computed<Row[]>(() => {
    const s = this.status();
    const plan = this.plan();
    const byService = new Map((s?.services ?? []).map((x) => [x.service, x]));
    const order = plan?.order.length ? plan.order : (s?.services ?? []).map((x) => x.service);
    return order.map((service) => {
      const entry = byService.get(service);
      const phase = entry?.phase ?? '';
      const current = !s?.outcome && s?.currentService === service;
      const glyph = BACK_PHASES.has(phase) ? 'back' : DONE_PHASES.has(phase) ? 'done' : current || phase ? 'run' : 'wait';
      return { service, action: entry?.action ?? plan?.actions[service] ?? null, phase, current, glyph };
    });
  });

  protected readonly stepText = computed(() => {
    const step = this.status()?.step;
    return step ? this.key(`stacks.job.step.${step}`, 'stacks.job.step.unknown') : '';
  });
  protected readonly codeText = computed(() => {
    const code = this.status()?.code;
    return code ? this.key(`stacks.job.code.${code}`, this.textKey('failed')) : '';
  });
  protected readonly lastStateText = computed(() => {
    const s = this.status();
    if (!s?.lastState) return '';
    const state = this.key(`stacks.job.lastState.${s.lastState}`, 'stacks.job.lastState.unknown');
    const line = this.locale.format('stacks.job.lastStateLine', { state });
    return s.exitCode !== undefined ? `${line} ${this.locale.format('stacks.job.exitCode', { code: s.exitCode })}` : line;
  });
  /** E8: Zusatz nur, wenn ein Dienst mit `rollback_data_compat` schon gestartet war. */
  protected readonly dataMayBeMigrated = computed(() => {
    const status = this.status();
    if (status?.dataMayBeMigrated) return true;
    const compat = new Set(this.plan()?.compat ?? []);
    return (status?.services ?? []).some((s) => compat.has(s.service) && STARTED_PHASES.has(s.phase));
  });

  constructor() {
    this.focus('#stack-job-title');
    effect(() => {
      if (this.outcome() || this.state() !== 'polling') untracked(() => this.focus(this.outcome() ? '#stack-job-result' : '#stack-job-alert'));
    });
    effect(() => {
      const status = this.status();
      if (status?.outcome && this.update()) untracked(() => this.keepNotice(status));
    });
  }

  /** Text je Art: `stacks.job.<update|remove>.<key>`, beim Bereitstellen `stacks.job.<key>`. */
  protected textKey(key: string): string {
    const kind = this.kind();
    return kind === 'apply' ? `stacks.job.${key}` : `stacks.job.${kind}.${key}`;
  }

  /** Offene Objekte gelten nach dem Ende als nicht entfernt. */
  protected objectResult(o: StackJobObject): string {
    const result = o.result || (this.outcome() ? 'notRemoved' : 'open');
    return this.locale.t(`stacks.job.remove.result.${result}`);
  }

  /** Nach dem Ergebnis bleibt nur ein Problem als Hinweis stehen; sonst wird er gelöscht. */
  private keepNotice(status: StackJobStatus) {
    const texts = this.hintKeys().map((k) => this.locale.t(k));
    if (status.outcome === 'rollback_failed' || status.outcome === 'interrupted') {
      texts.unshift(this.locale.t(this.textKey(status.outcome === 'interrupted' ? 'interrupted' : 'rollbackFailed')));
    }
    const id = stackNoticeId(status.stack);
    if (texts.length) this.notice.set(id, `${status.stack}: ${texts.join(' ')}`);
    else this.notice.clear(id);
  }

  protected actionLabel(action: StackAction | null): string {
    return action ? this.locale.t(`stacks.action.${action}`) : '';
  }

  protected servicePhase(phase: string): string {
    return phase ? this.key(`stacks.job.servicePhase.${phase}`, 'stacks.job.servicePhase.unknown') : this.locale.t('stacks.images.state.waiting');
  }

  protected noteText(note: string): string {
    const own = `stacks.job.remove.note.${note}`;
    if (this.kind() === 'remove' && this.locale.has(own)) return this.locale.t(own);
    return this.key(`stacks.job.note.${note}`, '');
  }

  protected failedAt(s: StackJobStatus): string {
    if (!s.currentService && !s.step) return '';
    if (this.kind() === 'remove') return this.locale.format('stacks.job.remove.failedAt', { step: this.stepText() });
    return this.locale.format('stacks.job.rolledBackAt', {
      service: s.currentService || this.locale.t('common.noValue'),
      step: this.stepText() || this.locale.t('stacks.job.step.unknown'),
    });
  }

  protected async requestElevation() {
    const poller = this.poller();
    const user = this.auth.user();
    const elevated = await this.auth.requestElevation();
    if (elevated && !this.destroyRef.destroyed && user === this.auth.user() && poller === this.poller()) {
      poller.resume();
    }
  }

  protected retry() {
    this.poller().resume();
  }

  /** Text zum Schlüssel; unbekannte Werte fallen auf `fallback` zurück (nie ein roher Code). */
  private key(key: string, fallback: string): string {
    if (this.locale.has(key)) return this.locale.t(key);
    return fallback ? this.locale.t(fallback) : '';
  }

  private focus(selector: string) {
    afterNextRender(() => this.host.nativeElement.querySelector<HTMLElement>(selector)?.focus(), { injector: this.injector });
  }
}
