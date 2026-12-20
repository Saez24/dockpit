import { formatDate } from '@angular/common';
import {
  afterNextRender, Component, computed, DestroyRef, ElementRef, inject, Injector, linkedSignal, LOCALE_ID, signal, viewChild,
} from '@angular/core';
import { FormField, form } from '@angular/forms/signals';
import { MatButton } from '@angular/material/button';
import { MatCheckbox } from '@angular/material/checkbox';
import { MAT_DIALOG_DATA, MatDialog, MatDialogActions, MatDialogContent, MatDialogRef, MatDialogTitle } from '@angular/material/dialog';
import { firstValueFrom } from 'rxjs';
import { createCountdown } from '../../../core/api/retry-after';
import { DRAFT_FOREIGN_AUTHOR, MissingImage, parseFindings, parseMissingImages, StackAction, StackChange, StackFinding, StackPreview, StackPreviewService, StackResponseError } from '../../../core/api/stack';
import { StackService } from '../../../core/api/stack.service';
import { LocaleService } from '../../../core/i18n/locale.service';
import { formatBytes } from '../../../shared/format/units';
import { StackChownCommand } from '../shared/stack-chown-command';
import type { StackJobPlan } from '../shared/stack-job-plan';
import { StackPreviewSources } from '../shared/stack-preview-sources';
import {
  isUncertain, minutesSeconds, STACK_EXPIRES_SOON_SECONDS, stackErrorBody, stackErrorCode, stackNonceSeconds, stackRetrySeconds,
} from '../shared/stack-errors';

/** Feste Maske: immer 8 Zeichen, verrät keine Länge (D-3). */
const MASK = '••••••••';
/** Zuerst angezeigte Änderungen je Dienst, danach „Alle n anzeigen“ (§7.3). */
const CHANGES_PAGE = 20;
const ACTIONS: readonly StackAction[] = ['create', 'replace', 'start', 'unchanged'];

/** Warnungen aus Bearbeiten und Anlegen: vorhandene Texte (stack-ui-copy.md, offene Punkte 6). */
const EDIT_WARNING_KEYS: Readonly<Record<string, string>> = {
  host_network: 'edit.host_network',
  writable_home_bind: 'edit.writable_home_bind',
  writable_bind_setuid: 'edit.writable_bind_setuid',
  entrypoint_drops_image_cmd: 'edit.entrypoint_drops_image_cmd',
  shared_named_volume: 'create.shared_named_volume',
  binds_unverified_until_start: 'create.binds_unverified_until_start',
};

export interface StackPreviewDialogData {
  name: string;
  revision: string;
  waitSeconds: number;
  preview: StackPreview;
}

/** Ergebnis des Dialogs. Die Vorschau selbst (mit sensiblen Werten) verlässt den Dialog nie (D5-6). */
export type StackPreviewOutcome =
  | { kind: 'started'; jobId: string; plan: StackJobPlan }
  | { kind: 'cancelled' }
  /** `stack_revision_conflict`: Fehler auf der Seite (§5.9). */
  | { kind: 'conflict' }
  /** `stack_budget_exceeded` bei einer neuen Vorschau: Hinweis auf der Seite (§7.8). */
  | { kind: 'budget'; estimated: number; budget: number }
  | { kind: 'imageMissing'; images: MissingImage[] }
  | { kind: 'findings'; code: string; findings: StackFinding[] }
  /** Keine Antwort bzw. `502`/`504` auf `apply`: Ausgang unklar, kein automatischer Versuch. */
  | { kind: 'uncertain' };

