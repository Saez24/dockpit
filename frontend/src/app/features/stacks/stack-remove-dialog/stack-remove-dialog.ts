import { afterNextRender, Component, computed, DestroyRef, ElementRef, inject, Injector, signal } from '@angular/core';
import { FormField, form } from '@angular/forms/signals';
import { MatButton } from '@angular/material/button';
import { MatCheckbox } from '@angular/material/checkbox';
import { MAT_DIALOG_DATA, MatDialog, MatDialogActions, MatDialogContent, MatDialogRef, MatDialogTitle } from '@angular/material/dialog';
import { firstValueFrom } from 'rxjs';
import { createCountdown } from '../../../core/api/retry-after';
import { StackResponseError } from '../../../core/api/stack';
import { REMOVE_WARNINGS, StackRemoveContainer, StackRemovePreview, StackRemoveWarning } from '../../../core/api/stack-remove';
import { StackService } from '../../../core/api/stack.service';
import { LocaleService } from '../../../core/i18n/locale.service';
import { isUncertain, minutesSeconds, STACK_EXPIRES_SOON_SECONDS, stackErrorCode, stackNonceSeconds, stackRetrySeconds } from '../shared/stack-errors';
import { stackRemoveErrorText } from '../shared/stack-remove-errors';

export interface StackRemoveDialogData {
  name: string;
  /** `null`: ohne Volume-Löschung gibt es nichts zu entfernen (`422 no_changes`). */
  preview: StackRemovePreview | null;
}

export type StackRemoveOutcome =
  | { kind: 'cancelled' }
  | { kind: 'started'; jobId: string }
  /** Antwort auf das Entfernen unklar: Der Job läuft vielleicht. */
  | { kind: 'uncertain' };

const RETRY_CODES: ReadonlySet<string> = new Set(['busy', 'rate_limited', 'too_many_confirmations']);

