import { Component, Injector, computed, inject, signal } from '@angular/core';
import { MatButton } from '@angular/material/button';
import {
  MAT_DIALOG_DATA, MatDialog, MatDialogActions, MatDialogContent, MatDialogRef, MatDialogTitle,
} from '@angular/material/dialog';
import { firstValueFrom } from 'rxjs';
import { CheckResult } from '../../../../core/api/compose';
import { createCountdown } from '../../../../core/api/retry-after';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { SafeText } from '../../../../shared/safe-text/safe-text';
import { ComposeRegistryLogins } from '../shared/registry-logins';
import { ComposeSelection } from '../shared/selection';
import { ComposeWarnings } from '../shared/warnings';

export interface CheckDialogData {
  name: string;
  result: CheckResult;
  /** Die vorige Bestätigung galt nicht mehr: Hinweis zeigen. */
  changed: boolean;
  /** Fehlt: aus der Datei. */
  source?: 'file' | 'previous' | 'update';
}

export type CheckDialogResult =
  | { action: 'deploy'; confirmName?: string }
  | { action: 'recheck' }
  | { action: 'goto'; line: number }
  | undefined;

const EXPIRES_SOON_SECONDS = 20;
const NONCE_SECONDS = 120;

/** Bestätigung vor dem Bereitstellen (stack-compose-ui.md §6): ein Button bestätigt alles. */
export async function openCheckDialog(injector: Injector, data: CheckDialogData): Promise<CheckDialogResult> {
  const ref = injector.get(MatDialog).open<CheckDialog, CheckDialogData, CheckDialogResult>(CheckDialog, {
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
  selector: 'app-compose-check-dialog',
  imports: [ComposeRegistryLogins, ComposeSelection, ComposeWarnings, MatButton, MatDialogActions, MatDialogContent, MatDialogTitle, SafeText],
  styleUrl: './check-dialog.scss',
  templateUrl: './check-dialog.html',
})
export class CheckDialog {
  protected readonly locale = inject(LocaleService);
  protected readonly data = inject<CheckDialogData>(MAT_DIALOG_DATA);
  protected readonly ref = inject<MatDialogRef<CheckDialog, CheckDialogResult>>(MatDialogRef);
  protected readonly result = this.data.result;
  protected readonly summary = this.data.source === 'previous' ? ['compose.previous.help']
    : this.data.source === 'update'
      ? [this.result.selection ? 'compose.services.help' : 'compose.update.help', 'compose.update.notEffective']
      : ['compose.deploy.summary'];
  /** Aktualisieren hat eigene Titel und Knöpfe; alles andere ist „Bereitstellen“. */
  private readonly update = this.data.source === 'update';
  protected readonly titleKey = this.result.selection ? 'compose.services.dialogTitle'
    : this.update ? 'compose.update.dialogTitle' : 'compose.deploy.title';
  protected readonly submitKey = this.update
    ? (this.result.warnings.length ? 'update.submitAnyway' : 'update.stack.submit')
    : (this.result.warnings.length ? 'compose.deploy.submitAnyway' : 'compose.deploy.submit');
  protected readonly takeover = this.result.takeover;
  protected readonly draft = this.result.draft;
  protected readonly newWarnings = this.result.warnings.filter((w) => w.new);
  protected readonly oldWarnings = this.result.warnings.filter((w) => !w.new);
  protected readonly typed = signal('');
  private readonly remaining = createCountdown();
  protected readonly expired = computed(() => this.remaining.seconds() === 0);
  protected readonly soon = computed(() => !this.expired() && this.remaining.seconds() <= EXPIRES_SOON_SECONDS);
  protected readonly time = computed(() => {
    const s = this.remaining.seconds();
    return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`;
  });
  protected readonly canDeploy = computed(
    () => !this.expired() && (!this.takeover || this.typed() === this.data.name));

  constructor() {
    // Falsch gehende Client-Uhr: die Nonce ist gerade erst ausgestellt, der Server entscheidet.
    const left = (Date.parse(this.result.expiresAt) - Date.now()) / 1000;
    this.remaining.start(left > 0 && left <= NONCE_SECONDS ? left : NONCE_SECONDS - 10);
  }

  protected deploy() {
    if (!this.canDeploy()) return;
    this.ref.close({ action: 'deploy', ...(this.takeover ? { confirmName: this.typed() } : {}) });
  }

  protected goto(line: number) {
    this.ref.close({ action: 'goto', line });
  }

  protected reasonText(reason: string): string {
    const key = `compose.draft.reason.${reason}`;
    return this.locale.t(this.locale.has(key) ? key : 'compose.warning.unknown');
  }

  protected mountText(m: { type: string; source: string; target: string }): string {
    return `${m.type}: ${m.source} → ${m.target}`;
  }
}