/** Öffnet den Dialog (lazy Chunk `stack-preview-dialog`). */
export async function openStackPreview(
  injector: Injector, data: StackPreviewDialogData, owner?: AbortSignal,
): Promise<StackPreviewOutcome> {
  if (owner?.aborted) return { kind: 'cancelled' };
  const ref = injector.get(MatDialog).open<StackPreviewDialog, StackPreviewDialogData, StackPreviewOutcome>(StackPreviewDialog, {
    data,
    role: 'alertdialog',
    ariaLabelledBy: 'stack-preview-title',
    ariaDescribedBy: 'stack-preview-summary stack-preview-important',
    autoFocus: 'first-heading',
    restoreFocus: true,
    panelClass: ['app-dialog', 'stack-preview-panel'],
  });
  const close = () => ref.close({ kind: 'cancelled' });
  owner?.addEventListener('abort', close, { once: true });
  try {
    return (await firstValueFrom(ref.afterClosed())) ?? { kind: 'cancelled' };
  } finally {
    owner?.removeEventListener('abort', close);
  }
}

function compatServices(p: StackPreview): string[] {
  return p.services.filter((s) => s.warnings?.includes('rollback_data_compat')).map((s) => s.service);
}

/** Wert einer Änderung als Text (nur Interpolation, nie HTML). */
function valueText(v: unknown): string {
  if (v === undefined || v === null) return '';
  return typeof v === 'string' ? v : JSON.stringify(v);
}

/**
 * Vorschau und Bestätigung „Stack bereitstellen“ (stack-ui.md §7, stack-apply.md §17). Sensible Werte
 * maskiert, Aufdecken je Wert per Klick (Klartext erst danach im DOM, D-3); `rollback_data_compat`
 * je Dienst zuerst und nie eingeklappt (E8); „Sicherungen behalten“ löst eine neue Vorschau aus;
 * Countdown der Nonce; Namenseingabe byte-genau.
 */
