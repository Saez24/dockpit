import { HttpErrorResponse } from '@angular/common/http';
import { Component, DestroyRef, Injector, computed, inject, signal } from '@angular/core';
import { MatButton } from '@angular/material/button';
import {
  MAT_DIALOG_DATA, MatDialog, MatDialogActions, MatDialogContent, MatDialogRef, MatDialogTitle,
} from '@angular/material/dialog';
import { firstValueFrom } from 'rxjs';
import { ComposeRemovePreview } from '../../../../core/api/compose';
import { ComposeService } from '../../../../core/api/compose.service';
import { createCountdown } from '../../../../core/api/retry-after';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { SafeText } from '../../../../shared/safe-text/safe-text';
import { composeErrorBody, composeErrorText, retrySeconds } from '../shared/compose-texts';

export interface RemoveDialogData {
  name: string;
}

export type RemoveDialogResult =
  | { kind: 'started'; jobId: string }
  /** Keine verwertbare Antwort: Der Job läuft vielleicht. */
  | { kind: 'uncertain' }
  | undefined;

const NONCE_SECONDS = 120;
const UNCERTAIN_STATUS: ReadonlySet<number> = new Set([0, 500, 502, 504]);

/** Vorschau und Bestätigung „Stack entfernen“: Namen eintippen, Volumes nur mit Häkchen. */
export async function openRemoveDialog(injector: Injector, data: RemoveDialogData): Promise<RemoveDialogResult> {
  const ref = injector.get(MatDialog).open<RemoveDialog, RemoveDialogData, RemoveDialogResult>(RemoveDialog, {
    data,
    role: 'alertdialog',
    autoFocus: 'first-heading',
    restoreFocus: true,
    width: 'min(640px, 100vw)',
    maxWidth: '100vw',
    maxHeight: '100dvh',
    panelClass: 'app-dialog',
  });
  return firstValueFrom(ref.afterClosed());
}

@Component({
  selector: 'app-compose-remove-dialog',
  imports: [MatButton, MatDialogActions, MatDialogContent, MatDialogTitle, SafeText],
  styleUrl: './remove-dialog.scss',
  templateUrl: './remove-dialog.html',
})
export class RemoveDialog {
  protected readonly locale = inject(LocaleService);
  protected readonly data = inject<RemoveDialogData>(MAT_DIALOG_DATA);
  protected readonly ref = inject<MatDialogRef<RemoveDialog, RemoveDialogResult>>(MatDialogRef);
  private readonly api = inject(ComposeService);
  private readonly destroyRef = inject(DestroyRef);

  protected readonly deleteVolumes = signal(false);
  protected readonly preview = signal<ComposeRemovePreview | null>(null);
  /** `422 no_changes`. */
  protected readonly nothing = signal(false);
  protected readonly pending = signal(false);
  protected readonly error = signal('');
  protected readonly typed = signal('');
  protected readonly retry = createCountdown();
  private readonly remaining = createCountdown();
  protected readonly expired = computed(() => !!this.preview() && this.remaining.seconds() === 0);
  protected readonly time = computed(() => {
    const s = this.remaining.seconds();
    return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`;
  });
  protected readonly canSubmit = computed(() =>
    !!this.preview() && !this.pending() && !this.expired() && this.typed() === this.data.name);

  protected readonly removed = computed(() => {
    const p = this.preview();
    return {
      containers: p?.containers.filter((c) => c.class === 'own' || c.class === 'confirmed') ?? [],
      networks: p?.networks.filter((n) => n.remove) ?? [],
      volumes: p?.volumes.filter((v) => v.remove) ?? [],
    };
  });
  protected readonly kept = computed(() => {
    const p = this.preview();
    return {
      containers: p?.containers.filter((c) => c.class !== 'own' && c.class !== 'confirmed') ?? [],
      resources: [...(p?.networks ?? []), ...(p?.volumes ?? [])].filter((r) => !r.remove),
    };
  });

  constructor() {
    void this.load();
  }

  protected async load() {
    if (this.pending()) return;
    this.pending.set(true);
    this.typed.set('');
    this.preview.set(null);
    this.nothing.set(false);
    this.remaining.stop();
    try {
      const preview = await this.api.removePreview(this.data.name, this.deleteVolumes());
      if (this.destroyRef.destroyed) return;
      this.preview.set(preview);
      // Falsch gehende Client-Uhr: die Nonce ist gerade erst ausgestellt, der Server entscheidet.
      const left = (Date.parse(preview.expiresAt) - Date.now()) / 1000;
      this.remaining.start(left > 0 && left <= NONCE_SECONDS ? left : NONCE_SECONDS - 10);
    } catch (error) {
      if (composeErrorBody(error).error === 'no_changes') this.nothing.set(true);
      else this.fail(error);
    } finally {
      this.pending.set(false);
    }
  }

  protected toggleVolumes(on: boolean) {
    this.deleteVolumes.set(on);
    this.error.set('');
    void this.load();
  }

  protected async submit() {
    const preview = this.preview();
    if (!preview || !this.canSubmit()) return;
    this.pending.set(true);
    this.error.set('');
    let reload = false;
    try {
      const jobId = await this.api.remove(this.data.name, { confirmNonce: preview.confirmNonce, confirmName: this.typed() });
      this.ref.close({ kind: 'started', jobId });
    } catch (error) {
      const code = composeErrorBody(error).error;
      if (code === 'conflict') {
        this.error.set(this.locale.t('compose.remove.conflict'));
        reload = true;
      } else if (error instanceof HttpErrorResponse && UNCERTAIN_STATUS.has(error.status)) {
        this.ref.close({ kind: 'uncertain' });
      } else {
        // Die Nonce gilt nur einmal: nie von selbst wiederholen, sondern neue Vorschau anbieten.
        this.fail(error);
        this.preview.set(null);
        this.remaining.stop();
      }
    } finally {
      this.pending.set(false);
    }
    if (reload) await this.load();
  }

  protected warningText(code: string): string {
    const key = `compose.remove.warning.${code}`;
    if (!/^[a-z_]+$/.test(code) || !this.locale.has(key)) return this.locale.t('compose.remove.warning.unknown');
    return this.locale.format(key, { names: this.preview()?.uncheckedStacks.join(', ') ?? '' });
  }

  protected reasonText(reason: string): string {
    const key = `compose.remove.reason.${reason}`;
    return /^[a-z_]+$/.test(reason) && this.locale.has(key) ? this.locale.t(key) : this.locale.t('compose.remove.keptLabel');
  }

  private fail(error: unknown) {
    this.error.set(composeErrorBody(error).error === 'denied'
      ? this.locale.t('compose.remove.expired')
      : composeErrorText(this.locale, error));
    if (error instanceof HttpErrorResponse) this.retry.start(retrySeconds(error));
  }
}