export async function openStackRemove(injector: Injector, data: StackRemoveDialogData, owner?: AbortSignal): Promise<StackRemoveOutcome> {
  const ref = injector.get(MatDialog).open<StackRemoveDialog, StackRemoveDialogData, StackRemoveOutcome>(StackRemoveDialog, {
    data,
    role: 'alertdialog',
    ariaLabelledBy: 'stack-remove-title',
    ariaDescribedBy: 'stack-remove-summary stack-remove-warnings',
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

/**
 * Vorschau und Bestätigung „Stack entfernen“ (stack-remove.md §4, §7). Alle Serverwerte nur als Text.
 * „Volumes löschen“ ist an die Nonce gebunden: Umschalten holt eine neue Vorschau und leert die Eingabe.
 */
@Component({
  selector: 'app-stack-remove-dialog',
  imports: [FormField, MatButton, MatCheckbox, MatDialogTitle, MatDialogContent, MatDialogActions],
  templateUrl: './stack-remove-dialog.html',
  styleUrls: ['../stack-preview-dialog/stack-preview-dialog.scss', './stack-remove-dialog.scss'],
})
export class StackRemoveDialog {
  protected readonly data = inject<StackRemoveDialogData>(MAT_DIALOG_DATA);
  private readonly ref = inject<MatDialogRef<StackRemoveDialog, StackRemoveOutcome>>(MatDialogRef);
  private readonly api = inject(StackService);
  protected readonly locale = inject(LocaleService);
  private readonly injector = inject(Injector);
  private readonly destroyRef = inject(DestroyRef);
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);

  protected readonly p = signal(this.data.preview);
  protected readonly deleteVolumes = signal(this.data.preview?.deleteVolumes ?? false);
  private readonly model = signal({ typed: '' });
  protected readonly f = form(this.model);
  protected readonly pending = signal(false);
  protected readonly removing = signal(false);
  /** Nonce verbraucht bzw. ungültig: erst eine neue Vorschau macht den Dialog wieder bestätigbar. */
  protected readonly stale = signal(false);
  protected readonly message = signal('');
  protected readonly live = signal('');
  protected readonly callsOpen = signal(false);
  protected readonly expiry = createCountdown();
  protected readonly retry = createCountdown();

  protected readonly expired = computed(() => this.p() !== null && this.expiry.seconds() === 0);
  protected readonly expiryTime = computed(() => minutesSeconds(this.expiry.seconds()));
  protected readonly expiresSoon = computed(() => {
    const s = this.expiry.seconds();
    return !this.stale() && this.p() !== null && s > 0 && s <= STACK_EXPIRES_SOON_SECONDS;
  });
  protected readonly needsReload = computed(() => this.stale() || this.expired());
  /** Byte-genau, ohne Trimmen. */
  protected readonly canSubmit = computed(() =>
    this.p() !== null && this.model().typed === this.data.name && !this.pending() && !this.needsReload());

  protected readonly removedContainers = computed(() => this.p()?.containers.filter((c) => c.class !== 'unrelated') ?? []);
  protected readonly keptContainers = computed(() => this.p()?.containers.filter((c) => c.class === 'unrelated') ?? []);
  protected readonly removedNetworks = computed(() => this.p()?.networks.filter((n) => n.remove) ?? []);
  protected readonly keptNetworks = computed(() => this.p()?.networks.filter((n) => !n.remove) ?? []);
  protected readonly removedVolumes = computed(() => this.p()?.volumes.filter((v) => v.remove) ?? []);
  protected readonly keptVolumes = computed(() => this.p()?.volumes.filter((v) => !v.remove) ?? []);
  /** In fester Reihenfolge; `uncheckedStacks` wird auch ohne die Warnung angezeigt. */
  protected readonly warnings = computed(() => {
    const p = this.p();
    if (!p) return [];
    const set = new Set<StackRemoveWarning>(p.warnings);
    if (p.uncheckedStacks.length) set.add('references_unchecked');
    return REMOVE_WARNINGS.filter((w) => set.has(w));
  });
  protected readonly duration = computed(() => {
    const seconds = this.p()?.estimatedSeconds ?? 0;
    return seconds < 60
      ? this.locale.t('stacks.preview.durationUnderMinute')
      : this.locale.format('stacks.preview.durationMinutes', { minutes: Math.ceil(seconds / 60) });
  });

  constructor() {
    this.startExpiry(this.data.preview);
  }

  protected nothingText(): string {
    return this.locale.t(this.deleteVolumes() ? 'stacks.remove.nothingWithVolumes' : 'stacks.remove.nothing');
  }

  protected warningText(code: StackRemoveWarning): string {
    if (code === 'references_unchecked') {
      const names = this.p()?.uncheckedStacks ?? [];
      return names.length
        ? this.locale.format('stacks.remove.warning.references_unchecked', { names: names.join(', ') })
        : this.locale.t('stacks.remove.warning.references_unchecked_unnamed');
    }
    return this.locale.t(`stacks.remove.warning.${code}`);
  }

  protected containerMeta(c: StackRemoveContainer): string {
    const state = `stacks.state.${c.state}`;
    return [
      c.service ? this.locale.format('stacks.images.service', { service: c.service }) : '',
      this.locale.t(`stacks.remove.class.${c.class}`),
      this.locale.has(state) ? this.locale.t(state) : this.locale.t('stacks.job.lastState.unknown'),
    ].filter(Boolean).join(' · ');
  }

  protected reasonText(reason: string): string {
    return this.locale.t(`stacks.remove.reason.${reason}`);
  }

  protected callsCount(n: number): string {
    return this.locale.format(`stacks.preview.calls.${n === 1 ? 'one' : 'other'}`, { n });
  }

  protected onCallsToggle(event: Event) {
    this.callsOpen.set((event.target as HTMLDetailsElement).open);
  }

  protected close() {
    if (!this.pending()) this.ref.close({ kind: 'cancelled' });
  }

  protected async changeDeleteVolumes(checked: boolean) {
    if (this.pending() || this.retry.seconds() > 0) return;
    const before = this.deleteVolumes();
    this.deleteVolumes.set(checked);
    this.model.set({ typed: '' });
    if (await this.reload('', true)) return;
    if (!this.destroyRef.destroyed) this.deleteVolumes.set(this.p()?.deleteVolumes ?? before);
  }

  protected async onSubmit(event: Event) {
    event.preventDefault();
    const plan = this.p();
    if (!plan || !this.canSubmit()) return;
    this.removing.set(true);
    this.busy(true);
    this.message.set('');
    try {
      const { jobId } = await this.api.remove(this.data.name, { confirmNonce: plan.confirmNonce, confirmName: this.model().typed });
      if (this.destroyRef.destroyed) return;
      this.busy(false);
      this.ref.close({ kind: 'started', jobId });
    } catch (error) {
      if (this.destroyRef.destroyed) return;
      this.removing.set(false);
      this.busy(false);
      await this.removeFailed(error);
    }
  }

  /** Jede Fehlerantwort gilt als verbrauchte Nonce. */
  private async removeFailed(error: unknown) {
    if (isUncertain(error) || error instanceof StackResponseError) return this.ref.close({ kind: 'uncertain' });
    const code = stackErrorCode(error);
    this.stale.set(true);
    if (code === 'denied' || code === 'conflict') {
      this.model.set({ typed: '' });
      await this.reload(`${stackRemoveErrorText(this.locale, error)} ${this.locale.t('stacks.preview.reloaded')}`);
      return;
    }
    this.message.set(stackRemoveErrorText(this.locale, error));
    if (RETRY_CODES.has(code)) this.retry.start(stackRetrySeconds(error));
    if (code !== 'busy') this.model.set({ typed: '' });
    this.focusAfterRender('#sr-message');
  }

  /** Neue Vorschau mit der aktuellen Volume-Wahl. `true` bei Erfolg (auch „nichts zu entfernen“). */
  protected async reload(hint = '', keepCheckboxFocus = false): Promise<boolean> {
    if (this.pending() || this.retry.seconds() > 0) return false;
    this.busy(true);
    this.message.set('');
    this.live.set('');
    let next: StackRemovePreview | null = null;
    try {
      next = await this.api.removePreview(this.data.name, this.deleteVolumes());
    } catch (error) {
      if (this.destroyRef.destroyed) return false;
      if (stackErrorCode(error) !== 'no_changes') {
        this.busy(false);
        this.stale.set(true);
        this.message.set(stackRemoveErrorText(this.locale, error));
        if (RETRY_CODES.has(stackErrorCode(error))) this.retry.start(stackRetrySeconds(error));
        this.focusAfterRender('#sr-message');
        return false;
      }
    }
    if (this.destroyRef.destroyed) return false;
    this.busy(false);
    this.p.set(next);
    // Neue Nonce, neue Bestätigung: auch nach abgelaufener Nonce oder `busy`.
    this.model.set({ typed: '' });
    this.stale.set(false);
    this.retry.stop();
    this.callsOpen.set(false);
    this.startExpiry(next);
    this.message.set(next ? hint : '');
    if (keepCheckboxFocus) this.live.set(next ? this.locale.t('stacks.preview.refreshed') : this.nothingText());
    else this.focusAfterRender(next ? '#sp-name' : '#sr-nothing');
    return true;
  }

  private startExpiry(preview: StackRemovePreview | null) {
    if (preview) this.expiry.start(stackNonceSeconds(preview.expiresAt));
    else this.expiry.stop();
  }

  private busy(on: boolean) {
    this.pending.set(on);
    this.ref.disableClose = on;
  }

  private focusAfterRender(selector: string) {
    afterNextRender(() => this.host.nativeElement.querySelector<HTMLElement>(selector)?.focus(), { injector: this.injector });
  }
}