@Component({
  selector: 'app-stack-preview-dialog',
  imports: [FormField, MatButton, MatCheckbox, MatDialogTitle, MatDialogContent, MatDialogActions, StackPreviewSources, StackChownCommand],
  templateUrl: './stack-preview-dialog.html',
  styleUrl: './stack-preview-dialog.scss',
})
export class StackPreviewDialog {
  protected readonly data = inject<StackPreviewDialogData>(MAT_DIALOG_DATA);
  private readonly ref = inject<MatDialogRef<StackPreviewDialog, StackPreviewOutcome>>(MatDialogRef);
  private readonly api = inject(StackService);
  protected readonly locale = inject(LocaleService);
  private readonly localeId = inject(LOCALE_ID);
  private readonly injector = inject(Injector);
  private readonly destroyRef = inject(DestroyRef);
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);
  private readonly callsDetails = viewChild<ElementRef<HTMLDetailsElement>>('callsDetails');
  protected readonly mask = MASK;

  /** Die Vorschau lebt nur hier; beim Schließen ist sie weg. */
  protected readonly p = signal(this.data.preview);
  protected readonly keepBackup = signal(this.data.preview.keepBackup);
  private readonly model = signal({ typed: '' });
  protected readonly f = form(this.model);
  protected readonly pending = signal(false);
  protected readonly applying = signal(false);
  /** Nonce verbraucht bzw. ungültig: erst eine neue Vorschau macht den Dialog wieder bestätigbar. */
  protected readonly stale = signal(false);
  protected readonly message = signal('');
  protected readonly live = signal('');
  protected readonly expiry = createCountdown();
  protected readonly retry = createCountdown();
  /** Aufgedeckte Werte (`<dienst>#<index>`), je Dialog-Instanz und Vorschau; nirgends gespeichert. */
  protected readonly revealed = signal<ReadonlySet<string>>(new Set());
  protected readonly expandedChanges = signal<ReadonlySet<string>>(new Set());
  /** Aufrufliste erst beim Öffnen rendern. */
  protected readonly callsOpen = signal(false);

  protected readonly expired = computed(() => this.expiry.seconds() === 0);
  protected readonly expiryTime = computed(() => minutesSeconds(this.expiry.seconds()));
  protected readonly expiresSoon = computed(() => {
    const s = this.expiry.seconds();
    return !this.stale() && s > 0 && s <= STACK_EXPIRES_SOON_SECONDS;
  });
  protected readonly needsReload = computed(() => this.stale() || this.expired());
  /** Byte-genau, ohne Trimmen (§7.6). */
  protected readonly matches = computed(() => this.model().typed === this.p().confirmName);
  /** EF-7a: Name und Zeitpunkt des fremden Autors, sonst `null`. */
  protected readonly foreign = computed(() => {
    const p = this.p();
    if (!p.warnings.includes(DRAFT_FOREIGN_AUTHOR)) return null;
    return { name: p.draftSavedBy ?? '', time: formatDate(p.draftSavedAt ?? 0, 'dd.MM.yyyy, HH:mm', this.localeId) };
  });
  /** Gilt nur für die angezeigte Vorschau: jede neue setzt sie zurück. */
  protected readonly foreignAccepted = linkedSignal({ source: this.p, computation: () => false });
  protected readonly canSubmit = computed(() => this.matches() && !this.pending() && !this.needsReload()
    && (!this.foreign() || this.foreignAccepted()));

  protected readonly services = computed(() => {
    const p = this.p();
    const byName = new Map(p.services.map((s) => [s.service, s]));
    const ordered = p.order.map((n) => byName.get(n)).filter((s): s is StackPreviewService => !!s);
    return [...ordered, ...p.services.filter((s) => !p.order.includes(s.service))];
  });
  protected readonly summary = computed(() => {
    const counts = ACTIONS.map((action) => ({ action, n: this.p().services.filter((s) => s.action === action).length }))
      .filter((c) => c.n > 0)
      .map((c) => this.locale.format('stacks.preview.actionCount', { action: this.locale.t(`stacks.action.${c.action}`), n: c.n }));
    return counts.join(' · ');
  });
  protected readonly compat = computed(() => compatServices(this.p()));
  protected readonly layerLost = computed(() => this.p().services
    .filter((s) => s.action === 'replace' && s.impact?.writableLayerLost)
    .map((s) => s.service));
  protected readonly hasReplace = computed(() => this.p().services.some((s) => s.action === 'replace'));
  protected readonly stackWarnings = computed(() => this.p().warnings
    .filter((w) => w !== 'orphaned_services' && w !== DRAFT_FOREIGN_AUTHOR));
  protected readonly duration = computed(() => {
    const seconds = this.p().estimatedSeconds;
    return seconds < 60
      ? this.locale.t('stacks.preview.durationUnderMinute')
      : this.locale.format('stacks.preview.durationMinutes', { minutes: Math.ceil(seconds / 60) });
  });

  constructor() {
    this.expiry.start(stackNonceSeconds(this.data.preview.expiresAt));
  }

  // ── Darstellung ──

  protected actionLabel(action: StackAction): string {
    return this.locale.t(`stacks.action.${action}`);
  }

  /** Dienst-Warnungen, `rollback_data_compat` immer zuerst (E8). */
  protected warnings(s: StackPreviewService): string[] {
    const list = (s.warnings ?? []).filter((w) => w !== 'diff_unavailable');
    return [...list.filter((w) => w === 'rollback_data_compat'), ...list.filter((w) => w !== 'rollback_data_compat')];
  }

  protected warningText(code: string): string {
    const own = `stacks.warning.${code}`;
    if (this.locale.has(own)) return this.locale.t(own);
    const edit = EDIT_WARNING_KEYS[code];
    return edit ? this.locale.t(edit) : this.locale.t('stacks.editor.finding.note');
  }

  protected changeGroups(s: StackPreviewService) {
    return [
      { kind: 'changes', entries: s.changes ?? [] },
      { kind: 'adjustments', entries: s.adjustments ?? [] },
    ] as const;
  }

  protected visibleEntries(entries: StackChange[], groupKey: string): StackChange[] {
    return this.expandedChanges().has(groupKey) ? entries : entries.slice(0, CHANGES_PAGE);
  }

  protected showAllChanges(groupKey: string) {
    this.expandedChanges.update((set) => new Set(set).add(groupKey));
  }

  /** Fehlt `sensitive`, gilt der Wert als sensibel (fail-closed, Elena S-1). */
  protected isSensitive(c: StackChange): boolean {
    return c.sensitive !== false;
  }

  /** Zurückgehaltener Env-Wert einer Anpassung (EF-6a): beide Seiten leer, nichts aufzudecken. */
  protected isWithheld(c: StackChange): boolean {
    return c.path.startsWith('env') && c.old === '' && c.new === '';
  }

  protected changeText(c: StackChange, newOnly: boolean): string {
    return newOnly ? valueText(c.new) : `${valueText(c.old)} → ${valueText(c.new)}`;
  }

  protected isRevealed(key: string): boolean {
    return !this.pending() && this.revealed().has(key);
  }

  protected toggleReveal(key: string) {
    if (this.pending()) return;
    this.revealed.update((set) => {
      const next = new Set(set);
      if (!next.delete(key)) next.add(key);
      return next;
    });
  }

  protected lostText(s: StackPreviewService): string {
    const bytes = s.impact?.writableLayerBytes;
    return bytes === null || bytes === undefined
      ? this.locale.t('stacks.preview.lostUnknown')
      : this.locale.format('stacks.preview.lostSize', { size: this.bytes(bytes) });
  }

  protected volumeText(v: unknown): string {
    if (typeof v === 'object' && v !== null) {
      const o = v as Record<string, unknown>;
      return [valueText(o['target']), valueText(o['name'])].filter(Boolean).join(' · ');
    }
    return valueText(v);
  }

  protected plural(base: string, n: number): string {
    return this.locale.format(`${base}.${n === 1 ? 'one' : 'other'}`, { n });
  }

  protected jumpTo(service: string) {
    const target = this.host.nativeElement.querySelector<HTMLElement>(`#svc-${service}`);
    target?.scrollIntoView({ block: 'start' });
    target?.focus();
  }

  protected onCallsToggle(event: Event) {
    this.callsOpen.set((event.target as HTMLDetailsElement).open);
  }

  // ── Ablauf ──

  protected close(outcome: StackPreviewOutcome) {
    if (!this.pending()) this.ref.close(outcome);
  }

  /** „Sicherungen behalten“ ist an die Nonce gebunden (ST-17): sofort neue Vorschau. */
  protected async changeKeepBackup(checked: boolean) {
    if (this.pending() || this.retry.seconds() > 0) return;
    this.keepBackup.set(checked);
    const ok = await this.reload('', true);
    if (!ok && !this.destroyRef.destroyed) this.keepBackup.set(this.p().keepBackup);
  }

  protected async onSubmit(event: Event) {
    event.preventDefault();
    if (!this.canSubmit()) return;
    const plan = this.p();
    this.applying.set(true);
    this.busy(true);
    this.message.set('');
    const chownFolders = (plan.foldersCreated ?? []).filter((f) => f.chownCommand);
    try {
      const { jobId } = await this.api.apply(this.data.name, { confirmNonce: plan.confirmNonce, confirmName: plan.confirmName });
      if (this.destroyRef.destroyed) return;
      this.busy(false);
      this.ref.close({
        kind: 'started', jobId,
        plan: {
          order: [...plan.order],
          actions: Object.fromEntries(plan.services.map((s) => [s.service, s.action])),
          compat: this.compat(),
          ...(chownFolders.length ? { chownFolders } : {}),
        },
      });
    } catch (error) {
      if (this.destroyRef.destroyed) return;
      this.applying.set(false);
      this.busy(false);
      await this.applyFailed(error);
    }
  }

  /** Fehler beim Bereitstellen (§7.7); jede Fehlerantwort gilt als verbrauchte Nonce. */
  private async applyFailed(error: unknown) {
    const code = stackErrorCode(error);
    if (code === 'stack_revision_conflict') return this.ref.close({ kind: 'conflict' });
    if (isUncertain(error) || error instanceof StackResponseError) return this.ref.close({ kind: 'uncertain' });
    this.stale.set(true);
    if (code === 'denied' || code === 'conflict') {
      this.model.set({ typed: '' });
      await this.reload(`${this.errorText(error)} ${this.locale.t('stacks.preview.reloaded')}`);
      return;
    }
    this.message.set(this.errorText(error));
    if (code === 'busy' || code === 'rate_limited' || code === 'too_many_confirmations') {
      this.retry.start(stackRetrySeconds(error));
      // Nach `busy` bleibt der Name, sonst neu eintippen.
      if (code !== 'busy') this.model.set({ typed: '' });
    }
    this.focusAfterRender('#sp-message');
  }

  /**
   * Neue Vorschau mit gleicher Revision und Wartezeit (nach Ablauf, Fehler oder `keepBackup`).
   * Aufgedeckte Werte springen auf verborgen. `true` bei Erfolg.
   */
  protected async reload(hint = '', keepCheckboxFocus = false): Promise<boolean> {
    if (this.pending() || this.retry.seconds() > 0) return false;
    this.busy(true);
    this.message.set('');
    this.live.set('');
    this.revealed.set(new Set());
    try {
      const next = await this.api.preview(this.data.name, {
        revision: this.data.revision, waitSeconds: this.data.waitSeconds, keepBackup: this.keepBackup(),
        profiles: this.data.preview.profiles,
      });
      this.busy(false);
      if (this.destroyRef.destroyed) return false;
      this.revealed.set(new Set());
      this.p.set(next);
      this.keepBackup.set(next.keepBackup);
      this.stale.set(false);
      this.retry.stop();
      this.expandedChanges.set(new Set());
      const details = this.callsDetails()?.nativeElement;
      if (details) details.open = false;
      this.callsOpen.set(false);
      this.expiry.start(stackNonceSeconds(next.expiresAt));
      this.message.set(hint);
      if (keepCheckboxFocus) this.live.set(this.locale.t('stacks.preview.refreshed'));
      else this.focusAfterRender('#sp-name');
      return true;
    } catch (error) {
      this.busy(false);
      if (this.destroyRef.destroyed) return false;
      this.previewFailed(error);
      return false;
    }
  }

  private previewFailed(error: unknown) {
    const code = stackErrorCode(error);
    const body = stackErrorBody(error);
    if (code === 'stack_revision_conflict') return this.ref.close({ kind: 'conflict' });
    if (code === 'stack_budget_exceeded') {
      return this.ref.close({ kind: 'budget', estimated: Number(body['estimatedSeconds']) || 0, budget: Number(body['budgetSeconds']) || 0 });
    }
    if (code === 'image_missing') return this.ref.close({ kind: 'imageMissing', images: parseMissingImages(body['missingImages'] ?? []) ?? [] });
    if (code === 'yaml_invalid' || code === 'stack_invalid' || code === 'policy_violation') {
      return this.ref.close({ kind: 'findings', code, findings: parseFindings(body['findings'] ?? []) ?? [] });
    }
    this.stale.set(true);
    this.message.set(this.errorText(error));
    if (code === 'busy' || code === 'rate_limited' || code === 'too_many_confirmations') this.retry.start(stackRetrySeconds(error));
    this.focusAfterRender('#sp-message');
  }

  private errorText(error: unknown): string {
    const code = stackErrorCode(error);
    const body = stackErrorBody(error);
    if (code === 'stack_service_state' && typeof body['service'] === 'string' && /^[a-z0-9][a-z0-9_-]{0,27}$/.test(body['service'])) {
      const stateKey = `stacks.state.${typeof body['state'] === 'string' ? body['state'] : ''}`;
      const state = this.locale.has(stateKey) ? this.locale.t(stateKey) : this.locale.t('stacks.job.lastState.unknown');
      return this.locale.format('errors.stack_service_state', { service: body['service'], state });
    }
    return this.locale.errorText(error);
  }

  private busy(on: boolean) {
    this.pending.set(on);
    // Während einer Anfrage weder Esc noch Klick auf den Hintergrund (§7.1).
    this.ref.disableClose = on;
  }

  private bytes(value: number): string {
    return formatBytes(value, {
      localeId: this.localeId,
      t: (key) => this.locale.t(key),
      format: (key, params) => this.locale.format(key, params),
    });
  }

  private focusAfterRender(selector: string) {
    afterNextRender(() => {
      this.host.nativeElement.querySelector<HTMLElement>(selector)?.focus();
    }, { injector: this.injector });
  }
}
