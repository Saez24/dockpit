import { HttpErrorResponse } from '@angular/common/http';
import { afterNextRender, Component, computed, DestroyRef, ElementRef, inject, Injector, linkedSignal, signal, untracked } from '@angular/core';
import { MatButton } from '@angular/material/button';
import { RouterLink } from '@angular/router';
import { createCountdown, retryAfterSeconds } from '../../core/api/retry-after';
import { UpdateAllStatus, UpdateUnit } from '../../core/api/update-all';
import { UpdateAllService } from '../../core/api/update-all.service';
import { AuthService } from '../../core/auth/auth.service';
import { LocaleService } from '../../core/i18n/locale.service';
import { SafeText } from '../../shared/safe-text/safe-text';
import { reasonText } from './reason-text';
import { UpdateUnitItem } from './update-unit';

export const UPDATE_ALL_BUSY_MS = 2000;
export const UPDATE_ALL_READY_MS = 15000;

/** Fehlschläge zuerst. */
const DONE_ORDER: readonly string[] = ['failed', 'rolled_back', 'not_run', '', 'skipped', 'updated'];

const errorCode = (e: unknown): string => {
  const code: unknown = e instanceof HttpErrorResponse ? e.error?.error : '';
  return typeof code === 'string' ? code : '';
};
const status = (e: unknown): number => (e instanceof HttpErrorResponse ? e.status : -1);

/**
 * „Alle aktualisieren“ (updates-registry-settings.md §7, §9): Liste, Bestätigung, Fortschritt und
 * Ergebnis des Laufs im Helper. Beim Betreten wird zuerst der Status gelesen; `apply` wird nie
 * automatisch wiederholt.
 */
