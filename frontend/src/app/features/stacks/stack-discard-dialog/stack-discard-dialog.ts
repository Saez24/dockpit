import { DatePipe } from '@angular/common';
import { Component, computed, DestroyRef, inject, Injector, signal } from '@angular/core';
import { FormField, form } from '@angular/forms/signals';
import { MatButton } from '@angular/material/button';
import {
  MAT_DIALOG_DATA, MatDialog, MatDialogActions, MatDialogContent, MatDialogRef, MatDialogTitle,
} from '@angular/material/dialog';
import { firstValueFrom } from 'rxjs';
import { createCountdown } from '../../../core/api/retry-after';
import { StackDiscardPreview } from '../../../core/api/stack';
import { StackService } from '../../../core/api/stack.service';
import { LocaleService } from '../../../core/i18n/locale.service';
import { BytesPipe } from '../../../shared/format/unit-pipes';
import { minutesSeconds, stackErrorCode, stackNonceSeconds, stackRetrySeconds } from '../shared/stack-errors';

interface DiscardData {
  preview: StackDiscardPreview;
  revision: string;
}

export type StackDiscardOutcome = 'discarded' | 'deployed' | 'cancelled';

export async function openStackDiscard(injector: Injector, data: DiscardData, signal?: AbortSignal): Promise<StackDiscardOutcome> {
  const ref = injector.get(MatDialog).open<StackDiscardDialog, DiscardData, StackDiscardOutcome>(StackDiscardDialog, {
    data, role: 'alertdialog', ariaLabelledBy: 'stack-discard-title', autoFocus: 'first-heading',
    restoreFocus: true, width: 'min(640px, 94vw)', maxHeight: '92vh', panelClass: 'app-dialog',
  });
  const abort = () => ref.close('cancelled');
  signal?.addEventListener('abort', abort, { once: true });
  const unregister = injector.get(DestroyRef).onDestroy(abort);
  try {
    return await firstValueFrom(ref.afterClosed()) ?? 'cancelled';
  } finally {
    unregister();
    signal?.removeEventListener('abort', abort);
  }
}

@Component({
  imports: [BytesPipe, DatePipe, FormField, MatButton, MatDialogActions, MatDialogContent, MatDialogTitle],
  templateUrl: './stack-discard-dialog.html',
  styles: `
    input { display: block; min-block-size: 44px; margin-block: .4rem; width: min(100%, 24rem); }
    mat-dialog-actions { gap: .5rem; flex-wrap: wrap; }
    .destructive:not(:disabled) { background: var(--bad); color: var(--bg); }
  `,
})
export class StackDiscardDialog {
  private readonly data = inject<DiscardData>(MAT_DIALOG_DATA);
  private readonly ref = inject<MatDialogRef<StackDiscardDialog, StackDiscardOutcome>>(MatDialogRef);
  private readonly stack = inject(StackService);
  private readonly destroyRef = inject(DestroyRef);
  protected readonly locale = inject(LocaleService);
  private readonly expiry = createCountdown();
  protected readonly retry = createCountdown();
  protected readonly preview = signal(this.data.preview);
  protected readonly typed = signal({ name: '' });
  protected readonly fields = form(this.typed);
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly reloadRequired = signal(false);
  protected readonly seconds = this.expiry.seconds;
  protected readonly expiryText = computed(() => minutesSeconds(this.seconds()));
  protected readonly changed = computed(() => this.preview().revision !== this.data.revision);
  protected readonly canDiscard = computed(() => !this.busy() && !this.reloadRequired() && this.seconds() > 0
    && this.retry.seconds() === 0 && this.typed().name === this.preview().name);

  constructor() {
    this.setPreview(this.data.preview);
  }

  protected cancel() {
    if (!this.busy()) this.ref.close('cancelled');
  }

  protected async discard(event: Event) {
    event.preventDefault();
    if (!this.canDiscard()) return;
    const { name, confirmNonce } = this.preview();
    await this.run(async () => {
      await this.stack.discard(name, { confirmName: this.typed().name, confirmNonce });
      if (!this.destroyRef.destroyed) this.ref.close('discarded');
    });
  }

  protected async reload() {
    if (this.busy() || this.retry.seconds()) return;
    await this.run(async () => {
      const preview = await this.stack.discardPreview(this.preview().name);
      if (!this.destroyRef.destroyed) this.setPreview(preview);
    });
  }

  private setPreview(preview: StackDiscardPreview) {
    this.preview.set(preview);
    this.typed.set({ name: '' });
    this.reloadRequired.set(false);
    this.expiry.start(stackNonceSeconds(preview.expiresAt));
  }

  private async run(action: () => Promise<void>) {
    this.error.set('');
    this.busy.set(true);
    this.ref.disableClose = true;
    try {
      await action();
    } catch (error) {
      if (this.destroyRef.destroyed) return;
      const code = stackErrorCode(error);
      if (code === 'stack_deployed') {
        this.ref.close('deployed');
      } else if (code === 'denied') {
        this.reloadRequired.set(true);
        this.typed.set({ name: '' });
        this.error.set(this.locale.t('stacks.discard.expired'));
      } else {
        if (code === 'busy') this.retry.start(stackRetrySeconds(error));
        this.error.set(this.locale.errorText(error));
      }
    } finally {
      if (!this.destroyRef.destroyed) {
        this.busy.set(false);
        this.ref.disableClose = false;
      }
    }
  }
}