@Component({
  selector: 'app-update-all',
  imports: [MatButton, RouterLink, SafeText, UpdateUnitItem],
  templateUrl: './update-all.html',
  styleUrl: './update-all.scss',
})
export class UpdateAll {
  private readonly api = inject(UpdateAllService);
  private readonly auth = inject(AuthService);
  private readonly injector = inject(Injector);
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);
  protected readonly locale = inject(LocaleService);
  protected readonly canElevate = this.auth.canElevate;

  protected readonly run = signal<UpdateAllStatus | null>(null);
  /** Erster Status ist noch nicht da. */
  protected readonly loading = signal(true);
  /** Eine eigene ändernde Anfrage läuft. */
  protected readonly sending = signal(false);
  /** Der Status verlangt den Verwaltungszugriff. */
  protected readonly locked = signal(false);
  /** Der Lauf ist dem Helper nicht mehr bekannt. */
  protected readonly lost = signal(false);
  /** Status nicht lesbar; der letzte Stand bleibt stehen. */
  protected readonly pollError = signal('');
  /** Ablehnung einer eigenen Anfrage. */
  protected readonly actionError = signal('');
  /** `apply` ohne eindeutige Antwort bzw. mit verbrauchter Bestätigung: diese Liste nicht mehr senden. */
  private readonly blocked = signal<'' | 'uncertain' | 'consumed'>('');
  protected readonly cancelling = signal(false);
  protected readonly retry = createCountdown();
  private readonly validity = createCountdown();

  private wanted = false;
  private timer: ReturnType<typeof setTimeout> | undefined;
  /** Nur die Antwort der jüngsten Statusabfrage zählt. */
  private reads = 0;
  private destroyed = false;

  protected readonly phase = computed(() => this.run()?.phase ?? '');
  protected readonly own = computed(() => !!this.run() && this.run()!.startedBy === this.auth.user());
  protected readonly foreign = computed(() => !!this.run() && !this.own());
  protected readonly expired = computed(() => {
    const run = this.run();
    if (!run || run.phase !== 'ready' || !this.own() || this.locked()) return false;
    return this.blocked() === 'consumed' || !run.confirmNonce || this.validity.seconds() === 0;
  });
  protected readonly selectable = computed(() =>
    this.phase() === 'ready' && this.own() && !this.locked() && !this.lost() && !this.expired());
  protected readonly expiresIn = computed(() => {
    const s = this.validity.seconds();
    return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')} min`;
  });

  private readonly planKey = computed(() => (this.phase() === 'ready' ? this.run()!.jobId : ''));
  /** Vorauswahl je Liste; Nachladen derselben Liste ändert die Auswahl nicht. */
  private readonly selection = linkedSignal<string, ReadonlySet<string>>({
    source: this.planKey,
    computation: () => new Set(untracked(this.run)?.units.filter((u) => u.selected).map((u) => u.id)),
  });
  /** Nie vorausgehakt. */
  private readonly acks = linkedSignal<string, ReadonlySet<string>>({ source: this.planKey, computation: () => new Set<string>() });

  protected readonly chosen = computed(() => (this.run()?.units ?? []).filter((u) => this.selection().has(u.id)));
  protected readonly unconfirmed = computed(() =>
    this.chosen().filter((u) => u.acknowledge.length > 0 && !this.acks().has(u.id)));
  protected readonly canApply = computed(() => this.selectable() && !this.sending() && !this.blocked()
    && this.chosen().length > 0 && this.unconfirmed().length === 0);

  protected readonly units = computed(() => {
    const run = this.run();
    if (!run) return [];
    if (run.phase !== 'done') return run.units;
    return [...run.units].sort((a, b) => DONE_ORDER.indexOf(a.outcome) - DONE_ORDER.indexOf(b.outcome));
  });
  private readonly started = computed(() => (this.run()?.units ?? []).filter((u) => u.reason !== 'not_selected'));
  protected readonly progress = computed(() => ({
    done: this.started().filter((u) => u.outcome).length, total: this.started().length,
  }));
  protected readonly summary = computed(() => {
    const count = (outcome: string) => (this.run()?.units ?? []).filter((u) => (u.outcome || 'not_run') === outcome).length;
    return this.locale.format('updateAll.summary', {
      updated: count('updated'), rolledBack: count('rolled_back'), failed: count('failed'),
      skipped: count('skipped'), notRun: count('not_run'),
    });
  });
  protected readonly rollbackFailed = computed(() => {
    const run = this.run();
    return !!run && (run.reason === 'rollback_failed' || run.units.some((u) => u.reason === 'rollback_failed'));
  });
  protected readonly runReason = computed(() => {
    const run = this.run();
    // `rollback_failed` steht schon im Hinweis oben.
    return run?.phase === 'done' && run.outcome === 'failed' && run.reason && run.reason !== 'rollback_failed'
      ? reasonText(this.locale, run.reason) : '';
  });
  /** Ansage: nur Phase und fertige Einheiten. */
  protected readonly announcement = computed(() => {
    const run = this.run();
    if (!run) return '';
    const phase = this.locale.t(`updateAll.phase.${run.phase}`);
    if (run.phase !== 'applying') return phase;
    const last = [...this.started()].reverse().find((u) => u.outcome);
    return [phase, this.locale.format('updateAll.progress', this.progress()),
      ...(last ? [`${last.name}: ${this.locale.t(`updateAll.unitOutcome.${last.outcome}`)}`] : [])].join(' ');
  });

  constructor() {
    this.wanted = this.api.takeListRequest();
    inject(DestroyRef).onDestroy(() => {
      this.destroyed = true;
      clearTimeout(this.timer);
    });
    void this.enter();
  }

  protected isSelected(u: UpdateUnit): boolean {
    return this.selectable() ? this.selection().has(u.id) : u.selected;
  }

  protected isAcknowledged(u: UpdateUnit): boolean {
    return this.acks().has(u.id);
  }

  protected select(u: UpdateUnit, on: boolean): void {
    this.selection.update((set) => toggle(set, u.id, on));
    if (!on) this.acks.update((set) => toggle(set, u.id, false));
  }

  protected acknowledge(u: UpdateUnit, on: boolean): void {
    this.acks.update((set) => toggle(set, u.id, on));
  }

  protected countText(key: string, n: number): string {
    return this.locale.format(`${key}.${n === 1 ? 'one' : 'other'}`, { n });
  }

  protected reason(code: string): string {
    return reasonText(this.locale, code);
  }

  /** Erster Status; danach ggf. die angeforderte Liste erstellen. */
  private async enter(): Promise<void> {
    await this.read(false);
    const run = this.run();
    if (!this.wanted || this.destroyed || this.locked() || this.pollError()) return;
    const stale = !run || run.phase === 'done' || run.phase === 'ready' && this.own() && !run.confirmNonce;
    this.wanted = false;
    if (stale) await this.prepare();
  }

  protected async prepare(): Promise<void> {
    if (this.sending() || this.retry.seconds() > 0) return;
    if (!(await this.auth.requestElevation()) || this.destroyed) return;
    this.sending.set(true);
    this.actionError.set('');
    try {
      await this.api.prepare();
      this.reset();
      await this.read(false);
      this.focusTitle();
    } catch (e) {
      const seconds = retryAfterSeconds(e);
      if (status(e) === 429 && seconds !== null) this.retry.start(seconds);
      else if (errorCode(e) === 'elevation_required') this.locked.set(true);
      else if (errorCode(e) === 'busy') {
        // Meist läuft schon ein Lauf: ihn zeigen.
        await this.read(false);
        if (this.phase() !== 'preparing' && this.phase() !== 'applying') this.actionError.set(this.locale.t('compose.action.busy'));
      } else this.actionError.set(this.locale.errorText(e));
    } finally {
      this.sending.set(false);
    }
  }

  /** Genau ein Versuch je Klick. */
  protected async apply(): Promise<void> {
    const run = this.run();
    if (!this.canApply() || !run?.confirmNonce) {
      const first = this.unconfirmed()[0];
      if (first) this.focus(`[data-unit="${CSS.escape(first.id)}"] [data-ack]`);
      return;
    }
    const chosen = this.chosen();
    this.sending.set(true);
    this.actionError.set('');
    try {
      await this.api.apply({
        confirmNonce: run.confirmNonce,
        units: chosen.map((u) => u.id),
        acknowledged: chosen.filter((u) => u.acknowledge.length).map((u) => ({ unit: u.id, codes: [...u.acknowledge] })),
      });
      this.blocked.set('consumed');
      await this.read(true);
      this.focusTitle();
    } catch (e) {
      await this.applyFailed(e);
    } finally {
      this.sending.set(false);
    }
  }

  private async applyFailed(e: unknown): Promise<void> {
    const code = errorCode(e);
    if (code === 'busy') this.actionError.set(this.locale.t('compose.action.busy'));
    else if (code === 'elevation_required') this.locked.set(true);
    else if (code === 'ack_required' || code === 'invalid_input' || code === 'denied') {
      this.blocked.set('consumed');
      this.actionError.set(this.locale.t(code === 'denied' ? 'updateAll.error.denied'
        : code === 'ack_required' ? 'errors.ack_required' : 'updateAll.error.consumed'));
      this.focusTitle();
    } else {
      // Unklar, ob der Lauf gestartet ist: nur den Status lesen.
      this.blocked.set('uncertain');
      this.actionError.set(this.locale.errorText(e));
      await this.read(true);
    }
  }

  protected async cancel(): Promise<void> {
    const run = this.run();
    if (!run || this.sending() || this.cancelling()) return;
    if (!(await this.auth.requestElevation()) || this.destroyed) return;
    this.sending.set(true);
    this.actionError.set('');
    try {
      await this.api.cancel(run.jobId);
      this.cancelling.set(true);
      await this.read(true);
      this.focusTitle();
    } catch (e) {
      if (errorCode(e) === 'elevation_required') this.locked.set(true);
      else if (status(e) === 404) await this.read(true);
      else this.actionError.set(this.locale.errorText(e));
    } finally {
      this.sending.set(false);
    }
  }

  protected async elevate(): Promise<void> {
    if (!(await this.auth.requestElevation()) || this.destroyed) return;
    this.locked.set(false);
    if (this.run()) await this.read(true);
    else {
      this.loading.set(true);
      await this.enter();
    }
  }

  protected refresh(): void {
    void this.read(true);
  }

  private reset(): void {
    this.run.set(null);
    this.lost.set(false);
    this.blocked.set('');
    this.cancelling.set(false);
  }

  /** `byId`: denselben Lauf verfolgen, sonst den aktuellen lesen. Plant die nächste Abfrage. */
  private async read(byId: boolean): Promise<void> {
    clearTimeout(this.timer);
    const seq = ++this.reads;
    const id = byId ? this.run()?.jobId ?? '' : '';
    try {
      const run = await this.api.status(id);
      if (seq !== this.reads || this.destroyed) return;
      // Ein anderer Lauf: nichts vom vorigen übernehmen.
      if (this.run() && this.run()!.jobId !== run.jobId) {
        this.blocked.set('');
        this.cancelling.set(false);
        this.actionError.set('');
      }
      this.run.set(run);
      this.lost.set(false);
      this.locked.set(false);
      this.pollError.set('');
      if (this.blocked() === 'uncertain') this.blocked.set('');
      if (run.phase === 'done') this.cancelling.set(false);
      if (run.expiresAt) this.validity.start(Math.ceil((Date.parse(run.expiresAt) - Date.now()) / 1000));
      else this.validity.stop();
      this.schedule();
    } catch (e) {
      if (seq !== this.reads || this.destroyed) return;
      if (errorCode(e) === 'elevation_required') {
        this.locked.set(true);
        this.pollError.set('');
      } else if (status(e) === 404 && errorCode(e) === 'not_found') {
        // Ohne Lauf-ID heißt das nur: es gibt keinen Lauf.
        if (id) this.lost.set(true);
        else this.run.set(null);
        this.pollError.set('');
      } else {
        this.pollError.set(this.locale.errorText(e));
      }
    } finally {
      if (seq === this.reads) this.loading.set(false);
    }
  }

  private schedule(): void {
    const phase = this.phase();
    if (phase === 'done' || !phase) return;
    this.timer = setTimeout(() => void this.read(true), phase === 'ready' ? UPDATE_ALL_READY_MS : UPDATE_ALL_BUSY_MS);
  }

  /** Nur nach eigenen Aktionen, nie beim Nachladen. */
  private focusTitle(): void {
    this.focus('#update-all-title');
  }

  private focus(selector: string): void {
    afterNextRender(() => this.host.nativeElement.querySelector<HTMLElement>(selector)?.focus(), { injector: this.injector });
  }
}

function toggle(set: ReadonlySet<string>, id: string, on: boolean): ReadonlySet<string> {
  const next = new Set(set);
  if (on) next.add(id);
  else next.delete(id);
  return next;
}
